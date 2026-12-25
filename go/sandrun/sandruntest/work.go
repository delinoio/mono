// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// AddRequest seeds a work request. A dev session with the same organization
// and ID takes precedence.
func (s *Server) AddRequest(r *sandrunv1.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, proto.CloneOf(r))
}

// AddRunner seeds a runner.
func (s *Server) AddRunner(r *sandrunv1.Runner) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runners = append(s.runners, proto.CloneOf(r))
}

// AddDevice seeds the capacity view.
func (s *Server) AddDevice(d *sandrunv1.DeviceCapacity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices = append(s.devices, proto.CloneOf(d))
}

type workService struct {
	sandrunv1connect.UnimplementedWorkServiceHandler
	s *Server
}

// workRequestLocked projects the session as a work request. The timestamps
// still belong to the session, so callers clone the result before releasing mu.
func (record *devSessionRecord) workRequestLocked() *sandrunv1.Request {
	ds := record.session
	return &sandrunv1.Request{
		RequestId:       ds.GetDevSessionId(),
		OrganizationId:  ds.GetOrganizationId(),
		RunnerProfileId: ds.GetRunnerProfileId(),
		OwnerUserId:     ds.GetOwnerUserId(),
		Kind:            sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION,
		Priority:        record.priority,
		State:           ds.GetState(),
		EndReason:       ds.GetEndReason(),
		QueuedAt:        ds.GetQueuedAt(),
		StartedAt:       ds.GetStartedAt(),
		EndedAt:         ds.GetEndedAt(),
		RunnerId:        ds.GetRunnerId(),
	}
}

// organizationRequestsLocked combines session and seeded requests before callers filter them.
func (s *Server) organizationRequestsLocked(orgID string) []*sandrunv1.Request {
	var sessionRequests []*sandrunv1.Request
	sessionIDs := make(map[string]struct{})
	for _, record := range s.sessions {
		if ds := record.session; ds.GetOrganizationId() == orgID {
			sessionIDs[ds.GetDevSessionId()] = struct{}{}
			sessionRequests = append(sessionRequests, record.workRequestLocked())
		}
	}
	var requests []*sandrunv1.Request
	for _, r := range s.requests {
		if _, shadowed := sessionIDs[r.GetRequestId()]; r.GetOrganizationId() == orgID && !shadowed {
			requests = append(requests, r)
		}
	}
	return append(requests, sessionRequests...)
}

func (s *Server) findSeededRequestLocked(orgID, id string) *sandrunv1.Request {
	for _, r := range s.requests {
		if r.GetOrganizationId() == orgID && r.GetRequestId() == id {
			return r
		}
	}
	return nil
}

func terminalRunner(st sandrunv1.RunnerState) bool {
	return st == sandrunv1.RunnerState_RUNNER_STATE_DELETED || st == sandrunv1.RunnerState_RUNNER_STATE_FAILED
}

func terminalRequest(st sandrunv1.RequestState) bool {
	switch st {
	case sandrunv1.RequestState_REQUEST_STATE_ENDED, sandrunv1.RequestState_REQUEST_STATE_CANCELED,
		sandrunv1.RequestState_REQUEST_STATE_EXPIRED, sandrunv1.RequestState_REQUEST_STATE_FAILED:
		return true
	}
	return false
}

var openRequestStates = []sandrunv1.RequestState{
	sandrunv1.RequestState_REQUEST_STATE_QUEUED,
	sandrunv1.RequestState_REQUEST_STATE_STARTING,
	sandrunv1.RequestState_REQUEST_STATE_RUNNING,
	sandrunv1.RequestState_REQUEST_STATE_PAUSING,
	sandrunv1.RequestState_REQUEST_STATE_PAUSED,
	sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED,
	sandrunv1.RequestState_REQUEST_STATE_RESUMING,
}

var openRunnerStates = []sandrunv1.RunnerState{
	sandrunv1.RunnerState_RUNNER_STATE_CREATING,
	sandrunv1.RunnerState_RUNNER_STATE_PREPARING,
	sandrunv1.RunnerState_RUNNER_STATE_WARM,
	sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK,
	sandrunv1.RunnerState_RUNNER_STATE_BUSY,
	sandrunv1.RunnerState_RUNNER_STATE_DELETING,
}

func (w *workService) ListRequests(_ context.Context, req *connect.Request[sandrunv1.ListRequestsRequest]) (*connect.Response[sandrunv1.ListRequestsResponse], error) {
	m := req.Msg
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	if _, err := w.s.requireOrg(m.GetOrganizationId()); err != nil {
		return nil, err
	}
	profileID, err := normalizeListProfileID(m.GetRunnerProfileId())
	if err != nil {
		return nil, err
	}
	kind := m.GetKind()
	if err := definedListEnum("kind", "WorkloadKind", kind, sandrunv1.WorkloadKind_name); err != nil {
		return nil, err
	}
	states, err := listStates(m.GetStates(), openRequestStates, m.GetIncludeEnded(), "RequestState", sandrunv1.RequestState_name)
	if err != nil {
		return nil, err
	}
	var mine []*sandrunv1.Request
	for _, r := range w.s.organizationRequestsLocked(m.GetOrganizationId()) {
		if profileID != "" && r.GetRunnerProfileId() != profileID {
			continue
		}
		if kind != sandrunv1.WorkloadKind_WORKLOAD_KIND_UNSPECIFIED && r.GetKind() != kind {
			continue
		}
		if len(states) > 0 && !slices.Contains(states, r.GetState()) {
			continue
		}
		mine = append(mine, r)
	}
	slices.SortStableFunc(mine, compareListRequests)
	// Mirror the production activeOnly rule: explicit or default states that
	// are all open. Such listings continue from a sort-key token.
	activeOnly := len(states) > 0 && !slices.ContainsFunc(states, func(state sandrunv1.RequestState) bool {
		return !slices.Contains(openRequestStates, state)
	})
	var items []*sandrunv1.Request
	var next string
	if activeOnly {
		items, next, err = pageActiveRequests(mine, m.GetPageSize(), m.GetPageToken())
	} else {
		items, next, err = page(mine, m.GetPageSize(), m.GetPageToken())
	}
	if err != nil {
		return nil, err
	}
	res := &sandrunv1.ListRequestsResponse{NextPageToken: next}
	for _, it := range items {
		res.Requests = append(res.Requests, proto.CloneOf(it))
	}
	return connect.NewResponse(res), nil
}

