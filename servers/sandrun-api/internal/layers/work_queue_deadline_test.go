// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/lease"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestWarmBindingQueueDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		advance time.Duration
	}{
		{"at_deadline", time.Hour},
		{"before_deadline", time.Hour - time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorkWorld(t, devsession.Timing{})
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			profileID := w.createProfile(t, devProfileProto("warm", 1, 0))
			var warm *sandrunv1.Runner
			eventuallyCtx(t, "an idle warm runner", func(ctx context.Context) (bool, error) {
				runners, err := listRunners(ctx, w.env.User(w.org.Owner).Work, w.org.ID, sandrunv1.RunnerState_RUNNER_STATE_WARM)
				if err != nil || len(runners) != 1 {
					return false, err
				}
				warm = runners[0]
				return true, nil
			})

			// The holder runs outside the application pool so that a pool capped at
			// one connection still serves the request RPC and the dispatch pass.
			holder := holdTxOutsidePool(t, w.env, "SELECT 1 FROM runners WHERE runner_id = $1 FOR UPDATE", warm.GetRunnerId())
			member := w.env.User(w.org.Member)
			id := w.createSessionWithin(t, member, profileID).GetDevSessionId()
			waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: "FROM runners WHERE runner_id = $1 FOR UPDATE"})
			w.env.Clock.Advance(tc.advance)
			holder.commit()

			if tc.advance == time.Hour {
				w.waitState(t, id, sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
				assertQueueExpiry(t, requireWorkRequest(ctx, t, w, id))
				runner := w.runner(t, warm.GetRunnerId())
				if runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_WARM || runner.GetRequestId() != "" {
					t.Fatalf("runner after expiry: %v", runner)
				}
				id = w.createSession(t, member, profileID).GetDevSessionId()
			}
			w.waitState(t, id, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
			w.env.Clock.Advance(2 * time.Millisecond)
			w.l.Engine.Pass(context.Background(), w.org.ID)
			req := requireWorkRequest(ctx, t, w, id)
			if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || req.GetStartAttempts() != 1 || req.GetRunnerId() != warm.GetRunnerId() {
				t.Fatalf("request after warm binding: %v", req)
			}
		})
	}
}

type warmBindingGate struct {
	runnerID    string
	beforeLock  string
	entered     chan struct{}
	resume      chan struct{}
	runnerLocks int
}

func (g *warmBindingGate) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if ctx.Value(manualDispatchKey{}) == nil {
		return ctx
	}
	const runnerLock = "FROM runners WHERE runner_id = $1 FOR UPDATE"
	if strings.HasSuffix(q.SQL, runnerLock) && q.Args[0] == g.runnerID {
		g.runnerLocks++
	}
	if g.beforeLock != "" && strings.HasSuffix(q.SQL, g.beforeLock) {
		g.beforeLock = ""
		close(g.entered)
		select {
		case <-g.resume:
		case <-ctx.Done():
		}
	}
	return ctx
}

