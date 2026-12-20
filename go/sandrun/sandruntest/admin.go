// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// AddOrganization adds an organization whose owner is the server's user and
// returns a copy of it. Changing the copy does not change the server's state.
func (s *Server) AddOrganization(name string) *sandrunv1.Organization {
	s.mu.Lock()
	defer s.mu.Unlock()
	return proto.CloneOf(s.addOrgLocked(name))
}

func (s *Server) addOrgLocked(name string) *sandrunv1.Organization {
	o := &sandrunv1.Organization{
		OrganizationId: s.newID(),
		Name:           name,
		CreateTime:     timestamppb.Now(),
		CallerRole:     sandrunv1.Role_ROLE_OWNER,
		Settings:       &sandrunv1.OrganizationSettings{},
	}
	s.orgs = append(s.orgs, o)
	s.members[o.GetOrganizationId()] = []*sandrunv1.Member{{
		OrganizationId: o.GetOrganizationId(), UserId: s.UserID, Role: sandrunv1.Role_ROLE_OWNER,
		DisplayName: "Test User", JoinTime: timestamppb.Now(),
	}}
	return o
}

// AddMember adds a member with the given user ID and role to an organization.
// It returns false when the organization is unknown. The server treats only its
// own user, the seeded owner, as the caller of owner-only rules.
func (s *Server) AddMember(orgID, userID string, role sandrunv1.Role) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.members[orgID]; !ok {
		return false
	}
	s.members[orgID] = append(s.members[orgID], &sandrunv1.Member{
		OrganizationId: orgID, UserId: userID, Role: role, JoinTime: timestamppb.Now(),
	})
	return true
}

// Organizations returns copies of the organizations.
func (s *Server) Organizations() []*sandrunv1.Organization {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*sandrunv1.Organization, 0, len(s.orgs))
	for _, o := range s.orgs {
		out = append(out, proto.CloneOf(o))
	}
	return out
}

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

// watchQueue is protected by Server.mu. A closed ready channel signals that
// events are available for watches to compete for under that lock.
type watchQueue struct {
	events []*sandrunv1.WatchQueueResponse
	ready  chan struct{}
}

// SendQueueEvent queues a request or runner update for one WatchQueue stream
// of the event's organization. Updates with no organization ID are ignored.
// Other event types are queued for any one WatchQueue stream.
func (s *Server) SendQueueEvent(ev *sandrunv1.WatchQueueResponse) {
	var orgID string
	switch event := ev.GetEvent().(type) {
	case *sandrunv1.WatchQueueResponse_Request:
		if event != nil {
			orgID = event.Request.GetOrganizationId()
		}
	case *sandrunv1.WatchQueueResponse_Runner:
		if event != nil {
			orgID = event.Runner.GetOrganizationId()
		}
	default:
		s.enqueueWatchEvent("", ev)
		return
	}
	if orgID != "" {
		s.enqueueWatchEvent(orgID, ev)
	}
}

func (s *Server) enqueueWatchEvent(orgID string, ev *sandrunv1.WatchQueueResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.queueByOrg == nil {
		return // The server has shut down.
	}
	queue := s.watchQueueLocked(orgID)
	queue.events = append(queue.events, proto.CloneOf(ev))
	if len(queue.events) == 1 {
		close(queue.ready)
	}
}

func (s *Server) watchQueueLocked(orgID string) *watchQueue {
	if orgID == "" {
		return &s.unscopedQueue
	}
	queue := s.queueByOrg[orgID]
	if queue == nil {
		queue = &watchQueue{ready: make(chan struct{})}
		s.queueByOrg[orgID] = queue
	}
	return queue
}

func (s *Server) watchQueuesReady(orgID string) (scoped, unscoped <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.queueByOrg == nil {
		return nil, nil
	}
	return s.watchQueueLocked(orgID).ready, s.unscopedQueue.ready
}

func (s *Server) dequeueWatchEvent(ctx context.Context, orgID string) (*sandrunv1.WatchQueueResponse, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || s.queueByOrg == nil {
		return nil, false
	}
	queue := s.watchQueueLocked(orgID)
	if len(queue.events) == 0 {
		return nil, false
	}
	event := queue.events[0]
	queue.events[0] = nil
	queue.events = queue.events[1:]
	if len(queue.events) == 0 {
		queue.events = nil
		queue.ready = make(chan struct{})
	}
	return event, true
}

