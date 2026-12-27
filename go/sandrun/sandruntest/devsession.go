// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

type devSessionRecord struct {
	session *sandrunv1.DevSession
	// priority is the current priority of the request. A resume replaces it, and
	// creationPriority keeps the one of the creation.
	priority         sandrunv1.Priority
	creationPriority sandrunv1.Priority
	// pauseGets counts the GetDevSession calls since the last pause or resume.
	pauseGets int
}

// setState changes the state of a dev session with the timestamps of the pause
// and the resume that sandrun-api reports in that state.
func (r *devSessionRecord) setState(state sandrunv1.RequestState) {
	d := r.session
	switch state {
	case sandrunv1.RequestState_REQUEST_STATE_PAUSED:
		if d.GetState() != state {
			d.PausedAt = timestamppb.Now()
		}
		d.ResumeQueuedAt = nil
	case sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED, sandrunv1.RequestState_REQUEST_STATE_RESUMING:
		if d.ResumeQueuedAt == nil {
			d.ResumeQueuedAt = timestamppb.Now()
		}
	default:
		d.ResumeQueuedAt = nil
	}
	if terminalRequest(state) {
		d.DeviceState = sandrunv1.DeviceState_DEVICE_STATE_UNSPECIFIED
	}
	d.State = state
}

// settlePauseLocked finishes a pause or a resume after settleAfter GetDevSession
// calls; see Server.PauseSettleAfterGets.
func (r *devSessionRecord) settlePauseLocked(settleAfter int) {
	target := sandrunv1.RequestState_REQUEST_STATE_RUNNING
	switch r.session.GetState() {
	case sandrunv1.RequestState_REQUEST_STATE_PAUSING:
		target = sandrunv1.RequestState_REQUEST_STATE_PAUSED
	case sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED, sandrunv1.RequestState_REQUEST_STATE_RESUMING:
	default:
		return
	}
	r.pauseGets++
	if settleAfter >= 0 && r.pauseGets >= settleAfter {
		r.setState(target)
	}
}

// SetSessionDeviceState changes the reported state of the device that serves a
// dev session.
func (s *Server) SetSessionDeviceState(id string, state sandrunv1.DeviceState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range s.sessions {
		if d := record.session; d.GetDevSessionId() == id {
			d.DeviceState = state
		}
	}
}

// SetSessionState changes the state of a dev session. It also sets paused_at for
// PAUSED and resume_queued_at for the states of a resume.
func (s *Server) SetSessionState(id string, state sandrunv1.RequestState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range s.sessions {
		if record.session.GetDevSessionId() == id {
			record.setState(state)
		}
	}
}

// Sessions returns copies of the dev sessions.
func (s *Server) Sessions() []*sandrunv1.DevSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*sandrunv1.DevSession, 0, len(s.sessions))
	for _, d := range s.sessions {
		out = append(out, proto.CloneOf(d.session))
	}
	return out
}

// ExecRequests returns the admitted exec requests in order, with their
// original exec IDs. Tests can check which values the caller sent to the
// guest, such as environment variables.
func (s *Server) ExecRequests() []*sandrunv1.ExecDevSessionRequest {
	s.guest.mu.Lock()
	defer s.guest.mu.Unlock()
	return cloneMessages(s.guest.requests)
}

// ReadRequests returns the ReadDevSessionFile requests that the server
// received, in order.
func (s *Server) ReadRequests() []*sandrunv1.ReadDevSessionFileRequest {
	s.guest.mu.Lock()
	defer s.guest.mu.Unlock()
	return cloneMessages(s.guest.reads)
}

type devSessionService struct {
	sandrunv1connect.UnimplementedDevSessionServiceHandler
	s *Server
}

func (d *devSessionService) ListDevSessionProfiles(_ context.Context, req *connect.Request[sandrunv1.ListDevSessionProfilesRequest]) (*connect.Response[sandrunv1.ListDevSessionProfilesResponse], error) {
	s := d.s
	s.mu.Lock()
	defer s.mu.Unlock()
	org, err := s.devSessionOrgLocked(req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	var mine []*sandrunv1.DevSessionProfile
	for _, p := range s.profiles {
		if p.GetOrganizationId() == org.GetOrganizationId() && p.GetWorkloadKind() == sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION {
			mine = append(mine, &sandrunv1.DevSessionProfile{
				RunnerProfileId: p.GetRunnerProfileId(), Name: p.GetName(), GuestOs: p.GetGuestOs(),
				Resources: p.GetResources(), WorkspacePath: p.GetWorkspacePath(),
				IdleTtl: p.GetIdleTtl(), MaxTtl: p.GetMaxTtl(), MaxQueueWait: p.GetMaxQueueWait(),
			})
		}
	}
	items, next, err := pageByID(mine, (*sandrunv1.DevSessionProfile).GetRunnerProfileId, req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	res := &sandrunv1.ListDevSessionProfilesResponse{NextPageToken: next}
	for _, it := range items {
		res.Profiles = append(res.Profiles, proto.CloneOf(it))
	}
	return connect.NewResponse(res), nil
}

func (d *devSessionService) CreateDevSession(_ context.Context, req *connect.Request[sandrunv1.CreateDevSessionRequest]) (*connect.Response[sandrunv1.CreateDevSessionResponse], error) {
	s := d.s
	s.mu.Lock()
	defer s.mu.Unlock()
	org, err := s.devSessionOrgLocked(req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	profileID, err := requireRunnerProfileID(req.Msg.GetRunnerProfileId())
	if err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(req.Msg.GetLabel()) > 100 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("label has more than 100 characters"))
	}
	for _, r := range req.Msg.GetLabel() {
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid label: must not contain control characters"))
		}
	}
	var prof *sandrunv1.RunnerProfile
	for _, p := range s.profiles {
		if p.GetOrganizationId() == org.GetOrganizationId() && p.GetRunnerProfileId() == profileID && p.GetWorkloadKind() == sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION {
			prof = p
		}
	}
	if prof == nil {
		return nil, notFound("runner profile")
	}
	// Workaround: sandrun-api cannot start Windows runners, so it rejects a
	// saved WINDOWS profile before the per-user limit. This repeats that rule
	// and its text (profile.Profiles.IneligibleError) because this Apache-2.0
	// package cannot import the FSL-1.1-ALv2 server package. Remove the check
	// when sandrun-api accepts WINDOWS runner profiles.
	if prof.GetGuestOs() == sandrunv1.GuestOs_GUEST_OS_WINDOWS && !s.AllowWindowsGuests {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("runner profile "+prof.GetName()+
			" cannot start runners: WINDOWS runner profiles are not supported yet: OwnSand Windows guests require NONE networking, but SandRun requires OUTBOUND."+
			" Edit the profile to use LINUX or MACOS with a matching source, delete it, or choose another profile."))
	}
	if org.GetSettings().MaxDevSessionsPerUser != nil {
		active := 0
		for _, record := range s.sessions {
			x := record.session
			if x.GetOrganizationId() == org.GetOrganizationId() && x.GetOwnerUserId() == s.UserID && !terminalRequest(x.GetState()) {
				active++
			}
		}
		if active >= int(org.GetSettings().GetMaxDevSessionsPerUser()) {
			return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("the per-user dev session limit is reached"))
		}
	}
	state := s.NewSessionState
	if state == sandrunv1.RequestState_REQUEST_STATE_UNSPECIFIED {
		state = sandrunv1.RequestState_REQUEST_STATE_RUNNING
	}
	ds := &sandrunv1.DevSession{
		DevSessionId: s.newID(), OrganizationId: org.GetOrganizationId(), RunnerProfileId: prof.GetRunnerProfileId(),
		OwnerUserId: s.UserID, Label: req.Msg.GetLabel(), GuestOs: prof.GetGuestOs(), WorkspacePath: prof.GetWorkspacePath(),
		State: state, QueuedAt: timestamppb.Now(), RunnerProfileName: prof.GetName(),
	}
	if state == sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		ds.StartedAt = timestamppb.Now()
		ds.RunnerId = s.newID()
		ds.DeviceState = sandrunv1.DeviceState_DEVICE_STATE_ONLINE
	}
	s.sessions = append(s.sessions, &devSessionRecord{session: ds, priority: prof.GetPriority(), creationPriority: prof.GetPriority()})
	return connect.NewResponse(&sandrunv1.CreateDevSessionResponse{DevSession: proto.CloneOf(ds)}), nil
}

