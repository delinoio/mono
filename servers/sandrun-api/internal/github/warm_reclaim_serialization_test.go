// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

// reclaimClaimGate pauses the second warm reclaim transaction, the one that
// calls the provider. Both reclaim transactions read the surplus claim of the
// candidate with the same statement, so the second execution of the statement
// marks the second transaction, after it holds the organization and
// installation locks and before it locks the pool.
type reclaimClaimGate struct {
	// claimBackend is the PostgreSQL backend that read a surplus claim last.
	// During the provider call this is the second reclaim transaction.
	claimBackend atomic.Uint32

	calls   atomic.Int32
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

const surplusClaimStatement = "SELECT EXISTS (SELECT FROM github_surplus_checks WHERE claimed_runner_id = $1)"

func (g *reclaimClaimGate) TraceQueryStart(ctx context.Context, conn *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if q.SQL != surplusClaimStatement {
		return ctx
	}
	g.claimBackend.Store(conn.PgConn().PID())
	if g.armed.Load() && g.calls.Add(1) == 2 {
		close(g.entered)
		select {
		case <-g.release:
		case <-ctx.Done():
		}
	}
	return ctx
}

func (*reclaimClaimGate) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

type warmReclaimFixture struct {
	w      *ghWorld
	gate   *reclaimClaimGate
	warm   *sandrunv1.Runner
	name   string
	regID  int64
	highID string
}

// newWarmReclaimFixture links one installation with a low-priority profile
// that keeps one warm runner. A high-priority profile of the same installation
// needs the only OwnSand slot, so the dispatcher reclaims that warm runner.
func newWarmReclaimFixture(t *testing.T, budget time.Duration) *warmReclaimFixture {
	t.Helper()
	f := &warmReclaimFixture{gate: &reclaimClaimGate{entered: make(chan struct{}), release: make(chan struct{})}}
	f.w = newGHWorld(t, worldOpts{manualDispatch: true, warmReclaimTimeout: budget}, func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.Tracer = f.gate
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})
	w := f.w
	w.os.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 1 })
	w.link(t, 501, "acme")
	low := ghProfile("linux", 1)
	low.Priority = sandrunv1.Priority_PRIORITY_LOW
	w.createProfile(t, low)
	runSurplusTestDrivers(t, w)
	w.l.Engine.Pass(t.Context(), w.org.ID)
	eventually(t, "a warm runner", func() bool {
		idle := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
		if len(idle) != 1 {
			return false
		}
		f.warm = idle[0]
		return true
	})
	f.name = "sandrun-" + f.warm.GetRunnerId()
	reg, ok := w.gh.RunnerByName(f.name)
	if !ok {
		t.Fatal("the warm runner has no GitHub registration")
	}
	f.regID = reg.ID
	high := ghProfile("big", 0)
	high.Priority = sandrunv1.Priority_PRIORITY_HIGH
	f.highID = w.createProfile(t, high)
	w.send(t, "workflow_job", job("queued", 501, 1, []string{"sandrun-big"}, ""))
	return f
}

// pass runs one dispatch pass in the background.
func (f *warmReclaimFixture) pass(t *testing.T) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.w.l.Engine.Pass(context.WithoutCancel(t.Context()), f.w.org.ID)
	}()
	return done
}

func (f *warmReclaimFixture) markerSet(t *testing.T) bool {
	t.Helper()
	var removed bool
	if err := f.w.env.DB.Pool.QueryRow(t.Context(), "SELECT registration_removed FROM github_runners WHERE runner_id = $1", f.warm.GetRunnerId()).Scan(&removed); err != nil {
		t.Fatal(err)
	}
	return removed
}

func (f *warmReclaimFixture) assertWarmRunnerIntact(t *testing.T) {
	t.Helper()
	w := f.w
	if r := w.runner(t, f.warm.GetRunnerId()); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
		t.Fatalf("warm runner = %v, want it waiting for work", r)
	}
	if _, ok := w.gh.RunnerByName(f.name); !ok {
		t.Fatal("the registration of the warm runner was removed")
	}
	if f.markerSet(t) || w.os.Calls("DeleteSandbox") != 0 {
		t.Fatal("the warm runner has a removal marker or lost its sandbox")
	}
}

// sendQueuedInBackground delivers a queued job and reports the delivery's end.
func (f *warmReclaimFixture) sendQueuedInBackground(t *testing.T, jobID int64, labels []string) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.w.send(t, "workflow_job", job("queued", 501, jobID, labels, ""))
	}()
	return done
}

