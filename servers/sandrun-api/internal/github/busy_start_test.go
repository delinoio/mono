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

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// reserveBlockKey is the PostgreSQL advisory lock that the test trigger takes
// when a driver writes the exec ID reservation.
const reserveBlockKey = 7770

// blockExecReservation makes the write of the exec ID reservation wait for
// an advisory lock that the test holds. It returns the function that releases
// the lock and the PID of the backend that holds it. The driver that waits
// stands in for a lease holder that stops after the GitHub registration and
// before the program start.
//
// The holder is a dedicated connection to the fixture database, and not a
// connection of the application pool. The driver that waits keeps a pool
// connection, so with pool_max_conns=1 a holder that took its connection from
// the pool would leave the driver without one, and the fixture could not read
// the runner while the reservation waits.
func blockExecReservation(t *testing.T, w *ghWorld) (release func(), holderPID uint32) {
	t.Helper()
	ctx := t.Context()
	if _, err := w.env.DB.Pool.Exec(ctx, `
		CREATE FUNCTION block_exec_reservation() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_advisory_xact_lock(`+"7770"+`);
			RETURN NEW;
		END;
		$$;
		CREATE TRIGGER block_exec_reservation BEFORE UPDATE OF pending_program_exec_id ON runners
		FOR EACH ROW WHEN (OLD.pending_program_exec_id IS NULL AND NEW.pending_program_exec_id IS NOT NULL)
		EXECUTE FUNCTION block_exec_reservation();`); err != nil {
		t.Fatal(err)
	}
	// The fixture connection closes in its own cleanup. The cleanup of release
	// below is registered later, so it runs first and unlocks on an open session.
	conn := newGitHubLockFixtureConn(t, ctx, w, "exec reservation holder")
	lockCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := conn.Exec(lockCtx, "SELECT pg_advisory_lock($1)", int64(reserveBlockKey)); err != nil {
		t.Fatalf("hold the exec reservation lock: %v", err)
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			// Use a fresh context: the test context can end before cleanup runs.
			unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if _, err := conn.Exec(unlockCtx, "SELECT pg_advisory_unlock($1)", int64(reserveBlockKey)); err != nil {
				t.Error(err)
			}
		})
	}
	t.Cleanup(release)
	return release, conn.PgConn().PID()
}

// preparingRunner reads the PREPARING runner of the organization on conn, a
// fixture connection. It reports no runner until exactly one exists and has a
// sandbox. A fixture connection does not need an application pool connection,
// so the read works while the reservation write occupies the pool.
func preparingRunner(t pollT, conn *pgx.Conn, organizationID string) (runnerID, sandboxID string, ok bool) {
	t.Helper()
	rows, err := conn.Query(observeCtx(t),
		"SELECT runner_id::text, COALESCE(ownsand_sandbox_id::text, '') FROM runners WHERE organization_id::text = $1 AND state = $2",
		organizationID, int16(sandrunv1.RunnerState_RUNNER_STATE_PREPARING))
	if err != nil {
		observeFatal(t, err)
	}
	type row struct{ runnerID, sandboxID string }
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var v row
		return v, r.Scan(&v.runnerID, &v.sandboxID)
	})
	if err != nil {
		observeFatal(t, err)
	}
	if len(found) != 1 || found[0].sandboxID == "" {
		return "", "", false
	}
	return found[0].runnerID, found[0].sandboxID, true
}

// execReservationWaitTimeout bounds the observation of the reservation wait.
const execReservationWaitTimeout = 15 * time.Second

