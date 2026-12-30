// SPDX-License-Identifier: FSL-1.1-ALv2

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/uuidv7"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/transcripts"
)

// supportedMajors are the bridge protocol major versions of this server.
var supportedMajors = []uint32{1}

var errLong = errors.New("the stored event is over the line limit")

// transcriptEvent copies the envelope explicitly, because the time fields of
// the two messages have different numbers.
func transcriptEvent(ev *pb.BridgeEvent) *pb.TranscriptEvent {
	t := &pb.TranscriptEvent{Sequence: ev.Sequence, Time: ev.Time}
	switch v := ev.Event.(type) {
	case *pb.BridgeEvent_Hello:
		t.Event = &pb.TranscriptEvent_Hello{Hello: v.Hello}
	case *pb.BridgeEvent_InputAccepted:
		t.Event = &pb.TranscriptEvent_InputAccepted{InputAccepted: v.InputAccepted}
	case *pb.BridgeEvent_InputRejected:
		t.Event = &pb.TranscriptEvent_InputRejected{InputRejected: v.InputRejected}
	case *pb.BridgeEvent_UserMessageChunk:
		t.Event = &pb.TranscriptEvent_UserMessageChunk{UserMessageChunk: v.UserMessageChunk}
	case *pb.BridgeEvent_AgentMessageChunk:
		t.Event = &pb.TranscriptEvent_AgentMessageChunk{AgentMessageChunk: v.AgentMessageChunk}
	case *pb.BridgeEvent_AgentThoughtChunk:
		t.Event = &pb.TranscriptEvent_AgentThoughtChunk{AgentThoughtChunk: v.AgentThoughtChunk}
	case *pb.BridgeEvent_ToolCall:
		t.Event = &pb.TranscriptEvent_ToolCall{ToolCall: v.ToolCall}
	case *pb.BridgeEvent_ToolCallUpdate:
		t.Event = &pb.TranscriptEvent_ToolCallUpdate{ToolCallUpdate: v.ToolCallUpdate}
	case *pb.BridgeEvent_Plan:
		t.Event = &pb.TranscriptEvent_Plan{Plan: v.Plan}
	case *pb.BridgeEvent_PermissionRequest:
		t.Event = &pb.TranscriptEvent_PermissionRequest{PermissionRequest: v.PermissionRequest}
	case *pb.BridgeEvent_PermissionResponse:
		t.Event = &pb.TranscriptEvent_PermissionResponse{PermissionResponse: v.PermissionResponse}
	case *pb.BridgeEvent_TurnEnded:
		t.Event = &pb.TranscriptEvent_TurnEnded{TurnEnded: v.TurnEnded}
	case *pb.BridgeEvent_ModeChanged:
		t.Event = &pb.TranscriptEvent_ModeChanged{ModeChanged: v.ModeChanged}
	case *pb.BridgeEvent_ConfigOptions:
		t.Event = &pb.TranscriptEvent_ConfigOptions{ConfigOptions: v.ConfigOptions}
	case *pb.BridgeEvent_SessionState:
		t.Event = &pb.TranscriptEvent_SessionState{SessionState: v.SessionState}
	case *pb.BridgeEvent_BridgeError:
		t.Event = &pb.TranscriptEvent_BridgeError{BridgeError: v.BridgeError}
	case *pb.BridgeEvent_AgentExited:
		t.Event = &pb.TranscriptEvent_AgentExited{AgentExited: v.AgentExited}
	case *pb.BridgeEvent_UnknownUpdate:
		t.Event = &pb.TranscriptEvent_UnknownUpdate{UnknownUpdate: v.UnknownUpdate}
	case *pb.BridgeEvent_AgentReady:
		t.Event = &pb.TranscriptEvent_AgentReady{AgentReady: v.AgentReady}
	default:
		t.Event = &pb.TranscriptEvent_UnknownUpdate{UnknownUpdate: &pb.UnknownUpdate{SessionUpdate: transcripts.UnsupportedEvent}}
	}
	return t
}