func (*warmBindingGate) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestWarmBindingSamePass(t *testing.T) {
	t.Parallel()
	const (
		queued   = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		starting = sandrunv1.RequestState_REQUEST_STATE_STARTING
		canceled = sandrunv1.RequestState_REQUEST_STATE_CANCELED
		expired  = sandrunv1.RequestState_REQUEST_STATE_EXPIRED
	)
	for _, tc := range []struct {
		name          string
		first, second sandrunv1.RequestState
		staleRunner   bool
		alternateWarm bool
		createCalls   int
	}{
		{name: "canceled", first: canceled, second: starting, createCalls: 1},
		{name: "committed_binding", first: starting, second: queued, createCalls: 2},
		{name: "binding_deadline", first: expired, second: starting, createCalls: 1},
		{name: "stale_runner", first: queued, second: queued, staleRunner: true, createCalls: 3},
		{name: "stale_runner_with_alternate", first: starting, second: queued, staleRunner: true, alternateWarm: true, createCalls: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorkWorld(t, devsession.Timing{})
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			warmCount := int32(1)
			if tc.alternateWarm {
				warmCount = 2
			}
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = int(warmCount) })
			profileID := w.createProfile(t, devProfileProto("warm", warmCount, 0))
			var runnerIDs []string
			eventually(t, "warm runners", func() bool {
				rows, err := w.env.DB.Pool.Query(ctx, `SELECT runner_id::text FROM runners
					WHERE runner_profile_id = $1 AND state = $2 ORDER BY create_time, runner_id`,
					profileID, int16(sandrunv1.RunnerState_RUNNER_STATE_WARM))
				if err != nil {
					t.Fatal(err)
				}
				runnerIDs, err = pgx.CollectRows(rows, pgx.RowTo[string])
				if err != nil {
					t.Fatal(err)
				}
				return len(runnerIDs) == int(warmCount)
			})
			runnerID := runnerIDs[0]

			// Park the lease before creating demand so only the manual pass
			// can dispatch it and the reconciler cannot advance the runner.
			w.env.Stop()
			parked := lease.Lease{DB: w.env.DB, InstanceID: "parked"}
			if held, err := parked.TryAcquire(ctx); err != nil || !held {
				t.Fatalf("park lease: held=%v, err=%v", held, err)
			}
			defer parked.Release()

			g := &warmBindingGate{
				runnerID:   runnerID,
				beforeLock: "FROM requests WHERE request_id = $1 FOR UPDATE",
				entered:    make(chan struct{}),
				resume:     make(chan struct{}),
			}
			if tc.staleRunner {
				g.beforeLock = "FROM runners WHERE runner_id = $1 FOR UPDATE"
			}
			var replica layers.Layers
			w.env = w.env.NewReplica(t, testenv.WithLayers(w.fake, &replica), func(o *app.Options) {
				cfg := o.DB.Pool.Config()
				cfg.ConnConfig.Tracer = g
				// The manual pass holds its connection at the gate while the
				// canceled case cancels the request through this replica, so a
				// one-connection URL must not apply to the traced replica.
				cfg.MaxConns = max(cfg.MaxConns, 2)
				pool, err := pgxpool.NewWithConfig(ctx, cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(pool.Close)
				o.DB = &db.DB{Pool: pool}
			})
			member := w.env.User(w.org.Member)
			first := w.createSession(t, member, profileID).GetDevSessionId()
			w.env.Clock.Advance(time.Millisecond)
			second := w.createSession(t, member, profileID).GetDevSessionId()

			dispatched := make(chan struct{})
			go func() {
				defer close(dispatched)
				replica.Engine.Pass(context.WithValue(ctx, manualDispatchKey{}, true), w.org.ID)
			}()
			select {
			case <-g.entered:
			case <-dispatched:
				t.Fatal("dispatch ended before reaching the warm binding")
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			switch {
			case tc.first == canceled:
				if _, err := w.env.User(w.org.Owner).Work.CancelRequest(ctx, connect.NewRequest(&sandrunv1.CancelRequestRequest{
					OrganizationId: w.org.ID, RequestId: first,
				})); err != nil {
					t.Fatal(err)
				}
			case tc.first == expired:
				w.env.Clock.Advance(time.Hour - time.Millisecond)
			case tc.staleRunner:
				if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE runners SET state = $2 WHERE runner_id = $1",
					runnerID, int16(sandrunv1.RunnerState_RUNNER_STATE_DELETING)); err != nil {
					t.Fatal(err)
				}
			}
			close(g.resume)
			select {
			case <-dispatched:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}

			for _, want := range []struct {
				id    string
				state sandrunv1.RequestState
			}{{first, tc.first}, {second, tc.second}} {
				req := requireWorkRequest(ctx, t, w, want.id)
				var attempts int32
				var boundRunner string
				if want.state == starting {
					attempts, boundRunner = 1, runnerID
					if tc.alternateWarm {
						boundRunner = runnerIDs[1]
					}
				}
				if req.GetState() != want.state || req.GetStartAttempts() != attempts || req.GetRunnerId() != boundRunner {
					t.Fatalf("request %s after dispatch: state=%s, attempts=%d, runner=%q, want %s, %d, %q",
						want.id, req.GetState(), req.GetStartAttempts(), req.GetRunnerId(), want.state, attempts, boundRunner)
				}
				if want.state == expired {
					assertQueueExpiry(t, req)
				}
				if want.state == canceled && req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER {
					t.Fatalf("canceled request end reason: %s", req.GetEndReason())
				}
			}
			if got := w.fake.Calls("CreateSandbox"); got != tc.createCalls {
				t.Fatalf("CreateSandbox calls: %d, want %d", got, tc.createCalls)
			}
			wantLocks := 1
			if tc.second == starting {
				wantLocks = 2
			}
			if g.runnerLocks != wantLocks {
				t.Fatalf("warm runner locks: %d, want %d", g.runnerLocks, wantLocks)
			}
			if tc.alternateWarm {
				t.Log("one pass bound the older request to the second warm runner and left the younger request queued")
			}
		})
	}
}