// normalizeOrganizationID validates a client-supplied organization_id and
// returns its canonical lowercase form, as sandrun-api does before it checks
// the caller's scope. It does not change the request, so ReadRequests and
// ExecRequests keep the spelling that the client sent.
func normalizeOrganizationID(value string) (string, error) {
	if value == "" {
		return "", connect.NewError(connect.CodeInvalidArgument, errors.New("invalid organization_id: is required"))
	}
	id, err := uuidv7.Parse(value)
	if err != nil {
		return "", connect.NewError(connect.CodeInvalidArgument, errors.New("invalid organization_id: must be a UUID v7"))
	}
	return id.String(), nil
}

// devSessionOrgLocked returns the organization that a DevSessionService
// request names. Every handler of that service calls it before it looks
// anything else up and uses the returned ID. The caller holds s.mu.
func (s *Server) devSessionOrgLocked(value string) (*sandrunv1.Organization, error) {
	id, err := normalizeOrganizationID(value)
	if err != nil {
		return nil, err
	}
	return s.requireOrg(id)
}

// normalizeDevSessionID validates a client-supplied dev_session_id and returns
// its canonical lowercase form, as sandrun-api does. Every handler that takes a
// dev session ID from a request normalizes it before it looks the session up
// or keys request-local state by it.
func normalizeDevSessionID(value string) (string, error) {
	if value == "" {
		return "", connect.NewError(connect.CodeInvalidArgument, errors.New("invalid dev_session_id: is required"))
	}
	id, err := uuidv7.Parse(value)
	if err != nil {
		return "", connect.NewError(connect.CodeInvalidArgument, errors.New("invalid dev_session_id: must be a UUID v7"))
	}
	return id.String(), nil
}

// findSessionLocked returns the dev session for this organization and the
// canonical ID.
func (s *Server) findSessionLocked(org, id string) *devSessionRecord {
	for _, record := range s.sessions {
		x := record.session
		if x.GetOrganizationId() == org && x.GetDevSessionId() == id {
			return record
		}
	}
	return nil
}

// requestSessionLocked returns the dev session that a request names. Like
// sandrun-api, it checks the organization before the dev session ID. The
// caller holds s.mu.
func (s *Server) requestSessionLocked(rawOrg, rawID string) (*devSessionRecord, error) {
	org, err := s.devSessionOrgLocked(rawOrg)
	if err != nil {
		return nil, err
	}
	id, err := normalizeDevSessionID(rawID)
	if err != nil {
		return nil, err
	}
	record := s.findSessionLocked(org.GetOrganizationId(), id)
	if record == nil {
		return nil, notFound("dev session")
	}
	return record, nil
}

// cancelQueuedSessionLocked ends a dev session that the caller verified is queued.
func cancelQueuedSessionLocked(ds *sandrunv1.DevSession) {
	endQueuedSessionLocked(ds, sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER)
}

// endQueuedSessionLocked cancels a queued dev session with the given end reason.
func endQueuedSessionLocked(ds *sandrunv1.DevSession, reason sandrunv1.RequestEndReason) {
	ds.State = sandrunv1.RequestState_REQUEST_STATE_CANCELED
	ds.EndReason = reason
	ds.EndedAt = timestamppb.Now()
}

// runningSession returns a copy of a RUNNING dev session.
func (s *Server) runningSession(rawOrg, rawID string) (*sandrunv1.DevSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.requestSessionLocked(rawOrg, rawID)
	if err != nil {
		return nil, err
	}
	x, err := s.runningSessionLocked(record.session.GetOrganizationId(), record.session.GetDevSessionId())
	if err != nil {
		return nil, err
	}
	return proto.CloneOf(x), nil
}

// runningSessionLocked checks the session state while the caller holds s.mu.
func (s *Server) runningSessionLocked(org, id string) (*sandrunv1.DevSession, error) {
	record := s.findSessionLocked(org, id)
	if record == nil {
		return nil, notFound("dev session")
	}
	x := record.session
	if x.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the dev session is not running"))
	}
	return x, nil
}

