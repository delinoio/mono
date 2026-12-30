// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// AddOwnSandLink seeds a managed link to the same organization without a key.
func (s *Server) AddOwnSandLink(orgID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.requireOrg(orgID); err != nil || s.links[orgID] != nil {
		return false
	}
	s.links[orgID] = &sandrunv1.OwnSandLink{
		OwnsandLinkId: s.newID(), OrganizationId: orgID, OwnsandOrganizationId: orgID,
		State: sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE, CreateTime: timestamppb.Now(),
	}
	return true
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
