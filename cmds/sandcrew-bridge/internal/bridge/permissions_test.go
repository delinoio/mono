// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	"github.com/delinoio/mono/go/uuidv7"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func TestAutoApproveAnswersAndRecordsPermissionRequests(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.write(prompt("permission"))
	request := h.waitKind(idle, "permission_request")
	response := h.waitKind(request, "permission_response")
	h.waitKind(response, "turn_ended")
	events := h.events()
	req := events[request].GetPermissionRequest()
	if req.GetToolCallId() != "call-2" || len(req.GetOptions()) != 3 || req.GetToolCall().GetTitle() != "Run ls" ||
		req.GetOptions()[0].GetKind() != sandcrewv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE {
		t.Fatalf("permission_request %v", req)
	}
	if !uuidv7.Valid(req.GetPermissionRequestId()) {
		t.Fatalf("permission request ID %q is no UUID v7", req.GetPermissionRequestId())
	}
	resp := events[response].GetPermissionResponse()
	want := &sandcrewv1.PermissionResponse{
		PermissionRequestId: req.GetPermissionRequestId(),
		Outcome:             sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_SELECTED,
		OptionId:            "once",
		AutoApproved:        true,
	}
	if !proto.Equal(resp, want) {
		t.Fatalf("permission_response %v, want %v", resp, want)
	}
	for _, e := range events[request:response] {
		if e.GetSessionState().GetState() == sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION {
			t.Fatal("an auto-approved request waited for permission")
		}
	}
	_, _, _, _, permissions := h.agent.snapshot()
	if fmt.Sprint(permissions) != "[map[outcome:map[optionId:once outcome:selected]]]" {
		t.Fatalf("agent received %v", permissions)
	}
	h.checkLog()
}

func TestAutoApproveSendsEmptyPermissionOptionID(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	// The "wait" prompt keeps the turn active while the fake agent asks.
	h.write(prompt("wait"))
	working := h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)

	answer := make(chan json.RawMessage, 1)
	go func() {
		answer <- h.agent.request("session/request_permission", acp.RequestPermissionRequest{
			SessionID: "fake-session",
			ToolCall:  json.RawMessage(`{"toolCallId":"call-empty-id"}`),
			Options:   []acp.PermissionOption{{Name: "Allow once", Kind: acp.PermissionAllowOnce}},
		})
	}()
	select {
	case result := <-answer:
		if want := `{"outcome":{"outcome":"selected","optionId":""}}`; string(result) != want {
			t.Fatalf("agent received %s, want %s", result, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the agent received no permission reply")
	}

	request := h.waitKind(working, "permission_request")
	response := h.waitKind(request, "permission_response")
	events := h.events()
	want := &sandcrewv1.PermissionResponse{
		PermissionRequestId: events[request].GetPermissionRequest().GetPermissionRequestId(),
		Outcome:             sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_SELECTED,
		AutoApproved:        true,
	}
	if got := events[response].GetPermissionResponse(); !proto.Equal(got, want) {
		t.Fatalf("permission_response %v, want %v", got, want)
	}
	close(h.agent.release)
	h.waitKind(response, "turn_ended")
	h.checkLog()
}

// A permission request without a valid tool call, without options or with an
// option that lacks optionId, name or kind gets the
// JSON-RPC error invalid params and one ACP_PROTOCOL_ERROR. A request without a
// session ID gets the error but no ACP_PROTOCOL_ERROR (see
// TestMessagesOfAnotherSessionAreDropped). It starts no
// pending request and publishes no permission event, so the turn does not wait
// on a request that nobody can answer. A valid request after it works as usual.
func TestMalformedPermissionRequestsAreRejectedWithoutPendingState(t *testing.T) {
	t.Parallel()
	for name, mode := range map[string]harnessOption{"auto-approve": nil, "ask": askMode} {
		t.Run(name, func(t *testing.T) {
			var options []harnessOption
			if mode != nil {
				options = append(options, mode)
			}
			h := newHarness(t, options...)
			h.run()
			idle := h.waitIdle()
			h.write(prompt("malformed permission requests"))
			// The valid request of the fake agent waits in ASK mode.
			if name == "ask" {
				request := h.waitKind(idle, "permission_request")
				requestID := h.events()[request].GetPermissionRequest().GetPermissionRequestId()
				h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_PermissionAnswer{PermissionAnswer: &sandcrewv1.PermissionAnswerInput{
					PermissionRequestId: requestID, OptionId: "once",
				}}})
			}
			h.waitKind(idle, "turn_ended")
			h.waitIdle()
			events := h.events()[idle:]
			requests, protocolErrors := 0, 0
			for _, event := range events {
				if event.GetPermissionRequest() != nil {
					requests++
					if got := event.GetPermissionRequest().GetToolCallId(); got != "call-3" {
						t.Fatalf("permission_request for tool call %q, want call-3", got)
					}
				}
				if event.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
					protocolErrors++
				}
			}
			// The first two requests (null params and an empty object) name no
			// session, so the session check drops them without a protocol error.
			const malformed, withoutSession = 16, 2
			if requests != 1 || protocolErrors != malformed-withoutSession {
				t.Fatalf("%d permission_request events and %d protocol errors, want 1 and %d: %v", requests, protocolErrors, malformed-withoutSession, kinds(events))
			}
			codes := h.agent.requestErrors()
			if len(codes) != malformed {
				t.Fatalf("the agent received %d error responses, want %d: %v", len(codes), malformed, codes)
			}
			for _, code := range codes {
				if code != acp.CodeInvalidParams {
					t.Fatalf("error codes %v, want only %d", codes, acp.CodeInvalidParams)
				}
			}
			_, _, _, _, permissions := h.agent.snapshot()
			if fmt.Sprint(permissions) != "[map[outcome:map[optionId:once outcome:selected]]]" {
				t.Fatalf("agent received %v", permissions)
			}
			h.checkLog()
		})
	}
}

