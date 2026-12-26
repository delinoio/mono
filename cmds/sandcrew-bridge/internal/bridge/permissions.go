// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"errors"
	"slices"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/normalize"
	byoa "github.com/delinoio/mono/go/byoa/acp"
	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// pendingPermission is an ASK-mode permission request that waits for an
// answer.
type pendingPermission struct {
	options []acp.PermissionOption
	answer  chan acp.PermissionOutcome
}

func (b *Bridge) answerPermission(id string, answer *sandcrewv1.PermissionAnswerInput) {
	b.mu.Lock()
	defer b.mu.Unlock()
	pending, ok := b.pending[answer.GetPermissionRequestId()]
	if !ok {
		b.reject(id, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNKNOWN_PERMISSION_REQUEST)
		return
	}
	if !slices.ContainsFunc(pending.options, func(o acp.PermissionOption) bool { return o.OptionID == answer.GetOptionId() }) {
		b.reject(id, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNKNOWN_OPTION)
		return
	}
	if !b.accept(id) {
		return
	}
	b.resolveLocked(answer.GetPermissionRequestId(), acp.PermissionOutcome{Outcome: acp.OutcomeSelected, OptionID: answer.GetOptionId()}, false)
}

// cancelPendingLocked answers every pending permission request with the
// outcome cancelled.
func (b *Bridge) cancelPendingLocked() {
	ids := make([]string, 0, len(b.pending))
	for requestID := range b.pending {
		ids = append(ids, requestID)
	}
	slices.Sort(ids)
	for _, requestID := range ids {
		b.resolveLocked(requestID, acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}, false)
	}
}

// resolveLocked answers a pending permission request and writes its
// permission_response.
func (b *Bridge) resolveLocked(requestID string, outcome acp.PermissionOutcome, autoApproved bool) {
	pending, ok := b.pending[requestID]
	if !ok {
		return
	}
	delete(b.pending, requestID)
	b.emit(permissionResponse(requestID, outcome, autoApproved))
	pending.answer <- outcome
	if len(b.pending) == 0 && b.activity == sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION {
		b.setActivityLocked(sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	}
}

func permissionResponse(requestID string, outcome acp.PermissionOutcome, autoApproved bool) *sandcrewv1.BridgeEvent {
	response := &sandcrewv1.PermissionResponse{PermissionRequestId: requestID, AutoApproved: autoApproved}
	if outcome.Outcome == acp.OutcomeSelected {
		response.Outcome = sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_SELECTED
		response.OptionId = outcome.OptionID
	} else {
		response.Outcome = sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_CANCELLED
	}
	return &sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_PermissionResponse{PermissionResponse: response}}
}

// permissionTurnKey is the context key of the turn that was active when the
// agent sent a permission request.
type permissionTurnKey struct{}

// AdmitPermissionRequest implements agent.Handler. It binds the request to
// the active turn on the ACP reader goroutine. The turn cannot end before this
// returns, because the reader handles the session/prompt response after it.
// The handler goroutine of RequestPermission may run after the turn ended, and
// the binding tells it so. A request that the agent sends while no turn is
// active binds to turn zero, which never is active, so it settles without
// events too. That case happens when a failed write ended the turn before
// the reader read the request.
func (b *Bridge) AdmitPermissionRequest(ctx context.Context) context.Context {
	b.mu.Lock()
	defer b.mu.Unlock()
	turn := uint64(0)
	if b.turnActive {
		turn = b.turnSeq
	}
	return context.WithValue(ctx, permissionTurnKey{}, turn)
}

