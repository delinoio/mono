// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Profile is one DEV_SESSION runner profile.
type Profile struct {
	Name          string `json:"name"`
	GuestOS       string `json:"guest_os"`
	VCPUCount     int32  `json:"vcpu_count"`
	MemoryMiB     int64  `json:"memory_mib"`
	DiskGiB       int64  `json:"disk_gib"`
	WorkspacePath string `json:"workspace_path"`
	IdleTTL       string `json:"idle_ttl"`
	// MaxTTL is absent when the sessions of the profile have no maximum lifetime.
	MaxTTL       string `json:"max_ttl,omitempty"`
	MaxQueueWait string `json:"max_queue_wait"`
}

// Session is one dev session.
type Session struct {
	SessionID     string `json:"session_id"`
	Profile       string `json:"profile"`
	GuestOS       string `json:"guest_os"`
	State         string `json:"state"`
	EndReason     string `json:"end_reason,omitempty"`
	Label         string `json:"label,omitempty"`
	WorkspacePath string `json:"workspace_path"`
	QueuedAt      string `json:"queued_at,omitempty"`
	StartedAt     string `json:"started_at,omitempty"`
	EndedAt       string `json:"ended_at,omitempty"`
	// PausedAt is the time of the last pause. ResumeQueuedAt is set while a resume
	// is in progress.
	PausedAt       string `json:"paused_at,omitempty"`
	ResumeQueuedAt string `json:"resume_queued_at,omitempty"`
	// DeviceState is online or offline while a runner serves the session.
	DeviceState string `json:"device_state,omitempty"`
}

func sessionOf(d *sandrunv1.DevSession) Session {
	s := Session{
		SessionID: d.GetDevSessionId(), Profile: d.GetRunnerProfileName(),
		GuestOS: enumText(d.GetGuestOs(), "GUEST_OS_"), State: enumText(d.GetState(), "REQUEST_STATE_"),
		Label: d.GetLabel(), WorkspacePath: d.GetWorkspacePath(),
		QueuedAt: tsText(d.GetQueuedAt(), d.GetQueuedAt() != nil), StartedAt: tsText(d.GetStartedAt(), d.GetStartedAt() != nil),
		EndedAt: tsText(d.GetEndedAt(), d.GetEndedAt() != nil), PausedAt: tsText(d.GetPausedAt(), d.GetPausedAt() != nil),
		ResumeQueuedAt: tsText(d.GetResumeQueuedAt(), d.GetResumeQueuedAt() != nil),
	}
	if d.GetDeviceState() != sandrunv1.DeviceState_DEVICE_STATE_UNSPECIFIED {
		s.DeviceState = enumText(d.GetDeviceState(), "DEVICE_STATE_")
	}
	if d.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_UNSPECIFIED {
		s.EndReason = enumText(d.GetEndReason(), "REQUEST_END_REASON_")
	}
	return s
}

func durText(d interface{ AsDuration() time.Duration }, set bool) string {
	if !set {
		return ""
	}
	return d.AsDuration().String()
}

func tsText(t interface{ AsTime() time.Time }, set bool) string {
	if !set {
		return ""
	}
	return t.AsTime().UTC().Format(time.RFC3339)
}

type listProfilesResult struct {
	Profiles []Profile `json:"profiles"`
}

type createSessionArgs struct {
	ClientRequestID string `json:"client_request_id,omitempty" jsonschema:"optional UUID v7 to reuse when retrying this creation"`
	Profile         string `json:"profile" jsonschema:"the name of a dev session profile from list_profiles"`
	Label           string `json:"label,omitempty" jsonschema:"optional label for display, at most 100 characters"`
}

type sessionArgs struct {
	SessionID string `json:"session_id" jsonschema:"the dev session ID"`
}

type waitSessionArgs struct {
	SessionID   string `json:"session_id" jsonschema:"the dev session ID"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"seconds to wait, 0 to 50, default 50"`
}

type sessionResult struct {
	Session Session `json:"session"`
}

type listSessionsArgs struct {
	IncludeEnded bool `json:"include_ended,omitempty" jsonschema:"also list ended dev sessions"`
}

type listSessionsResult struct {
	Sessions []Session `json:"sessions"`
}