func encode(ev *pb.BridgeEvent) ([]byte, error) {
	raw, err := protojson.Marshal(transcriptEvent(ev))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.Grow(len(raw))
	if err := json.Compact(&out, raw); err != nil {
		return nil, err
	}
	// Only a line that spells its values shorter than the canonical encoding
	// grows here. The bridge writes the canonical encoding.
	if out.Len() > MaxLine {
		return nil, errLong
	}
	return out.Bytes(), nil
}

// identifier keeps guest text out of the log and the database that does not
// look like a version.
func identifier(s string) *string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 100 {
		s = string(r[:100])
	}
	return &s
}

// The guest is untrusted, so what a session row keeps of an event is bounded.
const (
	maxPermissions = 1000
	maxOptions     = 100
	maxID          = 500
	// maxChoice is the limit that a creation request has for the same IDs.
	maxChoice    = 200
	maxAgentInfo = 256 << 10
)

// apply changes the session for one event that is stored in this transaction.
// It reports whether the event ends a turn.
func (c *Collector) apply(ctx context.Context, t *sessions.Tx, ev *pb.BridgeEvent) (turnEnded bool, err error) {
	r := &t.Runtime
	agent := func() *pb.AgentInfo {
		if t.Agent == nil {
			t.Agent = &pb.AgentInfo{}
		}
		return t.Agent
	}
	if !r.FirstEvent {
		switch ev.Event.(type) {
		case *pb.BridgeEvent_Hello, *pb.BridgeEvent_SessionState, *pb.BridgeEvent_BridgeError, *pb.BridgeEvent_InputAccepted, *pb.BridgeEvent_InputRejected, nil:
		default:
			r.FirstEvent = true
			vendor, wait := t.Vendor, t.Now.Sub(t.CreatedAt)
			t.OnCommit(func() { c.Svc.Metrics.FirstEvent(context.WithoutCancel(ctx), vendor, max(wait, 0)) })
		}
	}
	switch v := ev.Event.(type) {
	case *pb.BridgeEvent_Hello:
		h := v.Hello
		major, minor := int32(h.GetProtocolVersion().GetMajor()), int32(h.GetProtocolVersion().GetMinor())
		t.BridgeVersion, t.AgentVersion, t.ProtocolMajor, t.ProtocolMinor = identifier(h.BridgeVersion), identifier(h.AgentVersion), &major, &minor
		agent().AgentVersion = *t.AgentVersion
		// A new bridge process has no turn and no pending permission request.
		r.Activity, r.OpenTurns, r.TurnNotice, r.Permissions = pb.AgentActivity_AGENT_ACTIVITY_STARTING, 0, false, nil
		r.AcceptedPermissionMode = nil
	case *pb.BridgeEvent_InputAccepted:
		// Inputs run in order. Any result of the previous input precedes this acceptance.
		r.AcceptedPermissionMode = nil
		in, err := takeInput(ctx, t, v.InputAccepted.InputId)
		if err != nil || in == nil {
			return false, err
		}
		switch in.Input.(type) {
		case *pb.BridgeInput_Prompt:
			r.OpenTurns++
			r.TurnStarted, r.TurnNotice = true, false
			if r.Activity != pb.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION {
				r.Activity = pb.AgentActivity_AGENT_ACTIVITY_WORKING
			}
		case *pb.BridgeInput_CancelTurn:
			// The bridge drops the queued prompts. The active turn still ends.
			r.OpenTurns = min(r.OpenTurns, 1)
		case *pb.BridgeInput_PermissionAnswer:
			if r.Activity == pb.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION {
				r.Activity = pb.AgentActivity_AGENT_ACTIVITY_WORKING
			}
		case *pb.BridgeInput_SetMode:
			if mode := in.GetSetMode().GetPermissionMode(); mode == pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE || mode == pb.PermissionMode_PERMISSION_MODE_ASK {
				r.AcceptedPermissionMode = &sessions.PermissionModeChange{InputID: in.InputId, Mode: mode}
			}
		}
	case *pb.BridgeEvent_InputRejected:
		in, err := takeInput(ctx, t, v.InputRejected.InputId)
		if err != nil || in == nil {
			return false, err
		}
		if answer := in.GetPermissionAnswer(); answer != nil {
			id := answer.PermissionRequestId
			if p, ok := r.Permissions[id]; ok && p.Answer == in.InputId {
				p.Answer = ""
				r.Permissions[id] = p
				if v.InputRejected.Reason == pb.InputRejectionReason_INPUT_REJECTION_REASON_UNKNOWN_PERMISSION_REQUEST {
					delete(r.Permissions, id)
				}
			}
		}
	case *pb.BridgeEvent_PermissionRequest:
		p := sessions.Permission{}
		for _, o := range v.PermissionRequest.Options {
			if n := len(o.OptionId); n > 0 && n <= maxID && len(p.Options) < maxOptions {
				p.Options = append(p.Options, o.OptionId)
			}
		}
		if len(r.Permissions) < maxPermissions && uuidv7.Valid(v.PermissionRequest.PermissionRequestId) {
			if r.Permissions == nil {
				r.Permissions = map[string]sessions.Permission{}
			}
			r.Permissions[v.PermissionRequest.PermissionRequestId] = p
		}
	case *pb.BridgeEvent_PermissionResponse:
		delete(r.Permissions, v.PermissionResponse.PermissionRequestId)
	case *pb.BridgeEvent_TurnEnded:
		r.OpenTurns = max(r.OpenTurns-1, 0)
		r.TurnNotice, r.Permissions = true, nil
		// A queued prompt starts directly after this event, without an IDLE.
		r.Activity = pb.AgentActivity_AGENT_ACTIVITY_WORKING
		if r.OpenTurns == 0 {
			r.Activity = pb.AgentActivity_AGENT_ACTIVITY_IDLE
		}
		return true, nil
	case *pb.BridgeEvent_ModeChanged:
		if proto.Size(v.ModeChanged) <= maxAgentInfo {
			agent().CurrentModeId, agent().AvailableModes = v.ModeChanged.CurrentModeId, v.ModeChanged.AvailableModes
			keepMode(r, agent())
		}
		if change := r.AcceptedPermissionMode; change != nil && change.Mode == v.ModeChanged.PermissionMode &&
			(change.InputID == v.ModeChanged.PermissionInputId || !r.AuthenticatedInputs && v.ModeChanged.PermissionInputId == "") {
			if t.PermissionMode != pb.PermissionMode_PERMISSION_MODE_READ_ONLY {
				t.PermissionMode = change.Mode
			}
			r.AcceptedPermissionMode = nil
		}
	case *pb.BridgeEvent_ConfigOptions:
		if proto.Size(v.ConfigOptions) <= maxAgentInfo {
			previous := agent().ConfigOptions
			agent().ConfigOptions = v.ConfigOptions.Options
			keepOptions(r, previous, agent().ConfigOptions)
		}
	case *pb.BridgeEvent_SessionState:
		switch a := v.SessionState.State; a {
		case pb.AgentActivity_AGENT_ACTIVITY_IDLE:
			r.OpenTurns = 0
			fallthrough
		case pb.AgentActivity_AGENT_ACTIVITY_STARTING, pb.AgentActivity_AGENT_ACTIVITY_WORKING, pb.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION:
			r.Activity = a
		}
	case *pb.BridgeEvent_BridgeError:
		kind := v.BridgeError.Kind
		t.OnCommit(func() { c.Svc.Metrics.BridgeError(context.WithoutCancel(ctx), kind) })
		switch kind {
		case pb.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED:
			r.AcceptedPermissionMode = nil
		case pb.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED, pb.BridgeErrorKind_BRIDGE_ERROR_KIND_CHECKSUM_MISMATCH,
			pb.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED, pb.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_MISSING:
			if !r.TurnStarted {
				return false, t.End(ctx, pb.SessionEndReason_SESSION_END_REASON_START_FAILED)
			}
		}
	case *pb.BridgeEvent_AgentExited:
		return false, t.End(ctx, pb.SessionEndReason_SESSION_END_REASON_AGENT_EXITED)
	}
	return false, nil
}

