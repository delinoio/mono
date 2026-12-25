// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/claude"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/claude/claudefake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/codex"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/codex/codexfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// reservedStartWorld is an agent world whose runner program start is reserved
// under a durable exec ID: the Claude Code or the OpenAI Codex fixture with
// one request source.
type reservedStartWorld struct {
	*agentWorld
	// submit sends one demand and returns the ID of its request.
	submit func(t *testing.T) string
	// successor starts a replica that takes over the lease after
	// the first instance stopped.
	successor func(t *testing.T) *testenv.Env
	// confirmed waits for the state after the guest start is confirmed, and
	// checks the vendor-specific gate of the later state.
	confirmed func(t *testing.T, requestID, runnerID string)
}

func newReservedClaudeWorld(t *testing.T) *reservedStartWorld {
	t.Helper()
	w := newClaudeWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, 0)
	p := w.proc(t)
	return &reservedStartWorld{
		agentWorld: w.agentWorld,
		submit: func(t *testing.T) string {
			t.Helper()
			if code, stderr := p.Spawn(claudefake.Spawn{OrderID: "order-1", SessionID: "session_01", Reason: "session_created", WorkOrder: claudeWorkOrder}); code != 0 {
				t.Fatalf("hook exit %d: %s", code, stderr)
			}
			return w.requestBySource(t, "order-1").GetRequestId()
		},
		successor: func(t *testing.T) *testenv.Env {
			t.Helper()
			return w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{
				OwnSand: w.fake, AgentTiming: fastAgentTiming(),
				Claude: claude.Options{Start: w.orch.Start, HookPath: claudeHookPath, StopTimeout: time.Second},
			}, &layers.Layers{}))
		},
		confirmed: func(t *testing.T, requestID, runnerID string) {
			t.Helper()
			// The Claude Code work order binds the runner to its session, so
			// the claim poll takes the confirmed start as the session start.
			w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_BUSY)
			w.waitRequest(t, requestID, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
		},
	}
}

func newReservedCodexWorld(t *testing.T) *reservedStartWorld {
	t.Helper()
	w := newCodexWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	return &reservedStartWorld{
		agentWorld: w.agentWorld,
		submit: func(t *testing.T) string {
			t.Helper()
			w.openai.AddSession("sess_1", "ccarenv_1")
			if code := w.deliver(t, "wh_1", codexfake.ActionRequired("sess_1")); code != 200 {
				t.Fatalf("delivery status %d", code)
			}
			return w.requestBySource(t, "sess_1:ccarenv_1").GetRequestId()
		},
		successor: func(t *testing.T) *testenv.Env {
			t.Helper()
			return w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{
				OwnSand: w.fake, AgentTiming: fastAgentTiming(), Codex: codex.Options{BaseURL: w.openai.Server.URL},
				CodexGuestOSes: []sandrunv1.GuestOs{sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS},
			}, &layers.Layers{}))
		},
		confirmed: func(t *testing.T, requestID, runnerID string) {
			t.Helper()
			// The vendor connection check keeps its role: the confirmed start
			// leaves the request STARTING until the executor connects.
			w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
			stays(t, "a STARTING request before the executor connects", func() bool {
				return w.request(t, requestID).GetState() == sandrunv1.RequestState_REQUEST_STATE_STARTING
			})
			w.openai.Update("sess_1", func(s *codexfake.Session) { s.NeedsConnection, s.Status = false, "in_progress" })
			w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_BUSY)
			w.waitRequest(t, requestID, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
		},
	}
}

var reservedStartVendors = []struct {
	name string
	new  func(t *testing.T) *reservedStartWorld
}{
	{"Claude Code", newReservedClaudeWorld},
	{"Codex", newReservedCodexWorld},
}

func (w *reservedStartWorld) execIDs(t *testing.T, runnerID string) (pending, saved string) {
	t.Helper()
	if err := w.env.DB.Pool.QueryRow(t.Context(), `
		SELECT COALESCE(pending_program_exec_id::text, ''), COALESCE(program_exec_id::text, '')
		FROM runners WHERE runner_id = $1`, runnerID).Scan(&pending, &saved); err != nil {
		t.Fatal(err)
	}
	return pending, saved
}

// requireOneProgramStart checks that the guest received exactly one start of
// the runner program and returns its exec ID.
func (w *reservedStartWorld) requireOneProgramStart(t *testing.T) string {
	t.Helper()
	starts := w.guest.programStarts()
	if len(starts) != 1 {
		t.Fatalf("runner program starts = %v, want exactly one", starts)
	}
	return starts[0]
}