// A session update or a permission request whose session ID is different,
// empty or missing does not belong to the session of the bridge. The update
// adds nothing to the transcript, and the permission request gets the JSON-RPC
// error invalid params, with no pending request and no event. Messages for the
// established session after them work as usual.
func TestMessagesOfAnotherSessionAreDropped(t *testing.T) {
	t.Parallel()
	for name, mode := range map[string]harnessOption{"auto-approve": nil, "ask": askMode} {
		t.Run(name, func(t *testing.T) {
			var options []harnessOption
			if mode != nil {
				options = append(options, mode)
			}
			h := newHarness(t, options...)
			h.run()
			idle := h.waitIdle()
			h.write(prompt("foreign session messages"))
			// The valid request of the fake agent waits in ASK mode.
			if name == "ask" {
				request := h.waitKind(idle, "permission_request")
				requestID := h.events()[request].GetPermissionRequest().GetPermissionRequestId()
				h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_PermissionAnswer{PermissionAnswer: &sandcrewv1.PermissionAnswerInput{
					PermissionRequestId: requestID, OptionId: "once",
				}}})
			}
			h.waitKind(idle, "turn_ended")
			h.waitIdle()
			events := h.events()[idle:]
			var chunks []string
			requests := 0
			for _, event := range events {
				if text := event.GetAgentMessageChunk().GetContent().GetText(); text != "" {
					chunks = append(chunks, text)
				}
				if event.GetPermissionRequest() != nil {
					requests++
					if got := event.GetPermissionRequest().GetToolCallId(); got != "call-3" {
						t.Fatalf("permission_request for tool call %q, want call-3", got)
					}
				}
				if event.GetBridgeError() != nil {
					t.Fatalf("unexpected bridge_error %v: a dropped message must not add a transcript item", event.GetBridgeError())
				}
			}
			if !slices.Equal(chunks, []string{"right session"}) || requests != 1 {
				t.Fatalf("message chunks %q and %d permission_request events, want only the established session's: %v", chunks, requests, kinds(events))
			}
			codes := h.agent.requestErrors()
			if !slices.Equal(codes, []int{acp.CodeInvalidParams, acp.CodeInvalidParams, acp.CodeInvalidParams}) {
				t.Fatalf("the agent received error codes %v, want three %d", codes, acp.CodeInvalidParams)
			}
			_, _, _, _, permissions := h.agent.snapshot()
			if fmt.Sprint(permissions) != "[map[outcome:map[optionId:once outcome:selected]]]" {
				t.Fatalf("agent received %v", permissions)
			}
			h.checkLog()
		})
	}
}

