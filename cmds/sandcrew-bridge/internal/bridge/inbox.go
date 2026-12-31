// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"errors"
	"os"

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
		id := item.InputID
		if b.prompts.Inflight(id) {
			// An accepted prompt that waits in the queue or for its write.
			// Its file stays until the prompt is consumed.
			continue
		}
		recovered := false
		if b.log.HasInput(id) {
			input, err := b.recoverablePrompt(item)
			switch {
			case errors.Is(err, inbox.ErrNotRegular):
				b.ignoreEntry(id, err)
				continue
			case err != nil:
				b.logger.Warn("inbox read failed; will retry", "input_id", id, "error", err)
				// Keep later files pending to preserve input_id order.
				return
			}
			if input == nil {
				// A repeated write of an input that the log already holds.
				b.logger.Info("deleting a repeated input", "input_id", id)
				b.remove(item)
				continue
			}
			// The log holds the acceptance, but the prompt was neither
			// written to the agent nor dropped: the previous bridge process
			// ended in between. Deliver it without a second acceptance.
			b.logger.Info("delivering an accepted prompt again", "input_id", id)
			recovered = true
			b.applyPrompt(id, input.GetPrompt(), true)
		} else {
			input, err := b.cfg.ReadInput(item)
			switch {
			case err == nil:
				b.apply(input)
			case errors.Is(err, inbox.ErrUnauthenticated):
				b.logger.Warn("ignoring unauthenticated inbox file", "input_id", id)
				b.remove(item)
				continue
			case errors.Is(err, inbox.ErrMalformed):
				b.logger.Warn("malformed input", "input_id", id, "error", err)
				b.reject(id, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)
			case errors.Is(err, inbox.ErrNotRegular):
				b.ignoreEntry(id, err)
				continue
			default:
				b.logger.Warn("inbox read failed; will retry", "input_id", id, "error", err)
				// Keep later files pending to preserve input_id order.
				return
			}
		}
		if b.failed() {
			// The acceptance or rejection may be missing from the log. The
			// file stays, so the next bridge process handles the input; one
			// that the log holds is deleted there without a new effect, or
			// delivered when it is a prompt that was not consumed.
			b.logger.Warn("keeping the inbox file after an event log failure", "input_id", id)
			return
		}
		// Shutdown or transport failure can prevent admission after the read.
		if !b.log.HasInput(id) {
			return
		}
		if b.prompts.Inflight(id) {
			continue
		}
		if recovered && !b.prompts.Consumed(id) {
			// The delivery did not start, for example because the bridge
			// is stopping.
			return
		}
		b.remove(item)
	}
}

// ignoreEntry reports a listed entry that was no longer a regular file when it
// was opened. It gets no event and stays, and the scan goes on, like for the
// entries that the listing already ignores.
func (b *Bridge) ignoreEntry(id string, err error) {
	b.logger.Warn("ignoring inbox entry", "input_id", id, "error", err)
}

// recoverablePrompt returns the prompt of item when the log holds its
// acceptance and the prompt is not consumed. It returns no prompt and no error
// when item is a repeated write of any other input. It returns the read error
// when the file cannot be read.
func (b *Bridge) recoverablePrompt(item inbox.Item) (*sandcrewv1.BridgeInput, error) {
	id := item.InputID
	if !b.log.HasAcceptedInput(id) || b.prompts.Consumed(id) {
		return nil, nil
	}
	input, err := b.cfg.ReadInput(item)
	switch {
	case err == nil:
	case errors.Is(err, inbox.ErrMalformed), errors.Is(err, inbox.ErrUnauthenticated), errors.Is(err, os.ErrNotExist):
		return nil, nil
	default:
		return nil, err
	}
	if input.GetPrompt().GetText() == "" {
		return nil, nil
	}
	return input, nil
}

func (b *Bridge) remove(item inbox.Item) {
	if err := inbox.Remove(item); err != nil {
		b.logger.Warn("inbox file removal failed", "input_id", item.InputID, "error", err)
	}
}

func (b *Bridge) accept(id string) bool {
	return b.acceptWith(&sandcrewv1.InputAccepted{InputId: id}, b.log.Append)
}

func (b *Bridge) acceptWith(accepted *sandcrewv1.InputAccepted, appendEvent func(*sandcrewv1.BridgeEvent) error) bool {
	b.inputMu.Lock()
	defer b.inputMu.Unlock()
	if b.inputAdmissionClosed() {
		return false
	}
	event := &sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_InputAccepted{InputAccepted: accepted}}
	if published, _ := b.publishWith(event, appendEvent); !published {
		return false
	}
	b.logger.Info("input accepted", "input_id", accepted.InputId)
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

// applyPrompt accepts the prompt id and starts its turn, or queues it while a
// turn runs. A recovered prompt was accepted by an earlier bridge process, so
// it gets no second input_accepted. The inbox file of the prompt stays until
// its session/prompt is written or cancel_turn drops it, so a restart between
// the acceptance and the delivery does not lose it.
func (b *Bridge) applyPrompt(id string, input *sandcrewv1.PromptInput, recovered bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if recovered {
		if b.inputAdmissionClosed() {
			return
		}
	} else if !b.accept(id) {
		return
	}
	prompt := queuedPrompt{id: id, text: input.GetText()}
	if !b.turnActive {
		b.prompts.Track(id)
		b.startTurnLocked(prompt)
		return
	}
	if b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_PromptQueued{
		PromptQueued: &sandcrewv1.PromptQueued{InputId: id},
	}}) {
		b.prompts.Track(id)
		b.queue = append(b.queue, prompt)
	}
}

// apply validates one input, writes input_accepted or input_rejected and
// then applies the accepted input. The acceptance is logged before the
// effect. A restarted bridge applies a permission answer, cancel, mode change
// or configuration option at most once, and delivers a prompt that it did not
// consume again (see applyPrompt).
func (b *Bridge) apply(input *sandcrewv1.BridgeInput) {
	id := input.GetInputId()
	malformed := sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED
	// An input without a known case is not a READ_ONLY rejection: it falls to
	// the default case below and is UNSUPPORTED in every permission mode.
	if b.start.GetPermissionMode() == sandcrewv1.PermissionMode_PERMISSION_MODE_READ_ONLY && input.GetInput() != nil && input.GetPrompt() == nil && input.GetCancelTurn() == nil {
		b.reject(id, malformed)
		return
	}
	switch in := input.GetInput().(type) {
	case *sandcrewv1.BridgeInput_Prompt:
		if in.Prompt.GetText() == "" {
			b.reject(id, malformed)
			return
		}
		b.applyPrompt(id, in.Prompt, false)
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
				b.applyPermissionMode(target.PermissionMode, id)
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