// OwnSandLink returns the stored link of an organization and the API key
// that SetOwnSandLink received, for credential input tests.
func (s *Server) OwnSandLink(orgID string) (*sandrunv1.OwnSandLink, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.links[orgID]
	if l == nil {
		return nil, ""
	}
	return proto.CloneOf(l), s.linkKeys[orgID]
}

// Integrations returns the agent integrations with the credentials of
// their last create or update request.
func (s *Server) Integrations() ([]*sandrunv1.AgentIntegration, []*sandrunv1.CreateAgentIntegrationRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*sandrunv1.AgentIntegration, 0, len(s.integration))
	for _, i := range s.integration {
		out = append(out, proto.CloneOf(i))
	}
	return out, cloneMessages(s.integrationReqs)
}

// Name limits of sandrun-api.
const (
	maxOrganizationNameLength = 100
	maxAPIKeyNameLength       = 64
)

// validateDisplayName applies the display name rules of sandrun-api: 1 to
// maxChars characters of valid UTF-8, not only white space, without C0, DEL or
// C1 control characters. It does not trim the name.
func validateDisplayName(field, name string, maxChars int) error {
	invalid := func(format string, args ...any) error {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid "+field+": "+format, args...))
	}
	if strings.TrimSpace(name) == "" {
		return invalid("is required")
	}
	if !utf8.ValidString(name) {
		return invalid("must be valid UTF-8")
	}
	if utf8.RuneCountInString(name) > maxChars {
		return invalid("must be at most %d characters", maxChars)
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return invalid("must not contain control characters")
	}
	return nil
}

type orgService struct {
	sandrunv1connect.UnimplementedOrganizationServiceHandler
	s *Server
}

func (o *orgService) CreateOrganization(_ context.Context, req *connect.Request[sandrunv1.CreateOrganizationRequest]) (*connect.Response[sandrunv1.CreateOrganizationResponse], error) {
	if err := validateDisplayName("name", req.Msg.GetName(), maxOrganizationNameLength); err != nil {
		return nil, err
	}
	o.s.mu.Lock()
	defer o.s.mu.Unlock()
	org := o.s.addOrgLocked(req.Msg.GetName())
	return connect.NewResponse(&sandrunv1.CreateOrganizationResponse{Organization: proto.CloneOf(org)}), nil
}

func (o *orgService) GetOrganization(_ context.Context, req *connect.Request[sandrunv1.GetOrganizationRequest]) (*connect.Response[sandrunv1.GetOrganizationResponse], error) {
	o.s.mu.Lock()
	defer o.s.mu.Unlock()
	org, err := o.s.requireOrg(req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&sandrunv1.GetOrganizationResponse{Organization: proto.CloneOf(org)}), nil
}

func (o *orgService) ListOrganizations(_ context.Context, req *connect.Request[sandrunv1.ListOrganizationsRequest]) (*connect.Response[sandrunv1.ListOrganizationsResponse], error) {
	size, err := listPageSize(req.Msg.GetPageSize())
	if err != nil {
		return nil, err
	}
	after := ""
	if token := req.Msg.GetPageToken(); token != "" {
		raw, decodeErr := base64.RawURLEncoding.DecodeString(token)
		id, parseErr := uuidv7.Parse(string(raw))
		if decodeErr != nil || parseErr != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid page token"))
		}
		after = id.String()
	}

	o.s.mu.Lock()
	defer o.s.mu.Unlock()
	orgs := slices.Clone(o.s.orgs)
	slices.SortFunc(orgs, func(a, b *sandrunv1.Organization) int {
		return cmp.Compare(a.GetOrganizationId(), b.GetOrganizationId())
	})
	start := sort.Search(len(orgs), func(i int) bool {
		return orgs[i].GetOrganizationId() > after
	})
	end := min(start+size, len(orgs))
	res := &sandrunv1.ListOrganizationsResponse{}
	for _, org := range orgs[start:end] {
		res.Organizations = append(res.Organizations, proto.CloneOf(org))
	}
	if end < len(orgs) {
		res.NextPageToken = base64.RawURLEncoding.EncodeToString([]byte(orgs[end-1].GetOrganizationId()))
	}
	return connect.NewResponse(res), nil
}