// observeExecReservationWait reports whether the start of the runner reached
// the exec reservation wait. It returns nil only when both conditions hold on
// the observer connection: github_runners holds the provider runner ID that
// the fake GitHub assigned, as a committed value, and the write of the exec ID
// reservation waits for the lock that holder holds. A registration that the
// fake serves but the driver has not committed, or a committed ID without that
// wait, does not satisfy it.
func observeExecReservationWait(ctx context.Context, observer *pgx.Conn, runnerID string, providerID int64, holder uint32) error {
	ctx, cancel := context.WithTimeout(ctx, execReservationWaitTimeout)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var committed int64
		err := observer.QueryRow(ctx, "SELECT COALESCE(github_runner_id, 0) FROM github_runners WHERE runner_id::text = $1", runnerID).Scan(&committed)
		switch {
		case err != nil && !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("read the provider runner ID of runner %s: %w", runnerID, err)
		case err == nil && committed != 0 && committed != providerID:
			return fmt.Errorf("runner %s committed provider ID %d, want %d", runnerID, committed, providerID)
		case err == nil && committed == providerID:
			_, query, err := observeGitHubTestBlock(ctx, observer, 0, holder)
			if err != nil {
				return fmt.Errorf("the exec reservation of runner %s does not wait for backend %d: %w", runnerID, holder, err)
			}
			if !strings.Contains(query, "UPDATE runners") || !strings.Contains(query, "pending_program_exec_id") {
				return fmt.Errorf("backend waiting for backend %d runs %q, want the exec reservation update", holder, query)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("provider ID %d of runner %s is not committed: %w", providerID, runnerID, ctx.Err())
		case <-ticker.C:
		}
	}
}

func jitLaunches(w *ghWorld) int {
	n := 0
	for _, c := range w.progs.all() {
		if strings.Contains(strings.Join(c, " "), "--jitconfig") {
			n++
		}
	}
	return n
}

// TestBusyRegistrationDuringStartRetry covers a start retry by a new lease
// holder whose stored registration GitHub refuses to remove because the runner
// took a job. The runner keeps its sandbox, and the delayed webhooks settle it.
// The idle control removes the registration and starts the program once.
func TestBusyRegistrationDuringStartRetry(t *testing.T) {
	t.Parallel()
	for _, busy := range []bool{true, false} {
		name := "idle registration is replaced"
		if busy {
			name = "busy registration keeps the runner"
		}
		t.Run(name, func(t *testing.T) {
			w := newGHWorld(t, worldOpts{})
			w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", 0))
			releaseReservation, holderPID := blockExecReservation(t, w)
			observer := newGitHubLockObserver(t, t.Context(), w)

			w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
			var runnerID, sandboxID string
			eventually(t, "the first holder registered the runner and waits to reserve its exec", func() bool {
				id, sandbox, ok := preparingRunner(t, observer, w.org.ID)
				if !ok {
					return false
				}
				runnerID, sandboxID = id, sandbox
				_, registered := w.gh.RunnerByName("sandrun-" + runnerID)
				return registered
			})
			name := "sandrun-" + runnerID
			first, _ := w.gh.RunnerByName(name)
			// The registration at the fake does not show that the driver
			// recorded it. Stop the first holder only when its provider ID is
			// committed and the reservation waits for the lock holder. Then
			// the retry cannot recover the registration by its name.
			if err := observeExecReservationWait(t.Context(), observer, runnerID, first.ID, holderPID); err != nil {
				t.Fatal(err)
			}
			if jitLaunches(w) != 0 {
				t.Fatal("the program started before its exec was reserved")
			}
			if busy {
				// GitHub gave the runner a job. Its in_progress event has not come.
				w.gh.SetBusy(name, true)
			}

			// The first holder stops. A new lease holder retries the start.
			w.env.Stop()
			l := &layers.Layers{}
			opts := layers.Options{OwnSand: w.os, GitHub: w.githubOptions(w.env.Clock.Now)}
			w.env = w.env.NewReplica(t, testenv.WithLayerOptions(opts, l))
			w.l = l
			w.gh.Target, w.gh.TargetClient = w.env.Server.URL+"/webhooks/github", w.env.Server.Client()

			if !busy {
				releaseReservation()
				eventually(t, "the retry started one program on a new registration", func() bool {
					return jitLaunches(w) == 1 && w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
				})
				second, ok := w.gh.RunnerByName(name)
				if !ok || second.ID == first.ID || w.gh.Calls("generate_jitconfig") != 2 {
					t.Fatalf("registration replaced = %t (ID %d -> %d), JIT calls = %d, want true and 2", ok && second.ID != first.ID, first.ID, second.ID, w.gh.Calls("generate_jitconfig"))
				}
				t.Log("GitHub confirmed the idle registration removal, so the retry replaced it and started one program.")
				return
			}

			eventually(t, "the retry deferred on the refused removal", func() bool {
				return strings.Contains(w.env.Logs.String(), `"msg":"runner_start_deferred"`)
			})
			stays(t, "the deferred runner keeps its sandbox, registration and state", func() bool {
				reg, ok := w.gh.RunnerByName(name)
				return ok && reg.ID == first.ID && w.os.Active(w.osOrg) == 1 && jitLaunches(w) == 0 &&
					w.gh.Calls("generate_jitconfig") == 1 &&
					w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_PREPARING &&
					w.runner(t, runnerID).GetOwnsandSandboxId() == sandboxID &&
					!strings.Contains(w.env.Logs.String(), `"msg":"runner_start_failed"`)
			})

			// The delayed webhooks settle the existing runner.
			w.send(t, "workflow_job", job("in_progress", 501, 1, sandRunLinux, name))
			if req := w.requestOfJob(t, 1); req.GetRunnerId() != runnerID || req.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING ||
				w.runner(t, runnerID).GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY {
				t.Fatalf("in_progress did not bind the existing runner: %v", req)
			}
			w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, name))
			if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED ||
				req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
				t.Fatalf("request after completed webhook: %v", req)
			}
			stays(t, "no program started and no start failed after the webhooks", func() bool {
				return jitLaunches(w) == 0 && w.gh.Calls("generate_jitconfig") == 1 &&
					!strings.Contains(w.env.Logs.String(), `"msg":"runner_start_failed"`)
			})
			t.Log("GitHub refused the removal of the busy registration. The retry kept the sandbox and sent no second program, and the delayed in_progress and completed events settled the runner.")
		})
	}
}