func askMode(_ *harness, start *sandcrewv1.BridgeStartConfig) {
	start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
}

func TestAskModeForwardsPermissionRequests(t *testing.T) {
	t.Parallel()
	h := newHarness(t, askMode)
	h.run()
	idle := h.waitIdle()
	if mode := h.events()[idle-1].GetModeChanged(); mode.GetCurrentModeId() != "default" || mode.GetPermissionMode() != sandcrewv1.PermissionMode_PERMISSION_MODE_ASK {
		t.Fatalf("start mode_changed %v", mode)
	}
	if _, _, setModes, _, _ := h.agent.snapshot(); len(setModes) != 0 {
		t.Fatalf("the agent already was in its asking mode, but got set_mode %v", setModes)
	}
	h.write(prompt("permission"))
	request := h.waitKind(idle, "permission_request")
	waiting := h.waitState(request, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
	requestID := h.events()[request].GetPermissionRequest().GetPermissionRequestId()

	answer := func(requestID, optionID string) string {
		return h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_PermissionAnswer{PermissionAnswer: &sandcrewv1.PermissionAnswerInput{
			PermissionRequestId: requestID, OptionId: optionID,
		}}})
	}
	h.waitRejected(waiting, answer("", "once"), sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)
	h.waitRejected(waiting, answer(requestID, ""), sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)
	h.waitRejected(waiting, answer("0190f3c4-0000-7000-8000-00000000dead", "once"), sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNKNOWN_PERMISSION_REQUEST)
	h.waitRejected(waiting, answer(requestID, "missing"), sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNKNOWN_OPTION)
	accepted := h.waitAccepted(waiting, answer(requestID, "reject"))
	response := h.waitKind(accepted, "permission_response")
	if resp := h.events()[response].GetPermissionResponse(); resp.GetAutoApproved() || resp.GetOptionId() != "reject" || resp.GetPermissionRequestId() != requestID {
		t.Fatalf("permission_response %v", resp)
	}
	working := h.waitState(response, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	end := h.waitKind(working, "turn_ended")
	h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	_, _, _, _, permissions := h.agent.snapshot()
	if fmt.Sprint(permissions) != "[map[outcome:map[optionId:reject outcome:selected]]]" {
		t.Fatalf("agent received %v", permissions)
	}

	// Switching to AUTO_APPROVE answers a pending request.
	h.write(prompt("permission"))
	request = h.waitKind(end+1, "permission_request")
	h.waitState(request, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
	h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetMode{SetMode: &sandcrewv1.SetModeInput{
		Target: &sandcrewv1.SetModeInput_PermissionMode{PermissionMode: sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE},
	}}})
	response = h.waitKind(request, "permission_response")
	if resp := h.events()[response].GetPermissionResponse(); !resp.GetAutoApproved() || resp.GetOptionId() != "once" {
		t.Fatalf("permission_response after the switch %v", resp)
	}
	h.waitFor(response, "AUTO_APPROVE mode_changed", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetModeChanged().GetPermissionMode() == sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE && e.GetModeChanged().GetCurrentModeId() == "bypassPermissions"
	})
	h.waitKind(response, "turn_ended")
	h.checkLog()
}

