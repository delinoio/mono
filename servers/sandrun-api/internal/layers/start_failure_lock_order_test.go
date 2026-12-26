// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// These fixtures cover the lock order between a failed runner start and
// profile deletion. Profile deletion locks the profile FOR UPDATE and then the
// queued requests and the waiting runners of the profile. A failed start that
// locks a runner or request first and waits for the profile afterwards closes
// a cycle that PostgreSQL ends with SQLSTATE 40P01. Each scenario runs the
// settlement and the deletion in both lock orders. A statement gate on the
// application pool holds one side at a chosen statement, and the lock waiter
// observer proves which transaction waits for which before the gate opens.

const (
	profileForUpdateSQL   = "SELECT 1 FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR UPDATE"
	profileSweepFragment  = "FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR SHARE"
	deletionRunnerSweep   = "SELECT runner_id::text FROM runners WHERE organization_id = $1 AND runner_profile_id = $2"
	deletionQueuedSweep   = "SELECT request_id::text FROM requests WHERE organization_id = $1 AND ($2 = '' OR runner_profile_id::text = $2)"
	bindAttemptSQL        = "UPDATE requests SET start_attempts = start_attempts + 1 WHERE request_id = $1"
	lockRequestSQL        = "SELECT " + work.RequestColumns + " FROM requests WHERE request_id = $1 FOR UPDATE"
	startFailureWaitLimit = 15 * time.Second
)

// sqlGate observes or holds the first statement of the application pool that
// matches. The statement is held before PostgreSQL receives it.
type sqlGate struct {
	match      func(sql string, args []any) bool
	hold       bool
	armed      atomic.Bool
	pid        atomic.Int32
	reached    chan struct{}
	resume     chan struct{}
	resumeOnce sync.Once
}

func newSQLGate(t *testing.T, hold bool, match func(sql string, args []any) bool) *sqlGate {
	g := &sqlGate{match: match, hold: hold, reached: make(chan struct{}), resume: make(chan struct{})}
	t.Cleanup(g.release)
	return g
}

func (g *sqlGate) arm()     { g.armed.Store(true) }
func (g *sqlGate) release() { g.resumeOnce.Do(func() { close(g.resume) }) }

// wait blocks until the gate has seen its statement.
func (g *sqlGate) wait(t *testing.T, what string) int32 {
	t.Helper()
	select {
	case <-g.reached:
		return g.pid.Load()
	case <-time.After(startFailureWaitLimit):
		t.Fatalf("timed out waiting for %s", what)
		return 0
	}
}

type sqlGates []*sqlGate

func (gs sqlGates) TraceQueryStart(ctx context.Context, conn *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	for _, g := range gs {
		if !g.armed.Load() || !g.match(q.SQL, q.Args) || !g.armed.CompareAndSwap(true, false) {
			continue
		}
		g.pid.Store(int32(conn.PgConn().PID()))
		close(g.reached)
		if g.hold {
			select {
			case <-g.resume:
			case <-ctx.Done():
			}
		}
	}
	return ctx
}

func (gs sqlGates) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func argIs(args []any, want string) bool {
	return len(args) > 0 && args[len(args)-1] == want
}

type requestRow struct {
	state     sandrunv1.RequestState
	reason    sandrunv1.RequestEndReason
	attempts  int
	queueTime time.Time
}

func readRequestRow(t *testing.T, env *testenv.Env, id string) requestRow {
	t.Helper()
	var state, reason int16
	var row requestRow
	if err := env.DB.Pool.QueryRow(t.Context(), "SELECT state, COALESCE(end_reason, 0), start_attempts, queue_time FROM requests WHERE request_id = $1", id).
		Scan(&state, &reason, &row.attempts, &row.queueTime); err != nil {
		t.Fatal(err)
	}
	row.state, row.reason = sandrunv1.RequestState(state), sandrunv1.RequestEndReason(reason)
	return row
}

func readRunnerRow(t *testing.T, env *testenv.Env, id string) (sandrunv1.RunnerState, sandrunv1.RunnerEndReason, bool) {
	t.Helper()
	var state, reason int16
	var cleanup bool
	if err := env.DB.Pool.QueryRow(t.Context(), "SELECT state, COALESCE(end_reason, 0), sandbox_cleanup FROM runners WHERE runner_id = $1", id).
		Scan(&state, &reason, &cleanup); err != nil {
		t.Fatal(err)
	}
	return sandrunv1.RunnerState(state), sandrunv1.RunnerEndReason(reason), cleanup
}