func (s *Server) listProfiles(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, listProfilesResult, error) {
	c, err := s.client(ctx)
	if err != nil {
		return nil, listProfilesResult{}, err
	}
	items, err := sandrun.Collect(c.AllDevSessionProfiles(ctx, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: s.cfg.OrganizationID, PageSize: 200}))
	if err != nil {
		return nil, listProfilesResult{}, toolError(err)
	}
	out := listProfilesResult{Profiles: []Profile{}}
	for _, p := range items {
		out.Profiles = append(out.Profiles, Profile{
			Name: p.GetName(), GuestOS: enumText(p.GetGuestOs(), "GUEST_OS_"),
			VCPUCount: p.GetResources().GetVcpuCount(), MemoryMiB: p.GetResources().GetMemoryMib(), DiskGiB: p.GetResources().GetDiskGib(),
			WorkspacePath: p.GetWorkspacePath(),
			IdleTTL:       durText(p.GetIdleTtl(), p.GetIdleTtl() != nil), MaxTTL: durText(p.GetMaxTtl(), p.GetMaxTtl() != nil),
			MaxQueueWait: durText(p.GetMaxQueueWait(), p.GetMaxQueueWait() != nil),
		})
	}
	return nil, out, nil
}

func (s *Server) createSession(ctx context.Context, _ *mcp.CallToolRequest, in createSessionArgs) (*mcp.CallToolResult, sessionResult, error) {
	if in.Profile == "" {
		return nil, sessionResult{}, invalid("profile is required")
	}
	c, err := s.client(ctx)
	if err != nil {
		return nil, sessionResult{}, err
	}
	var profileID string
	for p, err := range c.AllDevSessionProfiles(ctx, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: s.cfg.OrganizationID, PageSize: 200}) {
		if err != nil {
			return nil, sessionResult{}, toolError(err)
		}
		if p.GetName() == in.Profile {
			profileID = p.GetRunnerProfileId()
			break
		}
	}
	if profileID == "" {
		return nil, sessionResult{}, toolError(connect.NewError(connect.CodeNotFound, fmt.Errorf("no dev session profile is named %q; list_profiles lists them", in.Profile)))
	}
	res, err := c.DevSessions().CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: s.cfg.OrganizationID, RunnerProfileId: profileID, Label: in.Label, ClientRequestId: in.ClientRequestID}))
	if err != nil {
		return nil, sessionResult{}, toolError(err)
	}
	s.cfg.Logger.InfoContext(ctx, "delino sandrun mcp created a dev session", "dev_session_id", res.Msg.GetDevSession().GetDevSessionId())
	return nil, sessionResult{Session: sessionOf(res.Msg.GetDevSession())}, nil
}

var errWaitSessionTimeout = errors.New("wait_session tool deadline")

func (s *Server) waitSession(ctx context.Context, _ *mcp.CallToolRequest, in waitSessionArgs) (*mcp.CallToolResult, sessionResult, error) {
	start := time.Now()
	wait, err := s.waitDuration(in.WaitSeconds)
	if err != nil {
		return nil, sessionResult{}, err
	}
	singleLookup := wait == 0
	if singleLookup {
		wait = s.cfg.maxWait
	}
	deadline := start.Add(wait)
	wctx, cancel := context.WithDeadlineCause(ctx, deadline, errWaitSessionTimeout)
	defer cancel()
	c, err := s.clientBeforeDeadline(wctx)
	if err != nil {
		return nil, sessionResult{}, err
	}
	if singleLookup {
		res, err := c.DevSessions().GetDevSession(wctx, connect.NewRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: s.cfg.OrganizationID, DevSessionId: in.SessionID}))
		// A lookup that finishes after the tool deadline or caller cancellation is stale: report the context error.
		if ctxErr := wctx.Err(); ctxErr != nil {
			return nil, sessionResult{}, toolError(ctxErr)
		}
		// The context timer can run after the effective deadline (the tool wait or
		// an earlier caller deadline) has passed, so wctx.Err() can still be nil
		// for a lookup that was handled at or after that deadline. Compare the
		// clock with the deadline, as the SDK wait loop does.
		if effective, ok := wctx.Deadline(); ok && !time.Now().Before(effective) {
			return nil, sessionResult{}, toolError(context.DeadlineExceeded)
		}
		if err != nil {
			return nil, sessionResult{}, toolError(err)
		}
		return nil, sessionResult{Session: sessionOf(res.Msg.GetDevSession())}, nil
	}
	// Only the wait's own deadline is rounded up: the server then cannot end a
	// lookup before it, so every earlier server timeout is an unrelated error.
	effective, _ := wctx.Deadline()
	d, err := c.WaitDevSession(wctx, sandrun.WaitDevSessionParams{
		OrganizationID: s.cfg.OrganizationID, DevSessionID: in.SessionID,
		RoundUpTimeout: effective.Equal(deadline),
	})
	if err != nil && (d == nil || !waitDeadlineReached(wctx, deadline, err)) {
		return nil, sessionResult{}, toolError(err)
	}
	return nil, sessionResult{Session: sessionOf(d)}, nil
}

