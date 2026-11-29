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
)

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
			w := newWorkWorld(t, devsession.Timing{})
			ctx := t.Context()
			pool := w.env.DB.Pool
			profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))

			creating := make(chan string, 1)
			resume := make(chan struct{})
			var calls atomic.Int32
			w.fake.SetCreateRequestHook(func(ctx context.Context, req *ownsandv1.CreateSandboxRequest) error {
				if calls.Add(1) > 1 {
					return errors.New("unexpected CreateSandbox replay")
				}
				creating <- req.GetLabels()[ownsandclient.LabelRunnerID]
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-resume:
				}
				if tc.rejected {
					return connect.NewWireError(connect.CodeInvalidArgument, errors.New("fixture rejects the create"))
				}
				return nil
			})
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
			close(resume)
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