func (d *devSessionService) GetDevSession(_ context.Context, req *connect.Request[sandrunv1.GetDevSessionRequest]) (*connect.Response[sandrunv1.GetDevSessionResponse], error) {
	s := d.s
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.requestSessionLocked(req.Msg.GetOrganizationId(), req.Msg.GetDevSessionId())
	if err != nil {
		return nil, err
	}
	x := record.session
	s.sessionGets[x.GetDevSessionId()]++
	if s.PromoteAfterGets > 0 && s.sessionGets[x.GetDevSessionId()] >= s.PromoteAfterGets &&
		(x.GetState() == sandrunv1.RequestState_REQUEST_STATE_QUEUED || x.GetState() == sandrunv1.RequestState_REQUEST_STATE_STARTING) {
		x.RunnerId = s.newID()
		x.State = sandrunv1.RequestState_REQUEST_STATE_RUNNING
		x.StartedAt = timestamppb.Now()
		x.DeviceState = sandrunv1.DeviceState_DEVICE_STATE_ONLINE
	}
	record.settlePauseLocked(s.PauseSettleAfterGets)
	return connect.NewResponse(&sandrunv1.GetDevSessionResponse{DevSession: proto.CloneOf(x)}), nil
}

func (d *devSessionService) ListDevSessions(_ context.Context, req *connect.Request[sandrunv1.ListDevSessionsRequest]) (*connect.Response[sandrunv1.ListDevSessionsResponse], error) {
	s := d.s
	m := req.Msg
	s.mu.Lock()
	defer s.mu.Unlock()
	org, err := s.devSessionOrgLocked(m.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	ownerID := ""
	if owner, ok := m.GetOwner().(*sandrunv1.ListDevSessionsRequest_OwnerUserId); ok {
		ownerID = owner.OwnerUserId
		if ownerID == "" {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid owner_user_id: is empty"))
		}
		if strings.IndexByte(ownerID, 0) >= 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid owner_user_id: must not contain NUL"))
		}
	}
	profileID, err := normalizeListProfileID(m.GetRunnerProfileId())
	if err != nil {
		return nil, err
	}
	states, err := listStates(m.GetStates(), openRequestStates, m.GetIncludeEnded(), "RequestState", sandrunv1.RequestState_name)
	if err != nil {
		return nil, err
	}
	limit, err := listPageSize(m.GetPageSize())
	if err != nil {
		return nil, err
	}
	after := ""
	if token := m.GetPageToken(); token != "" {
		raw, decodeErr := base64.RawURLEncoding.DecodeString(token)
		id, parseErr := uuidv7.Parse(string(raw))
		if decodeErr != nil || parseErr != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid page token"))
		}
		after = id.String()
	}

	var mine []*sandrunv1.DevSession
	for _, record := range s.sessions {
		x := record.session
		if x.GetOrganizationId() != org.GetOrganizationId() || (profileID != "" && x.GetRunnerProfileId() != profileID) {
			continue
		}
		if m.GetOwnedByCaller() && x.GetOwnerUserId() != s.UserID {
			continue
		}
		if ownerID != "" && x.GetOwnerUserId() != ownerID {
			continue
		}
		if len(states) > 0 && !slices.Contains(states, x.GetState()) {
			continue
		}
		if x.GetDevSessionId() > after {
			mine = append(mine, x)
		}
	}
	slices.SortFunc(mine, func(a, b *sandrunv1.DevSession) int {
		return cmp.Compare(a.GetDevSessionId(), b.GetDevSessionId())
	})
	res := &sandrunv1.ListDevSessionsResponse{}
	// Like sandrun-api, every full page has a next token, so the page after an
	// exactly full final page is empty.
	if len(mine) >= limit {
		mine = mine[:limit]
		res.NextPageToken = base64.RawURLEncoding.EncodeToString([]byte(mine[limit-1].GetDevSessionId()))
	}
	for _, it := range mine {
		res.DevSessions = append(res.DevSessions, proto.CloneOf(it))
	}
	return connect.NewResponse(res), nil
}

// ownedSessionLocked returns the dev session that a pause or resume names. Only
// its owner can do either. The caller holds s.mu.
func (s *Server) ownedSessionLocked(rawOrg, rawID, verb string) (*devSessionRecord, error) {
	record, err := s.requestSessionLocked(rawOrg, rawID)
	if err != nil {
		return nil, err
	}
	if record.session.GetOwnerUserId() != s.UserID {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("only the session owner can "+verb+" a dev session"))
	}
	return record, nil
}

// PauseDevSession follows the state rules of sandrun-api. The guest is the local
// machine, so the fake does not suspend the running commands.
func (d *devSessionService) PauseDevSession(_ context.Context, req *connect.Request[sandrunv1.PauseDevSessionRequest]) (*connect.Response[sandrunv1.PauseDevSessionResponse], error) {
	s := d.s
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.ownedSessionLocked(req.Msg.GetOrganizationId(), req.Msg.GetDevSessionId(), "pause")
	if err != nil {
		return nil, err
	}
	switch record.session.GetState() {
	case sandrunv1.RequestState_REQUEST_STATE_PAUSING, sandrunv1.RequestState_REQUEST_STATE_PAUSED:
	case sandrunv1.RequestState_REQUEST_STATE_RUNNING:
		record.pauseGets = 0
		record.setState(sandrunv1.RequestState_REQUEST_STATE_PAUSING)
	default:
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("only a RUNNING dev session can be paused"))
	}
	return connect.NewResponse(&sandrunv1.PauseDevSessionResponse{DevSession: proto.CloneOf(record.session)}), nil
}