func TestBridgeAnswersPermissionsWhenTheAgentHasNoModes(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.agent.withoutModes = true
	h.run()
	idle := h.waitIdle()
	// Without session modes and without a MODE option, the bridge answers
	// permission requests itself.
	if mode := h.events()[idle-1].GetModeChanged(); mode.GetCurrentModeId() != "" || mode.GetPermissionMode() != sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE {
		t.Fatalf("mode_changed %v", mode)
	}
	if _, _, setModes, _, _ := h.agent.snapshot(); len(setModes) != 0 {
		t.Fatalf("set_mode without modes: %v", setModes)
	}

	h.write(prompt("permission"))
	request := h.waitKind(idle, "permission_request")
	response := h.waitKind(request, "permission_response")
	h.waitKind(response, "turn_ended")
	events := h.events()
	want := &sandcrewv1.PermissionResponse{
		PermissionRequestId: events[request].GetPermissionRequest().GetPermissionRequestId(),
		Outcome:             sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_SELECTED,
		OptionId:            "once",
		AutoApproved:        true,
	}
	if resp := events[response].GetPermissionResponse(); !proto.Equal(resp, want) {
		t.Fatalf("permission_response %v, want %v", resp, want)
	}
	_, _, _, _, permissions := h.agent.snapshot()
	if fmt.Sprint(permissions) != "[map[outcome:map[optionId:once outcome:selected]]]" {
		t.Fatalf("agent received %v", permissions)
	}
	h.checkLog()
}

// heldPermissionStart holds a permission callback before the bridge sees it,
// so the callback can run after the turn of its request ended.
type heldPermissionStart struct {
	agent.Handler
	gate <-chan struct{}
	done chan<- acp.PermissionOutcome
}

func (h heldPermissionStart) RequestPermission(ctx context.Context, request acp.RequestPermissionRequest) (acp.PermissionOutcome, error) {
	<-h.gate
	outcome, err := h.Handler.RequestPermission(ctx, request)
	h.done <- outcome
	return outcome, err
}

// TestBridgeSettlesPermissionRequestOfEndedTurnWithoutEvents covers an
// accepted permission request whose handler runs after adapter EOF ended the
// turn. The request must resolve as cancelled and publish no permission or
// waiting event after turn_ended.
func TestBridgeSettlesPermissionRequestOfEndedTurnWithoutEvents(t *testing.T) {
	t.Parallel()

	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("adapter fixture needs sh")
	}
	const adapter = `
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"fixture"}}'
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":"ask","method":"session/request_permission","params":{"sessionId":"fixture","toolCall":{"toolCallId":"fixture"},"options":[{"optionId":"once","name":"Allow once","kind":"allow_once"}]}}'
exit 7
`
	modes := map[string]harnessOption{
		"ask": askMode,
		"auto-approve": func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
			start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
		},
	}
	for name, mode := range modes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, mode)
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			defer release()
			done := make(chan acp.PermissionOutcome, 1)
			h.cfg.StartAgent = func(ctx context.Context, launch Launch) (agent.Agent, error) {
				launch.Name = sh
				launch.Args = []string{"-c", adapter, "adapter"}
				launch.Handler = heldPermissionStart{Handler: launch.Handler, gate: gate, done: done}
				return startProcessAgent(ctx, launch)
			}
			h.run()
			idle := h.waitIdle()
			h.write(prompt("exit"))
			turnEnded := h.waitKind(idle, "turn_ended")
			select {
			case code := <-h.done:
				h.done <- code
				t.Fatal("the bridge exited while the accepted permission callback was held")
			case <-time.After(50 * time.Millisecond):
			}
			release()
			select {
			case outcome := <-done:
				if want := (acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}); outcome != want {
					t.Fatalf("permission callback outcome = %+v, want %+v", outcome, want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the held permission callback did not settle")
			}
			if code := h.wait(); code != ExitAgentExited {
				t.Fatalf("bridge exit code %d", code)
			}
			events := h.events()
			if got := events[len(events)-1].GetAgentExited(); got == nil || got.GetExitCodeUnsigned() != 7 {
				t.Fatalf("expected a final agent_exited with exit code 7: %v", kinds(events))
			}
			for i, event := range events[turnEnded:] {
				if event.GetPermissionRequest() != nil || event.GetPermissionResponse() != nil ||
					event.GetSessionState().GetState() == sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION {
					t.Fatalf("permission activity at %d after turn_ended: %v", turnEnded+i, kinds(events))
				}
			}
			h.checkLog()
			t.Logf("event order: %v", kinds(events[idle:]))
		})
	}
}
