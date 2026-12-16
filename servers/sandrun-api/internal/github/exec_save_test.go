// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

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

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestRunnerExecIDSaveRetry(t *testing.T) {
	t.Parallel()
	const (
		preparing = sandrunv1.RunnerState_RUNNER_STATE_PREPARING
		waiting   = sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
		busy      = sandrunv1.RunnerState_RUNNER_STATE_BUSY
	)
	for _, tc := range []struct {
		name         string
		stateAtSave  sandrunv1.RunnerState
		progressWhen sandrunv1.RunnerState
	}{
		{name: "preparing", stateAtSave: waiting, progressWhen: waiting},
		{name: "busy", stateAtSave: busy, progressWhen: busy},
		{name: "webhook during retry", stateAtSave: busy, progressWhen: preparing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newExecSaveScenario(t)
			if tc.progressWhen == busy {
				s.progress(t)
			}
			s.failSave(t, tc.progressWhen == preparing, false)
			if tc.progressWhen == preparing {
				s.progress(t)
			}
			eventually(t, "the original exec ID saved", func() bool {
				if s.launches.Load() > 1 {
					t.Fatal("the driver launched a second runner program after the failed save")
				}
				return s.runner(t, s.runnerID).GetState() == tc.stateAtSave && s.storedID(t) == s.execID
			})
			s.assertOneLaunch(t)
			if tc.progressWhen == waiting {
				// The retry settles the reservation of the original exec ID in the
				// same update that saves it, before any webhook can bind a request.
				if pending := s.pendingID(t); pending != "" {
					t.Fatalf("pending exec ID after the retry saved the original ID = %s, want NULL", pending)
				}
				s.progress(t)
			}
			s.assertAttached(t, s.execID)
			if tc.progressWhen == busy {
				// The next lease holder can attach using the saved ID.
				s.env.Stop()
				l := &layers.Layers{}
				opts := layers.Options{OwnSand: s.os, GitHub: s.githubOptions(s.env.Clock.Now)}
				s.env = s.env.NewReplica(t, testenv.WithLayerOptions(opts, l))
				s.l = l
				s.gh.Target, s.gh.TargetClient = s.env.Server.URL+"/webhooks/github", s.env.Server.Client()
				s.assertAttached(t, s.execID)
			}
			s.progs.exit(s.sandboxID)
			wrongID := api.NewID()
			result, err := s.progs.attach(t.Context(), s.sandboxID, wrongID, ownsand.AttachParams{})
			if result != nil || connect.CodeOf(err) != connect.CodeNotFound {
				t.Fatalf("attach to a different exec ID = (%+v, %v), want no result and not_found", result, err)
			}
			eventually(t, "deleted after the original exec exits", func() bool {
				return s.runner(t, s.runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
			})
			if r := s.runner(t, s.runnerID); r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE ||
				s.os.Active(s.osOrg) != 0 || s.requestOfJob(t, 1).GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
				t.Fatal("the original exec exit did not retire only the runner")
			}
			s.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, s.runnerName))
			if req := s.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED ||
				req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
				t.Fatalf("request after completed webhook: %v", req)
			}
			t.Log("PostgreSQL rejected the first save. The same runner saved and attached to the original ID, and GitHub completed the request after sandbox cleanup.")
		})
	}
	t.Run("successor after holder stopped", func(t *testing.T) {
		s := newExecSaveScenario(t)
		s.blockSave(t)
		s.progress(t)
		s.release()
		eventually(t, "PostgreSQL rejecting the exec ID save of the first holder", func() bool {
			return strings.Contains(s.env.Logs.String(), "injected exec ID save block")
		})
		// The reservation is the only durable record of the exec ID.
		if id, pending := s.storedID(t), s.pendingID(t); id != "" || pending != s.execID {
			t.Fatalf("stored exec ID = %q, reserved exec ID = %q, want empty and %s", id, pending, s.execID)
		}
		s.env.Stop()
		s.unblockSave(t)
		l := &layers.Layers{}
		opts := layers.Options{OwnSand: s.os, GitHub: s.githubOptions(s.env.Clock.Now)}
		s.env = s.env.NewReplica(t, testenv.WithLayerOptions(opts, l))
		s.l = l
		s.gh.Target, s.gh.TargetClient = s.env.Server.URL+"/webhooks/github", s.env.Server.Client()
		s.assertAttached(t, s.execID)
		eventually(t, "the successor saved the original exec ID", func() bool {
			return s.storedID(t) == s.execID && s.pendingID(t) == "" &&
				s.runner(t, s.runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_BUSY
		})
		s.assertOneLaunch(t)
		s.progs.exit(s.sandboxID)
		eventually(t, "deleted after the original exec exits", func() bool {
			return s.runner(t, s.runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
		})
		if r := s.runner(t, s.runnerID); r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE || s.os.Active(s.osOrg) != 0 {
			t.Fatal("the original exec exit did not retire the sandbox")
		}
		if s.launches.Load() != 1 || s.gh.Calls("generate_jitconfig") != 1 {
			t.Fatalf("runner program launches = %d, registrations = %d, want 1 and 1", s.launches.Load(), s.gh.Calls("generate_jitconfig"))
		}
		t.Log("The first holder stopped after the BUSY webhook while the ID save was blocked. The successor attached to the reserved exec, and the sandbox ended after the exit with one launch.")
	})
}

func TestRunnerExecIDSaveGuards(t *testing.T) {
	t.Parallel()
	t.Run("deleted runner", func(t *testing.T) {
		gate := newRunnerLockGate()
		s := newExecSaveScenario(t, testenv.WithQueryTracer(t, gate))
		s.progress(t)
		s.failSave(t, false, true)
		eventually(t, "a retried exec ID save", func() bool { return s.saveAttempts(t) > 1 })
		// Hold the next read of the retry until the deletion has committed, so
		// that the retry must find the deleted runner. The held read starts a
		// new attempt and writes nothing yet, so the deletion is not blocked.
		gate.arm(s.runnerID)
		select {
		case <-gate.reached:
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for the retry to read the runner")
		}
		_, err := s.env.User(s.org.Admin).Work.DeleteRunner(t.Context(), connect.NewRequest(&sandrunv1.DeleteRunnerRequest{
			OrganizationId: s.org.ID, RunnerId: s.runnerID,
		}))
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, "runner deletion", func() bool {
			return s.runner(t, s.runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
		})
		// An attempt that was writing when the deletion locked the row has
		// rolled back by now, because the deletion waited for its transaction.
		// Every write attempt from here on would raise the counter.
		attemptsAtDeletion := s.saveAttempts(t)
		gate.open()
		eventually(t, "the held retry read of the deleted runner", func() bool {
			select {
			case <-gate.ended:
				return true
			default:
				return false
			}
		})
		stays(t, "the user deletion, empty exec ID and no write attempt", func() bool {
			return s.runner(t, s.runnerID).GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER &&
				s.storedID(t) == "" && s.os.Calls("AttachExec") == 0 && s.launches.Load() == 1 &&
				s.saveAttempts(t) == attemptsAtDeletion
		})
		t.Log("User deletion won while the exec ID write was failing, and the retry made no further write attempt.")
	})
	t.Run("already saved ID", func(t *testing.T) {
		s := newExecSaveScenario(t)
		s.progress(t)
		s.failSave(t, false, true)
		saved := api.NewID()
		if _, err := s.env.DB.Pool.Exec(t.Context(), "UPDATE runners SET program_exec_id = $2 WHERE runner_id = $1", s.runnerID, saved); err != nil {
			t.Fatal(err)
		}
		s.assertAttached(t, saved)
		if got := s.storedID(t); got != saved {
			t.Fatalf("stored exec ID = %s, want %s", got, saved)
		}
		s.assertOneLaunch(t)
		t.Log("The driver attached with the ID already stored in PostgreSQL.")
	})
	t.Run("driver canceled", func(t *testing.T) {
		gate := newRunnerLockGate()
		s := newExecSaveScenario(t, testenv.WithQueryTracer(t, gate))
		// Cleanups run last in, first out, so a failed assertion opens the gate
		// before the fixture shutdown waits for the held driver.
		t.Cleanup(gate.open)
		s.progress(t)
		s.failSave(t, false, true)
		// Hold the driver in the read that starts its next save attempt. The
		// previous attempt has ended, and this one has written nothing yet.
		gate.arm(s.runnerID)
		select {
		case <-gate.reached:
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for the retry to read the runner")
		}
		attemptsBeforeStop := s.saveAttempts(t)
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			s.env.Stop()
		}()
		// The held read runs with the driver context, or with a context that
		// derives from it. Its cancellation shows that the driver is stopping
		// while the gate still holds it.
		select {
		case <-gate.heldCtx.Done():
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for the driver context to be canceled")
		}
		gate.open()
		select {
		case <-stopped:
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for the fixture shutdown")
		}
		// Every write of the exec ID since the hold raised the counter, even the
		// ones that PostgreSQL rejected, so a retry after the cancellation or
		// during the shutdown cannot pass unseen.
		stays(t, "no write attempt after driver cancellation, empty exec ID and one launch", func() bool {
			return s.saveAttempts(t) == attemptsBeforeStop && s.launches.Load() == 1 && s.storedID(t) == ""
		})
		t.Log("Stopping the SandRun instance ended the retries without another save attempt or launch.")
	})
}

