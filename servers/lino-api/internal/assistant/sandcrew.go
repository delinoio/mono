// SPDX-License-Identifier: FSL-1.1-ALv2

package assistant

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/go/uuidv7"
	crew "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
)

type client struct {
	sessions     sandcrewv1connect.SessionServiceClient
	owner, token string
}

func (w *Worker) client(ctx context.Context, owner string) (client, error) {
	token, err := w.Token(ctx)
	if err != nil {
		return client{}, err
	}
	if token == "" || owner == "" {
		return client{}, ErrInvalid
	}
	var hc http.Client
	if w.HTTPClient != nil {
		hc = *w.HTTPClient
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client{owner: owner, token: token, sessions: sandcrewv1connect.NewSessionServiceClient(&hc, w.Endpoint, connect.WithReadMaxBytes(8<<20))}, nil
}

func request[T any](c client, body *T) *connect.Request[T] {
	r := connect.NewRequest(body)
	r.Header().Set("Authorization", "Bearer "+c.token)
	r.Header().Set("Delino-Acting-User", c.owner)
	return r
}

const readOnly = crew.PermissionMode_PERMISSION_MODE_READ_ONLY

func (c client) session(ctx context.Context, v turn) (*crew.Session, error) {
	// Earlier persisted turns may still use uppercase UUIDs.
	v.Execution = v.Execution.canonical()
	var session *crew.Session
	vendor := crew.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
	if v.Execution.Vendor == "CLAUDE" {
		vendor = crew.AgentVendor_AGENT_VENDOR_CLAUDE_CODE
	}
	if v.SessionID == "" {
		resp, err := c.sessions.CreateSession(ctx, request(c, &crew.CreateSessionRequest{
			OrganizationId:  v.Execution.OrganizationID,
			RunnerProfileId: v.Execution.RunnerProfileID,
			Vendor:          vendor,
			PermissionMode:  readOnly,
			ClientRequestId: v.ID,
			FirstMessage:    v.Prompt,
			Label:           "Lino " + string(v.Operation),
		}))
		if err != nil {
			return nil, err
		}
		session = resp.Msg.GetSession()
	} else {
		resp, err := c.sessions.GetSession(ctx, request(c, &crew.GetSessionRequest{
			OrganizationId: v.Execution.OrganizationID, SessionId: v.SessionID,
		}))
		if err != nil {
			return nil, err
		}
		session = resp.Msg.GetSession()
	}
	if session.GetOrganizationId() != v.Execution.OrganizationID || session.GetOwnerUserId() != c.owner ||
		session.GetRunnerProfileId() != v.Execution.RunnerProfileID || session.GetVendor() != vendor ||
		session.GetPermissionMode() != readOnly || !uuidv7.Valid(session.GetSessionId()) ||
		v.SessionID != "" && session.GetSessionId() != v.SessionID {
		return nil, ErrInvalid
	}
	return session, nil
}

var (
	errIncomplete = errors.New("transcript not complete")
	errDenied     = errors.New("tool permission denied")
)

// Read only the first turn; never dispatch a model's tool call or process
// its private reasoning. Only a clean end of turn can supply a result.
func (c client) transcript(ctx context.Context, v turn) (string, error) {
	var text strings.Builder
	var cursor uint64
	for page := 0; page < 64; page++ {
		resp, err := c.sessions.ListSessionEvents(ctx, request(c, &crew.ListSessionEventsRequest{
			OrganizationId: v.Execution.OrganizationID, SessionId: v.SessionID, AfterSequence: cursor, PageSize: 64,
		}))
		if err != nil {
			return "", err
		}
		for _, ev := range resp.Msg.GetEvents() {
			if ev.GetPermissionRequest() != nil {
				return "", errDenied
			}
			// Discard progress commentary from the earlier tool step.
			if ev.GetToolCall() != nil {
				text.Reset()
			}
			if ended := ev.GetTurnEnded(); ended != nil {
				if ended.GetStopReason() != crew.StopReason_STOP_REASON_END_TURN {
					return "", ErrInvalid
				}
				return text.String(), nil
			}
			text.WriteString(ev.GetAgentMessageChunk().GetContent().GetText())
			if text.Len() > 128<<10 {
				return "", ErrInvalid
			}
		}
		next := resp.Msg.GetNextSequence()
		if next == 0 {
			return "", errIncomplete
		}
		if next <= cursor {
			return "", ErrInvalid
		}
		cursor = next
	}
	return "", ErrInvalid
}

func (c client) remove(ctx context.Context, item cleanup) error {
	_, err := c.sessions.DeleteSession(ctx, request(c, &crew.DeleteSessionRequest{
		OrganizationId: item.OrganizationID, SessionId: item.SessionID, ClientRequestId: item.RequestID,
	}))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil
	}
	return err
}
