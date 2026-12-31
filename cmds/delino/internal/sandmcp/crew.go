// SPDX-License-Identifier: Apache-2.0

package sandmcp

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/cmds/delino/internal/sandapi"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	api "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
)

type sessionID struct {
	ID string `json:"session_id"`
}

type message struct {
	ID        string `json:"session_id"`
	Text      string `json:"text"`
	RequestID string `json:"client_message_id,omitempty"`
}

type events struct {
	ID    string `json:"session_id"`
	After uint64 `json:"after_sequence,omitempty"`
	Size  int32  `json:"page_size,omitempty"`
}

func registerCrew(s *mcp.Server, c sandapi.Config) {
	client := api.NewSessionServiceClient(c, c.Origin)
	rpc(s, "sandcrew_create_session", "Start an agent with one sandbox_spec, existing_sandbox_id (RUNNING) or legacy runner_profile_id. Use secret IDs only.", func(ctx context.Context, in sandapi.Session) (*pb.CreateSessionResponse, error) {
		m, err := in.Request(c.Org)
		if err != nil {
			return nil, invalid(err)
		}
		return sandapi.Unary(ctx, client.CreateSession, m)
	})
	rpc(s, "sandcrew_get_session", "Get a SandCrew session.", func(ctx context.Context, in sessionID) (*pb.GetSessionResponse, error) {
		return sandapi.Unary(ctx, client.GetSession, &pb.GetSessionRequest{OrganizationId: c.Org, SessionId: in.ID})
	})
	rpc(s, "sandcrew_list_sessions", "List visible sessions.", func(ctx context.Context, in Page) (*pb.ListSessionsResponse, error) {
		return sandapi.Unary(ctx, client.ListSessions, &pb.ListSessionsRequest{OrganizationId: c.Org, PageSize: in.Size, PageToken: in.Token})
	})
	rpc(s, "sandcrew_send_message", "Send a follow-up to a session.", func(ctx context.Context, in message) (*pb.SendMessageResponse, error) {
		if strings.TrimSpace(in.Text) == "" {
			return nil, invalidInput("text is required")
		}
		id, err := sandapi.RequestID(in.RequestID)
		if err != nil {
			return nil, invalid(err)
		}
		return sandapi.Unary(ctx, client.SendMessage, &pb.SendMessageRequest{OrganizationId: c.Org, SessionId: in.ID, ClientMessageId: id, Text: in.Text})
	})
	rpc(s, "sandcrew_list_events", "Read a page of transcript events after a sequence.", func(ctx context.Context, in events) (*pb.ListSessionEventsResponse, error) {
		return sandapi.Unary(ctx, client.ListSessionEvents, &pb.ListSessionEventsRequest{OrganizationId: c.Org, SessionId: in.ID, PageSize: in.Size, AfterSequence: in.After})
	})
	rpc(s, "sandcrew_pause_session", "Pause an owned session waiting for input.", func(ctx context.Context, in sessionID) (*pb.PauseSessionResponse, error) {
		return sandapi.Unary(ctx, client.PauseSession, &pb.PauseSessionRequest{OrganizationId: c.Org, SessionId: in.ID})
	})
	rpc(s, "sandcrew_resume_session", "Resume a paused session.", func(ctx context.Context, in sessionID) (*pb.ResumeSessionResponse, error) {
		return sandapi.Unary(ctx, client.ResumeSession, &pb.ResumeSessionRequest{OrganizationId: c.Org, SessionId: in.ID})
	})
	rpc(s, "sandcrew_delete_session", "Delete a session and release any sandbox it owns.", func(ctx context.Context, in sessionID) (*pb.DeleteSessionResponse, error) {
		return sandapi.Unary(ctx, client.DeleteSession, &pb.DeleteSessionRequest{OrganizationId: c.Org, SessionId: in.ID})
	})
}