// errExecUnavailable is the answer of OwnSand itself (a wire error) for an exec
// that it does not have.
var errExecUnavailable = connect.NewWireError(connect.CodeNotFound, errors.New("exec not found"))

// TestRunnerPendingExecUnavailable covers a GitHub runner that the in_progress
// webhook made BUSY while the first holder never saved its reserved exec ID. A
// successor follows that reserved exec by its ID.
func TestRunnerPendingExecUnavailable(t *testing.T) {
	t.Parallel()
	// busyWithUnsavedExec leaves a BUSY runner whose exec ID exists only as the
	// reservation, and replaces the SandRun instance that held it.
	busyWithUnsavedExec := func(t *testing.T, hook func(context.Context, string) error) *execSaveScenario {
		t.Helper()
		s := newExecSaveScenario(t)
		s.blockSave(t)
		s.progress(t)
		s.release()
		eventually(t, "PostgreSQL rejecting the exec ID save of the first holder", func() bool {
			return strings.Contains(s.env.Logs.String(), "injected exec ID save block")
		})
		if id, pending := s.storedID(t), s.pendingID(t); id != "" || pending != s.execID {
			t.Fatalf("stored exec ID = %q, reserved exec ID = %q, want empty and %s", id, pending, s.execID)
		}
		s.env.Stop()
		s.beforeAttach.Store(&hook)
		l := &layers.Layers{}
		opts := layers.Options{OwnSand: s.os, GitHub: s.githubOptions(s.env.Clock.Now)}
		s.env = s.env.NewReplica(t, testenv.WithLayerOptions(opts, l))
		s.l = l
		s.gh.Target, s.gh.TargetClient = s.env.Server.URL+"/webhooks/github", s.env.Server.Client()
		return s
	}
	t.Run("unavailable exec retires the busy runner", func(t *testing.T) {
		s := busyWithUnsavedExec(t, func(context.Context, string) error { return errExecUnavailable })
		eventually(t, "the unavailable reserved exec retiring the busy runner", func() bool {
			r := s.runner(t, s.runnerID)
			return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_FAILED &&
				r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED
		})
		eventually(t, "sandbox cleanup", func() bool {
			return s.os.Active(s.osOrg) == 0 && s.pendingID(t) == ""
		})
		if req := s.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || req.GetRunnerId() != s.runnerID {
			t.Fatalf("the started job request changed with its runner: %v", req)
		}
		if got := s.storedID(t); got != "" {
			t.Fatalf("stored exec ID = %q, want empty", got)
		}
		// GitHub ends the request of an already started job with its completed
		// event, as after any other end of its runner.
		s.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, s.runnerName))
		if req := s.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED ||
			req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
			t.Fatalf("request after the completed webhook: %v", req)
		}
		t.Log("The confirmed unavailable reserved exec retired the BUSY runner and deleted its sandbox. The started job kept its request until GitHub completed it.")
	})
	t.Run("exec saved by another driver keeps its follower", func(t *testing.T) {
		reached, proceed := make(chan struct{}), make(chan struct{})
		var once sync.Once
		s := busyWithUnsavedExec(t, func(ctx context.Context, execID string) error {
			held := false
			once.Do(func() { held = true })
			if !held {
				return nil
			}
			// The first attach reports the exec as unavailable after another
			// driver saved it.
			close(reached)
			select {
			case <-proceed:
			case <-ctx.Done():
				return ctx.Err()
			}
			return errExecUnavailable
		})
		select {
		case <-reached:
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for the follower to attach")
		}
		s.unblockSave(t)
		if _, err := s.env.DB.Pool.Exec(t.Context(),
			"UPDATE runners SET program_exec_id = $2, pending_program_exec_id = NULL WHERE runner_id = $1", s.runnerID, s.execID); err != nil {
			t.Fatal(err)
		}
		close(proceed)
		s.assertAttached(t, s.execID)
		stays(t, "the saved exec keeping its busy runner and sandbox", func() bool {
			return s.runner(t, s.runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_BUSY &&
				s.os.Active(s.osOrg) == 1 && s.storedID(t) == s.execID
		})
		s.assertOneLaunch(t)
		s.progs.exit(s.sandboxID)
		eventually(t, "deleted after the saved exec exits", func() bool {
			return s.runner(t, s.runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
		})
		if r := s.runner(t, s.runnerID); r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE {
			t.Fatalf("end reason = %v, want WORK_DONE", r.GetEndReason())
		}
		t.Log("A start that another driver saved kept following its exec after an unavailable attach.")
	})
}

type execSaveScenario struct {
	*ghWorld
	runnerID, runnerName, sandboxID, execID string
	registration                            int64
	launches                                atomic.Int32
	release                                 func()
	attached                                chan string
	// beforeAttach runs before every AttachExec of the fixture. A non-nil error
	// replaces the attach.
	beforeAttach atomic.Pointer[func(ctx context.Context, execID string) error]
}

// runnerLockGate holds the first read that locks one runner by its ID alone,
// as the retry of the exec ID save does on every attempt, until open (see
// testenv.WithQueryTracer; pgx calls TraceQueryStart in the caller's goroutine
// before it sends the statement). The held read has taken no row lock yet, so
// it does not block a deletion of the runner.
//
// It exists because the retry runs every few milliseconds: a test that only
// waits after a deletion cannot tell a retry that found the deleted runner and
// stopped from a retry that never ran again. Another read of the same
// statement can be the held one. That changes the order of the checks and not
// their result, because the assertions that follow cover the writes of every
// later attempt.
type runnerLockGate struct {
	// holdFor is the runner whose next read the gate holds; nil when unarmed.
	holdFor atomic.Pointer[string]
	// reached closes when the gate holds a read and ended when that read has
	// finished.
	reached, ended chan struct{}
	release        chan struct{}
	once           sync.Once
	// heldCtx is the context of the held read. It is set before reached closes.
	heldCtx context.Context
}

type heldReadKey struct{}

// runnerLockQuery is the statement of the work package's lockRunner.
const runnerLockQuery = "FROM runners WHERE runner_id = $1 FOR UPDATE"

func newRunnerLockGate() *runnerLockGate {
	return &runnerLockGate{reached: make(chan struct{}), ended: make(chan struct{}), release: make(chan struct{})}
}

// arm makes the gate hold the next lock read of runnerID.
func (g *runnerLockGate) arm(runnerID string) { g.holdFor.Store(&runnerID) }

// open lets the held read, and every later one, go on.
func (g *runnerLockGate) open() { g.once.Do(func() { close(g.release) }) }

func (g *runnerLockGate) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	target := g.holdFor.Load()
	if target == nil || !strings.Contains(data.SQL, runnerLockQuery) || len(data.Args) != 1 || data.Args[0] != *target ||
		!g.holdFor.CompareAndSwap(target, nil) {
		return ctx
	}
	g.heldCtx = ctx
	close(g.reached)
	select {
	case <-g.release:
	case <-ctx.Done():
	}
	return context.WithValue(ctx, heldReadKey{}, true)
}