func (o *orgService) DeleteOrganization(_ context.Context, req *connect.Request[sandrunv1.DeleteOrganizationRequest]) (*connect.Response[sandrunv1.DeleteOrganizationResponse], error) {
	s := o.s
	orgID := req.Msg.GetOrganizationId()
	s.mu.Lock()
	if _, err := s.requireOrg(orgID); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.orgs = slices.DeleteFunc(s.orgs, func(x *sandrunv1.Organization) bool { return x.GetOrganizationId() == orgID })
	s.profiles = slices.DeleteFunc(s.profiles, func(profile *sandrunv1.RunnerProfile) bool {
		return profile.GetOrganizationId() == orgID
	})
	// Seeded work belongs to the organization, so it goes with it. A seed that a
	// dev session of the same ID shadowed must not reappear after the session is deleted.
	s.requests = slices.DeleteFunc(s.requests, func(r *sandrunv1.Request) bool {
		return r.GetOrganizationId() == orgID
	})
	s.runners = slices.DeleteFunc(s.runners, func(r *sandrunv1.Runner) bool {
		return r.GetOrganizationId() == orgID
	})
	// integrationReqs stays: it is the request history, not per-organization state.
	s.integration = slices.DeleteFunc(s.integration, func(it *sandrunv1.AgentIntegration) bool {
		return it.GetOrganizationId() == orgID
	})
	delete(s.links, orgID)
	delete(s.linkKeys, orgID)
	// AddMember treats a present entry as a known organization, so the entry must go too.
	delete(s.members, orgID)
	// The organization's API keys go with it, so a key that it issued stops
	// authenticating and keys of other organizations stay.
	s.apiKeys = slices.DeleteFunc(s.apiKeys, func(k *sandrunv1.ApiKey) bool {
		return k.GetOrganizationId() == orgID
	})
	execScopes := make(map[string]*sessionExecs)
	s.sessions = slices.DeleteFunc(s.sessions, func(record *devSessionRecord) bool {
		if record.session.GetOrganizationId() != orgID {
			return false
		}
		id := record.session.GetDevSessionId()
		delete(s.sessionGets, id)
		if execs := s.sessionExecs[id]; execs != nil {
			execs.cancel()
			execScopes[id] = execs
		}
		return true
	})
	s.mu.Unlock()

	for _, execs := range execScopes {
		s.guest.stopSessionGroups(execs)
	}
	s.waitSessionExecs(execScopes)
	return connect.NewResponse(&sandrunv1.DeleteOrganizationResponse{}), nil
}

func (o *orgService) UpdateOrganizationSettings(_ context.Context, req *connect.Request[sandrunv1.UpdateOrganizationSettingsRequest]) (*connect.Response[sandrunv1.UpdateOrganizationSettingsResponse], error) {
	o.s.mu.Lock()
	defer o.s.mu.Unlock()
	org, err := o.s.requireOrg(req.Msg.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	paths := req.Msg.GetUpdateMask().GetPaths()
	if len(paths) == 0 || slices.ContainsFunc(paths, func(path string) bool {
		return path != "max_dev_sessions_per_user"
	}) {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("update_mask must name max_dev_sessions_per_user"))
	}
	if settings := req.Msg.GetSettings(); settings != nil && settings.MaxDevSessionsPerUser != nil {
		v := settings.GetMaxDevSessionsPerUser()
		if v <= 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("max_dev_sessions_per_user must be positive"))
		}
		org.Settings = &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: &v}
	} else {
		org.Settings = &sandrunv1.OrganizationSettings{}
	}
	return connect.NewResponse(&sandrunv1.UpdateOrganizationSettingsResponse{Organization: proto.CloneOf(org)}), nil
}

type memberService struct {
	sandrunv1connect.UnimplementedMemberServiceHandler
	s *Server
}