// poolLockWaiters counts the backends of this test's database that wait in the
// surplus pool lock statement for the holder backend. pg_stat_activity lists
// the whole server, which the parallel tests share.
func (f *warmReclaimFixture) poolLockWaiters(t *testing.T, holder uint32) int {
	t.Helper()
	var n int
	if err := f.w.env.DB.Pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock' AND wait_event = 'advisory'
			AND query LIKE '%sandrun.github-surplus-pool:%' AND $1 = ANY(pg_blocking_pids(pid))`, holder).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestWarmReclaimJobBeforeFinalCheckKeepsRegistration: the first reclaim
// transaction found no demand and committed, which released the pool lock. A
// job of the candidate's pool commits before the second transaction decides.
// The second transaction must see the job and keep the registration, so the
// runner stays available for the job.
func TestWarmReclaimJobBeforeFinalCheckKeepsRegistration(t *testing.T) {
	t.Parallel()
	f := newWarmReclaimFixture(t, 0)
	w := f.w
	f.gate.armed.Store(true)
	passDone := f.pass(t)
	awaitUnlinkStep(t, "the reclaim before its final check", f.gate.entered)
	w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
	close(f.gate.release)
	awaitUnlinkStep(t, "the dispatch pass", passDone)

	if w.gh.Calls("delete_runner") != 0 {
		t.Fatalf("the reclaim sent %d runner DELETE calls although the job needs the runner", w.gh.Calls("delete_runner"))
	}
	f.assertWarmRunnerIntact(t)
	if req := w.requestOfJob(t, 2); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("request of the same-pool job = %v, want queued", req)
	}
}

// TestWarmReclaimHoldsPoolLockThroughProviderCall: a same-pool delivery waits
// for the pool lock while the provider call runs, an unrelated pool admits its
// job, and a confirmed removal still finishes the guarded transition to
// DELETING and the sandbox cleanup although the delivery committed first.
func TestWarmReclaimHoldsPoolLockThroughProviderCall(t *testing.T) {
	t.Parallel()
	f := newWarmReclaimFixture(t, 0)
	w := f.w
	w.createProfile(t, ghProfile("other", 0))
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	w.gh.Update(func() {
		w.gh.DeleteGate = func(id int64) {
			if id == f.regID {
				once.Do(func() { close(entered) })
				<-release
			}
		}
	})
	releaseProvider := sync.OnceFunc(func() { close(release) })
	defer releaseProvider()
	passDone := f.pass(t)
	awaitUnlinkStep(t, "the provider call", entered)
	reclaim := f.gate.claimBackend.Load()

	sameDone := f.sendQueuedInBackground(t, 2, sandRunLinux)
	eventually(t, "the same-pool delivery waits for the pool lock", func() bool { return f.poolLockWaiters(t, reclaim) > 0 })
	select {
	case <-sameDone:
		t.Fatal("the same-pool delivery committed during the provider call")
	default:
	}
	otherDone := f.sendQueuedInBackground(t, 3, []string{"sandrun-other"})
	awaitUnlinkStep(t, "the delivery of an unrelated pool", otherDone)

	releaseProvider()
	awaitUnlinkStep(t, "the same-pool delivery", sameDone)
	awaitUnlinkStep(t, "the dispatch pass", passDone)

	eventually(t, "the confirmed removal finishes the reclaim", func() bool {
		r := w.runner(t, f.warm.GetRunnerId())
		return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED &&
			r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WARM_RECLAIMED
	})
	if _, ok := w.gh.RunnerByName(f.name); ok || w.os.Calls("DeleteSandbox") == 0 {
		t.Fatal("the reclaim did not remove the registration and the sandbox")
	}
	if req := w.requestOfJob(t, 2); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("request of the same-pool job = %v, want queued", req)
	}
}

// TestWarmReclaimUnconfirmedRemovalKeepsRunner: a busy refusal and a provider
// call that reaches its deadline both release the pool lock without a
// confirmed removal. The waiting delivery proceeds, SandRun records no marker
// and the sandbox stays.
func TestWarmReclaimUnconfirmedRemovalKeepsRunner(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f *warmReclaimFixture, entered chan struct{})
	}{
		{name: "busy refusal", setup: func(t *testing.T, f *warmReclaimFixture, entered chan struct{}) {
			f.w.gh.SetBusyByID(f.regID, true)
			var once sync.Once
			f.w.gh.Update(func() {
				f.w.gh.DeleteGate = func(int64) {
					once.Do(func() { close(entered) })
					time.Sleep(300 * time.Millisecond)
				}
			})
		}},
		{name: "provider deadline", setup: func(t *testing.T, f *warmReclaimFixture, entered chan struct{}) {
			var once sync.Once
			f.w.gh.Update(func() {
				f.w.gh.DeleteRequestGate = func(ctx context.Context, _ int64) {
					once.Do(func() { close(entered) })
					<-ctx.Done()
				}
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWarmReclaimFixture(t, 500*time.Millisecond)
			w := f.w
			entered := make(chan struct{})
			tc.setup(t, f, entered)
			passDone := f.pass(t)
			awaitUnlinkStep(t, "the provider call", entered)
			sameDone := f.sendQueuedInBackground(t, 2, sandRunLinux)
			awaitUnlinkStep(t, "the same-pool delivery", sameDone)
			awaitUnlinkStep(t, "the dispatch pass", passDone)

			f.assertWarmRunnerIntact(t)
			if req := w.requestOfJob(t, 2); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
				t.Fatalf("request of the same-pool job = %v, want queued", req)
			}
		})
	}
}