func (g *runnerLockGate) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if held, _ := ctx.Value(heldReadKey{}).(bool); held {
		close(g.ended)
	}
}

func newExecSaveScenario(t *testing.T, extra ...testenv.Option) *execSaveScenario {
	t.Helper()
	w := newGHWorld(t, worldOpts{}, extra...)
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	gate, started := make(chan struct{}), make(chan string, 1)
	s := &execSaveScenario{ghWorld: w, release: sync.OnceFunc(func() { close(gate) }), attached: make(chan string, 2)}
	t.Cleanup(s.release)
	w.progs.hold(gate, nil)
	w.os.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		if strings.Contains(strings.Join(p.Command, " "), "--jitconfig") && s.launches.Add(1) == 1 {
			started <- p.ExecID
		}
		return w.progs.exec(ctx, sandboxID, p)
	}, func(ctx context.Context, sandboxID, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
		if hook := s.beforeAttach.Load(); hook != nil {
			if err := (*hook)(ctx, execID); err != nil {
				return nil, err
			}
		}
		select {
		case s.attached <- execID:
		default:
		}
		return w.progs.attach(ctx, sandboxID, execID, p)
	})
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	select {
	case s.execID = <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for the original runner program")
	}
	r := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
	if len(r) != 1 {
		t.Fatalf("got %d preparing runners, want 1", len(r))
	}
	s.runnerID, s.sandboxID = r[0].GetRunnerId(), r[0].GetOwnsandSandboxId()
	s.runnerName = "sandrun-" + s.runnerID
	reg, ok := w.gh.RunnerByName(s.runnerName)
	if !ok {
		t.Fatal("the original GitHub registration is missing")
	}
	s.registration = reg.ID
	return s
}