func (m *memberService) ListMembers(_ context.Context, req *connect.Request[sandrunv1.ListMembersRequest]) (*connect.Response[sandrunv1.ListMembersResponse], error) {
	m.s.mu.Lock()
	defer m.s.mu.Unlock()
	if _, err := m.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	items, next, err := page(m.s.members[req.Msg.GetOrganizationId()], req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	res := &sandrunv1.ListMembersResponse{NextPageToken: next}
	for _, it := range items {
		res.Members = append(res.Members, proto.CloneOf(it))
	}
	return connect.NewResponse(res), nil
}

func (m *memberService) RemoveMember(_ context.Context, req *connect.Request[sandrunv1.RemoveMemberRequest]) (*connect.Response[sandrunv1.RemoveMemberResponse], error) {
	m.s.mu.Lock()
	defer m.s.mu.Unlock()
	org := req.Msg.GetOrganizationId()
	if _, err := m.s.requireOrg(org); err != nil {
		return nil, err
	}
	// sandrun-api validates the target before it looks the membership up.
	if err := validateMembershipTargetUserID(req.Msg.GetUserId()); err != nil {
		return nil, err
	}
	// sandrun-api denies the leave action to an owner, so the sole seeded owner
	// cannot remove itself.
	if req.Msg.GetUserId() == m.s.UserID {
		for _, x := range m.s.members[org] {
			if x.GetUserId() == m.s.UserID && x.GetRole() == sandrunv1.Role_ROLE_OWNER {
				return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the owner must transfer ownership before leaving"))
			}
		}
	}
	before := len(m.s.members[org])
	m.s.members[org] = slices.DeleteFunc(m.s.members[org], func(x *sandrunv1.Member) bool { return x.GetUserId() == req.Msg.GetUserId() })
	if len(m.s.members[org]) == before {
		return nil, notFound("member")
	}
	return connect.NewResponse(&sandrunv1.RemoveMemberResponse{}), nil
}

// validateMembershipTargetUserID rejects a member user ID that sandrun-api
// rejects before it looks up the membership: empty or containing NUL.
func validateMembershipTargetUserID(userID string) error {
	if userID == "" {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid user_id: is required"))
	}
	if strings.IndexByte(userID, 0) >= 0 {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid user_id: must not contain NUL"))
	}
	return nil
}

type linkService struct {
	sandrunv1connect.UnimplementedOwnSandLinkServiceHandler
	s *Server
}

func checkExpectedOwnSandLinkID(expected *string, link *sandrunv1.OwnSandLink) error {
	if expected == nil {
		return nil
	}
	id, err := uuidv7.Parse(*expected)
	if err != nil {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid expected_ownsand_link_id: must be a UUID v7"))
	}
	if link.GetOwnsandLinkId() != id.String() {
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("the OwnSand link changed; refresh and try again"))
	}
	return nil
}

func (l *linkService) SetOwnSandLink(_ context.Context, req *connect.Request[sandrunv1.SetOwnSandLinkRequest]) (*connect.Response[sandrunv1.SetOwnSandLinkResponse], error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	org := req.Msg.GetOrganizationId()
	if _, err := l.s.requireOrg(org); err != nil {
		return nil, err
	}
	if req.Msg.GetOwnsandApiKey() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("ownsand_api_key is required"))
	}
	targetID := req.Msg.GetOwnsandOrganizationId()
	existing := l.s.links[org]
	if req.Msg.GetCreateOnly() {
		if req.Msg.ExpectedOwnsandLinkId != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("create_only cannot be combined with expected_ownsand_link_id"))
		}
		if existing != nil {
			err := connect.NewError(connect.CodeFailedPrecondition, errors.New("the organization already has an OwnSand link; replace its key instead"))
			if detail, derr := connect.NewErrorDetail(&sandrunv1.OwnSandLinkAlreadyExists{}); derr == nil {
				err.AddDetail(detail)
			}
			return nil, err
		}
	}
	if err := checkExpectedOwnSandLinkID(req.Msg.ExpectedOwnsandLinkId, existing); err != nil {
		return nil, err
	}
	if existing != nil && existing.GetOwnsandOrganizationId() != targetID {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the organization is linked to another OwnSand organization; remove the link first"))
	}
	now := timestamppb.Now()
	linkID := existing.GetOwnsandLinkId()
	if linkID == "" {
		linkID = l.s.newID()
	}
	// Key rotation keeps the link's original creation time; only fresh links record now.
	createTime := now
	if existing != nil && existing.GetCreateTime() != nil {
		createTime = existing.GetCreateTime()
	}
	link := &sandrunv1.OwnSandLink{
		OwnsandLinkId: linkID, OrganizationId: org, OwnsandOrganizationId: targetID,
		State: sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE, CredentialSet: true,
		CredentialSetAt: now, CreateTime: proto.CloneOf(createTime),
	}
	l.s.links[org] = link
	if l.s.linkKeys == nil {
		l.s.linkKeys = map[string]string{}
	}
	l.s.linkKeys[org] = req.Msg.GetOwnsandApiKey()
	return connect.NewResponse(&sandrunv1.SetOwnSandLinkResponse{Link: proto.CloneOf(link)}), nil
}

func (l *linkService) GetOwnSandLink(_ context.Context, req *connect.Request[sandrunv1.GetOwnSandLinkRequest]) (*connect.Response[sandrunv1.GetOwnSandLinkResponse], error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	org := req.Msg.GetOrganizationId()
	if _, err := l.s.requireOrg(org); err != nil {
		return nil, err
	}
	res := &sandrunv1.GetOwnSandLinkResponse{}
	if link := l.s.links[org]; link != nil {
		res.Link = proto.CloneOf(link)
	}
	return connect.NewResponse(res), nil
}