// ResumeDevSession follows the state rules of sandrun-api. The resume has the
// current priority of the runner profile while the profile exists, and the
// priority of the creation otherwise.
func (d *devSessionService) ResumeDevSession(_ context.Context, req *connect.Request[sandrunv1.ResumeDevSessionRequest]) (*connect.Response[sandrunv1.ResumeDevSessionResponse], error) {
	s := d.s
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.ownedSessionLocked(req.Msg.GetOrganizationId(), req.Msg.GetDevSessionId(), "resume")
	if err != nil {
		return nil, err
	}
	switch record.session.GetState() {
	case sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED, sandrunv1.RequestState_REQUEST_STATE_RESUMING, sandrunv1.RequestState_REQUEST_STATE_RUNNING:
	case sandrunv1.RequestState_REQUEST_STATE_PAUSED:
		record.priority = record.creationPriority
		for _, p := range s.profiles {
			if p.GetOrganizationId() == record.session.GetOrganizationId() && p.GetRunnerProfileId() == record.session.GetRunnerProfileId() {
				record.priority = p.GetPriority()
			}
		}
		record.pauseGets = 0
		record.setState(sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED)
	case sandrunv1.RequestState_REQUEST_STATE_PAUSING:
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the dev session is still PAUSING; resume it when it is PAUSED"))
	default:
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("only a PAUSED dev session can be resumed"))
	}
	return connect.NewResponse(&sandrunv1.ResumeDevSessionResponse{DevSession: proto.CloneOf(record.session)}), nil
}

func (d *devSessionService) DeleteDevSession(_ context.Context, req *connect.Request[sandrunv1.DeleteDevSessionRequest]) (*connect.Response[sandrunv1.DeleteDevSessionResponse], error) {
	s := d.s
	s.mu.Lock()
	record, err := s.requestSessionLocked(req.Msg.GetOrganizationId(), req.Msg.GetDevSessionId())
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	x := record.session
	switch {
	case terminalRequest(x.GetState()):
	case x.GetState() == sandrunv1.RequestState_REQUEST_STATE_QUEUED:
		cancelQueuedSessionLocked(x)
	default:
		record.setState(sandrunv1.RequestState_REQUEST_STATE_ENDED)
		x.EndReason = sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_DELETED
		x.EndedAt = timestamppb.Now()
	}
	res := &sandrunv1.DeleteDevSessionResponse{DevSession: proto.CloneOf(x)}
	id := x.GetDevSessionId()
	execs := s.sessionExecs[id]
	if execs != nil {
		execs.cancel()
	}
	s.mu.Unlock()

	if execs != nil {
		s.guest.stopSessionGroups(execs)
		s.waitSessionExecs(map[string]*sessionExecs{id: execs})
	}
	return connect.NewResponse(res), nil
}

// waitSessionExecs keeps canceled scopes until their execs finish so concurrent
// deletes can wait for the same shutdown. Call it without holding s.mu.
func (s *Server) waitSessionExecs(scopes map[string]*sessionExecs) {
	if len(scopes) == 0 {
		return
	}
	for _, execs := range scopes {
		execs.wg.Wait()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, execs := range scopes {
		if s.sessionExecs[id] == execs {
			delete(s.sessionExecs, id)
		}
	}
}

func normalizeExecID(value string) (string, error) {
	id, err := uuidv7.Parse(value)
	if err != nil {
		return "", connect.NewError(connect.CodeInvalidArgument, errors.New("invalid exec_id: must be a UUID v7"))
	}
	return id.String(), nil
}

// normalizeTransferID validates a client-generated read_id or write_id and
// returns its canonical lowercase form, as sandrun-api does.
func normalizeTransferID(field, value string) (string, error) {
	id, err := uuidv7.Parse(value)
	if err != nil {
		return "", connect.NewError(connect.CodeInvalidArgument, errors.New("invalid "+field+": must be a UUID v7"))
	}
	return id.String(), nil
}

// validateTransferPath rejects a transfer path or an exec working directory
// that sandrun-api rejects before it resolves the path: NUL or invalid UTF-8.
func validateTransferPath(path string) error {
	if strings.IndexByte(path, 0) >= 0 || !utf8.ValidString(path) {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid path: must be valid UTF-8 without NUL"))
	}
	return nil
}

func (d *devSessionService) ExecDevSession(ctx context.Context, req *connect.Request[sandrunv1.ExecDevSessionRequest], stream *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error {
	ds, err := d.s.runningSession(req.Msg.GetOrganizationId(), req.Msg.GetDevSessionId())
	if err != nil {
		return err
	}
	execID, err := normalizeExecID(req.Msg.GetExecId())
	if err != nil {
		return err
	}
	command := req.Msg.GetCommand()
	if len(command) == 0 {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("exec_id and command are required"))
	}
	if command[0] == "" {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid command: the program is required"))
	}
	// sandrun-api resolves the working directory after the command checks and
	// before the timeout check, so the order of the errors matches production.
	if err := validateTransferPath(req.Msg.GetWorkingDirectory()); err != nil {
		return err
	}
	if timeout := req.Msg.GetTimeout(); timeout != nil && (timeout.CheckValid() != nil || timeout.AsDuration() <= 0) {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid timeout: must be greater than zero"))
	}
	if d.s.BeforeExec != nil {
		d.s.BeforeExec(proto.CloneOf(req.Msg))
	}
	p, err := d.s.guest.start(ds, req.Msg, execID)
	if err != nil {
		return err
	}
	return d.s.guest.serve(ctx, p, 0, 0, func(ev *sandrunv1.DevSessionExecEvent) error {
		return stream.Send(&sandrunv1.ExecDevSessionResponse{Event: ev})
	})
}

func (d *devSessionService) AttachDevSessionExec(ctx context.Context, req *connect.Request[sandrunv1.AttachDevSessionExecRequest], stream *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
	m := req.Msg
	ds, err := d.s.runningSession(m.GetOrganizationId(), m.GetDevSessionId())
	if err != nil {
		return err
	}
	execID, err := normalizeExecID(m.GetExecId())
	if err != nil {
		return err
	}
	stdout, stderr := m.GetStdoutOffset(), m.GetStderrOffset()
	if stdout < 0 || stderr < 0 {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid offsets: must not be negative"))
	}
	d.s.guest.mu.Lock()
	p, _ := d.s.guest.lookupExecLocked(execID)
	d.s.guest.mu.Unlock()
	if p == nil || p.session != ds.GetDevSessionId() {
		return notFound("exec")
	}
	return d.s.guest.serve(ctx, p, stdout, stderr, func(ev *sandrunv1.DevSessionExecEvent) error {
		return stream.Send(&sandrunv1.AttachDevSessionExecResponse{Event: ev})
	})
}

// guestPath resolves a request path against the workspace path.
func guestPath(ds *sandrunv1.DevSession, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	workspace := ds.GetWorkspacePath()
	if runtime.GOOS == "windows" {
		return filepath.Join(workspace, p)
	}
	if workspace == "" {
		return p
	}
	// Keep .. after a symbolic link so the filesystem resolves it in order.
	return strings.TrimRight(workspace, "/") + "/" + p
}

func (d *devSessionService) ReadDevSessionFile(ctx context.Context, req *connect.Request[sandrunv1.ReadDevSessionFileRequest], stream *connect.ServerStream[sandrunv1.ReadDevSessionFileResponse]) error {
	ds, err := d.s.runningSession(req.Msg.GetOrganizationId(), req.Msg.GetDevSessionId())
	if err != nil {
		return err
	}
	readID, err := normalizeTransferID("read_id", req.Msg.GetReadId())
	if err != nil {
		return err
	}
	guest := d.s.guest
	guest.mu.Lock()
	guest.reads = append(guest.reads, proto.CloneOf(req.Msg))
	guest.mu.Unlock()

	off := req.Msg.GetOffset()
	if off < 0 {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("the offset is outside the file"))
	}
	path := req.Msg.GetPath()
	if path == "" {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid path: is required"))
	}
	if err := validateTransferPath(path); err != nil {
		return err
	}
	data, err := guest.readSnapshot(ds, readID, req.Msg)
	if err != nil {
		return err
	}
	if off > int64(len(data)) {
		// The OwnSand guest's code and message, as sandrun-api relays them.
		return connect.NewError(connect.CodeOutOfRange, errors.New("OwnSand: offset is beyond the end of the file"))
	}
	sent := 0
	for off < int64(len(data)) {
		n := min(int64(len(data))-off, 1<<20)
		if err := stream.Send(&sandrunv1.ReadDevSessionFileResponse{Event: &sandrunv1.ReadDevSessionFileResponse_Chunk{Chunk: &sandrunv1.DevSessionFileChunk{Offset: off, Data: slices.Clone(data[off : off+n])}}}); err != nil {
			return err
		}
		off += n
		sent++
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.s.ReadStreamChunkLimit > 0 && sent >= d.s.ReadStreamChunkLimit {
			// Like the stream limit of sandrun-api: an OK status without the
			// end message.
			return nil
		}
	}
	return stream.Send(&sandrunv1.ReadDevSessionFileResponse{Event: &sandrunv1.ReadDevSessionFileResponse_End{End: &sandrunv1.DevSessionFileEnd{SizeBytes: off}}})
}