// agentStarted reports whether the bridge applied its start configuration.
// Before that, the events also show the defaults of the new agent process,
// which must not replace the choices that the bridge still has to apply.
func agentStarted(r *sessions.Runtime) bool {
	return r.Activity != pb.AgentActivity_AGENT_ACTIVITY_UNSPECIFIED && r.Activity != pb.AgentActivity_AGENT_ACTIVITY_STARTING
}

// keepMode keeps the effective mode for the next start of the bridge. It
// replaces an earlier choice of the option that shows the same mode, because
// the bridge applies the options after the mode.
func keepMode(r *sessions.Runtime, agent *pb.AgentInfo) {
	if !agentStarted(r) || !sessions.ValidText(agent.CurrentModeId, maxChoice) {
		return
	}
	next := sessions.Choices{Mode: agent.CurrentModeId}
	for _, o := range r.Choices().Options {
		if !slices.ContainsFunc(agent.ConfigOptions, func(a *pb.ConfigOption) bool {
			return a.ConfigOptionId == o.ID && a.Category == pb.ConfigOptionCategory_CONFIG_OPTION_CATEGORY_MODE
		}) {
			next.Options = append(next.Options, o)
		}
	}
	r.Latest = &next
}

// keepOptions keeps the effective values of the chosen options for the next
// start of the bridge: those that were chosen before and those that differ
// from the previous list. An untouched option keeps the agent's default, and
// an option that the agent offers no more is dropped. The model comes first,
// because it decides which other options and values the agent offers.
func keepOptions(r *sessions.Runtime, previous, current []*pb.ConfigOption) {
	if !agentStarted(r) {
		return
	}
	chosen := r.Choices()
	next := sessions.Choices{Mode: chosen.Mode}
	for _, model := range []bool{true, false} {
		for _, o := range current {
			if (o.Category == pb.ConfigOptionCategory_CONFIG_OPTION_CATEGORY_MODEL) != model || len(next.Options) >= maxOptions ||
				o.ConfigOptionId == "" || o.CurrentValueId == "" || !sessions.ValidText(o.ConfigOptionId, maxChoice) || !sessions.ValidText(o.CurrentValueId, maxChoice) {
				continue
			}
			same := slices.ContainsFunc(previous, func(p *pb.ConfigOption) bool {
				return p.ConfigOptionId == o.ConfigOptionId && p.CurrentValueId == o.CurrentValueId
			})
			if !same || slices.ContainsFunc(chosen.Options, func(c sessions.Option) bool { return c.ID == o.ConfigOptionId }) {
				next.Options = append(next.Options, sessions.Option{ID: o.ConfigOptionId, Value: o.CurrentValueId})
			}
		}
	}
	r.Latest = &next
}