func TestWarmAssignmentRollback(t *testing.T) {
	t.Parallel()
	const (
		queued   = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		starting = sandrunv1.RequestState_REQUEST_STATE_STARTING
	)
	for _, tc := range []struct {
		name           string
		deferred       bool
		dropCommitAck  bool
		failRunnerRead bool
		runnerMoved    bool
		first, second  sandrunv1.RequestState
		runnerReads    int
		runnerLocks    int
		createCalls    int
	}{
		{name: "statement_error", first: queued, second: starting, runnerReads: 1, runnerLocks: 2, createCalls: 1},
		{name: "commit_rejected", deferred: true, first: queued, second: starting, runnerReads: 1, runnerLocks: 2, createCalls: 1},
		{name: "runner_read_failed", failRunnerRead: true, first: queued, second: queued, runnerReads: 1, runnerLocks: 1, createCalls: 3},
		{name: "runner_changed_profile", runnerMoved: true, first: queued, second: queued, runnerReads: 1, runnerLocks: 1, createCalls: 3},
		{name: "commit_ack_lost", dropCommitAck: true, first: starting, second: queued, runnerLocks: 1, createCalls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorkWorld(t, devsession.Timing{})
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 1 })
			profileID := w.createProfile(t, devProfileProto("warm", 1, 0))
			var runnerID string
			eventually(t, "one warm runner", func() bool {
				err := w.env.DB.Pool.QueryRow(ctx, "SELECT runner_id::text FROM runners WHERE runner_profile_id = $1 AND state = $2",
					profileID, int16(sandrunv1.RunnerState_RUNNER_STATE_WARM)).Scan(&runnerID)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					t.Fatal(err)
				}
				return err == nil
			})

			var newProfileID string
			if tc.runnerMoved {
				newProfileID = w.createProfile(t, devProfileProto("other", 0, 0))
			}
			w.env.StopBackground()
			parked := lease.Lease{DB: w.env.DB, InstanceID: "parked"}
			if held, err := parked.TryAcquire(ctx); err != nil || !held {
				t.Fatalf("park lease: held=%v, err=%v", held, err)
			}
			defer parked.Release()

			member := w.env.User(w.org.Member)
			first := w.createSession(t, member, profileID).GetDevSessionId()
			w.env.Clock.Advance(time.Millisecond)
			second := w.createSession(t, member, profileID).GetDevSessionId()

			trace := &warmAssignmentTrace{runnerID: runnerID}
			switch {
			case tc.failRunnerRead:
				trace.beforeRead = func(_ context.Context, conn *pgx.Conn) { _ = conn.PgConn().Conn().Close() }
			case tc.runnerMoved:
				trace.beforeRead = func(ctx context.Context, _ *pgx.Conn) {
					if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE runners SET runner_profile_id = $2 WHERE runner_id = $1",
						runnerID, newProfileID); err != nil {
						t.Fatal(err)
					}
				}
			}
			proxy := newAdmissionProxy(t, admissionDropAck)
			proxy.commitAfterQuery = "UPDATE requests SET start_attempts = start_attempts + 1"
			var replica layers.Layers
			replicaEnv := w.env.NewReplica(t, testenv.WithLayers(w.fake, &replica), func(o *app.Options) {
				cfg := o.DB.Pool.Config()
				cfg.ConnConfig.Tracer = trace
				if tc.dropCommitAck {
					if cfg.ConnConfig.TLSConfig != nil || len(cfg.ConnConfig.Fallbacks) != 0 {
						t.Skip("the PostgreSQL wire fault fixture requires sslmode=disable")
					}
					cfg.ConnConfig.DialFunc = proxy.dial
				}
				pool, err := pgxpool.NewWithConfig(ctx, cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(pool.Close)
				o.DB = &db.DB{Pool: pool}
			})
			if !tc.dropCommitAck {
				trigger := "CREATE TRIGGER fail_start BEFORE UPDATE ON requests"
				if tc.deferred {
					trigger = "CREATE CONSTRAINT TRIGGER fail_start AFTER UPDATE ON requests DEFERRABLE INITIALLY DEFERRED"
				}
				// Scope the failure to the first request's start attempt.
				if _, err := w.env.DB.Pool.Exec(ctx, fmt.Sprintf(`
					CREATE FUNCTION fail_start() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN RAISE EXCEPTION 'start attempt failed'; END; $$;
					%s FOR EACH ROW
					WHEN (OLD.request_id = '%s'::uuid AND NEW.start_attempts > OLD.start_attempts)
					EXECUTE FUNCTION fail_start();
				`, trigger, first)); err != nil {
					t.Fatal(err)
				}
			}

			dispatchCtx := context.WithValue(ctx, manualDispatchKey{}, true)
			replica.Engine.Pass(dispatchCtx, w.org.ID)
			if tc.dropCommitAck && proxy.armed.Load() {
				t.Fatal("the proxy did not drop the warm assignment's COMMIT acknowledgement")
			}
			if !strings.Contains(replicaEnv.Logs.String(), "dispatch_assign_failed") {
				t.Fatal("warm assignment failure was not logged")
			}
			assertRequest := func(id string, want sandrunv1.RequestState) {
				t.Helper()
				req := requireWorkRequest(ctx, t, w, id)
				var wantRunner string
				var attempts int32
				if want == starting {
					wantRunner, attempts = runnerID, 1
				}
				if req.GetState() != want || req.GetRunnerId() != wantRunner || req.GetStartAttempts() != attempts {
					t.Fatalf("request %s: state=%s, runner=%q, attempts=%d, want %s, %q, %d",
						id, req.GetState(), req.GetRunnerId(), req.GetStartAttempts(), want, wantRunner, attempts)
				}
			}
			assertRequest(first, tc.first)
			assertRequest(second, tc.second)
			var wantBinding string
			switch {
			case tc.first == starting:
				wantBinding = first
			case tc.second == starting:
				wantBinding = second
			}
			if got := w.runner(t, runnerID).GetRequestId(); got != wantBinding {
				t.Fatalf("warm runner binding = %q, want %q", got, wantBinding)
			}
			if trace.reads != tc.runnerReads || trace.locks != tc.runnerLocks {
				t.Fatalf("warm runner reads = %d, locks = %d, want %d and %d", trace.reads, trace.locks, tc.runnerReads, tc.runnerLocks)
			}
			if got := w.fake.Calls("CreateSandbox"); got != tc.createCalls {
				t.Fatalf("CreateSandbox calls = %d, want %d", got, tc.createCalls)
			}
			t.Logf("first request %s, second request %s, warm runner re-reads %d, warm runner locks %d, new CreateSandbox calls %d",
				tc.first, tc.second, trace.reads, trace.locks, tc.createCalls-1)

			// Each pass reads the open runners once for its snapshot. After a
			// create call that OwnSand rejects for capacity, the pass reads them
			// once more before it reclaims a warm runner, to check that the
			// rejected request still needs capacity. This fixture has one such
			// rejection in each of the two passes.
			const wantSnapshots = 2 + 2
			switch {
			case tc.dropCommitAck:
				replica.Engine.Pass(dispatchCtx, w.org.ID)
				assertRequest(first, starting)
				assertRequest(second, queued)
				if trace.snapshots != wantSnapshots || trace.locks != 1 || w.fake.Calls("CreateSandbox") != 3 {
					t.Fatalf("next pass: snapshots=%d, locks=%d, CreateSandbox calls=%d, want %d, 1, 3",
						trace.snapshots, trace.locks, w.fake.Calls("CreateSandbox"), wantSnapshots)
				}
				t.Log("next pass loaded the committed binding and sent the queued request to the cold path")
			case tc.failRunnerRead:
				replica.Engine.Pass(dispatchCtx, w.org.ID)
				assertRequest(first, queued)
				assertRequest(second, starting)
				if trace.snapshots != wantSnapshots || w.fake.Calls("CreateSandbox") != 3 {
					t.Fatalf("next pass: snapshots=%d, CreateSandbox calls=%d, want %d and 3",
						trace.snapshots, w.fake.Calls("CreateSandbox"), wantSnapshots)
				}
				t.Log("next pass loaded the idle runner again and assigned it to the second request")
			}
		})
	}
}

