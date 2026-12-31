// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"errors"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/normalize"
	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

type turnResult struct {
	stopReason string
	err        error
}

// queuedPrompt is an accepted prompt that waits for the active turn.
type queuedPrompt struct {
	id              string
	text            string
	clientMessageID string
}

// startTurnLocked starts the turn of the accepted prompt. The inbox file
// of the prompt stays until the session/prompt is written.
func (b *Bridge) startTurnLocked(prompt queuedPrompt) {
	b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_UserMessageChunk{UserMessageChunk: &sandcrewv1.ContentChunk{
		Content:               &sandcrewv1.ContentBlock{Block: &sandcrewv1.ContentBlock_Text{Text: prompt.text}},
		PromptClientMessageId: &prompt.clientMessageID,
	}}})
	b.turnActive = true
	b.activePromptID = prompt.id
	b.turnSeq++
	sent := make(chan struct{})
	b.promptSent = sent
	b.setActivityLocked(sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	// Stopping the agent closes the ACP connection after it drains stdout.
	// Keep the prompt alive through that drain when the bridge is canceled.
	a := b.currentAgent()
	a.Prompt(context.WithoutCancel(b.ctx), prompt.text, func(written bool) {
		close(sent)
		b.promptWritten(prompt.id, written)
	}, func(stopReason string, err error) {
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
	b.activePromptID = ""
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
	// Record the active and queued prompts in one synced append before
	// acceptance. If the active prompt's write is still unconfirmed at
	// shutdown, the accepted cancel still prevents it from running after
	// restart. Recovery applies the record only if the event log holds the
	// acceptance.
	droppedIDs := make([]string, 0, 1+len(b.queue))
	droppedIDs = append(droppedIDs, b.activePromptID)
	for _, prompt := range b.queue {
		droppedIDs = append(droppedIDs, prompt.id)
	}
	if !b.prompts.RecordDrop(id, droppedIDs) {
		b.mu.Unlock()
		b.reject(id, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNSPECIFIED)
		return
	}
	// The receipt metadata is optional. Limit it to 32,768 UUIDs (under
	// 1.25 MiB of JSON) so a large queue still fits the 4 MiB event line.
	const maxReportedPromptIDs = 32768
	accepted := &sandcrewv1.InputAccepted{InputId: id}
	for _, prompt := range b.queue {
		if prompt.clientMessageID == "" {
			continue
		}
		if len(accepted.DroppedPromptClientMessageIds) == maxReportedPromptIDs {
			b.logger.Warn("cancel receipt metadata reached the event limit", "input_id", id, "reported_prompts", maxReportedPromptIDs)
			break
		}
		accepted.DroppedPromptClientMessageIds = append(accepted.DroppedPromptClientMessageIds, prompt.clientMessageID)
	}
	// Recovery needs both the drop record and the acceptance. Sync the
	// acceptance before stdout can acknowledge the cancel.
	if !b.acceptWith(accepted, b.log.AppendSynced) {
		b.mu.Unlock()
		return
	}
	dropped := b.queue
	b.queue = nil
	turn := b.turnSeq
	b.canceledTurn = turn
	b.cancelPendingLocked()
	sent := b.promptSent
	b.mu.Unlock()
	// The cancel is accepted, so the dropped prompts must not return after a
	// restart of the bridge. The drop record already guarantees that; this
	// loop consumes the prompts and deletes their files.
	for _, prompt := range dropped {
		b.logger.Info("queued prompt dropped by cancel_turn", "input_id", prompt.id)
		b.finishPrompt(prompt.id)
	}
	a := b.currentAgent()
	timer := time.NewTimer(b.cfg.PromptSentTimeout)
	defer timer.Stop()
	// The prompt of this turn may still wait for its goroutine; the agent
	// must see session/cancel after session/prompt.
	select {
	case <-sent:
		b.deliverCancel(a, turn)
	case <-b.ctx.Done():
		b.logger.Warn("session/prompt was not sent before the bridge stopped; session/cancel is dropped", "turn", turn)
	case <-timer.C:
		// The write can still finish on the open transport. The bridge
		// accepted the cancel, so a later write must not leave the turn
		// running: hand the cancel to a goroutine and free the inbox scan.
		b.logger.Warn("session/prompt was not sent within the wait for the cancel; session/cancel follows the prompt", "turn", turn, "wait", b.cfg.PromptSentTimeout.String())
		go b.cancelAfterPrompt(a, turn, sent)
	}
}

// cancelAfterPrompt sends the session/cancel of an accepted cancel_turn once
// the session/prompt of turn was written, however long the write takes. It
// ends without a cancel when the bridge stops or the adapter ends first. A
// write that fails because the transport closed also closes sent. Then the
// turn is gone or the cancel fails with ErrClosed, which is logged, so a
// closed transport cancels nothing.
func (b *Bridge) cancelAfterPrompt(a agent.Agent, turn uint64, sent <-chan struct{}) {
	select {
	case <-sent:
		b.deliverCancel(a, turn)
	case <-b.ctx.Done():
		b.logger.Warn("session/prompt was not sent before the bridge stopped; session/cancel is dropped", "turn", turn)
	case <-a.Done():
		b.logger.Warn("the agent ended before session/prompt was sent; session/cancel is dropped", "turn", turn)
	}
}

// deliverCancel sends session/cancel for turn after its session/prompt was
// written. It sends nothing when turn already ended: a cancel for it must not
// reach a later turn, for example one that started from a prompt that was
// queued after the cancel.
//
// The turn check and the hand-off of session/cancel to the connection writer
// run under b.mu. finishTurn and startTurnLocked need b.mu too, so no later
// turn can admit its session/prompt between the check and the cancel: the
// connection writes messages in the order that it admits them, and the cancel
// is admitted first. The cancel carries only the session ID, so one that
// follows the prompt of a later turn would cancel that turn. The call is
// bounded by callTimeout; the prompt of this turn was written already, so the
// writer is not held up by it.
func (b *Bridge) deliverCancel(a agent.Agent, turn uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !(b.turnActive && b.turnSeq == turn) {
		b.logger.Info("the turn ended before its session/cancel; no cancel is sent", "turn", turn)
		return
	}
	ctx, cancel := context.WithTimeout(b.ctx, callTimeout)
	defer cancel()
	if err := a.Cancel(ctx); err != nil {
		b.logger.Warn("session/cancel failed", "error", err, "turn", turn)
	}
}

// promptWritten runs after the session/prompt of the prompt id was written to
// the agent, or could not be. written is the outcome of that write, not the
// liveness of the agent now: an agent that exits after it received the prompt
// still consumed it. A prompt that the agent received is consumed: a restart
// of the bridge never delivers it again, also when its turn did not finish,
// because the new agent session cannot continue the old turn. When the write
// failed, or the closure of the connection hides whether it finished, the
// prompt stays in the inbox. Recovery delivers it unless an accepted cancel
// covers it.
func (b *Bridge) promptWritten(id string, written bool) {
	if !written {
		b.logger.Warn("session/prompt may not have been written; the prompt stays in the inbox", "input_id", id)
		return
	}
	b.finishPrompt(id)
}

// finishPrompt records that the accepted prompt id needs no delivery and
// deletes its inbox file.
func (b *Bridge) finishPrompt(id string) {
	b.prompts.Consume(id)
	b.remove(b.inbox.Item(id))
}