func (w *workService) GetRequest(_ context.Context, req *connect.Request[sandrunv1.GetRequestRequest]) (*connect.Response[sandrunv1.GetRequestResponse], error) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	if _, err := w.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	orgID, id := req.Msg.GetOrganizationId(), req.Msg.GetRequestId()
	if ds := w.s.findSessionLocked(orgID, id); ds != nil {
		return connect.NewResponse(&sandrunv1.GetRequestResponse{Request: proto.CloneOf(ds.workRequestLocked())}), nil
	}
	r := w.s.findSeededRequestLocked(orgID, id)
	if r == nil {
		return nil, notFound("request")
	}
	return connect.NewResponse(&sandrunv1.GetRequestResponse{Request: proto.CloneOf(r)}), nil
}

func (w *workService) CancelRequest(_ context.Context, req *connect.Request[sandrunv1.CancelRequestRequest]) (*connect.Response[sandrunv1.CancelRequestResponse], error) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	if _, err := w.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	orgID, id := req.Msg.GetOrganizationId(), req.Msg.GetRequestId()
	ds := w.s.findSessionLocked(orgID, id)
	var r *sandrunv1.Request
	if ds != nil {
		r = ds.workRequestLocked()
	} else {
		r = w.s.findSeededRequestLocked(orgID, id)
	}
	if r == nil {
		return nil, notFound("request")
	}
	if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the request is not queued"))
	}
	// Mirror the server: a requeue increments the count, so a mismatch means
	// the confirmation targeted an earlier attempt.
	if req.Msg.ExpectedStartAttempts != nil && r.GetStartAttempts() != req.Msg.GetExpectedStartAttempts() {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the request start attempts changed since the confirmation"))
	}
	if ds != nil {
		cancelQueuedSessionLocked(ds.session)
		r = ds.workRequestLocked()
	} else {
		r.State = sandrunv1.RequestState_REQUEST_STATE_CANCELED
		r.EndReason = sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER
		r.EndedAt = timestamppb.Now()
	}
	return connect.NewResponse(&sandrunv1.CancelRequestResponse{Request: proto.CloneOf(r)}), nil
}

func (w *workService) ListRunners(_ context.Context, req *connect.Request[sandrunv1.ListRunnersRequest]) (*connect.Response[sandrunv1.ListRunnersResponse], error) {
	m := req.Msg
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	if _, err := w.s.requireOrg(m.GetOrganizationId()); err != nil {
		return nil, err
	}
	profileID, err := normalizeListProfileID(m.GetRunnerProfileId())
	if err != nil {
		return nil, err
	}
	states, err := listStates(m.GetStates(), openRunnerStates, m.GetIncludeEnded(), "RunnerState", sandrunv1.RunnerState_name)
	if err != nil {
		return nil, err
	}
	var mine []*sandrunv1.Runner
	for _, r := range w.s.runners {
		if r.GetOrganizationId() != m.GetOrganizationId() || (profileID != "" && r.GetRunnerProfileId() != profileID) {
			continue
		}
		if len(states) > 0 && !slices.Contains(states, r.GetState()) {
			continue
		}
		mine = append(mine, r)
	}
	// Order by runner ID so pages do not depend on the order of AddRunner calls.
	slices.SortFunc(mine, func(a, b *sandrunv1.Runner) int {
		return cmp.Compare(a.GetRunnerId(), b.GetRunnerId())
	})
	items, next, err := page(mine, m.GetPageSize(), m.GetPageToken())
	if err != nil {
		return nil, err
	}
	res := &sandrunv1.ListRunnersResponse{NextPageToken: next}
	for _, it := range items {
		res.Runners = append(res.Runners, proto.CloneOf(it))
	}
	return connect.NewResponse(res), nil
}

func (w *workService) GetRunner(_ context.Context, req *connect.Request[sandrunv1.GetRunnerRequest]) (*connect.Response[sandrunv1.GetRunnerResponse], error) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	if _, err := w.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	for _, r := range w.s.runners {
		if r.GetOrganizationId() == req.Msg.GetOrganizationId() && r.GetRunnerId() == req.Msg.GetRunnerId() {
			return connect.NewResponse(&sandrunv1.GetRunnerResponse{Runner: proto.CloneOf(r)}), nil
		}
	}
	return nil, notFound("runner")
}

func (w *workService) GetCapacity(_ context.Context, req *connect.Request[sandrunv1.GetCapacityRequest]) (*connect.Response[sandrunv1.GetCapacityResponse], error) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	if _, err := w.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	res := &sandrunv1.GetCapacityResponse{}
	for _, d := range w.s.devices {
		res.Devices = append(res.Devices, proto.CloneOf(d))
	}
	return connect.NewResponse(res), nil
}
