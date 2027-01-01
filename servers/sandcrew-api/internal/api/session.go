// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/delinoio/mono/go/uuidv7"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/analytics"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
)

type sessionAPI struct{ *Service }

// session loads a session of the organization after the membership check. An
// owner-only RPC answers for the session of another user as for a missing one.
func (s sessionAPI) session(ctx context.Context, org, id string, ownerOnly bool) (*sessions.Session, error) {
	user, org, err := s.authorize(ctx, org, membership.Member)
	if err != nil {
		return nil, err
	}
	if id, err = canonical("session_id", id); err != nil {
		return nil, err
	}
	cur, err := s.Sessions.Load(ctx, id)
	if err != nil {
		return nil, err
	}
	actor := from(ctx)
	if cur.OrganizationID != org || (ownerOnly || actor.clientID != "") && cur.OwnerUserID != user {
		return nil, sessions.ErrGone
	}
	if actor.clientID != "" && (cur.DelegateClientID != actor.clientID || actor.readOnly && cur.PermissionMode != pb.PermissionMode_PERMISSION_MODE_READ_ONLY) {
		return nil, sessions.ErrGone
	}
	return cur, nil
}

func (s sessionAPI) CreateSession(ctx context.Context, r *connect.Request[pb.CreateSessionRequest]) (*connect.Response[pb.CreateSessionResponse], error) {
	m := r.Msg
	user, org, err := s.authorize(ctx, m.OrganizationId, membership.Member)
	if err != nil {
		return nil, err
	}
	actor := from(ctx)
	if actor.readOnly && (len(m.SessionSecretIds) != 0 || m.PermissionMode != pb.PermissionMode_PERMISSION_MODE_READ_ONLY) {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("the delegated scope does not allow these session options"))
	}
	c := sessions.Creation{MembershipID: actor.memberID, DelegateClientID: actor.clientID, OrganizationID: org, UserID: user, ClientRequestID: m.ClientRequestId, Vendor: m.Vendor, RunnerProfileID: m.RunnerProfileId,
		SandboxSpec: m.SandboxSpec, ExistingSandboxID: m.ExistingSandboxId, WorkspacePath: m.WorkspacePath, OutputSchemaJSON: m.OutputSchemaJson, FallbackVendors: m.FallbackVendors,
		Message: m.FirstMessage, PermissionMode: m.PermissionMode, Label: m.Label, ModeID: m.ModeId, SecretIDs: m.SessionSecretIds}
	for _, o := range m.ConfigOptions {
		c.Options = append(c.Options, sessions.Option{ID: o.ConfigOptionId, Value: o.ValueId})
	}
	cur, created, err := s.Sessions.Create(ctx, c)
	if err != nil {
		return nil, err
	}
	if created {
		s.capture(user, org, analytics.SessionCreated, analytics.Properties{Vendor: cur.Vendor, GuestOS: cur.GuestOS})
	}
	return connect.NewResponse(&pb.CreateSessionResponse{Session: cur.Proto(user)}), nil
}

func (s sessionAPI) RestartSessionFromTranscript(ctx context.Context, r *connect.Request[pb.RestartSessionFromTranscriptRequest]) (*connect.Response[pb.RestartSessionFromTranscriptResponse], error) {
	m := r.Msg
	user, org, err := s.authorize(ctx, m.OrganizationId, membership.Member)
	if err != nil {
		return nil, err
	}
	// The creation checks the owner and the state of the previous session,
	// after it looked for the first result of a repeated request.
	previous, err := canonical("session_id", m.SessionId)
	if err != nil {
		return nil, err
	}
	cur, created, err := s.Sessions.Create(ctx, sessions.Creation{MembershipID: from(ctx).memberID, OrganizationID: org, UserID: user, ClientRequestID: m.ClientRequestId, Message: m.FirstMessage, PreviousSessionID: previous})
	if err != nil {
		return nil, err
	}
	if created {
		s.capture(user, org, analytics.SessionRestarted, analytics.Properties{})
	}
	return connect.NewResponse(&pb.RestartSessionFromTranscriptResponse{Session: cur.Proto(user)}), nil
}