func (g *guest) readSnapshot(ds *sandrunv1.DevSession, id string, req *sandrunv1.ReadDevSessionFileRequest) ([]byte, error) {
	path := guestPath(ds, req.GetPath())
	orgID, sessionID := ds.GetOrganizationId(), ds.GetDevSessionId()
	g.mu.Lock()
	snapshot, ok := g.snapshots[id]
	afterMiss := g.afterSnapshotMiss
	g.mu.Unlock()
	if !ok {
		if afterMiss != nil {
			afterMiss(id)
		}
		data, err := readSnapshotFile(path)

		// Another request may have bound this ID during the file read.
		g.mu.Lock()
		defer g.mu.Unlock()
		snapshot, ok = g.snapshots[id]
		if !ok {
			if err == nil {
				g.snapshots[id] = readSnapshot{organizationID: orgID, devSessionID: sessionID, path: path, data: data}
			}
			return data, err
		}
	}
	if snapshot.organizationID != orgID || snapshot.devSessionID != sessionID {
		return nil, connect.NewError(connect.CodeAlreadyExists, errors.New("read_id is already bound to another dev session"))
	}
	if snapshot.path != path {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("read_id is already bound to a different path"))
	}
	return snapshot.data, nil
}

func readSnapshotFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, notFound("file")
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	if !info.Mode().IsRegular() {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("not a regular file"))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return data, nil
}

func (d *devSessionService) WriteDevSessionFile(ctx context.Context, req *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
	ds, err := d.s.runningSession(req.Msg.GetOrganizationId(), req.Msg.GetDevSessionId())
	if err != nil {
		return nil, err
	}
	m := req.Msg
	writeID, err := normalizeTransferID("write_id", m.GetWriteId())
	if err != nil {
		return nil, err
	}
	chunkSize := int64(len(m.GetData()))
	if chunkSize > 1<<20 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("a chunk holds at most 1 MiB"))
	}
	if m.GetOffset() < 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid offset: must not be negative"))
	}
	if m.GetOffset() > math.MaxInt64-chunkSize {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid offset: the chunk end offset exceeds the maximum int64 value"))
	}
	if m.GetMode() > 0o7777 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid mode: must be at most 07777"))
	}
	if m.GetPath() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid path: is required"))
	}
	if err := validateTransferPath(m.GetPath()); err != nil {
		return nil, err
	}
	key := writeKey{
		organizationID: ds.GetOrganizationId(),
		devSessionID:   ds.GetDevSessionId(),
		writeID:        writeID,
	}
	path := guestPath(ds, m.GetPath())
	g := d.s.guest
	// Like sandrun-api, a chunk whose request ended is not admitted, before it
	// binds a new write ID or while it waits for an earlier chunk of the write.
	if err := writeContextError(ctx); err != nil {
		return nil, err
	}
	g.mu.Lock()
	w := g.writes[key]
	if w == nil {
		// The request can end while this call waits for guest.mu, so check it
		// again under the lock: an ended request must not leave a binding that
		// rejects a retry with a corrected path.
		if err := writeContextError(ctx); err != nil {
			g.mu.Unlock()
			return nil, err
		}
		w = newPendingWrite(path)
		g.writes[key] = w
	} else if w.path != path {
		g.mu.Unlock()
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("every chunk of a write_id must name the same path"))
	}
	g.mu.Unlock()
	// Wait for an earlier chunk of the same write outside guest.mu, so other
	// guest calls proceed and the wait ends with the request.
	select {
	case w.busy <- struct{}{}:
	case <-ctx.Done():
		return nil, writeContextError(ctx)
	}
	defer func() { <-w.busy }()
	// The select can pick the busy channel when the request ended at the same
	// time. The chunk must not stage in that case.
	if err := writeContextError(ctx); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if completed := w.completed; completed != nil {
		if !m.GetFinal() || m.GetMode() != completed.mode ||
			m.GetOffset() != completed.response.GetOffset() || chunkSize != completed.response.GetLength() ||
			sha256.Sum256(m.GetData()) != completed.digest {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("write already finished with a different final request"))
		}
		return connect.NewResponse(proto.CloneOf(completed.response)), nil
	}
	end := m.GetOffset() + chunkSize
	if err := w.stageChunk(m.GetOffset(), m.GetData()); err != nil {
		return nil, err
	}
	res := &sandrunv1.WriteDevSessionFileResponse{WriteId: writeID, Offset: m.GetOffset(), Length: chunkSize}
	if m.GetFinal() {
		var data []byte
		switch {
		case len(w.ranges) == 0 && end == 0:
		case len(w.ranges) == 1 && w.ranges[0].offset == 0 && w.ranges[0].end() == end:
			data = w.ranges[0].data
		default:
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("written ranges do not cover exactly the final file"))
		}
		wireMode := m.GetMode()
		mode := fs.FileMode(wireMode).Perm()
		preserveStickyBit := runtime.GOOS == "linux" || runtime.GOOS == "darwin"
		if preserveStickyBit && wireMode&0o1000 != 0 {
			mode |= fs.ModeSticky
		}
		if wireMode == 0 || (!preserveStickyBit && mode == 0) {
			mode = 0o644
		}
		tmp, err := stageWrite(w.path, data, mode)
		if err != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, err)
		}
		if err := os.Rename(tmp, w.path); err != nil {
			_ = os.Remove(tmp)
			return nil, connect.NewError(connect.CodeFailedPrecondition, err)
		}
		res.Finished = true
		res.SizeBytes = end
		w.completed = &completedWrite{
			mode:     wireMode,
			digest:   sha256.Sum256(m.GetData()),
			response: proto.CloneOf(res),
		}
		w.ranges = nil
	}
	return connect.NewResponse(res), nil
}