// TestBusyRegistrationKeepsFailedStartSandbox covers cleanup after a start
// failure while GitHub refuses the registration removal: the sandbox stays
// until the registration goes away or the give-up time passes, and an idle
// registration is removed at once.
func TestBusyRegistrationKeepsFailedStartSandbox(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		busy       bool
		forget     bool
		wantGiveUp bool
	}{
		{name: "idle registration removed", busy: false},
		{name: "busy registration released after the job", busy: true, forget: true},
		{name: "busy registration given up", busy: true, wantGiveUp: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newGHWorld(t, worldOpts{})
			w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", 0))
			var first atomic.Bool
			// firstStartSandbox is the sandbox that the first failing jitconfig
			// exec ran in. The test checks this sandbox itself, and not the
			// sandbox ID on the failed runner row: a row that lost its sandbox
			// reference must not make the cleanup checks pass for nothing.
			var (
				observedMu        sync.Mutex
				firstStartSandbox string
			)
			w.os.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
				if !strings.Contains(strings.Join(p.Command, " "), "--jitconfig") {
					return w.progs.exec(ctx, sandboxID, p)
				}
				observedMu.Lock()
				if firstStartSandbox == "" {
					firstStartSandbox = sandboxID
				}
				observedMu.Unlock()
				// Only the first start gets a job: GitHub assigned one to its
				// runner before the start failed. Replacement runners stay idle.
				if tc.busy && first.CompareAndSwap(false, true) {
					for _, reg := range w.gh.Runners() {
						w.gh.SetBusy(reg.Name, true)
					}
				}
				return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultFailed, FailureReason: ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER}, nil
			}, w.progs.attach)
			w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))

			var runnerID string
			eventually(t, "the first start failed", func() bool {
				failed := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_FAILED)
				if len(failed) == 0 {
					return false
				}
				runnerID = failed[0].GetRunnerId()
				return true
			})
			observedMu.Lock()
			sandboxID := firstStartSandbox
			observedMu.Unlock()
			if sandboxID == "" {
				t.Fatal("the first failing jitconfig exec reported no sandbox ID")
			}
			name := "sandrun-" + runnerID
			live := func() bool {
				for _, sb := range w.os.Sandboxes(w.osOrg) {
					if sb.GetSandboxId() == sandboxID {
						return !ownsand.IsTerminal(sb.GetState())
					}
				}
				return false
			}
			if !tc.busy {
				eventually(t, "the failed start released its sandbox and registration", func() bool {
					_, registered := w.gh.RunnerByName(name)
					return !live() && !registered
				})
				return
			}
			eventually(t, "GitHub refused the cleanup removal", func() bool {
				return strings.Contains(w.env.Logs.String(), `"msg":"runner_sandbox_cleanup_failed"`)
			})
			stays(t, "the failed start keeps its sandbox while the registration is busy", func() bool {
				_, registered := w.gh.RunnerByName(name)
				return live() && registered
			})
			if tc.forget {
				// The job ended, and GitHub removed its JIT runner.
				reg, _ := w.gh.RunnerByName(name)
				w.gh.ForgetRunner(reg.ID)
			}
			if tc.wantGiveUp {
				w.env.Clock.Advance(2 * time.Minute)
			}
			eventually(t, "the cleanup deleted the sandbox", func() bool { return !live() })
		})
	}
}