func (s sessionAPI) GetSession(ctx context.Context, r *connect.Request[pb.GetSessionRequest]) (*connect.Response[pb.GetSessionResponse], error) {
	cur, err := s.session(ctx, r.Msg.OrganizationId, r.Msg.SessionId, false)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.GetSessionResponse{Session: cur.Proto(from(ctx).user)}), nil
}

// sessionPosition is the page token of ListSessions.
type sessionPosition struct {
	Created time.Time `json:"c"`
	ID      string    `json:"i"`
}

func (s sessionAPI) ListSessions(ctx context.Context, r *connect.Request[pb.ListSessionsRequest]) (*connect.Response[pb.ListSessionsResponse], error) {
	m := r.Msg
	user, org, err := s.authorize(ctx, m.OrganizationId, membership.Member)
	if err != nil {
		return nil, err
	}
	limit, err := pageSize(m.PageSize)
	if err != nil {
		return nil, err
	}
	var owner *string
	switch v := m.Owner.(type) {
	case *pb.ListSessionsRequest_OwnerUserId:
		if v.OwnerUserId == "" || strings.ContainsRune(v.OwnerUserId, 0) {
			return nil, invalidf("invalid owner_user_id")
		}
		owner = &v.OwnerUserId
	case *pb.ListSessionsRequest_OwnedByCaller:
		if v.OwnedByCaller {
			owner = &user
		}
	}
	vendors, states := []int32{}, []int32{}
	for _, v := range m.Vendors {
		if err := definedEnum("vendors", v, pb.AgentVendor_name); err != nil {
			return nil, err
		}
		vendors = append(vendors, int32(v))
	}
	for _, v := range m.States {
		if err := definedEnum("states", v, pb.SessionState_name); err != nil {
			return nil, err
		}
		states = append(states, int32(v))
	}
	var after *sessionPosition
	if err := decodeToken(m.PageToken, &after); err != nil {
		return nil, err
	}
	var at *time.Time
	var id *string
	if after != nil {
		if !uuidv7.Valid(after.ID) {
			return nil, invalidf("invalid page_token")
		}
		at, id = &after.Created, &after.ID
	}
	list, err := s.Sessions.Query(ctx, `organization_id=$1 AND ($2::text IS NULL OR owner_user_id=$2) AND (cardinality($3::int[])=0 OR vendor=ANY($3))
 AND (cardinality($4::int[])=0 OR state=ANY($4)) AND ($5::timestamptz IS NULL OR (created_at,session_id)<($5,$6::uuid)) ORDER BY created_at DESC,session_id DESC LIMIT $7`,
		org, owner, vendors, states, at, id, limit+1)
	if err != nil {
		return nil, err
	}
	out := &pb.ListSessionsResponse{}
	if len(list) > limit {
		list = list[:limit]
		last := list[limit-1]
		out.NextPageToken = encodeToken(sessionPosition{last.CreatedAt, last.ID})
	}
	for _, cur := range list {
		out.Sessions = append(out.Sessions, cur.Proto(user))
	}
	return connect.NewResponse(out), nil
}

