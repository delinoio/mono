// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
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
			releaseReservation, _ := blockExecReservation(t, w)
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