type warmAssignmentTrace struct {
	runnerID                string
	beforeRead              func(context.Context, *pgx.Conn)
	reads, locks, snapshots int
}

func (g *warmAssignmentTrace) TraceQueryStart(ctx context.Context, conn *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if ctx.Value(manualDispatchKey{}) == nil {
		return ctx
	}
	switch {
	case strings.HasSuffix(q.SQL, "FROM runners WHERE runner_id = $1 FOR UPDATE") && q.Args[0] == g.runnerID:
		g.locks++
	case strings.HasSuffix(q.SQL, "FROM runners WHERE organization_id = $1 AND runner_id = $2") && q.Args[1] == g.runnerID:
		g.reads++
		if g.beforeRead != nil {
			g.beforeRead(ctx, conn)
			g.beforeRead = nil
		}
	case strings.HasSuffix(q.SQL, "FROM runners WHERE organization_id = $1 AND state = ANY($2) ORDER BY create_time, runner_id"):
		g.snapshots++
	}
	return ctx
}

func (*warmAssignmentTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestColdReservationQueueDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		advance time.Duration
		expired bool
	}{
		{"at_deadline", time.Hour, true},
		{"before_deadline", time.Hour - time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorkWorld(t, devsession.Timing{})
			coldID := w.createProfile(t, devProfileProto("cold", 0, 0))
			warmID := w.createProfile(t, devProfileProto("unrelated-warm", 1, 0))
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()

			var warmRunnerID string
			eventually(t, "one unrelated warm runner", func() bool {
				err := w.env.DB.Pool.QueryRow(ctx, "SELECT runner_id::text FROM runners WHERE runner_profile_id = $1 AND state = $2",
					warmID, int16(sandrunv1.RunnerState_RUNNER_STATE_WARM)).Scan(&warmRunnerID)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					t.Fatal(err)
				}
				return err == nil
			})
			w.env.StopBackground()
			createCalls := w.fake.Calls("CreateSandbox")
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				if tc.expired {
					o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("no capacity"))
				}
			})

			id := w.createSession(t, w.env.User(w.org.Member), coldID).GetDevSessionId()
			// The holder runs outside the application pool so that Engine.Pass can
			// take the only connection of a pool capped at one and reach the lock.
			holder := holdTxOutsidePool(t, w.env, "SELECT 1 FROM requests WHERE request_id = $1 FOR UPDATE", id)
			done := make(chan struct{})
			go func() {
				defer close(done)
				w.l.Engine.Pass(ctx, w.org.ID)
			}()
			waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: "FROM requests WHERE request_id = $1 FOR UPDATE"})
			w.env.Clock.Advance(tc.advance)
			holder.commit()
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}

			var rows int
			if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM runners WHERE runner_profile_id = $1", coldID).Scan(&rows); err != nil {
				t.Fatal(err)
			}
			req := requireWorkRequest(ctx, t, w, id)
			calls := w.fake.Calls("CreateSandbox") - createCalls
			if tc.expired {
				if rows != 0 || calls != 0 {
					t.Fatalf("expired request runner rows = %d, CreateSandbox calls = %d, want zero", rows, calls)
				}
				assertQueueExpiry(t, req)
			} else if rows != 1 || calls != 1 || req.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING ||
				req.GetStartAttempts() != 1 || req.GetRunnerId() == "" {
				t.Fatalf("eligible request = %v, runner rows = %d, CreateSandbox calls = %d", req, rows, calls)
			}
			if runner := w.runner(t, warmRunnerID); runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_WARM {
				t.Fatalf("unrelated runner after dispatch: %v", runner)
			}
			t.Logf("request %s, runner rows = %d, CreateSandbox calls = %d, unrelated runner still warm", req.GetState(), rows, calls)
		})
	}
}