// waitDeadlineReached reports whether err is the end of the wait_session wait
// at its own deadline, so that the last observed state is a valid result.
// It accepts two forms of that deadline:
//   - the local timer ran, and the wait deadline (not an earlier caller
//     deadline) caused it;
//   - the lookup saw the deadline pass before the local timer ran, so
//     WaitDevSession returned context.DeadlineExceeded while ctx.Err() is
//     still nil.
//
// An earlier effective deadline, such as the caller's, and any other error,
// including a deadline_exceeded error of the server, are not the wait's own
// deadline. The positive wait advertises its timeout rounded up, so a server
// cannot end a lookup because of that deadline before it passes.
func waitDeadlineReached(ctx context.Context, deadline time.Time, err error) bool {
	if !errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if ctx.Err() != nil {
		return context.Cause(ctx) == errWaitSessionTimeout
	}
	if effective, ok := ctx.Deadline(); ok && effective.Before(deadline) {
		return false
	}
	return !time.Now().Before(deadline)
}

// clientBeforeDeadline lets the caller leave while a local credential read is blocked.
func (s *Server) clientBeforeDeadline(ctx context.Context) (*sandrun.Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, toolError(err)
	}
	type result struct {
		client *sandrun.Client
		err    error
	}
	done := make(chan result, 1)
	go func() {
		client, err := s.client(ctx)
		done <- result{client: client, err: err}
	}()

	var acquired result
	select {
	case acquired = <-done:
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		return nil, toolError(err)
	}
	// The context timer can run after the effective deadline (the tool wait or
	// an earlier caller deadline) has passed, so ctx.Err() can still be nil when
	// setup returns at or after that deadline. Compare the clock with the
	// deadline, so that an expired call sends no lookup. A factory error keeps
	// its own classification.
	if acquired.err == nil {
		if effective, ok := ctx.Deadline(); ok && !time.Now().Before(effective) {
			return nil, toolError(context.DeadlineExceeded)
		}
	}
	return acquired.client, acquired.err
}

func (s *Server) listSessions(ctx context.Context, _ *mcp.CallToolRequest, in listSessionsArgs) (*mcp.CallToolResult, listSessionsResult, error) {
	c, err := s.client(ctx)
	if err != nil {
		return nil, listSessionsResult{}, err
	}
	items, err := sandrun.Collect(c.AllDevSessions(ctx, &sandrunv1.ListDevSessionsRequest{
		OrganizationId: s.cfg.OrganizationID, PageSize: 200, IncludeEnded: in.IncludeEnded,
		Owner: &sandrunv1.ListDevSessionsRequest_OwnedByCaller{OwnedByCaller: true},
	}))
	if err != nil {
		return nil, listSessionsResult{}, toolError(err)
	}
	out := listSessionsResult{Sessions: []Session{}}
	for _, d := range items {
		out.Sessions = append(out.Sessions, sessionOf(d))
	}
	return nil, out, nil
}

func (s *Server) getSession(ctx context.Context, _ *mcp.CallToolRequest, in sessionArgs) (*mcp.CallToolResult, sessionResult, error) {
	c, err := s.client(ctx)
	if err != nil {
		return nil, sessionResult{}, err
	}
	res, err := c.DevSessions().GetDevSession(ctx, connect.NewRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: s.cfg.OrganizationID, DevSessionId: in.SessionID}))
	if err != nil {
		return nil, sessionResult{}, toolError(err)
	}
	return nil, sessionResult{Session: sessionOf(res.Msg.GetDevSession())}, nil
}

func (s *Server) deleteSession(ctx context.Context, _ *mcp.CallToolRequest, in sessionArgs) (*mcp.CallToolResult, sessionResult, error) {
	c, err := s.client(ctx)
	if err != nil {
		return nil, sessionResult{}, err
	}
	res, err := c.DevSessions().DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: s.cfg.OrganizationID, DevSessionId: in.SessionID}))
	if err != nil {
		return nil, sessionResult{}, toolError(err)
	}
	s.cfg.Logger.InfoContext(ctx, "delino sandrun mcp deleted a dev session", "dev_session_id", in.SessionID)
	return nil, sessionResult{Session: sessionOf(res.Msg.GetDevSession())}, nil
}