func (l *linkService) RemoveOwnSandLink(_ context.Context, req *connect.Request[sandrunv1.RemoveOwnSandLinkRequest]) (*connect.Response[sandrunv1.RemoveOwnSandLinkResponse], error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	orgID := req.Msg.GetOrganizationId()
	link := l.s.links[orgID]
	if err := checkExpectedOwnSandLinkID(req.Msg.ExpectedOwnsandLinkId, link); err != nil {
		return nil, err
	}
	if link == nil {
		return nil, notFound("link")
	}
	delete(l.s.links, orgID)
	// Drop the key together with the link so the fake does not keep a key for a removed link.
	delete(l.s.linkKeys, orgID)
	return connect.NewResponse(&sandrunv1.RemoveOwnSandLinkResponse{}), nil
}

type gitHubService struct {
	sandrunv1connect.UnimplementedGitHubServiceHandler
	s *Server
}

func (g *gitHubService) CreateGitHubInstallUrl(_ context.Context, req *connect.Request[sandrunv1.CreateGitHubInstallUrlRequest]) (*connect.Response[sandrunv1.CreateGitHubInstallUrlResponse], error) {
	g.s.mu.Lock()
	defer g.s.mu.Unlock()
	if _, err := g.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	return connect.NewResponse(&sandrunv1.CreateGitHubInstallUrlResponse{
		Url:        "https://github.com/apps/sandrun/installations/new?state=test-state",
		ExpireTime: timestamppb.New(time.Now().Add(10 * time.Minute)),
	}), nil
}

type integrationService struct {
	sandrunv1connect.UnimplementedAgentIntegrationServiceHandler
	s *Server
}

func (i *integrationService) CreateAgentIntegration(_ context.Context, req *connect.Request[sandrunv1.CreateAgentIntegrationRequest]) (*connect.Response[sandrunv1.CreateAgentIntegrationResponse], error) {
	i.s.mu.Lock()
	defer i.s.mu.Unlock()
	if _, err := i.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	it := &sandrunv1.AgentIntegration{
		AgentIntegrationId: i.s.newID(), OrganizationId: req.Msg.GetOrganizationId(),
		Vendor: req.Msg.GetVendor(), Name: req.Msg.GetName(),
		CreateTime: timestamppb.Now(), UpdateTime: timestamppb.Now(),
	}
	i.s.integration = append(i.s.integration, it)
	i.s.integrationReqs = append(i.s.integrationReqs, proto.CloneOf(req.Msg))
	return connect.NewResponse(&sandrunv1.CreateAgentIntegrationResponse{Integration: proto.CloneOf(it)}), nil
}

