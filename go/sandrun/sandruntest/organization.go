// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"sort"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// initialSettingsRevision is the settings_revision of a new organization, as in
// sandrun-api. Zero is reserved for a control plane that reports no revision.
const initialSettingsRevision int64 = 1

// AddOrganization adds an organization whose owner is the server's user and
// returns a copy of it. Changing the copy does not change the server's state.
func (s *Server) AddOrganization(name string) *sandrunv1.Organization {
	s.mu.Lock()
	defer s.mu.Unlock()
	return proto.CloneOf(s.addOrgLocked(name))
}

func (s *Server) addOrgLocked(name string) *sandrunv1.Organization {
	o := &sandrunv1.Organization{
		OrganizationId:   s.newID(),
		Name:             name,
		CreateTime:       timestamppb.Now(),
		CallerRole:       sandrunv1.Role_ROLE_OWNER,
		Settings:         &sandrunv1.OrganizationSettings{},
		SettingsRevision: initialSettingsRevision,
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
	// Open queue watches of the organization end with not_found.
	s.deleteWatchQueueLocked(orgID)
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
	// An omitted settings message has no value for the masked path, so it
	// clears the limit like an empty message does.
	var newMax *int32
	if settings := req.Msg.GetSettings(); settings != nil && settings.MaxDevSessionsPerUser != nil {
		v := settings.GetMaxDevSessionsPerUser()
		if v <= 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("max_dev_sessions_per_user must be positive"))
		}
		newMax = &v
	}
	// The revision orders the settings, so a save that changes no value keeps it.
	next := &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: newMax}
	if !proto.Equal(org.GetSettings(), next) {
		org.Settings = next
		org.SettingsRevision++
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
	// sandrun-api never ends an owner membership. It denies the leave action to
	// an owner and denies every other caller the removal of an owner.
	if slices.ContainsFunc(m.s.members[org], func(x *sandrunv1.Member) bool {
		return x.GetUserId() == req.Msg.GetUserId() && x.GetRole() == sandrunv1.Role_ROLE_OWNER
	}) {
		if req.Msg.GetUserId() == m.s.UserID {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the owner must transfer ownership before leaving"))
		}
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("the owner cannot be removed"))
	}
	before := len(m.s.members[org])
	m.s.members[org] = slices.DeleteFunc(m.s.members[org], func(x *sandrunv1.Member) bool { return x.GetUserId() == req.Msg.GetUserId() })
	if len(m.s.members[org]) == before {
		return nil, notFound("member")
	}
	return connect.NewResponse(&sandrunv1.RemoveMemberResponse{}), nil
}