// TestExecReservationWaitObservation covers the barrier of the busy start
// retry. A registration that the fake serves and holds back from the driver
// does not satisfy it. The committed provider ID satisfies it only with the
// reservation wait on the lock holder, and only for the ID that the fake
// assigned.
func TestExecReservationWaitObservation(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	releaseReservation, holderPID := blockExecReservation(t, w)
	observer := newGitHubLockObserver(t, t.Context(), w)

	served := make(chan struct{})
	hold := make(chan struct{})
	var holdOnce, servedOnce sync.Once
	openGate := func() { holdOnce.Do(func() { close(hold) }) }
	// The gate runs after the fake registered the runner and before the
	// driver receives the response, so the driver cannot commit its ID yet.
	w.gh.JITResponseGate = func() {
		servedOnce.Do(func() { close(served) })
		<-hold
	}
	t.Cleanup(openGate)

	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	select {
	case <-served:
	case <-time.After(15 * time.Second):
		t.Fatal("the fake GitHub did not serve the JIT configuration")
	}
	var runnerID string
	eventually(t, "the runner is preparing", func() bool {
		id, _, ok := preparingRunner(t, observer, w.org.ID)
		runnerID = id
		return ok
	})
	registered, ok := w.gh.RunnerByName("sandrun-" + runnerID)
	if !ok {
		t.Fatal("the fake GitHub did not register the runner")
	}
	// A query that the deadline cancels makes pgx close its connection. Each
	// check that is expected to end on the deadline uses its own connection,
	// and the other checks keep the observer.
	failing := func(runner string, providerID int64, holder uint32) error {
		conn := newGitHubLockObserver(t, t.Context(), w)
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		defer cancel()
		return observeExecReservationWait(ctx, conn, runner, providerID, holder)
	}

	if err := failing(runnerID, registered.ID, holderPID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("barrier for a registration without a committed provider ID = %v, want the deadline", err)
	}
	if jitLaunches(w) != 0 {
		t.Fatal("the program started before its provider ID was committed")
	}

	openGate()
	if err := observeExecReservationWait(t.Context(), observer, runnerID, registered.ID, holderPID); err != nil {
		t.Fatalf("barrier for the committed provider ID with the reservation wait: %v", err)
	}
	if jitLaunches(w) != 0 {
		t.Fatal("the program started before the exec reservation")
	}

	// The ID is committed, so only the missing wait or the ID can fail.
	if err := failing(runnerID, registered.ID, observer.PgConn().PID()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("barrier for a committed provider ID without a wait on the holder = %v, want the deadline", err)
	}
	if err := observeExecReservationWait(t.Context(), observer, runnerID, registered.ID+1, holderPID); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("barrier for another provider ID = %v, want the mismatch", err)
	}

	// Stop the driver while it waits, and then let the lock go.
	w.env.Stop()
	releaseReservation()
}
