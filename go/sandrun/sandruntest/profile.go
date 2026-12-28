// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"context"
	"errors"
	"slices"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// AddDevSessionProfile adds a DEV_SESSION runner profile. workspace is a
// local absolute directory (see the package comment).
func (s *Server) AddDevSessionProfile(orgID, name string, os sandrunv1.GuestOs, workspace string) *sandrunv1.RunnerProfile {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := &sandrunv1.RunnerProfile{
		RunnerProfileId: s.newID(),
		OrganizationId:  orgID,
		Name:            name,
		WorkloadKind:    sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION,
		WorkspacePath:   workspace,
		GuestOs:         os,
		Source:          &sandrunv1.RunnerProfile_BaseImage{BaseImage: os},
		Resources:       &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 4096, DiskGib: 32},
		NetworkMode:     sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND,
		IdleTtl:         durationpb.New(time.Hour),
		MaxTtl:          durationpb.New(24 * time.Hour),
		Priority:        sandrunv1.Priority_PRIORITY_NORMAL,
		MaxQueueWait:    durationpb.New(30 * time.Minute),
		CreateTime:      timestamppb.Now(),
		UpdateTime:      timestamppb.Now(),
	}
	s.profiles = append(s.profiles, p)
	return proto.CloneOf(p)
}

type profileService struct {
	sandrunv1connect.UnimplementedRunnerProfileServiceHandler
	s *Server
}

func (p *profileService) ListRunnerProfiles(_ context.Context, req *connect.Request[sandrunv1.ListRunnerProfilesRequest]) (*connect.Response[sandrunv1.ListRunnerProfilesResponse], error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	if _, err := p.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	kind := req.Msg.GetWorkloadKind()
	if err := definedListEnum("workload_kind", "WorkloadKind", kind, sandrunv1.WorkloadKind_name); err != nil {
		return nil, err
	}
	var mine []*sandrunv1.RunnerProfile
	for _, it := range p.s.profiles {
		if it.GetOrganizationId() == req.Msg.GetOrganizationId() &&
			(kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_UNSPECIFIED || kind == it.GetWorkloadKind()) {
			mine = append(mine, it)
		}
	}
	items, next, err := pageByID(mine, (*sandrunv1.RunnerProfile).GetRunnerProfileId, req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	res := &sandrunv1.ListRunnerProfilesResponse{NextPageToken: next}
	for _, it := range items {
		res.Profiles = append(res.Profiles, proto.CloneOf(it))
	}
	return connect.NewResponse(res), nil
}

func (p *profileService) GetRunnerProfile(_ context.Context, req *connect.Request[sandrunv1.GetRunnerProfileRequest]) (*connect.Response[sandrunv1.GetRunnerProfileResponse], error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	if _, err := p.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	id, err := requireRunnerProfileID(req.Msg.GetRunnerProfileId())
	if err != nil {
		return nil, err
	}
	for _, it := range p.s.profiles {
		if it.GetOrganizationId() == req.Msg.GetOrganizationId() && it.GetRunnerProfileId() == id {
			return connect.NewResponse(&sandrunv1.GetRunnerProfileResponse{Profile: proto.CloneOf(it)}), nil
		}
	}
	return nil, notFound("runner profile")
}

func (p *profileService) CreateRunnerProfile(_ context.Context, req *connect.Request[sandrunv1.CreateRunnerProfileRequest]) (*connect.Response[sandrunv1.CreateRunnerProfileResponse], error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	if _, err := p.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	in := req.Msg.GetProfile()
	// Workaround: sandrun-api cannot start Windows runners, so it rejects a
	// WINDOWS profile before it checks any other profile field. This repeats
	// that rule and its text (profile.Rules.CheckGuestOS) because this
	// Apache-2.0 package cannot import the FSL-1.1-ALv2 server package.
	// AllowWindowsGuests affects only CreateDevSession. Remove the check when
	// sandrun-api accepts WINDOWS runner profiles.
	if in.GetGuestOs() == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid guest_os: WINDOWS runner profiles are not supported yet: "+
			"OwnSand Windows guests require NONE networking, but SandRun requires OUTBOUND. Select LINUX or MACOS and a matching source."))
	}
	if in.GetName() == "" || in.GetWorkloadKind() == sandrunv1.WorkloadKind_WORKLOAD_KIND_UNSPECIFIED || in.GetGuestOs() == sandrunv1.GuestOs_GUEST_OS_UNSPECIFIED {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("name, workload_kind and guest_os are required"))
	}
	if err := validateRunnerProfileName(in.GetName()); err != nil {
		return nil, err
	}
	if err := definedListEnum("workload_kind", "WorkloadKind", in.GetWorkloadKind(), sandrunv1.WorkloadKind_name); err != nil {
		return nil, err
	}
	if in.GetWorkloadKind() != sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB && in.GetWorkloadKind() != sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid workload_kind: must be GITHUB_JOB or DEV_SESSION"))
	}
	if in.GetAgentIntegrationId() != "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid agent_integration_id: must be absent"))
	}
	if err := definedListEnum("guest_os", "GuestOs", in.GetGuestOs(), sandrunv1.GuestOs_name); err != nil {
		return nil, err
	}
	pr := proto.CloneOf(in)
	if pr.GetPriority() == sandrunv1.Priority_PRIORITY_UNSPECIFIED {
		pr.Priority = defaultProfilePriority(pr.GetWorkloadKind())
	}
	pr.RunnerProfileId = p.s.newID()
	pr.OrganizationId = req.Msg.GetOrganizationId()
	pr.CreateTime = timestamppb.Now()
	pr.UpdateTime = pr.CreateTime
	p.s.profiles = append(p.s.profiles, pr)
	return connect.NewResponse(&sandrunv1.CreateRunnerProfileResponse{Profile: proto.CloneOf(pr)}), nil
}