func TestColdBindingQueueDeadline(t *testing.T) {
	t.Parallel()
	const maxQueueWait = time.Second
	for _, tc := range []struct {
		name    string
		advance time.Duration
		retry   bool
	}{
		{"at_deadline", maxQueueWait, false},
		{"recover_lost_response_after_deadline", maxQueueWait + time.Millisecond, true},
		{"before_deadline", maxQueueWait - time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorkWorld(t, devsession.Timing{})
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			profile := devProfileProto("cold", 0, 0)
			profile.MaxQueueWait = durationpb.New(maxQueueWait)
			profileID := w.createProfile(t, profile)
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.StartRunning = false
				if tc.retry {
					o.CreateResponseError = connect.NewError(connect.CodeDeadlineExceeded, errors.New("lost response"))
				}
			})
			call := int32(1)
			if tc.retry {
				call = 2
			}
			wait, resume := holdCreateSandbox(t, w.fake, call)
			id := w.createSession(t, w.env.User(w.org.Member), profileID).GetDevSessionId()
			wait()
			if tc.retry {
				if n := len(w.fake.Sandboxes(w.osOrg)); n != 1 {
					t.Fatalf("sandboxes after the lost response: %d, want 1", n)
				}
				w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateResponseError = nil })
			}
			w.env.Clock.Advance(tc.advance)
			resume()

			if tc.advance < maxQueueWait {
				w.waitState(t, id, sandrunv1.RequestState_REQUEST_STATE_STARTING)
				w.env.Clock.Advance(2 * time.Millisecond)
				w.l.Engine.Pass(context.Background(), w.org.ID)
				req := requireWorkRequest(ctx, t, w, id)
				if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING || req.GetStartAttempts() != 1 {
					t.Fatalf("request after the queue deadline: %v", req)
				}
				w.fake.SetRunning(w.osOrg, w.runner(t, req.GetRunnerId()).GetOwnsandSandboxId())
				w.waitState(t, id, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
				return
			}

			w.waitState(t, id, sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
			assertQueueExpiry(t, requireWorkRequest(ctx, t, w, id))
			assertUnusedSandboxDeleted(t, w.fake, w.osOrg)
			if got := w.fake.Calls("CreateSandbox"); got != int(call) {
				t.Fatalf("CreateSandbox calls: %d, want %d", got, call)
			}
		})
	}
}