func requireNoDeadlock(t *testing.T, env *testenv.Env) {
	t.Helper()
	logs := env.Logs.String()
	if strings.Contains(logs, "40P01") || strings.Contains(logs, "deadlock detected") {
		t.Fatalf("PostgreSQL reported a deadlock:\n%s", logs)
	}
}

// requireRowUnlocked fails when another transaction holds the row lock of the
// runner. The statement waits for nothing and its transaction ends at once.
func requireRowUnlocked(t *testing.T, env *testenv.Env, runnerID string) {
	t.Helper()
	conn, closeConn := openLockFixtureConn(t, t.Context(), env, "row probe")
	defer closeConn()
	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SELECT 1 FROM runners WHERE runner_id = $1 FOR UPDATE NOWAIT", runnerID); err != nil {
		t.Fatalf("the waiting settlement holds the lock of runner %s: %v", runnerID, err)
	}
}

func requireProfileDeleted(t *testing.T, env *testenv.Env, profileID string) {
	t.Helper()
	var n int
	if err := env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM runner_profiles WHERE runner_profile_id = $1", profileID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("runner profile rows = %d, %v; want the profile deleted", n, err)
	}
}

func countRunners(t *testing.T, env *testenv.Env, orgID string) int {
	t.Helper()
	var n int
	if err := env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM runners WHERE organization_id = $1", orgID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// startDeletion runs DeleteRunnerProfile on its own goroutine and reports the
// RPC error on the returned channel.
func startDeletion(t *testing.T, w *workWorld, profileID string) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	go func() {
		_, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: profileID}))
		done <- err
	}()
	return done
}

func awaitDeletion(t *testing.T, env *testenv.Env, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			// Report a PostgreSQL deadlock before the opaque internal error.
			requireNoDeadlock(t, env)
			t.Fatalf("DeleteRunnerProfile: %v", err)
		}
	case <-time.After(startFailureWaitLimit):
		t.Fatal("timed out waiting for DeleteRunnerProfile")
	}
}

// coldRejection is a queued DEV_SESSION whose cold runner is waiting for its
// CreateSandbox call, which OwnSand rejects once the test lets it.
type coldRejection struct {
	w         *workWorld
	profileID string
	requestID string
	runnerID  string
	queued    requestRow
	// reject lets the held CreateSandbox call answer with a rejection.
	reject      func()
	queuedSweep *sqlGate
	bindAttempt *sqlGate
	// deletionLock observes the profile lock of the deletion transaction.
	deletionLock *sqlGate
}

var errColdCreateRejected = connect.NewWireError(connect.CodeInvalidArgument, errors.New("OwnSand rejected the sandbox request"))