// RequestPermission implements agent.Handler. In AUTO_APPROVE it allows
// the request at once. In READ_ONLY it cancels it. Both paths record the
// request and the response. Otherwise the bridge waits for a
// permission_answer, a cancel or a switch to AUTO_APPROVE; this includes a
// request in AUTO_APPROVE while a switch to ASK is pending. A request whose
// turn already ended or was canceled by cancel_turn is answered cancelled
// without any event, because the events of that turn are complete. A request
// that would wait but offers no option with an ID fails with invalid params,
// because no permission_answer could name one of its options. A request whose
// event the bridge cannot publish (for example because its line is over the
// event line limit even when bounded) is answered cancelled at once.
func (b *Bridge) RequestPermission(ctx context.Context, request acp.RequestPermissionRequest) (acp.PermissionOutcome, error) {
	requestID := b.cfg.NewID()
	toolCall, err := normalize.ToolCallUpdate(request.ToolCall)
	if err != nil {
		b.ProtocolError(err)
	}
	event := &sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_PermissionRequest{PermissionRequest: &sandcrewv1.PermissionRequest{
		PermissionRequestId: requestID,
		ToolCallId:          toolCall.GetToolCallId(),
		Options:             normalize.PermissionOptions(request.Options),
		ToolCall:            toolCall,
	}}}
	b.mu.Lock()
	if turn, bound := ctx.Value(permissionTurnKey{}).(uint64); bound && (!b.turnActive || b.turnSeq != turn) {
		b.mu.Unlock()
		b.logger.Info("permission request of an ended turn was settled without events", "permission_request_id", requestID, "turn", turn)
		return acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}, nil
	}
	if b.turnActive && b.turnSeq == b.canceledTurn {
		// cancel_turn already answered every pending request of this turn, and
		// the agent ends the turn with its session/prompt response. Registering
		// this request would publish a permission_request and a waiting state
		// for a turn that no longer accepts answers.
		turn := b.turnSeq
		b.mu.Unlock()
		b.logger.Info("permission request of a canceled turn was settled without events", "permission_request_id", requestID, "turn", turn)
		return acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}, nil
	}
	if b.permissionMode == sandcrewv1.PermissionMode_PERMISSION_MODE_READ_ONLY {
		outcome := acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}
		if published, _ := b.publish(event); published {
			b.emit(permissionResponse(requestID, outcome, false))
		}
		b.mu.Unlock()
		b.logger.Info("permission cancelled in read-only session", "permission_request_id", requestID)
		return outcome, nil
	}
	if b.permissionMode == sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE && !b.askPending {
		if optionID, ok := byoa.Approval(request.Options); ok {
			outcome := acp.PermissionOutcome{Outcome: acp.OutcomeSelected, OptionID: optionID}
			// A request that the bridge dropped (see publish) never reached
			// the consumer, so a response for its ID would have no request.
			if published, _ := b.publish(event); published {
				b.emit(permissionResponse(requestID, outcome, true))
			}
			b.mu.Unlock()
			b.logger.Info("permission auto-approved", "permission_request_id", requestID)
			return outcome, nil
		}
	}
	if !slices.ContainsFunc(request.Options, func(o acp.PermissionOption) bool { return o.OptionID != "" }) {
		b.mu.Unlock()
		// ProtocolError takes inputMu, which is never taken under mu.
		b.ProtocolError(errors.New("agent: session/request_permission without an answerable option"))
		return acp.PermissionOutcome{}, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "invalid params"}
	}
	pending := &pendingPermission{options: request.Options, answer: make(chan acp.PermissionOutcome, 1)}
	b.pending[requestID] = pending
	if published, _ := b.publish(event); !published {
		// The consumer never received the permission_request (the bridge
		// dropped it, or the log failed and the bridge stops), so nobody can
		// answer it. Waiting would block the turn until a cancel. Settle the
		// ACP request as cancelled without a waiting state or a response.
		delete(b.pending, requestID)
		b.mu.Unlock()
		b.logger.Warn("permission request was not published; settling it as cancelled", "permission_request_id", requestID)
		return acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}, nil
	}
	b.setActivityLocked(sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
	b.mu.Unlock()
	b.logger.Info("permission request waits for an answer", "permission_request_id", requestID)
	select {
	case outcome := <-pending.answer:
		return outcome, nil
	case <-ctx.Done():
		b.mu.Lock()
		b.resolveLocked(requestID, acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}, false)
		b.mu.Unlock()
		// The resolver keeps any outcome already queued by another path.
		return <-pending.answer, nil
	}
}