func (s sessionAPI) DeleteSession(ctx context.Context, r *connect.Request[pb.DeleteSessionRequest]) (*connect.Response[pb.DeleteSessionResponse], error) {
	var cur *sessions.Session
	var err error
	if r.Msg.ClientRequestId != "" {
		actor := from(ctx)
		if actor.clientID == "" || !actor.readOnly {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("only a read-only delegate can cancel a creation"))
		}
		if r.Msg.SessionId != "" {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("supply only one session identifier"))
		}
		user, org, err := s.authorize(ctx, r.Msg.OrganizationId, membership.Member)
		if err != nil {
			return nil, err
		}
		id, err := canonical("client_request_id", r.Msg.ClientRequestId)
		if err != nil {
			return nil, err
		}
		cur, err = s.Sessions.CancelCreation(ctx, org, user, actor.memberID, actor.clientID, id)
		if err != nil {
			return nil, err
		}
		if cur == nil {
			return connect.NewResponse(&pb.DeleteSessionResponse{}), nil
		}
	} else {
		cur, err = s.session(ctx, r.Msg.OrganizationId, r.Msg.SessionId, true)
		if err != nil {
			return nil, err
		}
	}
	if err := s.Sessions.Delete(ctx, cur); err != nil {
		return nil, err
	}
	s.capture(cur.OwnerUserID, cur.OrganizationID, analytics.SessionDeleted, analytics.Properties{})
	return connect.NewResponse(&pb.DeleteSessionResponse{}), nil
}

// submit stores one input of the owner. The events describe what this call
// did, so a repeated call sends none.
func (s sessionAPI) submit(ctx context.Context, org, session, message string, in *pb.BridgeInput, event analytics.Event, p analytics.Properties) (*pb.Session, error) {
	cur, err := s.session(ctx, org, session, true)
	if err != nil {
		return nil, err
	}
	if message, err = canonical("client_message_id", message); err != nil {
		return nil, err
	}
	out, created, resumed, err := s.Sessions.Submit(ctx, sessions.Input{SessionID: cur.ID, ClientMessageID: message, Message: in})
	if created && event != "" {
		s.capture(cur.OwnerUserID, cur.OrganizationID, event, p)
	}
	if resumed {
		s.capture(cur.OwnerUserID, cur.OrganizationID, analytics.SessionResumed, analytics.Properties{})
	}
	return out, err
}

func (s sessionAPI) SendMessage(ctx context.Context, r *connect.Request[pb.SendMessageRequest]) (*connect.Response[pb.SendMessageResponse], error) {
	m := r.Msg
	in := &pb.BridgeInput{Input: &pb.BridgeInput_Prompt{Prompt: &pb.PromptInput{Text: m.Text}}}
	out, err := s.submit(ctx, m.OrganizationId, m.SessionId, m.ClientMessageId, in, analytics.MessageSent, analytics.Properties{})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.SendMessageResponse{Session: out, InputId: in.InputId}), nil
}

func (s sessionAPI) PauseSession(ctx context.Context, r *connect.Request[pb.PauseSessionRequest]) (*connect.Response[pb.PauseSessionResponse], error) {
	cur, err := s.session(ctx, r.Msg.OrganizationId, r.Msg.SessionId, true)
	if err != nil {
		return nil, err
	}
	next, err := s.Sessions.PauseSession(ctx, cur.ID)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.PauseSessionResponse{Session: next.Proto(cur.OwnerUserID)}), nil
}

func (s sessionAPI) ResumeSession(ctx context.Context, r *connect.Request[pb.ResumeSessionRequest]) (*connect.Response[pb.ResumeSessionResponse], error) {
	cur, err := s.session(ctx, r.Msg.OrganizationId, r.Msg.SessionId, true)
	if err != nil {
		return nil, err
	}
	next, resumed, err := s.Sessions.ResumeSession(ctx, cur)
	if err != nil {
		return nil, err
	}
	if resumed {
		s.capture(cur.OwnerUserID, cur.OrganizationID, analytics.SessionResumed, analytics.Properties{})
	}
	return connect.NewResponse(&pb.ResumeSessionResponse{Session: next.Proto(cur.OwnerUserID)}), nil
}

func (s sessionAPI) AnswerPermission(ctx context.Context, r *connect.Request[pb.AnswerPermissionRequest]) (*connect.Response[pb.AnswerPermissionResponse], error) {
	m := r.Msg
	in := &pb.BridgeInput{Input: &pb.BridgeInput_PermissionAnswer{PermissionAnswer: &pb.PermissionAnswerInput{PermissionRequestId: strings.ToLower(m.PermissionRequestId), OptionId: m.OptionId}}}
	out, err := s.submit(ctx, m.OrganizationId, m.SessionId, m.ClientMessageId, in, "", analytics.Properties{})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.AnswerPermissionResponse{Session: out}), nil
}