func newColdRejection(t *testing.T) *coldRejection {
	t.Helper()
	c := &coldRejection{}
	var requestID atomic.Pointer[string]
	c.queuedSweep = newSQLGate(t, true, func(sql string, _ []any) bool { return strings.HasPrefix(sql, deletionQueuedSweep) })
	c.deletionLock = newSQLGate(t, false, func(sql string, _ []any) bool { return sql == profileForUpdateSQL })
	c.bindAttempt = newSQLGate(t, true, func(sql string, args []any) bool {
		id := requestID.Load()
		return id != nil && sql == bindAttemptSQL && argIs(args, *id)
	})
	timing := testenv.FastWorkTiming()
	// The held CreateSandbox call must outlive the fixture steps.
	timing.CreateTimeout = time.Minute
	fake := ownsandfake.New()
	c.w = newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: fake, WorkTiming: &timing},
		testenv.WithPoolCapacityAtLeast(t, 16), testenv.WithQueryTracer(t, sqlGates{c.queuedSweep, c.deletionLock, c.bindAttempt}))
	w := c.w
	if _, err := w.env.User(w.org.Admin).Organization.UpdateOrganizationSettings(t.Context(), connect.NewRequest(&sandrunv1.UpdateOrganizationSettingsRequest{
		OrganizationId: w.org.ID, Settings: &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: proto.Int32(1)},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"max_dev_sessions_per_user"}}})); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var enteredOnce sync.Once
	c.reject = sync.OnceFunc(func() { close(release) })
	t.Cleanup(c.reject)
	w.fake.SetCreateHook(func(ctx context.Context) error {
		enteredOnce.Do(func() { close(entered) })
		select {
		case <-release:
			return errColdCreateRejected
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	c.profileID = w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	session := w.createSession(t, w.env.User(w.org.Member), c.profileID)
	c.requestID = session.GetDevSessionId()
	requestID.Store(&c.requestID)
	select {
	case <-entered:
	case <-time.After(startFailureWaitLimit):
		t.Fatal("timed out waiting for the cold CreateSandbox call")
	}
	c.queued = readRequestRow(t, w.env, c.requestID)
	if c.queued.state != sandrunv1.RequestState_REQUEST_STATE_QUEUED || c.queued.attempts != 0 {
		t.Fatalf("request during the create call = %+v, want QUEUED without attempts", c.queued)
	}
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT runner_id::text FROM runners WHERE organization_id = $1", w.org.ID).Scan(&c.runnerID); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestColdCreateRejectionLockOrderWithProfileDeletion(t *testing.T) {
	t.Parallel()

	t.Run("deletion first", func(t *testing.T) {
		c := newColdRejection(t)
		w := c.w
		c.queuedSweep.arm()
		deleted := startDeletion(t, w, c.profileID)
		deletionPID := c.queuedSweep.wait(t, "the deletion before its queued sweep")

		c.reject()
		waitForLockWaiter(t, w.env, lockWait{blockerPID: deletionPID, query: profileSweepFragment})
		requireRowUnlocked(t, w.env, c.runnerID)
		c.queuedSweep.release()

		awaitDeletion(t, w.env, deleted)
		requireProfileDeleted(t, w.env, c.profileID)
		ended := readRequestRow(t, w.env, c.requestID)
		if ended.state != sandrunv1.RequestState_REQUEST_STATE_CANCELED || ended.reason != sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED {
			t.Fatalf("request = %+v, want CANCELED/PROFILE_DELETED", ended)
		}
		eventually(t, "rejected runner failed", func() bool {
			state, reason, cleanup := readRunnerRow(t, w.env, c.runnerID)
			return state == sandrunv1.RunnerState_RUNNER_STATE_FAILED &&
				reason == sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED && !cleanup
		})
		requireNoDeadlock(t, w.env)
	})

	t.Run("settlement first", func(t *testing.T) {
		c := newColdRejection(t)
		w := c.w
		c.bindAttempt.arm()
		c.deletionLock.arm()
		c.reject()
		settlementPID := c.bindAttempt.wait(t, "the rejection settlement")

		deleted := startDeletion(t, w, c.profileID)
		deletionPID := c.deletionLock.wait(t, "the deletion transaction")
		waitForLockWaiter(t, w.env, lockWait{blockerPID: settlementPID, waiterPID: deletionPID})
		// The deletion commits its claim of the work before the transaction that
		// deletes the profile and ends the queued requests. The dispatcher can
		// start the requeued request again between the two, so stop dispatch: a
		// link that is being removed takes no new runner.
		if _, err := w.env.DB.Pool.Exec(t.Context(), "UPDATE ownsand_links SET removing = true WHERE organization_id = $1", w.org.ID); err != nil {
			t.Fatal(err)
		}
		c.bindAttempt.release()

		awaitDeletion(t, w.env, deleted)
		requireProfileDeleted(t, w.env, c.profileID)
		ended := readRequestRow(t, w.env, c.requestID)
		if ended.state != sandrunv1.RequestState_REQUEST_STATE_CANCELED || ended.reason != sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED ||
			ended.attempts != 1 || !ended.queueTime.Equal(c.queued.queueTime) {
			t.Fatalf("request = %+v, want CANCELED/PROFILE_DELETED after one attempt with queue time %v", ended, c.queued.queueTime)
		}
		eventually(t, "rejected runner failed", func() bool {
			state, reason, cleanup := readRunnerRow(t, w.env, c.runnerID)
			return state == sandrunv1.RunnerState_RUNNER_STATE_FAILED &&
				reason == sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED && !cleanup
		})
		requireNoDeadlock(t, w.env)
	})
}

// TestColdCreateRejectionRequeuesAndEndsAtAttemptCap covers a rejected cold
// create without deletion: the request keeps its queue time and ends with
// RUNNER_START_FAILED at the attempt cap.
func TestColdCreateRejectionRequeuesAndEndsAtAttemptCap(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = errColdCreateRejected })
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	session := w.createSession(t, w.env.User(w.org.Member), profileID)
	requestID := session.GetDevSessionId()
	queued := readRequestRow(t, w.env, requestID)

	w.waitState(t, requestID, sandrunv1.RequestState_REQUEST_STATE_FAILED)
	ended := readRequestRow(t, w.env, requestID)
	if ended.reason != sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED || ended.attempts != work.MaxStartAttempts ||
		!ended.queueTime.Equal(queued.queueTime) {
		t.Fatalf("request = %+v, want RUNNER_START_FAILED after %d attempts with queue time %v", ended, work.MaxStartAttempts, queued.queueTime)
	}
	requireNoDeadlock(t, w.env)
}
