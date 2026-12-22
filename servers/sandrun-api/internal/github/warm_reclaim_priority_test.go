// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// profileReadFault is a pgx query tracer that fails one single-row read of the
// armed profile with a context error, which is not a NotFound error. Later
// reads succeed, like after a temporary database error.
type profileReadFault struct {
	armed atomic.Pointer[string]
}

func (f *profileReadFault) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	id := f.armed.Load()
	if id == nil || !strings.HasPrefix(q.SQL, "SELECT runner_profile_id::text") || !strings.HasSuffix(q.SQL, "AND runner_profile_id = $2") ||
		len(q.Args) != 2 || q.Args[1] != *id || !f.armed.CompareAndSwap(id, nil) {
		return ctx
	}
	failed, cancel := context.WithCancel(ctx)
	cancel()
	return failed
}

func (*profileReadFault) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

type reclaimPriorityWorld struct {
	*ghWorld
	fault             *profileReadFault
	idle              sandrunv1.RunnerState
	highID, lowID     string
	highRun, lowRun   *sandrunv1.Runner
	pooledWarmRunners bool
}

// newReclaimPriorityWorld fills the OwnSand capacity with one warm runner of
// a HIGH and one of a LOW priority profile and then queues two requests of a
// third profile. The HIGH priority runner is the older one, so only the
// priority order makes the LOW priority runner go first.
func newReclaimPriorityWorld(t *testing.T, pooled bool) *reclaimPriorityWorld {
	t.Helper()
	fault := &profileReadFault{}
	w := &reclaimPriorityWorld{
		ghWorld: newGHWorld(t, worldOpts{manualDispatch: true}, testenv.WithQueryTracer(t, fault)),
		fault:   fault, idle: sandrunv1.RunnerState_RUNNER_STATE_WARM, pooledWarmRunners: pooled,
	}
	if pooled {
		w.idle = sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	}
	w.os.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 2 })
	w.link(t, 501, "acme")
	create := func(name string, priority sandrunv1.Priority) string {
		p := ghProfile(name, 1)
		p.Priority = priority
		if !pooled {
			p.WorkloadKind = sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION
			p.WorkspacePath = "/home/dev/work"
		}
		return w.createProfile(t, p)
	}
	w.highID = create("high", sandrunv1.Priority_PRIORITY_HIGH)
	runSurplusTestDrivers(t, w.ghWorld)
	w.l.Engine.Pass(t.Context(), w.org.ID)
	eventually(t, "the HIGH priority warm runner", func() bool { return len(w.runnersIn(t, w.idle)) == 1 })
	w.highRun = w.runnersIn(t, w.idle)[0]
	w.lowID = create("low", sandrunv1.Priority_PRIORITY_LOW)
	w.l.Engine.Pass(t.Context(), w.org.ID)
	eventually(t, "two warm runners", func() bool { return len(w.runnersIn(t, w.idle)) == 2 })
	for _, r := range w.runnersIn(t, w.idle) {
		if r.GetRunnerProfileId() == w.lowID {
			w.lowRun = r
		}
	}
	if w.lowRun == nil || w.highRun.GetRunnerProfileId() != w.highID {
		t.Fatalf("warm runners %v and %v", w.highRun, w.lowRun)
	}
	big := ghProfile("big", 0)
	big.Priority = sandrunv1.Priority_PRIORITY_HIGH
	w.createProfile(t, big)
	w.send(t, "workflow_job", job("queued", 501, 1, []string{"sandrun-big"}, ""))
	w.send(t, "workflow_job", job("queued", 501, 2, []string{"sandrun-big"}, ""))
	return w
}

func (w *reclaimPriorityWorld) wantIdle(t *testing.T, runners ...*sandrunv1.Runner) {
	t.Helper()
	for _, want := range runners {
		if got := w.runner(t, want.GetRunnerId()).GetState(); got != w.idle {
			t.Fatalf("runner of profile %s is %v, want %v", want.GetRunnerProfileId(), got, w.idle)
		}
		if _, ok := w.gh.RunnerByName("sandrun-" + want.GetRunnerId()); w.pooledWarmRunners && !ok {
			t.Fatalf("the registration of the runner of profile %s was removed", want.GetRunnerProfileId())
		}
	}
}

func (w *reclaimPriorityWorld) wantReclaimed(t *testing.T, gone *sandrunv1.Runner) {
	t.Helper()
	eventually(t, "the warm runner reclaimed", func() bool {
		r := w.runner(t, gone.GetRunnerId())
		return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED &&
			r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WARM_RECLAIMED
	})
}

// TestWarmReclaimDefersOnUnknownPriority: a failed priority read that is not
// NotFound leaves the reclaim order unknown, so the whole pass deletes no
// warm runner, although a second rejected request could read the priority.
// The next pass reclaims the LOW priority runner.
func TestWarmReclaimDefersOnUnknownPriority(t *testing.T) {
	t.Parallel()
	for _, pooled := range []bool{false, true} {
		t.Run(warmProfileKind(pooled), func(t *testing.T) {
			t.Parallel()
			w := newReclaimPriorityWorld(t, pooled)
			w.fault.armed.Store(&w.highID)
			w.l.Engine.Pass(t.Context(), w.org.ID)
			if w.fault.armed.Load() != nil {
				t.Fatal("the pass did not read the HIGH priority profile")
			}
			w.wantIdle(t, w.highRun, w.lowRun)
			if logs := w.env.Logs.String(); !strings.Contains(logs, `"reason":"priority_read_failed"`) {
				t.Fatal("the failed priority read was not logged")
			}

			w.l.Engine.Pass(t.Context(), w.org.ID)
			w.wantReclaimed(t, w.lowRun)
			w.wantIdle(t, w.highRun)
		})
	}
}

// TestWarmReclaimTakesMissingProfileFirst: a profile that is confirmed
// missing keeps its special rank and its runner goes before the LOW priority
// one. A pooled runner cannot lose its profile row, so only a runner that is
// bound at dispatch covers this case.
func TestWarmReclaimTakesMissingProfileFirst(t *testing.T) {
	t.Parallel()
	w := newReclaimPriorityWorld(t, false)
	// The pass lists the profiles before it creates a sandbox, so remove the
	// profile row while the first create runs, before the reclaim reads it.
	var removed atomic.Bool
	w.os.SetCreateHook(func(ctx context.Context) error {
		if removed.CompareAndSwap(false, true) {
			if _, err := w.env.DB.Pool.Exec(context.WithoutCancel(ctx), "DELETE FROM runner_profiles WHERE runner_profile_id = $1", w.highID); err != nil {
				t.Errorf("remove the profile: %v", err)
			}
		}
		return nil
	})
	w.l.Engine.Pass(t.Context(), w.org.ID)
	w.wantReclaimed(t, w.highRun)
	w.wantIdle(t, w.lowRun)
}