func stageWrite(path string, data []byte, mode fs.FileMode) (string, error) {
	var parent string
	if runtime.GOOS == "windows" {
		parent = filepath.Dir(path)
	} else {
		// Split keeps the parent components that Dir would clean.
		parent, _ = filepath.Split(path)
		if parent == "" {
			parent = "."
		}
	}
	file, err := os.CreateTemp(parent, ".sandrun-write-")
	if err != nil {
		return "", err
	}
	// The OwnSand Windows guest ignores the final mode. Chmod could make the file read-only.
	if _, err = file.Write(data); err == nil && runtime.GOOS != "windows" {
		err = file.Chmod(mode)
	}
	if err := errors.Join(err, file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

// The fake guest.

type writeKey struct {
	organizationID string
	devSessionID   string
	writeID        string
}

type pendingWrite struct {
	path string
	// busy is a one-slot semaphore. A chunk holds a slot from its admission
	// until it returns, so one chunk of a write is active at a time while
	// chunks of other writes and other guest calls are not blocked. A chunk
	// guards ranges and completed while it holds the slot.
	busy      chan struct{}
	ranges    []writeRange // Sorted by offset, with touching ranges merged.
	completed *completedWrite
}

func newPendingWrite(path string) *pendingWrite {
	return &pendingWrite{path: path, busy: make(chan struct{}, 1)}
}

// writeContextError maps an ended request context to the Connect code that
// sandrun-api returns: canceled or deadline_exceeded. It returns nil while the
// request is live.
func writeContextError(ctx context.Context) error {
	err := ctx.Err()
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, err)
	default:
		return connect.NewError(connect.CodeCanceled, err)
	}
}

type writeRange struct {
	offset int64
	data   []byte
}

func (r writeRange) end() int64 {
	return r.offset + int64(len(r.data))
}

// stageChunk checks every overlap before changing the staged bytes.
func (w *pendingWrite) stageChunk(offset int64, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	end := offset + int64(len(data))
	first := sort.Search(len(w.ranges), func(i int) bool { return w.ranges[i].end() >= offset })
	next := first
	for next < len(w.ranges) && w.ranges[next].offset <= end {
		r := w.ranges[next]
		lo, hi := max(offset, r.offset), min(end, r.end())
		if lo < hi && !bytes.Equal(data[lo-offset:hi-offset], r.data[lo-r.offset:hi-r.offset]) {
			return connect.NewError(connect.CodeFailedPrecondition, errors.New("chunk overlaps written bytes with different content"))
		}
		next++
	}

	if first == next {
		w.ranges = slices.Insert(w.ranges, first, writeRange{offset: offset, data: slices.Clone(data)})
		return nil
	}
	merged := writeRange{offset: offset}
	if head := w.ranges[first]; head.offset <= offset {
		if head.end() >= end {
			return nil
		}
		// Reuse the buffer when a chunk extends the range on the right.
		merged = head
	}
	merged.data = append(merged.data, data[merged.end()-offset:]...)
	if tail := w.ranges[next-1]; tail.end() > end {
		merged.data = append(merged.data, tail.data[end-tail.offset:]...)
	}
	w.ranges = slices.Replace(w.ranges, first, next, merged)
	return nil
}

type completedWrite struct {
	mode     uint32
	digest   [sha256.Size]byte
	response *sandrunv1.WriteDevSessionFileResponse
}

type readSnapshot struct {
	organizationID string
	devSessionID   string
	path           string
	data           []byte
}

// sessionExecs tracks the commands admitted to one dev session. Server.mu
// serializes admission and cancellation.
type sessionExecs struct {
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	// groups holds the groups of the scope that are still registered, from
	// the process start until the exec finishes draining its output. guest.mu
	// guards it.
	groups map[*execGroup]struct{}
}

// stopSessionGroups kills the still-registered groups of the given scopes. A
// foreground process that already exited leaves no context watcher to do it
// while a descendant holds the output pipes open. Groups of finished execs are
// no longer registered and stay alone. Call it without holding guest.mu.
func (g *guest) stopSessionGroups(scopes ...*sessionExecs) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, execs := range scopes {
		for group := range execs.groups {
			group.close()
		}
	}
}

