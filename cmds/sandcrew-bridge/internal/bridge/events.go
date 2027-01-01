// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"encoding/json"
	"errors"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/normalize"
	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// emit appends event to the log and stdout. It returns false and stops the
// bridge when the log failed. It returns true when the event was dropped and
// replaced by a protocol error; use publish to tell the two cases apart.
func (b *Bridge) emit(event *sandcrewv1.BridgeEvent) bool {
	_, ok := b.publish(event)
	return ok
}

// publish appends event like emit. published reports that the log and stdout
// hold the event itself (possibly in its bounded form). It is false when the
// event was dropped: a consumer never sees the event, so the caller must not
// wait for a reaction to it, such as the answer to a permission request. ok
// is false when the log failed and the bridge stops.
func (b *Bridge) publish(event *sandcrewv1.BridgeEvent) (published, ok bool) {
	return b.publishWith(event, b.log.Append)
}

func (b *Bridge) publishWith(event *sandcrewv1.BridgeEvent, appendEvent func(*sandcrewv1.BridgeEvent) error) (published, ok bool) {
	originalLineBytes, err := b.appendBounded(event, appendEvent)
	if errors.Is(err, eventlog.ErrEncode) {
		// Only this event is lost; the log is intact. Record one protocol
		// error with a fixed message (the event content is agent data and is
		// never logged) and keep the session alive.
		b.logger.Warn("event could not be encoded; dropping it", "event_kind", eventKind(event))
		err = b.log.Append(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_BridgeError{BridgeError: &sandcrewv1.BridgeError{
			Kind:    sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR,
			Message: "agent event could not be encoded",
		}}})
		if err == nil {
			return false, true
		}
	}
	if errors.Is(err, eventlog.ErrLineTooLong) {
		// Not even the smallest cap made the event fit, for example an
		// event with a huge number of small fields. Only this event is
		// lost; the log is intact. Record one protocol error with a fixed
		// message and keep the session alive.
		b.logger.Warn("event line is over the line limit and cannot be bounded; dropping it",
			"error_kind", "EVENT_LINE_TOO_LONG", "event_kind", eventKind(event),
			"original_line_bytes", originalLineBytes,
			"line_limit_bytes", eventlog.MaxLineBytes)
		err = b.log.Append(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_BridgeError{BridgeError: &sandcrewv1.BridgeError{
			Kind:    sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR,
			Message: "agent event exceeded the event line limit",
		}}})
		if err == nil {
			return false, true
		}
	}
	if err != nil {
		b.failOnce.Do(func() {
			b.logger.Error("event log failed; stopping", "error", err)
			// The fatal close and the agent snapshot share one lock with the
			// publication in startAgent, so exactly one of them stops the
			// adapter.
			b.agentMu.Lock()
			close(b.fatal)
			a := b.agent
			b.agentMu.Unlock()
			if a != nil {
				b.stopAdapter(a)
			}
		})
		return false, false
	}
	b.logger.Debug("event", "event_kind", eventKind(event), "sequence", event.GetSequence())
	return true, true
}

// appendBounded appends event. When its encoded line is longer than
// eventlog.MaxLineBytes, it appends a bounded copy of the event instead, so
// the line limit of the collector holds for the log and for stdout: the
// event has no durable sequence before the bounded copy is appended, and the
// sequence stays contiguous. It tries each size cap of eventlog.BoundCaps,
// from the largest to the smallest. When no cap is enough, it returns
// eventlog.ErrLineTooLong and the caller records a fixed protocol error.
// The log holds only the bounded copy: the omitted content is dropped, and
// never written to the log, to stdout or to bridge.log.
//
// originalLineBytes is the encoded line length (with the final newline) of the
// event before any bounding, and is set only when that line was over the
// limit. The caller needs it for the warning of a dropped event, because the
// error of the last append attempt carries the size of a bounded copy.
func (b *Bridge) appendBounded(event *sandcrewv1.BridgeEvent, appendEvent func(*sandcrewv1.BridgeEvent) error) (originalLineBytes int, err error) {
	err = appendEvent(event)
	if !errors.Is(err, eventlog.ErrLineTooLong) {
		return 0, err
	}
	var tooLong *eventlog.LineTooLongError
	if errors.As(err, &tooLong) {
		originalLineBytes = tooLong.Bytes
	}
	for _, maxBytes := range eventlog.BoundCaps {
		bounded, changed := eventlog.BoundedClone(event, maxBytes)
		if !changed {
			// No string is over this cap; a smaller cap can still change one.
			continue
		}
		boundedEvent := bounded.(*sandcrewv1.BridgeEvent)
		err = appendEvent(boundedEvent)
		if errors.Is(err, eventlog.ErrLineTooLong) {
			continue
		}
		if err == nil {
			b.logger.Warn("event line is over the line limit; appended a bounded event",
				"error_kind", "EVENT_LINE_BOUNDED",
				"event_kind", eventKind(event),
				"sequence", boundedEvent.GetSequence(),
				"original_line_bytes", originalLineBytes,
				"max_string_bytes", maxBytes,
				"line_limit_bytes", eventlog.MaxLineBytes)
			proto.Reset(event)
			proto.Merge(event, boundedEvent)
		}
		return originalLineBytes, err
	}
	return originalLineBytes, err
}

