// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor/cursorfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
)

// releaseFault is what goes wrong between the release of an ended claim and
// the record of its outcome.
type releaseFault int

const (
	// releaseAckLost: Cursor applies the release and SandRun gets no answer.
	releaseAckLost releaseFault = iota + 1
	// releaseWriteFailed: Cursor confirms the release and SandRun cannot
	// move the claim out of held.
	releaseWriteFailed
	// releaseRejected: the release does not reach Cursor.
	releaseRejected
)

// TestCursorEndedClaimReleaseChecksBinding: SandRun keeps the claim of an
// ended request held until it records the release. Cursor identifies a
// release only by the request ID, so a retry must not end an assignment that
// another worker took meanwhile.
func TestCursorEndedClaimReleaseChecksBinding(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		fault      releaseFault
		reassign   bool
		failLookup bool
	}{
		{name: "lost acknowledgment and a later assignment", fault: releaseAckLost, reassign: true},
		{name: "lost acknowledgment", fault: releaseAckLost},
		{name: "failed state write and a later assignment", fault: releaseWriteFailed, reassign: true},
		{name: "failed state write", fault: releaseWriteFailed},
		{name: "release that did not take effect", fault: releaseRejected},
		{name: "failed binding lookup", fault: releaseRejected, failLookup: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const id = "bc-release-binding"
			fake := cursorfake.New(t, cursorKey, "sandrun-pool")
			var faultRelease, failLookup atomic.Bool
			var faulted atomic.Int32
			vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if failLookup.Load() && r.URL.Path == "/v0/private-workers/tokens" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				if strings.HasSuffix(r.URL.Path, "/release") && faultRelease.CompareAndSwap(true, false) {
					if tc.fault == releaseAckLost {
						fake.Server.Config.Handler.ServeHTTP(httptest.NewRecorder(), r)
					}
					faulted.Add(1)
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				fake.Server.Config.Handler.ServeHTTP(w, r)
			}))
			t.Cleanup(func() {
				fake.DropStreams()
				vendor.Close()
			})
			timing := fastAgentTiming()
			timing.PollInterval = time.Hour // The test runs the poller with Poll.
			w := startCursorWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX,
				layers.Options{AgentTiming: timing, Cursor: cursor.Options{BaseURL: vendor.URL, RelistInterval: time.Hour}}, fake)
			ctx := context.Background()
			fake.AddRequest(id, true)
			req := w.requestBySource(t, id)
			var runner *sandrunv1.Runner
			eventually(t, "runner waits for work", func() bool {
				r := w.request(t, req.GetRequestId())
				if r.GetRunnerId() == "" {
					return false
				}
				runner = w.runner(t, r.GetRunnerId())
				return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
			})
			claimState := func() agent.ClaimState {
				t.Helper()
				c, err := w.l.Agents.Claim(ctx, req.GetRequestId())
				if err != nil {
					t.Fatal(err)
				}
				return c.State
			}

			if tc.fault == releaseWriteFailed {
				if _, err := w.env.DB.Pool.Exec(ctx, `
					CREATE FUNCTION fail_claim_release() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN
						RAISE EXCEPTION 'injected claim release write failure';
					END $$;
					CREATE TRIGGER fail_claim_release BEFORE UPDATE OF state ON agent_claims
						FOR EACH ROW EXECUTE FUNCTION fail_claim_release();`); err != nil {
					t.Fatal(err)
				}
			} else {
				faultRelease.Store(true)
			}
			// The program exits before Cursor reports the worker connected, so
			// the release returns the entry to the queue.
			if err := w.guest.exitProgram(runner.GetOwnsandSandboxId(), 0); err != nil {
				t.Fatalf("exit the program: %v", err)
			}
			w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_ENDED)
			if tc.fault == releaseWriteFailed {
				eventually(t, "the failed claim state write", func() bool {
					w.l.Agents.Poll(ctx)
					return strings.Contains(w.env.Logs.String(), "injected claim release write failure")
				})
				if _, err := w.env.DB.Pool.Exec(ctx, "DROP TRIGGER fail_claim_release ON agent_claims"); err != nil {
					t.Fatal(err)
				}
			} else {
				eventually(t, "the faulted release", func() bool {
					w.l.Agents.Poll(ctx)
					return faulted.Load() == 1
				})
			}
			if state := claimState(); state != agent.ClaimHeld {
				t.Fatalf("claim state = %v, want held", state)
			}
			if tc.reassign {
				// Cursor offers the released entry again and another worker takes it.
				fake.Reassign(id, "someone-else")
				if worker, held := fake.Claim(id); !held || worker != "someone-else" {
					t.Fatalf("Cursor claim = %q, held = %t after the reassignment", worker, held)
				}
			}
			if tc.failLookup {
				failLookup.Store(true)
				w.l.Agents.Poll(ctx)
				if state := claimState(); state != agent.ClaimHeld {
					t.Fatalf("claim state = %v after a failed lookup, want held", state)
				}
				if n := fake.ReleaseAttempts(id); n != 0 {
					t.Fatalf("%d release calls after a failed lookup", n)
				}
				failLookup.Store(false)
			}

			eventually(t, "the earlier claim settles", func() bool {
				w.l.Agents.Poll(ctx)
				return claimState() == agent.ClaimReleased
			})
			if n := fake.Released(id); n != 1 {
				t.Fatalf("vendor releases = %d, want only the release of the original claim", n)
			}
			worker, held := fake.Claim(id)
			if tc.reassign && (!held || worker != "someone-else") {
				t.Fatalf("Cursor claim = %q, held = %t, want the later assignment", worker, held)
			}
			if !tc.reassign && held {
				t.Fatalf("Cursor claim = %q, want none", worker)
			}
		})
	}
}