func (i *integrationService) ListAgentIntegrations(_ context.Context, req *connect.Request[sandrunv1.ListAgentIntegrationsRequest]) (*connect.Response[sandrunv1.ListAgentIntegrationsResponse], error) {
	i.s.mu.Lock()
	defer i.s.mu.Unlock()
	if _, err := i.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	var mine []*sandrunv1.AgentIntegration
	for _, it := range i.s.integration {
		if it.GetOrganizationId() == req.Msg.GetOrganizationId() {
			mine = append(mine, it)
		}
	}
	items, next, err := page(mine, req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	res := &sandrunv1.ListAgentIntegrationsResponse{NextPageToken: next}
	for _, it := range items {
		res.Integrations = append(res.Integrations, proto.CloneOf(it))
	}
	return connect.NewResponse(res), nil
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
	items, next, err := page(mine, req.Msg.GetPageSize(), req.Msg.GetPageToken())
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
	for _, it := range p.s.profiles {
		if it.GetOrganizationId() == req.Msg.GetOrganizationId() && it.GetRunnerProfileId() == req.Msg.GetRunnerProfileId() {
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
	if in.GetName() == "" || in.GetWorkloadKind() == sandrunv1.WorkloadKind_WORKLOAD_KIND_UNSPECIFIED || in.GetGuestOs() == sandrunv1.GuestOs_GUEST_OS_UNSPECIFIED {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("name, workload_kind and guest_os are required"))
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
	n := len(p.s.profiles)
	p.s.profiles = slices.DeleteFunc(p.s.profiles, func(x *sandrunv1.RunnerProfile) bool {
		return x.GetOrganizationId() == req.Msg.GetOrganizationId() && x.GetRunnerProfileId() == req.Msg.GetRunnerProfileId()
	})
	if len(p.s.profiles) == n {
		return nil, notFound("runner profile")
	}
	p.s.endQueuedWorkForProfileLocked(req.Msg.GetOrganizationId(), req.Msg.GetRunnerProfileId())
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
}

var openRunnerStates = []sandrunv1.RunnerState{
	sandrunv1.RunnerState_RUNNER_STATE_CREATING,
	sandrunv1.RunnerState_RUNNER_STATE_PREPARING,
	sandrunv1.RunnerState_RUNNER_STATE_WARM,
	sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK,
	sandrunv1.RunnerState_RUNNER_STATE_BUSY,
	sandrunv1.RunnerState_RUNNER_STATE_DELETING,
}

func definedListEnum[T ~int32](field, enum string, value T, names map[int32]string) error {
	if _, ok := names[int32(value)]; !ok {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid %s: must be a defined %s value", field, enum))
	}
	return nil
}

// listStates validates explicit states and returns the states to match. An
// empty result allows every state.
func listStates[T ~int32](states, open []T, includeEnded bool, enum string, names map[int32]string) ([]T, error) {
	if len(states) > 0 {
		for _, state := range states {
			if err := definedListEnum("states", enum, state, names); err != nil {
				return nil, err
			}
		}
		return states, nil
	}
	if includeEnded {
		return nil, nil
	}
	return open, nil
}

func normalizeListProfileID(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	return normalizeRunnerProfileID(value)
}

func normalizeRunnerProfileID(value string) (string, error) {
	id, err := uuidv7.Parse(value)
	if err != nil {
		return "", connect.NewError(connect.CodeInvalidArgument, errors.New("invalid runner_profile_id: must be a UUID v7"))
	}
	return id.String(), nil
}

type requestSortGroup uint8

const (
	requestSortOpen requestSortGroup = iota
	requestSortUnknown
	requestSortTerminal
)

func listRequestGroup(state sandrunv1.RequestState) requestSortGroup {
	if slices.Contains(openRequestStates, state) {
		return requestSortOpen
	}
	if terminalRequest(state) {
		return requestSortTerminal
	}
	return requestSortUnknown
}

// compareRequestTimes orders timestamps ascending with missing values last.
func compareRequestTimes(a, b *timestamppb.Timestamp) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	default:
		return a.AsTime().Compare(b.AsTime())
	}
}

// compareListRequests follows the production WorkService query order.
func compareListRequests(a, b *sandrunv1.Request) int {
	group := listRequestGroup(a.GetState())
	if order := cmp.Compare(group, listRequestGroup(b.GetState())); order != 0 {
		return order
	}
	switch group {
	case requestSortOpen:
		if order := cmp.Compare(a.GetPriority(), b.GetPriority()); order != 0 {
			return order
		}
		if order := compareRequestTimes(a.GetQueuedAt(), b.GetQueuedAt()); order != 0 {
			return order
		}
	case requestSortTerminal:
		// Descending end time puts missing values first.
		if order := compareRequestTimes(b.GetEndedAt(), a.GetEndedAt()); order != 0 {
			return order
		}
	}
	return cmp.Compare(a.GetRequestId(), b.GetRequestId())
}

// activeRequestTokenPrefix marks a sort-key continuation token for active-only
// ListRequests pages. The payload is "<priority>,<seconds>:<nanos>,<id>"; the
// queued_at field is empty when the request has no queue time. The timestamp
// travels as Unix seconds plus nanoseconds because a single Unix nanosecond
// count overflows int64 outside the years 1678 to 2262, which would wrap the
// boundary and misplace the next page. The prefix names this payload shape, so
// a token with the earlier nanosecond shape is rejected as invalid.
const activeRequestTokenPrefix = "q2:"

func activeRequestToken(r *sandrunv1.Request) string {
	queued := ""
	if t := r.GetQueuedAt(); t != nil {
		queued = strconv.FormatInt(t.GetSeconds(), 10) + ":" + strconv.FormatInt(int64(t.GetNanos()), 10)
	}
	raw := activeRequestTokenPrefix + strconv.Itoa(int(r.GetPriority())) + "," + queued + "," + r.GetRequestId()
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// parseActiveRequestToken returns a synthetic open request that carries the
// sort key of the last row of the previous page. ok is false for a token that
// is not a sort-key token.
func parseActiveRequestToken(token string) (boundary *sandrunv1.Request, ok bool, err error) {
	raw, decodeErr := base64.RawURLEncoding.DecodeString(token)
	if decodeErr != nil {
		return nil, false, nil
	}
	value, found := strings.CutPrefix(string(raw), activeRequestTokenPrefix)
	if !found {
		return nil, false, nil
	}
	invalid := connect.NewError(connect.CodeInvalidArgument, errors.New("invalid page token"))
	// Split off only the priority and queued_at fields: the request ID is
	// caller-seeded and may itself contain commas, so the remainder is the ID.
	parts := strings.SplitN(value, ",", 3)
	if len(parts) != 3 {
		return nil, true, invalid
	}
	priority, queued, id := parts[0], parts[1], parts[2]
	p, perr := strconv.ParseInt(priority, 10, 32)
	if perr != nil || id == "" {
		return nil, true, invalid
	}
	boundary = &sandrunv1.Request{
		RequestId: id,
		State:     sandrunv1.RequestState_REQUEST_STATE_QUEUED,
		Priority:  sandrunv1.Priority(p),
	}
	if queued != "" {
		seconds, nanos, split := strings.Cut(queued, ":")
		if !split {
			return nil, true, invalid
		}
		sec, serr := strconv.ParseInt(seconds, 10, 64)
		nsec, nerr := strconv.ParseInt(nanos, 10, 32)
		if serr != nil || nerr != nil {
			return nil, true, invalid
		}
		queuedAt := &timestamppb.Timestamp{Seconds: sec, Nanos: int32(nsec)}
		if queuedAt.CheckValid() != nil {
			return nil, true, invalid
		}
		boundary.QueuedAt = queuedAt
	}
	return boundary, true, nil
}

// pageActiveRequests pages a sorted active-only request list. A sort-key
// token resumes after the last returned row even when that row has since left
// the list, so a request that ends between pages neither shifts nor skips the
// rows after it. A numeric offset token stays accepted, like the production
// legacy offset token.
func pageActiveRequests(items []*sandrunv1.Request, size int32, token string) ([]*sandrunv1.Request, string, error) {
	if token == "" {
		return pageActiveRequestsFrom(items, size)
	}
	boundary, ok, err := parseActiveRequestToken(token)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		// Not a sort-key token: page rejects anything but a numeric offset.
		return page(items, size, token)
	}
	start := sort.Search(len(items), func(i int) bool {
		return compareListRequests(items[i], boundary) > 0
	})
	return pageActiveRequestsFrom(items[start:], size)
}

func pageActiveRequestsFrom(items []*sandrunv1.Request, size int32) ([]*sandrunv1.Request, string, error) {
	limit, err := listPageSize(size)
	if err != nil {
		return nil, "", err
	}
	if len(items) <= limit {
		return items, "", nil
	}
	items = items[:limit]
	return items, activeRequestToken(items[limit-1]), nil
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

func (w *workService) WatchQueue(ctx context.Context, req *connect.Request[sandrunv1.WatchQueueRequest], stream *connect.ServerStream[sandrunv1.WatchQueueResponse]) error {
	orgID := req.Msg.GetOrganizationId()
	w.s.mu.Lock()
	if _, err := w.s.requireOrg(orgID); err != nil {
		w.s.mu.Unlock()
		return err
	}
	var snap []*sandrunv1.WatchQueueResponse
	for _, r := range w.s.organizationRequestsLocked(orgID) {
		if !terminalRequest(r.GetState()) {
			snap = append(snap, &sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_Request{Request: proto.CloneOf(r)}})
		}
	}
	for _, r := range w.s.runners {
		if r.GetOrganizationId() == orgID && !terminalRunner(r.GetState()) {
			snap = append(snap, &sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_Runner{Runner: proto.CloneOf(r)}})
		}
	}
	limit := w.s.WatchEventLimit
	w.s.mu.Unlock()
	snap = append(snap, &sandrunv1.WatchQueueResponse{Event: &sandrunv1.WatchQueueResponse_SnapshotComplete{SnapshotComplete: &sandrunv1.WatchQueueSnapshotComplete{}}})
	sent := 0
	send := func(m *sandrunv1.WatchQueueResponse) (bool, error) {
		if err := stream.Send(m); err != nil {
			return false, err
		}
		sent++
		return limit > 0 && sent >= limit, nil
	}
	for _, m := range snap {
		if done, err := send(m); done || err != nil {
			return err
		}
	}
	for {
		scopedReady, unscopedReady := w.s.watchQueuesReady(orgID)
		if scopedReady == nil {
			return nil
		}
		var queueOrgID string
		select {
		case <-ctx.Done():
			return nil
		case <-w.s.watchDone:
			return nil
		case <-scopedReady:
			queueOrgID = orgID
		case <-unscopedReady:
		}
		m, ok := w.s.dequeueWatchEvent(ctx, queueOrgID)
		if !ok {
			continue
		}
		if done, err := send(m); done || err != nil {
			return err
		}
	}
}