func (b *Bridge) failed() bool {
	select {
	case <-b.fatal:
		return true
	default:
		return false
	}
}

func (b *Bridge) emitError(kind sandcrewv1.BridgeErrorKind, message string) bool {
	return b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_BridgeError{BridgeError: &sandcrewv1.BridgeError{Kind: kind, Message: message}}})
}

func (b *Bridge) setActivityLocked(activity sandcrewv1.AgentActivity) {
	if b.activity == activity {
		return
	}
	b.activity = activity
	b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_SessionState{SessionState: &sandcrewv1.AgentSessionState{State: activity}}})
}

func (b *Bridge) emitModeChangedLocked(permissionInputID string) {
	b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_ModeChanged{ModeChanged: &sandcrewv1.ModeChanged{
		CurrentModeId:     b.currentModeID,
		AvailableModes:    normalize.Modes(b.availableModes),
		PermissionMode:    b.permissionMode,
		PermissionInputId: permissionInputID,
	}}})
}

func (b *Bridge) emitConfigOptionsLocked() {
	options := make([]*sandcrewv1.ConfigOption, 0, len(b.configOptions))
	for _, option := range b.configOptions {
		options = append(options, option.Option)
	}
	b.emit(&sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_ConfigOptions{ConfigOptions: &sandcrewv1.ConfigOptions{Options: options}}})
}

// SessionUpdate implements agent.Handler.
func (b *Bridge) SessionUpdate(raw json.RawMessage, sequence acp.Sequence) {
	update, err := normalize.SessionUpdate(raw)
	if err != nil {
		b.ProtocolError(err)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case update.Event != nil:
		b.emit(update.Event)
	case update.CurrentModeID != nil:
		if b.modeConfigPending > 0 {
			previousModeID := b.currentModeID
			b.modeObservations = append(b.modeObservations, modeObservation{sequence: sequence, modeID: *update.CurrentModeID, dedicated: true})
			b.replayPendingModeObservationsLocked()
			if b.currentModeID != previousModeID {
				b.emitModeChangedLocked("")
			}
			break
		}
		b.currentModeID = *update.CurrentModeID
		b.modeUpdateSequence = sequence
		b.modeFromConfig = false
		// Before startup completes, the advertised modes and the permission
		// mode are not set, and agent_ready is not written yet. The startup
		// sequence publishes the newer mode, like replaceConfigOptionsLocked
		// defers its snapshot.
		if b.configReady {
			b.emitModeChangedLocked("")
		}
	case update.ConfigOptions != nil:
		b.replaceConfigOptionsLocked(update.ConfigOptions, sequence, "", true)
	}
	b.guardAskModeLocked()
	// Cancellation of the first violation ends the run context, so updates
	// that the adapter sends before it stops write no further error.
	if b.readOnlyReady && b.currentModeID != b.spec.ReadOnlyModeID && b.ctx.Err() == nil {
		// Cancellation closes admission and prevents queued prompts from
		// starting before the loop stops the adapter.
		b.cancel()
		b.logger.Error("agent left read-only mode; stopping the session")
		b.emitError(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR, "the agent left read-only mode")
	}
}

// ProtocolError implements agent.Handler.
func (b *Bridge) ProtocolError(err error) {
	b.inputMu.Lock()
	defer b.inputMu.Unlock()
	b.logger.Warn("ACP protocol error", "error_kind", "ACP_PROTOCOL_ERROR", "error", err)
	b.emitError(sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR, err.Error())
}

func eventKind(event *sandcrewv1.BridgeEvent) string {
	message := event.ProtoReflect()
	field := message.WhichOneof(message.Descriptor().Oneofs().ByName("event"))
	if field == nil {
		return "unknown"
	}
	return string(field.Name())
}