type guest struct {
	s                *Server
	ctx              context.Context
	cancel           context.CancelFunc
	mu               sync.Mutex
	closed           bool
	execs            map[string]*proc // nil after expiry; see lookupExecLocked
	activeExecGroups map[*execGroup]struct{}
	writes           map[writeKey]*pendingWrite
	requests         []*sandrunv1.ExecDevSessionRequest
	// snapshots holds the first snapshot bound to each read_id.
	snapshots map[string]readSnapshot
	reads     []*sandrunv1.ReadDevSessionFileRequest
	wg        sync.WaitGroup

	// afterExecAdmitted is a test hook called without locks before command setup.
	afterExecAdmitted func()
	// afterSnapshotMiss is a test hook called without locks after a read finds
	// no snapshot bound to its read_id and before the post-read recheck. Guard
	// it with mu. It is nil outside tests.
	afterSnapshotMiss func(id string)

	// armExecTimeout is a test seam for the request timeout. When it is set,
	// start calls it instead of time.AfterFunc, after the process started and
	// with the started command. It must return a stop function for the timer
	// and may call fire at any time, once or never, to deliver the deadline.
	// Tests use it to check that the timer arms after the process start and to
	// deliver the deadline only when the command reached the state under test.
	armExecTimeout func(cmd *exec.Cmd, timeout time.Duration, fire func()) (stop func() bool)

	// resolveExecAnchor is a test seam for the process group anchor lookup on
	// Linux and macOS. It is nil outside tests, which use it to simulate a
	// host without a usable anchor program.
	resolveExecAnchor func() (string, error)

	// execDrainDelay is a test seam for how long a command drains its output
	// after the direct process exits. When it is zero, the fake drains for
	// execOutputDrainDelay, the documented one second. Tests set it before they
	// start commands, to hold a drain pending until a deletion or Close stops
	// the process group. It is zero outside tests.
	execDrainDelay time.Duration
}

// execOutputDrainDelay is how long the fake drains the output of a command
// after its direct process exits, even if a descendant keeps a pipe open.
const execOutputDrainDelay = time.Second

// execRetention is how long the output and the result of an exec stay after
// the command ends, like execlog.Retention of the OwnSand agent.
const execRetention = 10 * time.Minute

func newGuest(s *Server) *guest {
	ctx, cancel := context.WithCancel(context.Background())
	return &guest{
		s: s, ctx: ctx, cancel: cancel,
		execs:            map[string]*proc{},
		activeExecGroups: map[*execGroup]struct{}{},
		writes:           map[writeKey]*pendingWrite{},
		snapshots:        map[string]readSnapshot{},
	}
}

func (g *guest) close() {
	g.mu.Lock()
	g.closed = true
	for group := range g.activeExecGroups {
		group.close()
	}
	g.cancel()
	g.mu.Unlock()
	g.wg.Wait()
}

// proc is one exec. Its output and result outlive every stream.
type proc struct {
	session string
	execID  string
	mu      sync.Mutex
	changed chan struct{}
	start   time.Time
	out     [2]outBuf // stdout, stderr
	final   *sandrunv1.DevSessionExecEvent
	end     time.Time // when final was set
	keep    int
}

type outBuf struct {
	base int64 // stream offset of data[0]
	data []byte
}

func (p *proc) notifyLocked() {
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *proc) append(i int, b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	o := &p.out[i]
	o.data = append(o.data, b...)
	if p.keep > 0 && len(o.data) > p.keep {
		drop := len(o.data) - p.keep
		o.data = slices.Clone(o.data[drop:])
		o.base += int64(drop)
	}
	p.notifyLocked()
}

func (p *proc) finish(ev *sandrunv1.DevSessionExecEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.final = ev
	p.end = time.Now()
	p.notifyLocked()
}

// expired reports whether the result of an ended exec is past execRetention.
func (p *proc) expired() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.final != nil && time.Since(p.end) >= execRetention
}

// lookupExecLocked returns the exec of id. used reports whether id was admitted
// before. An expired exec loses its output and its result, and p is then nil,
// but its id stays used so that the command cannot run again. Streams that
// already serve the exec keep it and finish. Call it with g.mu held.
func (g *guest) lookupExecLocked(id string) (p *proc, used bool) {
	p, used = g.execs[id]
	if p != nil && p.expired() {
		g.execs[id] = nil
		p = nil
	}
	return p, used
}

// admitExec registers the command before either deletion or Close can wait.
func (g *guest) admitExec(ds *sandrunv1.DevSession, req *sandrunv1.ExecDevSessionRequest, execID string) (*proc, *sessionExecs, error) {
	s := g.s
	s.mu.Lock()
	defer s.mu.Unlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil, nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the fake guest is closed"))
	}
	id := ds.GetDevSessionId()
	// BeforeExec runs outside the lock. Recheck the state at admission.
	if _, err := s.runningSessionLocked(ds.GetOrganizationId(), id); err != nil {
		return nil, nil, err
	}
	if p, used := g.lookupExecLocked(execID); p != nil {
		return nil, nil, connect.NewError(connect.CodeAlreadyExists, errors.New("the exec_id is in use"))
	} else if used {
		// Like the OwnSand agent for a retry after it dropped the result.
		return nil, nil, connect.NewError(connect.CodeNotFound, errors.New("the exec result is no longer kept; its outcome is unknown"))
	}
	execs := s.sessionExecs[id]
	if execs == nil {
		ctx, cancel := context.WithCancel(g.ctx)
		execs = &sessionExecs{ctx: ctx, cancel: cancel, groups: map[*execGroup]struct{}{}}
		s.sessionExecs[id] = execs
	} else if execs.ctx.Err() != nil {
		return nil, nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the dev session is stopping"))
	}
	p := &proc{session: id, execID: execID, changed: make(chan struct{}), start: time.Now(), keep: s.OutputKeepBytes}
	g.execs[execID] = p
	g.requests = append(g.requests, proto.CloneOf(req))
	execs.wg.Add(1)
	g.wg.Add(1)
	return p, execs, nil
}

