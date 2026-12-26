// SPDX-License-Identifier: FSL-1.1-ALv2

package executor

import (
	"context"
	"encoding/json"
	"strings"

	"connectrpc.com/connect"

	crew "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
)

const maxOutput = 512 << 10

type turn struct {
	Cursor  uint64
	Started bool
	Text    string
}

func (b *bound) agent(ctx context.Context, req engine.Request) engine.Response {
	res := engine.Response{SessionID: req.SessionID, DeviceID: req.DeviceID}
	var payload struct{ Prompt string }
	if json.Unmarshal(req.Payload, &payload) != nil || strings.TrimSpace(payload.Prompt) == "" {
		res.Error = "A SandCrew step needs a prompt."
		return res
	}
	manager := req.Kind == engine.KindManager
	org := b.actor.OrganizationID
	var state turn
	if len(req.State) == 0 {
		if req.SessionID != "" && (!manager || json.Unmarshal(req.PreviousState, &state) != nil || state.Cursor == 0) {
			res.Error = "Missing SandCrew continuation."
			return res
		}
		session, err := b.submit(ctx, req, payload.Prompt)
		if err != nil {
			return failed(res, "SandCrew", err)
		}
		if !b.validSession(session, req) {
			res.Error = "SandCrew returned an unexpected session or permission mode."
			return res
		}
		res.SessionID, res.DeviceID = session.GetSessionId(), session.GetOwnsandDeviceId()
		res.Pending = true
		res.State, _ = json.Marshal(turn{Cursor: state.Cursor})
		return res
	}
	if req.SessionID == "" || json.Unmarshal(req.State, &state) != nil {
		res.Error = "Invalid SandCrew continuation."
		return res
	}
	meta, err := b.crew.GetSession(ctx, connect.NewRequest(&crew.GetSessionRequest{OrganizationId: org, SessionId: req.SessionID}))
	if err != nil {
		return failed(res, "SandCrew", err)
	}
	session := meta.Msg.GetSession()
	if !b.validSession(session, req) {
		res.Error = "SandCrew session identity or permission mode changed."
		return res
	}
	if id := session.GetOwnsandDeviceId(); id != "" {
		res.DeviceID = id
	}
	page, err := b.crew.ListSessionEvents(ctx, connect.NewRequest(&crew.ListSessionEventsRequest{
		OrganizationId: org, SessionId: req.SessionID, AfterSequence: state.Cursor, PageSize: 100,
	}))
	if err != nil {
		return failed(res, "SandCrew", err)
	}
	var text strings.Builder
	text.WriteString(state.Text)
	for _, ev := range page.Msg.GetEvents() {
		if ev.GetSequence() != state.Cursor+1 {
			res.Error = "Incomplete SandCrew transcript."
			return res
		}
		state.Cursor = ev.GetSequence()
		switch {
		case ev.GetInputRejected() != nil:
			res.Error = "SandCrew rejected an input."
			return res
		case ev.GetUserMessageChunk() != nil && !state.Started:
			// The bridge records the exact prompt at the start of a turn.
			// Never apply another conversation's response to this workflow.
			if ev.GetUserMessageChunk().GetContent().GetText() != payload.Prompt {
				res.Error = "SandCrew received another prompt before this turn."
				return res
			}
			state.Started = true
		case ev.GetAgentMessageChunk() != nil && state.Started:
			chunk := ev.GetAgentMessageChunk().GetContent().GetText()
			if text.Len()+len(chunk) > maxOutput {
				res.Error = "SandCrew response exceeded 512 KiB."
				return res
			}
			text.WriteString(chunk)
		case ev.GetTurnEnded() != nil:
			res.State, _ = json.Marshal(turn{Cursor: state.Cursor})
			if !state.Started || ev.GetTurnEnded().GetStopReason() != crew.StopReason_STOP_REASON_END_TURN {
				res.Error = "SandCrew stopped before completing this turn."
				return res
			}
			if manager {
				result := strings.TrimSpace(text.String())
				if !json.Valid([]byte(result)) {
					res.Error = "The orchestrator did not return a JSON decision."
					return res
				}
				res.Output = json.RawMessage(result)
			} else {
				res.Output, _ = json.Marshal(map[string]string{"sessionId": req.SessionID, "text": text.String()})
			}
			return res
		}
	}
	if page.Msg.GetNextSequence() == 0 {
		switch {
		case session.GetState() == crew.SessionState_SESSION_STATE_ENDED:
			res.Error = "SandCrew ended before the turn completed."
			return res
		case session.GetResumeWaitExpired():
			res.Error = "SandCrew could not resume the session before the queue deadline."
			return res
		}
	}
	state.Text = text.String()
	res.State, _ = json.Marshal(state)
	res.Pending = true
	return res
}

func (b *bound) validSession(s *crew.Session, req engine.Request) bool {
	return s.GetSessionId() != "" && (req.SessionID == "" || req.SessionID == s.GetSessionId()) &&
		s.GetOwnerUserId() == b.actor.OwnerUserID && s.GetOrganizationId() == b.actor.OrganizationID &&
		s.GetRunnerProfileId() == b.actor.RunnerProfileID && s.GetVendor() == b.actor.Vendor &&
		(req.Kind != engine.KindManager || s.GetPermissionMode() == crew.PermissionMode_PERMISSION_MODE_READ_ONLY)
}

func (b *bound) submit(ctx context.Context, req engine.Request, prompt string) (*crew.Session, error) {
	if req.SessionID != "" {
		sent, err := b.crew.SendMessage(ctx, connect.NewRequest(&crew.SendMessageRequest{
			OrganizationId: b.actor.OrganizationID, SessionId: req.SessionID,
			ClientMessageId: req.AttemptID, Text: prompt,
		}))
		if err != nil {
			return nil, err
		}
		return sent.Msg.GetSession(), nil
	}
	create := &crew.CreateSessionRequest{
		OrganizationId: b.actor.OrganizationID, RunnerProfileId: b.actor.RunnerProfileID, Vendor: b.actor.Vendor,
		ClientRequestId: req.AttemptID, FirstMessage: prompt, Label: "SandFlow agent " + req.AttemptID,
	}
	if req.Kind == engine.KindManager {
		create.Label = "SandFlow orchestrator " + req.AttemptID
		create.PermissionMode = crew.PermissionMode_PERMISSION_MODE_READ_ONLY
	}
	started, err := b.crew.CreateSession(ctx, connect.NewRequest(create))
	if err != nil {
		return nil, err
	}
	return started.Msg.GetSession(), nil
}
