// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// orphanCleanupCreateTimeout bounds the fake CreateSandbox call in
// TestPurgedRequestRunnerCleanup. It is far above the time the fixture holds
// the call (a few database round trips and, in one scenario, two table
// renames), so only a stalled test can reach it.
const orphanCleanupCreateTimeout = 30 * time.Second

func TestPurgedRequestRunnerCleanup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		lostResponse bool
		rejected     bool
	}{
		{name: "successful response"},
		{name: "lost response and retryable database error", lostResponse: true},
		{name: "rejected create", rejected: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The fixture holds the fake create while it checks the runner, purges
			// the request and, in one case, renames a table, so the engine's
			// CreateTimeout must stay well above that hold. The default test
			// timing (one second) can expire first and make the fake skip the
			// outcome this scenario exercises.
			timing := testenv.FastWorkTiming()
			timing.CreateTimeout = orphanCleanupCreateTimeout
			w := newWorkWorldWithTiming(t, devsession.Timing{}, &timing)
			ctx := t.Context()
			pool := w.env.DB.Pool
			profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))

			creating := make(chan string, 1)
			resume := make(chan struct{})
			hookReturned := make(chan struct{})
			var calls atomic.Int32
			// createDeadlineErr records the context error when the create
			// deadline expires before the fixture releases the hook.
			var createDeadlineErr atomic.Pointer[error]
			// rejectionReturned records that the hook returned the configured
			// rejection for the rejected scenario.
			var rejectionReturned atomic.Bool
			w.fake.SetCreateRequestHook(func(ctx context.Context, req *ownsandv1.CreateSandboxRequest) error {
				if calls.Add(1) > 1 {
					return errors.New("unexpected CreateSandbox replay")
				}
				defer close(hookReturned)
				creating <- req.GetLabels()[ownsandclient.LabelRunnerID]
				select {
				case <-ctx.Done():
					err := ctx.Err()
					createDeadlineErr.Store(&err)
					return err
				case <-resume:
				}
				if tc.rejected {
					rejectionReturned.Store(true)
					return connect.NewWireError(connect.CodeInvalidArgument, errors.New("fixture rejects the create"))
				}
				return nil
			})
			requireNoEarlyCreateTimeout := func() {
				t.Helper()
				if errp := createDeadlineErr.Load(); errp != nil {
					t.Fatalf("CreateSandbox timed out before the fixture released it (create timeout %s): %v; "+
						"the fake skipped the intended create outcome, so the scenario did not exercise it",
						orphanCleanupCreateTimeout, *errp)
				}
			}
			if tc.lostResponse {
				w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
					o.CreateResponseError = connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded)
				})
			}

			session := w.createSession(t, w.env.User(w.org.Member), profileID)
			var runnerID string
			select {
			case runnerID = <-creating:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for CreateSandbox")
			}
			if r := w.runner(t, runnerID); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_CREATING {
				t.Fatalf("runner state = %s, want CREATING", r.GetState())
			}
			requireNoEarlyCreateTimeout()
			// Use an aged runner to exercise cleanup after the create key expires.
			if _, err := pool.Exec(ctx, "UPDATE runners SET create_time = create_time - interval '31 days' WHERE runner_id = $1", runnerID); err != nil {
				t.Fatal(err)
			}
			tag, err := pool.Exec(ctx, "DELETE FROM requests WHERE request_id = $1", session.GetDevSessionId())
			if err != nil || tag.RowsAffected() != 1 {
				t.Fatalf("purge the bound request: %v, %v", tag, err)
			}
			if tc.lostResponse {
				if _, err := pool.Exec(ctx, "ALTER TABLE requests RENAME TO requests_unavailable"); err != nil {
					t.Fatal(err)
				}
			}
			requireNoEarlyCreateTimeout()
			close(resume)
			select {
			case <-hookReturned:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for the CreateSandbox hook to return")
			}
			requireNoEarlyCreateTimeout()
			if tc.rejected && !rejectionReturned.Load() {
				t.Fatal("the configured create rejection was not returned by the fake create")
			}
			if tc.lostResponse {
				eventually(t, "driver observes PostgreSQL read failure", func() bool {
					return strings.Contains(w.env.Logs.String(), "runner_orphan_check_failed")
				})
				if r := w.runner(t, runnerID); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_CREATING || r.GetOwnsandSandboxId() != "" {
					t.Fatalf("runner after failed read = %v, want CREATING with unresolved sandbox ID", r)
				}
				if _, err := pool.Exec(ctx, "ALTER TABLE requests_unavailable RENAME TO requests"); err != nil {
					t.Fatal(err)
				}
			}

			var runner *sandrunv1.Runner
			eventually(t, "orphan runner deleted", func() bool {
				runner = w.runner(t, runnerID)
				return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
			})
			if runner.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP {
				t.Fatalf("runner end reason = %s, want CLEAN_UP", runner.GetEndReason())
			}
			requireNoEarlyCreateTimeout()
			sandboxes := w.fake.Sandboxes(w.osOrg)
			if tc.rejected {
				if len(sandboxes) != 0 || runner.GetOwnsandSandboxId() != "" {
					t.Fatalf("rejected create left sandbox tracking: %v, %v", runner, sandboxes)
				}
			} else if len(sandboxes) != 1 || sandboxes[0].GetSandboxId() != runner.GetOwnsandSandboxId() ||
				sandboxes[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
				t.Fatalf("runner did not keep and delete its sandbox: %v, %v", runner, sandboxes)
			}
			logs := w.env.Logs.String()
			if calls.Load() != 1 || strings.Contains(logs, "runner_sandbox_store_failed") || strings.Contains(logs, "runner_start_failure_update_failed") {
				t.Fatalf("create outcome write failed or replayed: %d create calls, logs %s", calls.Load(), logs)
			}
			t.Logf("runner reached DELETED with CLEAN_UP after one create call, with %d sandboxes left active", w.fake.Active(w.osOrg))
		})
	}
}

