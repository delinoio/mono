// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/inbox"
	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// The tests in this file run inside a synctest bubble, so the caller's
// deadline and the bridge's own call deadlines expire in fake time, and the
// held call is always the reason that Run returns.

// startOptionCalls are the ACP calls of the start configuration. setup selects
// the start configuration that reaches method.
var startOptionCalls = []struct {
	name   string
	method string
	setup  func(h *harness, start *sandcrewv1.BridgeStartConfig)
}{
	{
		name:   "vendor mode of the permission mode",
		method: acp.MethodSessionSetMode,
		setup:  func(*harness, *sandcrewv1.BridgeStartConfig) {},
	},
	{
		name:   "requested mode",
		method: acp.MethodSessionSetMode,
		setup: func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
			start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
			start.ModeId = "plan"
		},
	},
	{
		name:   "requested mode through the mode option",
		method: acp.MethodSessionSetConfig,
		setup: func(h *harness, start *sandcrewv1.BridgeStartConfig) {
			h.agent.withoutModes = true
			h.agent.modeOption = "default"
			h.agent.modeValues = []string{"default", "plan"}
			start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
			start.ModeId = "plan"
		},
	},
	{
		name:   "configuration option",
		method: acp.MethodSessionSetConfig,
		setup: func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
			start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
			start.ConfigOptions = []*sandcrewv1.ConfigOptionSelection{{ConfigOptionId: "model", ValueId: "opus"}}
		},
	},
}

// holdStartCall makes the fake agent keep method without a reply.
func holdStartCall(h *harness, method string) {
	h.agent.holdMethod = method
	h.agent.methodHeld = make(chan struct{})
}

// requireHeld fails unless the agent received the held call.
func requireHeld(t *testing.T, h *harness) {
	t.Helper()
	select {
	case <-h.agent.methodHeld:
	default:
		t.Fatalf("the agent did not receive %s", h.agent.holdMethod)
	}
}

// TestCallerDeadlineDuringStartupIsAStop expires a deadline of the caller of
// Run while the agent holds a startup call. The process context ended, so the
// bridge takes the normal stop path: no AGENT_START_FAILED, no OPTION_REJECTED
// and no IDLE.
func TestCallerDeadlineDuringStartupIsAStop(t *testing.T) {
	t.Parallel()

	type scenario struct {
		name   string
		method string
		setup  func(h *harness, start *sandcrewv1.BridgeStartConfig)
		want   []string
	}
	var scenarios []scenario
	for _, method := range []string{acp.MethodInitialize, acp.MethodSessionNew} {
		scenarios = append(scenarios, scenario{
			name:   method,
			method: method,
			setup:  func(*harness, *sandcrewv1.BridgeStartConfig) {},
			want:   []string{"hello", "session_state", "agent_exited"},
		})
	}
	for _, call := range startOptionCalls {
		scenarios = append(scenarios, scenario{
			name:   call.name,
			method: call.method,
			setup:  call.setup,
			want:   []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "agent_exited"},
		})
	}

	for _, tt := range scenarios {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t, func(h *harness, start *sandcrewv1.BridgeStartConfig) { tt.setup(h, start) })
				holdStartCall(h, tt.method)
				// Shorter than startTimeout and callTimeout, so only the
				// caller's deadline can end the held call.
				ctx, cancel := context.WithTimeout(context.Background(), callTimeout/2)
				defer cancel()

				if code := Run(ctx, h.cfg); code != ExitAgentExited {
					t.Errorf("exit code %d, want %d", code, ExitAgentExited)
				}
				requireHeld(t, h)
				select {
				case <-h.agent.exited:
				default:
					t.Error("Run returned before the agent process ended")
				}
				if got := kinds(h.events()); !slices.Equal(got, tt.want) {
					t.Fatalf("events %v, want %v", got, tt.want)
				}
				h.checkLog()
			})
		})
	}
}

// TestBridgeStartTimeoutStaysAStartFailure expires the bridge's own startup
// deadline while the caller's context stays live.
func TestBridgeStartTimeoutStaysAStartFailure(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		holdStartCall(h, acp.MethodSessionNew)
		started := time.Now()

		if code := Run(context.Background(), h.cfg); code != ExitStartFailed {
			t.Errorf("exit code %d, want %d", code, ExitStartFailed)
		}
		if elapsed := time.Since(started); elapsed < startTimeout {
			t.Errorf("Run returned after %s, before the startup deadline of %s", elapsed, startTimeout)
		}
		requireHeld(t, h)
		events := h.events()
		if got, want := kinds(events), []string{"hello", "session_state", "bridge_error"}; !slices.Equal(got, want) {
			t.Fatalf("events %v, want %v", got, want)
		}
		failure := events[2].GetBridgeError()
		if failure.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED || failure.GetMessage() != "the agent did not start its session in time" {
			t.Fatalf("bridge_error %v", failure)
		}
		h.checkLog()
	})
}

// TestBridgeOptionTimeoutStaysARejection expires the bridge's own deadline of
// a start configuration call while the caller's context stays live.
func TestBridgeOptionTimeoutStaysARejection(t *testing.T) {
	t.Parallel()

	for _, tt := range startOptionCalls {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t, func(h *harness, start *sandcrewv1.BridgeStartConfig) { tt.setup(h, start) })
				holdStartCall(h, tt.method)
				// A file system watcher never blocks durably, which stops the
				// fake clock. Poll the inbox instead.
				h.cfg.NotifyInbox = func(*inbox.Inbox) (*inbox.Notifier, error) {
					return nil, errors.New("notifications are off in this test")
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				done := make(chan ExitCode, 1)
				go func() { done <- Run(ctx, h.cfg) }()

				time.Sleep(callTimeout + time.Second)
				synctest.Wait()
				requireHeld(t, h)
				events := h.events()
				cancel()
				if code := <-done; code != ExitAgentExited {
					t.Errorf("exit code %d, want %d", code, ExitAgentExited)
				}

				rejected := slices.IndexFunc(events, func(e *sandcrewv1.BridgeEvent) bool { return e.GetBridgeError() != nil })
				if rejected < 0 {
					t.Fatalf("no bridge_error: %v", kinds(events))
				}
				failure := events[rejected].GetBridgeError()
				if failure.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED || !strings.Contains(failure.GetMessage(), "the agent did not answer in time") {
					t.Fatalf("bridge_error %v", failure)
				}
				if !slices.ContainsFunc(events[rejected:], func(e *sandcrewv1.BridgeEvent) bool {
					return e.GetSessionState().GetState() == sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE
				}) {
					t.Fatalf("no IDLE after the rejection: %v", kinds(events))
				}
				h.checkLog()
			})
		})
	}
}