// takeInput removes the pending input that the bridge settled. The ID comes
// from the guest, so an unknown one has no effect.
func takeInput(ctx context.Context, t *sessions.Tx, id string) (*pb.BridgeInput, error) {
	if !uuidv7.Valid(id) {
		return nil, nil
	}
	var encoded []byte
	err := t.QueryRow(ctx, "DELETE FROM pending_inputs WHERE input_id=$1 AND session_id=$2 RETURNING encoded_input", id, t.ID).Scan(&encoded)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t.Pending--
	t.Wake()
	in := new(pb.BridgeInput)
	return in, decoder.Unmarshal(encoded, in)
}

func unsupportedHello(ev *pb.BridgeEvent, mode pb.PermissionMode) bool {
	if ev.GetHello() == nil {
		return false
	}
	version := ev.GetHello().GetProtocolVersion()
	if !slices.Contains(supportedMajors, version.GetMajor()) {
		return true
	}
	// A 1.0 or 1.1 bridge cannot enforce the restricted start policy.
	return mode == pb.PermissionMode_PERMISSION_MODE_READ_ONLY && version.GetMinor() < 2
}

func age(now time.Time, ev *pb.BridgeEvent) time.Duration {
	if ev.Time == nil || !ev.Time.IsValid() {
		return 0
	}
	return max(now.Sub(ev.Time.AsTime()), 0)
}