type apiKeyService struct {
	sandrunv1connect.UnimplementedApiKeyServiceHandler
	s *Server
}

func (a *apiKeyService) CreateApiKey(_ context.Context, req *connect.Request[sandrunv1.CreateApiKeyRequest]) (*connect.Response[sandrunv1.CreateApiKeyResponse], error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	if _, err := a.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	name := req.Msg.GetName()
	if err := validateDisplayName("name", name, maxAPIKeyNameLength); err != nil {
		return nil, err
	}
	now := time.Now()
	expiresAt := req.Msg.GetExpiresAt()
	if expiresAt != nil {
		if err := expiresAt.CheckValid(); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid expires_at: %w", err))
		}
		// sandrun-api stores the expiry with microsecond precision and checks the
		// stored value, so a sub-microsecond expiry just after now is rejected. The
		// response and later lists carry the same truncated value.
		normalized := expiresAt.AsTime().UTC().Truncate(time.Microsecond)
		if !normalized.After(now) {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid expires_at: must be in the future"))
		}
		expiresAt = timestamppb.New(normalized)
	}
	k := &sandrunv1.ApiKey{
		ApiKeyId: a.s.newID(), OrganizationId: req.Msg.GetOrganizationId(), Name: name,
		DisplayPrefix: "sandrun_abcd", State: sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE,
		CreatedAt: timestamppb.New(now), ExpiresAt: expiresAt,
	}
	a.s.apiKeys = append(a.s.apiKeys, k)
	return connect.NewResponse(&sandrunv1.CreateApiKeyResponse{ApiKey: proto.CloneOf(k), Secret: issuedAPIKeyPrefix + k.GetApiKeyId()}), nil
}