const execSaveFailure = "injected exec ID save commit failure"

func (s *execSaveScenario) failSave(t *testing.T, whilePreparing, always bool) {
	t.Helper()
	s.installSaveFailure(t, whilePreparing, always)
	s.release()
	eventually(t, "PostgreSQL rejecting the first exec ID save", func() bool {
		return strings.Contains(s.env.Logs.String(), execSaveFailure)
	})
}

// installSaveFailure installs the trigger that rejects exec ID saves. It does
// not release the held runner program.
func (s *execSaveScenario) installSaveFailure(t *testing.T, whilePreparing, always bool) {
	t.Helper()
	const failure = execSaveFailure
	// nextval is visible across rollbacks. Reject the first COMMIT and
	// optionally hold later saves until the state changes or the driver stops.
	if _, err := s.env.DB.Pool.Exec(t.Context(), fmt.Sprintf(`
		CREATE SEQUENCE exec_save_attempts;
		CREATE FUNCTION fail_exec_save() RETURNS trigger LANGUAGE plpgsql AS $$
		DECLARE
			attempt bigint := nextval('exec_save_attempts');
		BEGIN
			-- The call sits in the declaration because the planner folds the
			-- condition to true when always is true and then never calls nextval.
			IF attempt = 1 OR (%t AND OLD.state = %d) OR %t THEN
				RAISE EXCEPTION '%s' USING ERRCODE = '40001';
			END IF;
			RETURN NULL;
		END;
		$$;
		CREATE CONSTRAINT TRIGGER fail_exec_save AFTER UPDATE ON runners DEFERRABLE INITIALLY DEFERRED
		FOR EACH ROW WHEN (NEW.runner_id = '%s' AND NEW.program_exec_id = '%s' AND OLD.program_exec_id IS DISTINCT FROM NEW.program_exec_id)
		EXECUTE FUNCTION fail_exec_save();`, whilePreparing, sandrunv1.RunnerState_RUNNER_STATE_PREPARING, always, failure, s.runnerID, s.execID)); err != nil {
		t.Fatal(err)
	}
	if id := s.storedID(t); id != "" {
		t.Fatalf("exec ID already stored before Start returns: %s", id)
	}
}