// runnerOf waits for the runner of a request and returns its ID.
func (w *reservedStartWorld) runnerOf(t *testing.T, requestID string) string {
	t.Helper()
	var runnerID string
	eventually(t, "a runner for the request", func() bool {
		runnerID = w.request(t, requestID).GetRunnerId()
		return runnerID != ""
	})
	return runnerID
}

// TestReservedAgentStartOrdinary: a start that the guest confirms with a start
// time saves the reserved exec ID, clears the pending ID and sends the program
// once.
func TestReservedAgentStartOrdinary(t *testing.T) {
	t.Parallel()
	for _, vendor := range reservedStartVendors {
		t.Run(vendor.name, func(t *testing.T) {
			w := vendor.new(t)
			requestID := w.submit(t)
			runnerID := w.runnerOf(t, requestID)
			w.confirmed(t, requestID, runnerID)
			execID := w.requireOneProgramStart(t)
			if pending, saved := w.execIDs(t, runnerID); pending != "" || saved != execID {
				t.Fatalf("pending and saved exec IDs = %q and %q, want %q saved only", pending, saved, execID)
			}
			sandboxID := w.runner(t, runnerID).GetOwnsandSandboxId()
			if err := w.guest.exitProgram(sandboxID, 0); err != nil {
				t.Fatal(err)
			}
			ended := w.waitRequest(t, requestID, sandrunv1.RequestState_REQUEST_STATE_ENDED)
			if ended.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
				t.Fatalf("request outcome = %v", ended)
			}
			w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_DELETED)
		})
	}
}

// TestReservedAgentStartAdmissionOnly: OwnSand admits the exec without a guest
// start time, as it does for an exec in a paused sandbox. The runner stays out
// of WAITING_FOR_WORK and the request stays STARTING, so a claim or connection
// poll cannot confirm a start that the guest did not make. A later attach that
// reports a start time confirms the same exec, and the program starts once.
func TestReservedAgentStartAdmissionOnly(t *testing.T) {
	t.Parallel()
	for _, vendor := range reservedStartVendors {
		t.Run(vendor.name, func(t *testing.T) {
			w := vendor.new(t)
			var attaches atomic.Int32
			confirm := make(chan struct{})
			w.guest.mu.Lock()
			w.guest.admitOnly = func(string) bool { return true }
			w.guest.attachStart = func(string, string) attachStartEvent {
				attaches.Add(1)
				select {
				case <-confirm:
					return attachStarted
				default:
					return attachAdmitted
				}
			}
			w.guest.mu.Unlock()

			requestID := w.submit(t)
			runnerID := w.runnerOf(t, requestID)
			execID := ""
			eventually(t, "attachments that see no guest start time", func() bool {
				if len(w.guest.programStarts()) == 0 {
					return false
				}
				execID = w.guest.programStarts()[0]
				return attaches.Load() >= 2
			})
			// The claim poll and the vendor check run every 50 ms.
			staysCtx(t, "a pending start", func(ctx context.Context) (bool, error) {
				runner, err := w.runnerCtx(ctx, runnerID)
				if err != nil {
					return false, err
				}
				request, err := w.requestCtx(ctx, requestID)
				if err != nil {
					return false, err
				}
				pending, saved := w.execIDs(t, runnerID)
				return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_PREPARING &&
					request.GetState() == sandrunv1.RequestState_REQUEST_STATE_STARTING && pending == execID && saved == "", nil
			})
			close(confirm)
			w.confirmed(t, requestID, runnerID)
			if got := w.requireOneProgramStart(t); got != execID {
				t.Fatalf("program start exec = %q, want %q", got, execID)
			}
			if pending, saved := w.execIDs(t, runnerID); pending != "" || saved != execID {
				t.Fatalf("pending and saved exec IDs = %q and %q, want %q saved only", pending, saved, execID)
			}
		})
	}
}