// defaultProfilePriority is the priority of a new runner profile that sets none.
// It repeats the sandrun-api rule (GitHub jobs run at HIGH, other workloads at
// NORMAL) because this Apache-2.0 package cannot import the FSL-1.1-ALv2 server
// package. Remove the copy if the rule moves to a shared Apache-2.0 package.
func defaultProfilePriority(kind sandrunv1.WorkloadKind) sandrunv1.Priority {
	if kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB {
		return sandrunv1.Priority_PRIORITY_HIGH
	}
	return sandrunv1.Priority_PRIORITY_NORMAL
}

func (p *profileService) DeleteRunnerProfile(_ context.Context, req *connect.Request[sandrunv1.DeleteRunnerProfileRequest]) (*connect.Response[sandrunv1.DeleteRunnerProfileResponse], error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	if _, err := p.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	id, err := requireRunnerProfileID(req.Msg.GetRunnerProfileId())
	if err != nil {
		return nil, err
	}
	n := len(p.s.profiles)
	p.s.profiles = slices.DeleteFunc(p.s.profiles, func(x *sandrunv1.RunnerProfile) bool {
		return x.GetOrganizationId() == req.Msg.GetOrganizationId() && x.GetRunnerProfileId() == id
	})
	if len(p.s.profiles) == n {
		return nil, notFound("runner profile")
	}
	p.s.endQueuedWorkForProfileLocked(req.Msg.GetOrganizationId(), id)
	return connect.NewResponse(&sandrunv1.DeleteRunnerProfileResponse{}), nil
}

// endQueuedWorkForProfileLocked cancels the queued dev sessions and seeded
// requests of a deleted runner profile with end reason PROFILE_DELETED, as
// sandrun-api does. Only QUEUED work ends: STARTING and RUNNING work keeps its
// state, and work of other profiles and organizations is untouched. The caller
// holds s.mu.
func (s *Server) endQueuedWorkForProfileLocked(org, profileID string) {
	queued := sandrunv1.RequestState_REQUEST_STATE_QUEUED
	for _, record := range s.sessions {
		x := record.session
		if x.GetOrganizationId() == org && x.GetRunnerProfileId() == profileID && x.GetState() == queued {
			endQueuedSessionLocked(x, sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED)
		}
	}
	for _, r := range s.requests {
		if r.GetOrganizationId() == org && r.GetRunnerProfileId() == profileID && r.GetState() == queued {
			r.State = sandrunv1.RequestState_REQUEST_STATE_CANCELED
			r.EndReason = sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED
			r.EndedAt = timestamppb.Now()
		}
	}
}
