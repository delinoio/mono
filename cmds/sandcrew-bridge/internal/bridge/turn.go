// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"errors"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/acp"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/normalize"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

type turnResult struct {
	stopReason string
	err        error
}

func (b *Bridge) startTurnLocked(text string) {
	b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_UserMessageChunk{UserMessageChunk: &sandcrewv1.ContentChunk{
		Content: &sandcrewv1.ContentBlock{Block: &sandcrewv1.ContentBlock_Text{Text: text}},
	}}})
	b.turnActive = true
	b.turnSeq++
	sent := make(chan struct{})
	b.promptSent = sent
	b.setActivityLocked(sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	// Stopping the agent closes the ACP connection after it drains stdout.
	// Keep the prompt alive through that drain when the bridge is canceled.
	b.currentAgent().Prompt(context.WithoutCancel(b.ctx), text, func() { close(sent) }, func(stopReason string, err error) {
		b.turnDone <- turnResult{stopReason: stopReason, err: err}
	})
}

func (b *Bridge) finishTurn(result turnResult, allowFollowUp bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	stopReason := normalize.StopReason(result.stopReason)
	if result.err != nil && !errors.Is(result.err, acp.ErrClosed) && !errors.Is(result.err, context.Canceled) {
		b.logger.Warn("session/prompt failed", "error_kind", "ACP_PROTOCOL_ERROR", "error", rpcSummary(result.err))
		// The connection already reported a malformed reply.
		var reported *acp.ReportedError
		if !errors.As(result.err, &reported) {
			b.emitError(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR, "session/prompt failed: "+rpcSummary(result.err))
		}
	}
	// A request that is still pending belongs to the ending turn.
	b.cancelPendingLocked()
	b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_TurnEnded{TurnEnded: &sandcrewv1.TurnEnded{StopReason: stopReason}}})
	b.logger.Info("turn ended", "stop_reason", stopReason.String())
	b.turnActive = false
	if !allowFollowUp || b.ctx.Err() != nil || b.currentAgent().InputClosed() {
		return
	}
	if len(b.queue) > 0 {
		next := b.queue[0]
		b.queue = b.queue[1:]
		b.startTurnLocked(next)
		return
	}
	b.setActivityLocked(sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
}

func (b *Bridge) cancelTurn(id string) {
	b.mu.Lock()
	if !b.turnActive {
		b.mu.Unlock()
		b.reject(id, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_NO_ACTIVE_TURN)
		return
	}
	if !b.accept(id) {
		b.mu.Unlock()
		return
	}
	b.queue = nil
	b.canceledTurn = b.turnSeq
	b.cancelPendingLocked()
	sent := b.promptSent
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(b.ctx, callTimeout)
	defer cancel()
	// The prompt of this turn may still wait for its goroutine; the agent
	// must see session/cancel after session/prompt.
	select {
	case <-sent:
	case <-ctx.Done():
		b.logger.Warn("session/prompt was not sent before the cancel", "error", ctx.Err())
		return
	}
	if err := b.currentAgent().Cancel(ctx); err != nil {
		b.logger.Warn("session/cancel failed", "error", err)
	}
}