func (s sessionAPI) CancelTurn(ctx context.Context, r *connect.Request[pb.CancelTurnRequest]) (*connect.Response[pb.CancelTurnResponse], error) {
	m := r.Msg
	out, err := s.submit(ctx, m.OrganizationId, m.SessionId, m.ClientMessageId, &pb.BridgeInput{Input: &pb.BridgeInput_CancelTurn{CancelTurn: &pb.CancelTurnInput{}}}, analytics.TurnCancelled, analytics.Properties{})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.CancelTurnResponse{Session: out}), nil
}

func (s sessionAPI) SetSessionMode(ctx context.Context, r *connect.Request[pb.SetSessionModeRequest]) (*connect.Response[pb.SetSessionModeResponse], error) {
	m := r.Msg
	set := &pb.SetModeInput{}
	event, p := analytics.Event(""), analytics.Properties{}
	var bad error
	switch v := m.Mode.(type) {
	case *pb.SetSessionModeRequest_ModeId:
		if v.ModeId == "" || !sessions.ValidText(v.ModeId, 200) {
			bad = invalidf("invalid mode_id")
		}
		set.Target = &pb.SetModeInput_ModeId{ModeId: v.ModeId}
	case *pb.SetSessionModeRequest_PermissionMode:
		bad = definedEnum("permission_mode", v.PermissionMode, pb.PermissionMode_name)
		if v.PermissionMode == pb.PermissionMode_PERMISSION_MODE_READ_ONLY {
			bad = invalidf("READ_ONLY must be selected when creating a session")
		}
		set.Target = &pb.SetModeInput_PermissionMode{PermissionMode: v.PermissionMode}
		// The event has only the permission mode, so a change of the agent mode
		// sends none.
		event, p.PermissionMode = analytics.ModeChanged, v.PermissionMode
	default:
		bad = invalidf("invalid mode: must be set")
	}
	if bad != nil {
		if _, err := s.session(ctx, m.OrganizationId, m.SessionId, true); err != nil {
			return nil, err
		}
		return nil, bad
	}
	out, err := s.submit(ctx, m.OrganizationId, m.SessionId, m.ClientMessageId, &pb.BridgeInput{Input: &pb.BridgeInput_SetMode{SetMode: set}}, event, p)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.SetSessionModeResponse{Session: out}), nil
}

func (s sessionAPI) SetSessionConfigOption(ctx context.Context, r *connect.Request[pb.SetSessionConfigOptionRequest]) (*connect.Response[pb.SetSessionConfigOptionResponse], error) {
	m := r.Msg
	if m.ConfigOptionId == "" || m.ValueId == "" || !sessions.ValidText(m.ConfigOptionId, 200) || !sessions.ValidText(m.ValueId, 200) {
		if _, err := s.session(ctx, m.OrganizationId, m.SessionId, true); err != nil {
			return nil, err
		}
		return nil, invalidf("invalid config_option_id or value_id")
	}
	in := &pb.BridgeInput{Input: &pb.BridgeInput_SetConfigOption{SetConfigOption: &pb.SetConfigOptionInput{ConfigOptionId: m.ConfigOptionId, ValueId: m.ValueId}}}
	out, err := s.submit(ctx, m.OrganizationId, m.SessionId, m.ClientMessageId, in, "", analytics.Properties{})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.SetSessionConfigOptionResponse{Session: out}), nil
}