// TestReservedAgentStartLeaseHandoff: the first lease holder stops while the
// guest start is unconfirmed. The successor attaches to the original exec and
// confirms it. It neither sends the program nor writes the credential again.
func TestReservedAgentStartLeaseHandoff(t *testing.T) {
	t.Parallel()
	for _, vendor := range reservedStartVendors {
		t.Run(vendor.name, func(t *testing.T) {
			w := vendor.new(t)
			var attachedMu sync.Mutex
			attached := map[string]int{}
			var confirmOnce atomic.Bool
			w.guest.mu.Lock()
			w.guest.admitOnly = func(string) bool { return true }
			w.guest.attachStart = func(_, execID string) attachStartEvent {
				attachedMu.Lock()
				attached[execID]++
				attachedMu.Unlock()
				if confirmOnce.Load() {
					return attachStarted
				}
				return attachAdmitted
			}
			w.guest.mu.Unlock()

			requestID := w.submit(t)
			runnerID := w.runnerOf(t, requestID)
			var execID string
			eventually(t, "an unconfirmed pending start", func() bool {
				pending, saved := w.execIDs(t, runnerID)
				execID = pending
				attachedMu.Lock()
				defer attachedMu.Unlock()
				return pending != "" && saved == "" && attached[pending] >= 1
			})
			w.env.StopBackground()
			writes := w.fake.Calls("WriteFile")
			w.successor(t)
			confirmOnce.Store(true)

			w.confirmed(t, requestID, runnerID)
			if got := w.requireOneProgramStart(t); got != execID {
				t.Fatalf("program start exec = %q, want the original %q", got, execID)
			}
			attachedMu.Lock()
			for id := range attached {
				if id != execID {
					t.Errorf("attached to exec %q, want only the original %q", id, execID)
				}
			}
			attachedMu.Unlock()
			if pending, saved := w.execIDs(t, runnerID); pending != "" || saved != execID {
				t.Fatalf("pending and saved exec IDs = %q and %q, want %q saved only", pending, saved, execID)
			}
			if got := w.fake.Calls("WriteFile"); got != writes {
				t.Fatalf("credential writes = %d, want %d", got, writes)
			}
		})
	}
}

// TestReservedAgentStartDefinitiveFailure: the guest reports that the
// reserved exec failed after an unconfirmed admission. The runner fails
// through the existing cleanup path. The request stays bound while OwnSand has
// not confirmed the end of the sandbox, and the retry uses a new sandbox with
// a new exec ID.
func TestReservedAgentStartDefinitiveFailure(t *testing.T) {
	t.Parallel()
	for _, vendor := range reservedStartVendors {
		t.Run(vendor.name, func(t *testing.T) {
			w := vendor.new(t)
			var attaches atomic.Int32
			w.guest.mu.Lock()
			w.guest.admitOnly = func(string) bool { return true }
			w.guest.attachStart = func(string, string) attachStartEvent {
				// The first attach sees only the admission.
				if attaches.Add(1) == 1 {
					return attachAdmitted
				}
				return attachNoStart
			}
			w.guest.programAttach = func(ctx context.Context, _, execID string) (*ownsand.ExecResult, error) {
				return &ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultFailed,
					FailureReason: ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND}, nil
			}
			w.guest.mu.Unlock()
			w.fake.Update(w.osOrg, func(org *ownsandfake.Org) { org.DeletePending = true })

			requestID := w.submit(t)
			runnerID := w.runnerOf(t, requestID)
			failed := w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_FAILED)
			if failed.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED {
				t.Fatalf("runner failure reason = %s, want START_FAILED", failed.GetEndReason())
			}
			eventually(t, "attempt to delete the failed sandbox", func() bool { return w.fake.Calls("DeleteSandbox") > 0 })
			current := w.request(t, requestID)
			if current.GetRunnerId() != runnerID || current.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING || current.GetStartAttempts() != 1 {
				t.Fatalf("request changed before the sandbox ended: %v", current)
			}
			first := w.requireOneProgramStart(t)

			w.fake.Update(w.osOrg, func(org *ownsandfake.Org) { org.DeletePending = false })
			// A Claude Code work order is single-use and the failed exec
			// consumed it, so its retry ends the request at once. Codex
			// retries up to the attempt limit.
			ended := w.waitRequest(t, requestID, sandrunv1.RequestState_REQUEST_STATE_FAILED)
			if ended.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED ||
				ended.GetStartAttempts() < 1 || ended.GetStartAttempts() > work.MaxStartAttempts {
				t.Fatalf("request after the failed start = %v, want RUNNER_START_FAILED within %d attempts", ended, work.MaxStartAttempts)
			}
			seen := map[string]bool{}
			for _, id := range w.guest.programStarts() {
				if seen[id] {
					t.Fatalf("exec ID %q was sent twice", id)
				}
				seen[id] = true
			}
			if !seen[first] {
				t.Fatalf("the first attempt's exec %q is missing from %v", first, w.guest.programStarts())
			}
			eventually(t, "failed sandboxes deleted", func() bool { return w.fake.Active(w.osOrg) == 0 })
		})
	}
}