func (s *execSaveScenario) progress(t *testing.T) {
	t.Helper()
	s.send(t, "workflow_job", job("in_progress", 501, 1, sandRunLinux, s.runnerName))
	if req := s.requestOfJob(t, 1); req.GetRunnerId() != s.runnerID ||
		req.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING ||
		s.runner(t, s.runnerID).GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY {
		t.Fatalf("in_progress did not bind the original runner: %v", req)
	}
}

func (s *execSaveScenario) storedID(t *testing.T) string {
	t.Helper()
	var id string
	if err := s.env.DB.Pool.QueryRow(t.Context(), "SELECT COALESCE(program_exec_id::text, '') FROM runners WHERE runner_id = $1", s.runnerID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// saveAttempts returns how many writes of the exec ID the injected trigger
// has seen. The sequence keeps its value across rollbacks.
func (s *execSaveScenario) saveAttempts(t *testing.T) int64 {
	t.Helper()
	var count int64
	if err := s.env.DB.Pool.QueryRow(t.Context(), "SELECT last_value FROM exec_save_attempts").Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func (s *execSaveScenario) blockSave(t *testing.T) {
	t.Helper()
	if _, err := s.env.DB.Pool.Exec(t.Context(), fmt.Sprintf(`
		CREATE TABLE exec_save_block (blocked boolean NOT NULL);
		INSERT INTO exec_save_block VALUES (true);
		CREATE FUNCTION block_exec_save() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF (SELECT blocked FROM exec_save_block) THEN
				RAISE EXCEPTION 'injected exec ID save block' USING ERRCODE = '40001';
			END IF;
			RETURN NULL;
		END;
		$$;
		CREATE CONSTRAINT TRIGGER block_exec_save AFTER UPDATE ON runners DEFERRABLE INITIALLY DEFERRED
		FOR EACH ROW WHEN (NEW.runner_id = '%s' AND NEW.program_exec_id = '%s' AND OLD.program_exec_id IS DISTINCT FROM NEW.program_exec_id)
		EXECUTE FUNCTION block_exec_save();`, s.runnerID, s.execID)); err != nil {
		t.Fatal(err)
	}
}

func (s *execSaveScenario) unblockSave(t *testing.T) {
	t.Helper()
	if _, err := s.env.DB.Pool.Exec(t.Context(), "UPDATE exec_save_block SET blocked = false"); err != nil {
		t.Fatal(err)
	}
}

func (s *execSaveScenario) pendingID(t *testing.T) string {
	t.Helper()
	var id string
	if err := s.env.DB.Pool.QueryRow(t.Context(), "SELECT COALESCE(pending_program_exec_id::text, '') FROM runners WHERE runner_id = $1", s.runnerID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (s *execSaveScenario) assertOneLaunch(t *testing.T) {
	t.Helper()
	reg, ok := s.gh.RunnerByName(s.runnerName)
	if !ok || reg.ID != s.registration || s.gh.Calls("generate_jitconfig") != 1 || s.launches.Load() != 1 {
		t.Fatalf("runner program launches = %d, registrations = %d, original registration present = %t",
			s.launches.Load(), s.gh.Calls("generate_jitconfig"), ok && reg.ID == s.registration)
	}
}

func (s *execSaveScenario) assertAttached(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-s.attached:
		if got != want {
			t.Fatalf("AttachExec ID = %s, want %s", got, want)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for AttachExec")
	}
}