// start starts a local process for the exec request.
func (g *guest) start(ds *sandrunv1.DevSession, req *sandrunv1.ExecDevSessionRequest, execID string) (*proc, error) {
	p, execs, err := g.admitExec(ds, req, execID)
	if err != nil {
		return nil, err
	}
	if g.afterExecAdmitted != nil {
		g.afterExecAdmitted()
	}
	done := func() {
		execs.wg.Done()
		g.wg.Done()
	}
	dir := ds.GetWorkspacePath()
	if wd := req.GetWorkingDirectory(); wd != "" {
		dir = guestPath(ds, wd)
	}
	failed := func(reason sandrunv1.ExecFailureReason, msg string) (*proc, error) {
		p.finish(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Failed{Failed: &sandrunv1.DevSessionExecFailed{Reason: reason, Message: msg}}})
		done()
		return p, nil
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return failed(sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_WORKING_DIRECTORY_INVALID, "the working directory does not exist")
	}
	// The request timeout limits how long the command runs, as in the
	// guest helper, so it starts after the process starts. A timeout that
	// is shorter than a slow process start then stops the command with a
	// timed-out exit and does not fail the start. The timeout cancels ctx
	// with the cause context.DeadlineExceeded.
	ctx, cancel := context.WithCancelCause(execs.ctx)
	cmd := newExecCommand(ctx, req.GetCommand(), req.GetEnv())
	group := new(execGroup)
	if g.resolveExecAnchor != nil {
		group.useAnchorResolver(g.resolveExecAnchor)
	}
	var timedOut bool
	cmd.Cancel = func() error {
		g.mu.Lock()
		defer g.mu.Unlock()
		deadline := errors.Is(context.Cause(ctx), context.DeadlineExceeded)
		err := group.cancel(deadline)
		timedOut = deadline && err == nil
		return err
	}
	cmd.Dir = dir
	cmd.Stdout = writerFunc(func(b []byte) (int, error) { p.append(0, b); return len(b), nil })
	cmd.Stderr = writerFunc(func(b []byte) (int, error) { p.append(1, b); return len(b), nil })
	cmd.WaitDelay = execOutputDrainDelay
	if g.execDrainDelay > 0 {
		cmd.WaitDelay = g.execDrainDelay
	}
	// Close and session deletion either see the started group or cancels its context before Start.
	g.mu.Lock()
	err = group.start(ctx, cmd)
	if err == nil {
		g.activeExecGroups[group] = struct{}{}
		execs.groups[group] = struct{}{}
	}
	g.mu.Unlock()
	if err != nil {
		group.release()
		cancel(nil)
		var anchorErr *execAnchorError
		switch {
		case errors.As(err, &anchorErr):
			// A fixture setup failure, not a problem with the requested program.
			return failed(sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER, err.Error())
		case errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist):
			return failed(sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND, "the program does not exist")
		case errors.Is(err, fs.ErrPermission):
			return failed(sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_PERMISSION_DENIED, "the program cannot run")
		}
		return failed(sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER, err.Error())
	}
	stopTimeout := func() bool { return false }
	if t := req.GetTimeout(); t != nil {
		fire := func() { cancel(context.DeadlineExceeded) }
		if g.armExecTimeout != nil {
			stopTimeout = g.armExecTimeout(cmd, t.AsDuration(), fire)
		} else {
			stopTimeout = time.AfterFunc(t.AsDuration(), fire).Stop
		}
	}
	go func() {
		defer done()
		defer cancel(nil)
		defer stopTimeout()
		// Wait joins Cmd.Cancel, but Close can still signal during output drain.
		_ = cmd.Wait()
		g.mu.Lock()
		delete(g.activeExecGroups, group)
		delete(execs.groups, group)
		g.mu.Unlock()
		group.release()
		p.finish(execWaitEvent(cmd.ProcessState, timedOut, time.Now()))
	}()
	return p, nil
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// chunkLimit bounds one output event of the fake.
const chunkLimit = 32 << 10

// serve sends the events of p from the given offsets until the final
// event, the end of ctx, or the stream event limit.
func (g *guest) serve(ctx context.Context, p *proc, so, se int64, send func(*sandrunv1.DevSessionExecEvent) error) error {
	limit := g.s.ExecStreamEventLimit
	sent := 0
	sendEvent := func(ev *sandrunv1.DevSessionExecEvent) (stop bool, err error) {
		if err := send(ev); err != nil {
			return true, err
		}
		sent++
		return limit > 0 && sent >= limit, nil
	}
	if stop, err := sendEvent(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Started{Started: &sandrunv1.DevSessionExecStarted{ExecId: p.execID, StartTime: timestamppb.New(p.start)}}}); stop {
		return err
	}
	offs := [2]int64{so, se}
	p.mu.Lock()
	if offs[0] < p.out[0].base || offs[1] < p.out[1].base {
		offs[0] = max(offs[0], p.out[0].base)
		offs[1] = max(offs[1], p.out[1].base)
		p.mu.Unlock()
		if stop, err := sendEvent(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_OutputTruncated{OutputTruncated: &sandrunv1.DevSessionExecOutputTruncated{StdoutOffset: offs[0], StderrOffset: offs[1]}}}); stop {
			return err
		}
	} else {
		p.mu.Unlock()
	}
	for {
		p.mu.Lock()
		var ev *sandrunv1.DevSessionExecEvent
		for i := range 2 {
			o := &p.out[i]
			if offs[i] < o.base {
				// The kept output moved past this stream.
				offs[0] = max(offs[0], p.out[0].base)
				offs[1] = max(offs[1], p.out[1].base)
				ev = &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_OutputTruncated{OutputTruncated: &sandrunv1.DevSessionExecOutputTruncated{StdoutOffset: offs[0], StderrOffset: offs[1]}}}
				break
			}
			end := o.base + int64(len(o.data))
			if offs[i] < end {
				from := offs[i] - o.base
				to := min(int64(len(o.data)), from+chunkLimit)
				chunk := &sandrunv1.DevSessionExecOutput{Offset: offs[i], Data: slices.Clone(o.data[from:to])}
				offs[i] += to - from
				if i == 0 {
					ev = &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stdout{Stdout: chunk}}
				} else {
					ev = &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stderr{Stderr: chunk}}
				}
				break
			}
		}
		final := p.final
		wait := p.changed
		p.mu.Unlock()
		switch {
		case ev != nil:
		case final != nil:
			_, err := sendEvent(final)
			return err
		default:
			select {
			case <-ctx.Done():
				return nil
			case <-wait:
				continue
			}
		}
		if stop, err := sendEvent(ev); stop {
			return err
		}
	}
}
