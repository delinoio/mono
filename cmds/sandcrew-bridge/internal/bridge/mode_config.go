// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/normalize"
	byoa "github.com/delinoio/mono/go/byoa/acp"
	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// modeOffered reports whether the agent offers mode id, as a session mode
// or as a value of a configuration option of category MODE.
func (b *Bridge) modeOfferedLocked(id string) bool {
	if slices.ContainsFunc(b.availableModes, func(m acp.Mode) bool { return m.ID == id }) {
		return true
	}
	if option, ok := modeConfigOption(b.configOptions); ok {
		return slices.ContainsFunc(option.Option.GetValues(), func(v *sandcrewv1.ConfigOptionValue) bool { return v.GetValueId() == id })
	}
	return false
}

func modeConfigOption(options []normalize.ConfigOption) (normalize.ConfigOption, bool) {
	for _, option := range options {
		if option.Option.GetCategory() == sandcrewv1.ConfigOptionCategory_CONFIG_OPTION_CATEGORY_MODE {
			return option, true
		}
	}
	return normalize.ConfigOption{}, false
}

// setAgentMode switches the agent mode with session/set_mode, or with the
// configuration option of category MODE when the agent has no session
// modes or advertises id only as a value of that option. A dedicated mode id
// always uses session/set_mode. An id that neither list advertises goes to
// the dedicated path when the agent has session modes, so the agent rejects
// it there. Without emitMode, the caller publishes mode and permission together.
func (b *Bridge) setAgentMode(id string, emitMode bool) error {
	b.mu.Lock()
	modeOption, hasModeOption := modeConfigOption(b.configOptions)
	dedicated := slices.ContainsFunc(b.availableModes, func(m acp.Mode) bool { return m.ID == id })
	configOnly := hasModeOption && !dedicated && slices.ContainsFunc(modeOption.Option.GetValues(), func(v *sandcrewv1.ConfigOptionValue) bool { return v.GetValueId() == id })
	useModes := len(b.availableModes) > 0 && !configOnly
	lastModeUpdate := b.modeUpdateSequence
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(b.ctx, callTimeout)
	defer cancel()
	switch {
	case useModes:
		if err := b.currentAgent().SetMode(ctx, id); err != nil {
			return err
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		// An update during the request can report a different effective mode.
		if b.modeUpdateSequence == lastModeUpdate {
			b.currentModeID = id
			if emitMode {
				b.emitModeChangedLocked("")
			}
		}
		return nil
	case hasModeOption:
		return b.setConfigOption(ctx, modeOption.Option.GetConfigOptionId(), configValue(modeOption, id), emitMode)
	default:
		return errors.New("the agent offers no modes")
	}
}

// applyModeID switches the agent mode. See optionOutcome for the result;
// atStart is true for the start configuration.
func (b *Bridge) applyModeID(id string, atStart bool) optionOutcome {
	b.mu.Lock()
	allowed := b.modeAllowedLocked(id)
	b.mu.Unlock()
	if !allowed {
		return b.optionChangeError(errModeConflictsWithAsk, errModeConflictsWithAsk.Error(), atStart)
	}
	if err := b.setAgentMode(id, true); err != nil {
		return b.optionChangeError(err, fmt.Sprintf("the agent rejected mode %q: %s", id, rpcSummary(err)), atStart)
	}
	return optionContinue
}

var errModeConflictsWithAsk = errors.New("the agent mode conflicts with ASK permission mode")

func (b *Bridge) modeAllowedLocked(id string) bool {
	return b.permissionMode != sandcrewv1.PermissionMode_PERMISSION_MODE_ASK || sandcrewv1.BridgeModeAllowsAsk(b.spec.Vendor, id)
}

func (b *Bridge) effectiveModeAllowsAskLocked() bool {
	return b.currentModeID == "" || sandcrewv1.BridgeModeAllowsAsk(b.spec.Vendor, b.currentModeID)
}

func (b *Bridge) guardAskModeLocked() {
	if b.approvalReady && !b.permissionSwitch && b.permissionMode == sandcrewv1.PermissionMode_PERMISSION_MODE_ASK && !b.effectiveModeAllowsAskLocked() && b.ctx.Err() == nil {
		b.cancel()
		b.logger.Error("agent left an ASK-compatible mode; stopping the session")
		b.emitError(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR, errModeConflictsWithAsk.Error())
	}
}

// requireReadOnly accepts no fallback. A mode notification can supersede
// a successful set_mode response, so check the effective mode under the same
// lock that enables the guard for subsequent adapter notifications.
func (b *Bridge) requireReadOnly() error {
	target := b.spec.ReadOnlyModeID
	b.mu.Lock()
	offered := target != "" && b.modeOfferedLocked(target)
	switchMode := b.currentModeID != target
	b.mu.Unlock()
	if !offered {
		return errors.New("the agent does not offer a read-only mode")
	}
	if switchMode {
		if err := b.setAgentMode(target, false); err != nil {
			return fmt.Errorf("the agent rejected the read-only mode: %s", rpcSummary(err))
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.currentModeID != target {
		return errors.New("the agent did not enter the read-only mode")
	}
	b.readOnlyReady = true
	b.emitModeChangedLocked("")
	return nil
}

// applyPermissionMode switches between AUTO_APPROVE and ASK: it switches
// the agent to the vendor's auto-approve or asking mode when the agent
// offers it, and in AUTO_APPROVE it answers the pending requests.
//
// The stricter mode applies first: a switch to ASK holds for permission
// requests while the agent has not answered it, and a switch to AUTO_APPROVE
// only after. A rejected switch ends the hold; the requests that waited
// meanwhile still wait for the user.
//
// A rejected live switch preserves the previous permission mode. Startup
// checks whether the resulting agent mode can satisfy the requested policy.
//
// It reports a stop or a lost adapter, before it changes or publishes the
// permission mode, when the vendor mode call ended that way (see
// optionOutcome). inputID is empty for the start configuration.
func (b *Bridge) applyPermissionMode(mode sandcrewv1.PermissionMode, inputID string) optionOutcome {
	atStart := inputID == ""
	target := b.spec.AskModeID
	if mode == sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE {
		target = b.spec.AutoApproveModeID
	}
	b.mu.Lock()
	b.permissionSwitch = true
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.permissionSwitch = false
		b.askPending = false
		b.guardAskModeLocked()
	}()
	offered := target != "" && b.modeOfferedLocked(target)
	switchMode := offered && b.currentModeID != target
	if switchMode && atStart {
		// Publish the advertised mode, from a dedicated session mode or from
		// the configuration option projection, before the startup switch.
		b.emitModeChangedLocked("")
	}
	if switchMode && mode == sandcrewv1.PermissionMode_PERMISSION_MODE_ASK {
		b.askPending = true
	}
	b.mu.Unlock()
	if target != "" && !offered {
		b.logger.Info("the agent does not offer the vendor mode; the bridge answers permission requests", "mode_id", target, "permission_mode", mode.String())
	}
	if switchMode {
		if err := b.setAgentMode(target, false); err != nil {
			if outcome := b.optionChangeError(err, fmt.Sprintf("the agent rejected mode %q: %s", target, rpcSummary(err)), atStart); outcome != optionContinue {
				return outcome
			}
			if !atStart {
				return optionContinue
			}
		}
	}
	b.mu.Lock()
	if mode == sandcrewv1.PermissionMode_PERMISSION_MODE_ASK && !b.effectiveModeAllowsAskLocked() {
		b.mu.Unlock()
		return b.optionChangeError(errModeConflictsWithAsk, errModeConflictsWithAsk.Error(), atStart)
	}
	defer b.mu.Unlock()
	b.permissionMode = mode
	if mode == sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE {
		ids := make([]string, 0, len(b.pending))
		for requestID := range b.pending {
			ids = append(ids, requestID)
		}
		slices.Sort(ids)
		for _, requestID := range ids {
			if optionID, ok := byoa.Approval(b.pending[requestID].options); ok {
				b.resolveLocked(requestID, acp.PermissionOutcome{Outcome: acp.OutcomeSelected, OptionID: optionID}, true)
			}
		}
	}
	b.emitModeChangedLocked(inputID)
	return optionContinue
}

// applyConfigOption sets a configuration option. See optionOutcome for the
// result; atStart is true for the start configuration.
func (b *Bridge) applyConfigOption(configID, valueID string, atStart bool) optionOutcome {
	b.mu.Lock()
	var value any = valueID
	allowed := true
	for _, option := range b.configOptions {
		if option.Option.GetConfigOptionId() == configID {
			value = configValue(option, valueID)
			if option.Option.GetCategory() == sandcrewv1.ConfigOptionCategory_CONFIG_OPTION_CATEGORY_MODE {
				allowed = b.modeAllowedLocked(valueID)
			}
		}
	}
	b.mu.Unlock()
	if !allowed {
		return b.optionChangeError(errModeConflictsWithAsk, errModeConflictsWithAsk.Error(), atStart)
	}
	ctx, cancel := context.WithTimeout(b.ctx, callTimeout)
	defer cancel()
	if err := b.setConfigOption(ctx, configID, value, true); err != nil {
		return b.optionChangeError(err, fmt.Sprintf("the agent rejected value %q of option %q: %s", valueID, configID, rpcSummary(err)), atStart)
	}
	return optionContinue
}

// configValue returns the ACP value of a configuration choice: a JSON boolean
// for the choices of a boolean option, otherwise the value ID.
func configValue(option normalize.ConfigOption, valueID string) any {
	if option.Boolean {
		switch valueID {
		case normalize.BooleanTrue:
			return true
		case normalize.BooleanFalse:
			return false
		}
	}
	return valueID
}

func (b *Bridge) setConfigOption(ctx context.Context, configID string, value any, emitMode bool) error {
	b.mu.Lock()
	if b.modeConfigPending == 0 {
		option, hasOption := modeConfigOption(b.configOptions)
		baseline := modeReplayState{
			sequence: b.configSequence, modeID: b.currentModeID,
			modeSequence: b.modeUpdateSequence, modeFromConfig: b.modeFromConfig,
			hasOption: hasOption,
		}
		if hasOption {
			baseline.optionID = option.Option.GetConfigOptionId()
			baseline.optionValueID = option.Option.GetCurrentValueId()
		}
		b.modeReplayBaseline = baseline
		b.modeObservations = nil
	}
	b.modeConfigPending++
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.modeConfigPending--
		if b.modeConfigPending == 0 {
			b.modeObservations = nil
			b.modeReplayBaseline = modeReplayState{}
		}
	}()

	raws, sequence, err := b.currentAgent().SetConfigOption(ctx, configID, value)
	if err != nil {
		return err
	}
	options, err := normalize.ConfigOptions(raws)
	if err != nil {
		return acp.ErrMalformedConfigOptionsReply
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.replaceConfigOptionsLocked(options, sequence, configID, emitMode)
	b.guardAskModeLocked()
	return nil
}

// replaceConfigOptionsLocked accepts snapshots in wire order. A notification
// can reach the bridge while a caller is still waiting to apply an earlier reply.
// changedOptionID is the option named in the request, or empty for a snapshot
// from a notification or session/new.
func (b *Bridge) replaceConfigOptionsLocked(options []normalize.ConfigOption, sequence acp.Sequence, changedOptionID string, emitMode bool) {
	if b.modeConfigPending > 0 {
		option, ok := modeConfigOption(options)
		optionID := ""
		modeID := ""
		if ok {
			optionID = option.Option.GetConfigOptionId()
			modeID = option.Option.GetCurrentValueId()
		}
		// Retain every snapshot, including removal and replies for other
		// options. Replay compares each MODE value with the prior wire snapshot.
		if sequence > b.modeReplayBaseline.sequence {
			b.modeObservations = append(b.modeObservations, modeObservation{
				sequence: sequence, modeID: modeID, optionID: optionID,
				optionValueID: modeID, changedOptionID: changedOptionID, hasOption: ok,
			})
		}
	}
	if sequence <= b.configSequence {
		// A reply may carry MODE even when it names another option. Replay it
		// with all later snapshots and dedicated updates from the common baseline.
		if b.configReady && b.modeConfigPending > 0 {
			previousModeID := b.currentModeID
			b.replayPendingModeObservationsLocked()
			if b.currentModeID != previousModeID && emitMode {
				b.emitModeChangedLocked("")
			}
		}
		return
	}
	previousOptions := b.configOptions
	b.configSequence = sequence
	b.configOptions = options
	if option, ok := modeConfigOption(options); ok && sequence > b.modeConfigSequence {
		// Keep the last observed MODE value after an option-removal snapshot.
		// A delayed reply still needs this wire-ordered evidence to decide
		// whether an intervening reversal superseded it.
		b.modeConfigSequence = sequence
		b.modeConfigOptionID = option.Option.GetConfigOptionId()
		b.modeConfigValueID = option.Option.GetCurrentValueId()
	}
	if !b.configReady {
		return
	}

	previousModeID := b.currentModeID
	if b.modeConfigPending > 0 {
		b.replayPendingModeObservationsLocked()
	} else if len(b.availableModes) == 0 {
		b.projectConfigOnlyModeLocked()
	} else if sequence > b.modeUpdateSequence {
		previous, hadMode := modeConfigOption(previousOptions)
		option, hasMode := modeConfigOption(options)
		// A snapshot can repeat a MODE value that a dedicated mode switch
		// superseded. Only a changed value or a reply to changing MODE
		// itself confirms the adapter's effective mode.
		if hasMode && (option.Option.GetConfigOptionId() == changedOptionID ||
			!hadMode || option.Option.GetCurrentValueId() != previous.Option.GetCurrentValueId()) {
			b.currentModeID = option.Option.GetCurrentValueId()
			b.modeUpdateSequence = sequence
		}
	}
	b.emitConfigOptionsLocked()
	if b.currentModeID != previousModeID && emitMode {
		b.emitModeChangedLocked("")
	}
}

func (b *Bridge) replayPendingModeObservationsLocked() {
	baseline := b.modeReplayBaseline
	modeID := baseline.modeID
	modeSequence := baseline.modeSequence
	modeFromConfig := baseline.modeFromConfig
	previousOptionID := baseline.optionID
	previousOptionValueID := baseline.optionValueID
	hadOption := baseline.hasOption

	sort.SliceStable(b.modeObservations, func(i, j int) bool {
		return b.modeObservations[i].sequence < b.modeObservations[j].sequence
	})
	for _, observation := range b.modeObservations {
		if observation.dedicated {
			modeID = observation.modeID
			modeSequence = observation.sequence
			modeFromConfig = false
			continue
		}

		changed := observation.hasOption && (observation.changedOptionID == observation.optionID ||
			!hadOption || observation.optionID != previousOptionID || observation.optionValueID != previousOptionValueID)
		if len(b.availableModes) == 0 {
			if observation.hasOption {
				modeID = observation.optionValueID
				modeFromConfig = true
			} else if modeFromConfig {
				modeID = ""
				modeFromConfig = false
			}
			modeSequence = observation.sequence
		} else if changed && observation.sequence > modeSequence {
			modeID = observation.optionValueID
			modeSequence = observation.sequence
			modeFromConfig = false
		}

		hadOption = observation.hasOption
		previousOptionID = observation.optionID
		previousOptionValueID = observation.optionValueID
	}

	b.currentModeID = modeID
	b.modeUpdateSequence = modeSequence
	b.modeFromConfig = modeFromConfig
}

// projectConfigOnlyModeLocked uses the MODE option for an agent without
// dedicated session modes. Removing the option clears the mode it supplied.
func (b *Bridge) projectConfigOnlyModeLocked() {
	if option, ok := modeConfigOption(b.configOptions); ok {
		b.currentModeID = option.Option.GetCurrentValueId()
		b.modeFromConfig = true
	} else if b.modeFromConfig {
		b.currentModeID = ""
		b.modeFromConfig = false
	}
}

// optionOutcome is the result of an option change call.
type optionOutcome int

const (
	// optionContinue: the agent applied the change, or rejected it and the
	// rejection was reported; the caller goes on.
	optionContinue optionOutcome = iota
	// optionStopped: a bridge stop canceled the call. It is no rejection by
	// the agent, and no event is written.
	optionStopped
	// optionAdapterLost: the adapter connection closed during a start
	// configuration call. The adapter did not reject the change, so no
	// OPTION_REJECTED is written; the caller fails the start.
	optionAdapterLost
)

// optionChangeError reports a failed option change. A call that the bridge
// stop canceled is the bridge's own cancellation, not a rejection by the
// agent: it writes no event and reports optionStopped. A closed adapter
// connection during the start configuration (atStart) writes no event and
// reports optionAdapterLost, because no IDLE can follow an adapter that ended.
// A deadline error of the call (callTimeout), every other adapter error and a
// closed connection after the start stay reported as OPTION_REJECTED.
func (b *Bridge) optionChangeError(err error, rejection string, atStart bool) optionOutcome {
	if b.canceledByStop(err) {
		b.logger.Info("option change canceled by the stop", "error", err)
		return optionStopped
	}
	if atStart && errors.Is(err, acp.ErrClosed) {
		b.logger.Error("the agent ended during the start configuration", "error", err)
		return optionAdapterLost
	}
	if errors.Is(err, acp.ErrMalformedConfigOptionsReply) {
		b.ProtocolError(err)
		return optionContinue
	}
	b.logger.Warn("option rejected", "error_kind", "OPTION_REJECTED", "error", rejection)
	b.emitError(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED, rejection)
	return optionContinue
}