// workRequest reads a request once for an assertion under a context that ends
// with the test or after observeBudget. A fixture that already has its own
// bounded context uses requireWorkRequest.
func workRequest(t *testing.T, w *workWorld, id string) *sandrunv1.Request {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), observeBudget)
	defer cancel()
	return requireWorkRequest(ctx, t, w, id)
}

// requireWorkRequest reads a request under ctx and fails the test with the
// operation and request ID when the read fails, so a stalled GetRequest ends at
// the fixture deadline instead of hanging.
func requireWorkRequest(ctx context.Context, t *testing.T, w *workWorld, id string) *sandrunv1.Request {
	t.Helper()
	req, err := workRequestCtx(ctx, w, id)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

// workRequestCtx reads a request as the organization owner under ctx.
func workRequestCtx(ctx context.Context, w *workWorld, id string) (*sandrunv1.Request, error) {
	return workRequestFrom(ctx, w.env.User(w.org.Owner).Work, w.org.ID, id)
}

// workRequestFrom reads one request through work under ctx. The error names the
// operation and the request ID so a stalled read reports what it was waiting for.
func workRequestFrom(ctx context.Context, work sandrunv1connect.WorkServiceClient, orgID, id string) (*sandrunv1.Request, error) {
	req, err := getRequest(ctx, work, orgID, id)
	if err != nil {
		return nil, fmt.Errorf("get request %s: %w", id, err)
	}
	return req, nil
}

func assertQueueExpiry(t *testing.T, req *sandrunv1.Request) {
	t.Helper()
	if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_EXPIRED ||
		req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT ||
		req.GetStartAttempts() != 0 || req.GetRunnerId() != "" {
		t.Fatalf("request after queue expiry: %v", req)
	}
}

func assertUnusedSandboxDeleted(t *testing.T, fake *ownsandfake.Fake, orgID string) {
	t.Helper()
	eventually(t, "the unused sandbox is deleted", func() bool {
		sandboxes := fake.Sandboxes(orgID)
		return len(sandboxes) == 1 && sandboxes[0].GetState() == ownsandv1.SandboxState_SANDBOX_STATE_DELETED
	})
	if got := fake.Calls("Exec"); got != 0 {
		t.Fatalf("guest exec calls: %d, want 0", got)
	}
}

func holdCreateSandbox(t *testing.T, fake *ownsandfake.Fake, call int32) (wait, resume func()) {
	t.Helper()
	entered, released := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	resume = sync.OnceFunc(func() { close(released) })
	t.Cleanup(resume)
	fake.SetCreateHook(func(ctx context.Context) error {
		if calls.Add(1) != call {
			return nil
		}
		close(entered)
		select {
		case <-released:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	return func() {
		t.Helper()
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("CreateSandbox did not reach the barrier")
		}
	}, resume
}
