// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"errors"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/inbox"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func (b *Bridge) inputAdmissionClosed() bool {
	return b.failed() || b.currentAgent().InputClosed() || b.ctx.Err() != nil
}

// processInbox applies pending inbox files in input_id order.
func (b *Bridge) processInbox() {
	if b.inputAdmissionClosed() {
		return
	}
	items, err := b.inbox.List()
	if err != nil {
		b.logger.Warn("inbox list failed", "error", err)
		return
	}
	for _, item := range items {
		if b.inputAdmissionClosed() {
			return
		}
		if b.log.HasInput(item.InputID) {
			// A repeated write of an input that the log already holds.
			b.logger.Info("deleting a repeated input", "input_id", item.InputID)
			b.remove(item)
			continue
		}
		input, err := inbox.Read(item)
		switch {
		case err == nil:
			b.apply(input)
		case errors.Is(err, inbox.ErrMalformed):
			b.logger.Warn("malformed input", "input_id", item.InputID, "error", err)
			b.reject(item.InputID, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)
		default:
			b.logger.Warn("inbox read failed; will retry", "input_id", item.InputID, "error", err)
			// Keep later files pending to preserve input_id order.
			return
		}
		if b.failed() {
			// The acceptance or rejection may be missing from the log. The
			// file stays, so the next bridge process handles the input; one
			// that the log holds is deleted there without a new effect.
			b.logger.Warn("keeping the inbox file after an event log failure", "input_id", item.InputID)
			return
		}
		// Shutdown or transport failure can prevent admission after the read.
		if !b.log.HasInput(item.InputID) {
			return
		}
		b.remove(item)
	}
}

func (b *Bridge) remove(item inbox.Item) {
	if err := inbox.Remove(item); err != nil {
		b.logger.Warn("inbox file removal failed", "input_id", item.InputID, "error", err)
	}
}

func (b *Bridge) accept(id string) bool {
	b.inputMu.Lock()
	defer b.inputMu.Unlock()
	if b.inputAdmissionClosed() {
		return false
	}
	if !b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_InputAccepted{InputAccepted: &sandcrewv1.InputAccepted{InputId: id}}}) {
		return false
	}
	b.logger.Info("input accepted", "input_id", id)
	return true
}

func (b *Bridge) reject(id string, reason sandcrewv1.InputRejectionReason) {
	b.inputMu.Lock()
	defer b.inputMu.Unlock()
	if b.inputAdmissionClosed() {
		return
	}
	if b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_InputRejected{InputRejected: &sandcrewv1.InputRejected{InputId: id, Reason: reason}}}) {
		b.logger.Info("input rejected", "input_id", id, "reason", reason.String())
	}
}

// apply validates one input, writes input_accepted or input_rejected and
// then applies the accepted input. The acceptance is logged before the
// effect, so a restarted bridge never applies an input twice.
func (b *Bridge) apply(input *sandcrewv1.BridgeInput) {
	id := input.GetInputId()
	malformed := sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED
	switch in := input.GetInput().(type) {
	case *sandcrewv1.BridgeInput_Prompt:
		if in.Prompt.GetText() == "" {
			b.reject(id, malformed)
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if !b.accept(id) {
			return
		}
		if b.turnActive {
			b.queue = append(b.queue, in.Prompt.GetText())
			return
		}
		b.startTurnLocked(in.Prompt.GetText())
	case *sandcrewv1.BridgeInput_PermissionAnswer:
		answer := in.PermissionAnswer
		if answer.GetPermissionRequestId() == "" || answer.GetOptionId() == "" {
			b.reject(id, malformed)
			return
		}
		b.answerPermission(id, answer)
	case *sandcrewv1.BridgeInput_CancelTurn:
		b.cancelTurn(id)
	case *sandcrewv1.BridgeInput_SetMode:
		switch target := in.SetMode.GetTarget().(type) {
		case *sandcrewv1.SetModeInput_ModeId:
			if target.ModeId == "" {
				b.reject(id, malformed)
				return
			}
			if b.accept(id) {
				b.applyModeID(target.ModeId, false)
			}
		case *sandcrewv1.SetModeInput_PermissionMode:
			if target.PermissionMode != sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE && target.PermissionMode != sandcrewv1.PermissionMode_PERMISSION_MODE_ASK {
				b.reject(id, malformed)
				return
			}
			if b.accept(id) {
				b.applyPermissionMode(target.PermissionMode, true)
			}
		default:
			b.reject(id, malformed)
		}
	case *sandcrewv1.BridgeInput_SetConfigOption:
		option := in.SetConfigOption
		if option.GetConfigOptionId() == "" || option.GetValueId() == "" {
			b.reject(id, malformed)
			return
		}
		if b.accept(id) {
			b.applyConfigOption(option.GetConfigOptionId(), option.GetValueId(), false)
		}
	default:
		// An input case of a later protocol version.
		b.reject(id, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNSUPPORTED)
	}
}