// runningRunnerWithPurgedRequest starts a dev session on a RUNNING runner,
// then purges the request row as the retention job does. runners.request_id
// has no foreign key, so the runner keeps pointing at the missing request.
// Only a runner in a startup state is retired by the driver's orphan check;
// a RUNNING runner depends on the delete path under test.
func runningRunnerWithPurgedRequest(t *testing.T, w *workWorld) (runnerID, sandboxID string) {
	t.Helper()
	session, sandboxID := w.runningSession(t)
	runnerID = session.GetRunnerId()
	if sandboxID == "" {
		t.Fatal("running runner has no sandbox")
	}
	tag, err := w.env.DB.Pool.Exec(t.Context(), "DELETE FROM requests WHERE request_id = $1", session.GetDevSessionId())
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("purge the bound request: %v, %v", tag, err)
	}
	return runnerID, sandboxID
}

func requireSandboxDeleted(t *testing.T, w *workWorld, sandboxID string) {
	t.Helper()
	for _, sb := range w.fake.Sandboxes(w.osOrg) {
		if sb.GetSandboxId() == sandboxID {
			if sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
				t.Fatalf("sandbox %s state = %s, want DELETED", sandboxID, sb.GetState())
			}
			return
		}
	}
	t.Fatalf("sandbox %s is not tracked by OwnSand", sandboxID)
}

func TestDeleteRunnerWithPurgedRequest(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	ctx := t.Context()
	admin := w.env.User(w.org.Admin)
	runnerID, sandboxID := runningRunnerWithPurgedRequest(t, w)

	if _, err := admin.Work.DeleteRunner(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerRequest{
		OrganizationId: w.org.ID, RunnerId: runnerID,
	})); err != nil {
		t.Fatalf("DeleteRunner with a purged request: %v", err)
	}
	eventually(t, "runner deleted", func() bool {
		return w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})
	if r := w.runner(t, runnerID); r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER {
		t.Fatalf("runner end reason = %s, want DELETED_BY_USER", r.GetEndReason())
	}
	requireSandboxDeleted(t, w, sandboxID)
	var audits int
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND target_id = $2 AND action = $3",
		w.org.ID, runnerID, int16(sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_DELETED)).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 1 {
		t.Fatalf("runner deletion audit events = %d, want 1", audits)
	}
}

func TestDeleteRunnerUnknownRunnerStaysNotFound(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	_, err := w.env.User(w.org.Admin).Work.DeleteRunner(t.Context(), connect.NewRequest(&sandrunv1.DeleteRunnerRequest{
		OrganizationId: w.org.ID, RunnerId: "00000000-0000-7000-8000-000000000001",
	}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("DeleteRunner of an unknown runner = %v, want not_found", err)
	}
}