func (s sessionAPI) GetAgentOptions(ctx context.Context, r *connect.Request[pb.GetAgentOptionsRequest]) (*connect.Response[pb.GetAgentOptionsResponse], error) {
	user, org, err := s.authorize(ctx, r.Msg.OrganizationId, membership.Member)
	if err != nil {
		return nil, err
	}
	if err := definedEnum("vendor", r.Msg.Vendor, pb.AgentVendor_name); err != nil {
		return nil, err
	}
	// A session stores its agent version before its agent advertises anything, so
	// any number of newer sessions can have nothing to offer. Read batches, newest
	// first, until one session advertises or none is left. The check stays in Go:
	// the column is json because it can hold U+0000, which the json operators of
	// PostgreSQL cannot read.
	const batch = 20
	type stored struct {
		ID      string
		Created pgtype.Timestamptz
		Owner   string
		Info    []byte
	}
	// The first batch starts after a position that no session reaches.
	last := stored{ID: uuid.Max.String(), Created: pgtype.Timestamptz{InfinityModifier: pgtype.Infinity, Valid: true}}
	out := &pb.GetAgentOptionsResponse{}
	for {
		rows, err := s.DB.Pool.Query(ctx, `SELECT session_id,created_at,owner_user_id,agent_options FROM sessions WHERE organization_id=$1 AND vendor=$2 AND agent_options IS NOT NULL
 AND (created_at,session_id)<($3,$4::uuid) ORDER BY created_at DESC,session_id DESC LIMIT $5`, org, r.Msg.Vendor, last.Created, last.ID, batch)
		if err != nil {
			return nil, err
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[stored])
		if err != nil {
			return nil, err
		}
		for _, v := range list {
			info := &pb.AgentInfo{}
			if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(v.Info, info); err != nil {
				return nil, err
			}
			if len(info.AvailableModes)+len(info.ConfigOptions) == 0 {
				// The agent of this session did not start yet, or it never did.
				continue
			}
			out.AvailableModes, out.ConfigOptions = info.AvailableModes, info.ConfigOptions
			if v.Owner != user {
				// The choices of another member are part of that member's session.
				for _, o := range out.ConfigOptions {
					o.CurrentValueId = ""
				}
			}
			return connect.NewResponse(out), nil
		}
		if len(list) < batch {
			return connect.NewResponse(out), nil
		}
		last = list[len(list)-1]
	}
}

const (
	defaultEvents = 200
	maxEvents     = 500
)

func (s sessionAPI) ListSessionEvents(ctx context.Context, r *connect.Request[pb.ListSessionEventsRequest]) (*connect.Response[pb.ListSessionEventsResponse], error) {
	cur, err := s.session(ctx, r.Msg.OrganizationId, r.Msg.SessionId, true)
	if err != nil {
		return nil, err
	}
	limit := int(r.Msg.PageSize)
	switch {
	case limit < 0:
		return nil, invalidf("invalid page_size: must not be negative")
	case limit == 0:
		limit = defaultEvents
	}
	if err := validSequence(r.Msg.AfterSequence); err != nil {
		return nil, err
	}
	events, more, err := s.Reader.Read(ctx, cur.ID, r.Msg.AfterSequence, min(limit, maxEvents))
	if err != nil {
		return nil, s.readError(ctx, cur.ID, err)
	}
	out := &pb.ListSessionEventsResponse{Events: events}
	if more && len(events) > 0 {
		out.NextSequence = events[len(events)-1].Sequence
	}
	return connect.NewResponse(out), nil
}

func validSequence(n uint64) error {
	if n > 1<<62 {
		return invalidf("invalid after_sequence")
	}
	return nil
}

// readError tells a deleted session from a failed read of its transcript.
func (s *Service) readError(ctx context.Context, id string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if _, load := s.Sessions.Load(ctx, id); errors.Is(load, sessions.ErrGone) {
		return sessions.ErrGone
	}
	s.Log.WarnContext(ctx, "transcript_read_failed", "session_id", id)
	return connect.NewError(connect.CodeUnavailable, errors.New("The transcript cannot be read right now. Try again in a moment."))
}