func (a *apiKeyService) ListApiKeys(_ context.Context, req *connect.Request[sandrunv1.ListApiKeysRequest]) (*connect.Response[sandrunv1.ListApiKeysResponse], error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	if _, err := a.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	var mine []*sandrunv1.ApiKey
	for _, k := range a.s.apiKeys {
		if k.GetOrganizationId() == req.Msg.GetOrganizationId() {
			mine = append(mine, k)
		}
	}
	items, next, err := page(mine, req.Msg.GetPageSize(), req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	res := &sandrunv1.ListApiKeysResponse{NextPageToken: next}
	now := time.Now()
	for _, it := range items {
		key := proto.CloneOf(it)
		if expiresAt := key.GetExpiresAt(); key.GetState() == sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE &&
			expiresAt != nil && !now.Before(expiresAt.AsTime()) {
			key.State = sandrunv1.ApiKeyState_API_KEY_STATE_EXPIRED
		}
		res.ApiKeys = append(res.ApiKeys, key)
	}
	return connect.NewResponse(res), nil
}

func (a *apiKeyService) RevokeApiKey(_ context.Context, req *connect.Request[sandrunv1.RevokeApiKeyRequest]) (*connect.Response[sandrunv1.RevokeApiKeyResponse], error) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	if _, err := a.s.requireOrg(req.Msg.GetOrganizationId()); err != nil {
		return nil, err
	}
	for _, k := range a.s.apiKeys {
		if k.GetOrganizationId() == req.Msg.GetOrganizationId() && k.GetApiKeyId() == req.Msg.GetApiKeyId() {
			if k.GetState() != sandrunv1.ApiKeyState_API_KEY_STATE_REVOKED {
				k.State = sandrunv1.ApiKeyState_API_KEY_STATE_REVOKED
				k.RevokedAt = timestamppb.Now()
			}
			return connect.NewResponse(&sandrunv1.RevokeApiKeyResponse{ApiKey: proto.CloneOf(k)}), nil
		}
	}
	return nil, notFound("api key")
}

// cloneMessages deep-copies every message of a stored history so that callers
// cannot mutate the fake's state through a returned slice. A nil or empty input
// keeps its nil or empty form. The caller holds the mutex that guards history.
func cloneMessages[M proto.Message](history []M) []M {
	if history == nil {
		return nil
	}
	out := make([]M, len(history))
	for i, m := range history {
		out[i] = proto.CloneOf(m)
	}
	return out
}
