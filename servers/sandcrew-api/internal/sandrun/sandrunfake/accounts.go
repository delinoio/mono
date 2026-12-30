// SPDX-License-Identifier: FSL-1.1-ALv2

package sandrunfake

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	rpc "github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	run "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

type directory struct {
	rpc.UnimplementedProductAccessServiceHandler
	*Fake
}

func (d directory) lookup(ctx context.Context, header http.Header, method, user, org string, product accounts.Product) error {
	if header.Get("Authorization") != "Bearer "+Token || header.Get("Delino-Acting-User") != "" || product != accounts.Product_PRODUCT_SANDCREW {
		return connect.NewError(connect.CodeUnauthenticated, errors.New("invalid directory request"))
	}
	c := Call{RPC: method, User: user, Org: org}
	d.mu.Lock()
	d.calls = append(d.calls, c)
	hook := d.hooks[method]
	d.mu.Unlock()
	if hook != nil {
		return hook(ctx, c)
	}
	return nil
}

func (d directory) CheckProductAccess(ctx context.Context, r *connect.Request[accounts.CheckProductAccessRequest]) (*connect.Response[accounts.CheckProductAccessResponse], error) {
	m := r.Msg
	if err := d.lookup(ctx, r.Header(), "CheckProductAccess", m.UserId, m.OrganizationId, m.Product); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	role := d.members[m.OrganizationId][m.UserId]
	if role == 0 {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no grant"))
	}
	result := &accounts.CheckProductAccessResponse{MembershipId: d.ids[m.OrganizationId][m.UserId], Role: accounts.ProductRole_PRODUCT_ROLE_MEMBER}
	if m.DelegatingClientId == "" && role != run.Role_ROLE_MEMBER {
		result.Role = accounts.ProductRole_PRODUCT_ROLE_ADMIN
		result.Owner = role == run.Role_ROLE_OWNER
	}
	return connect.NewResponse(result), nil
}

func (d directory) GetMembershipState(ctx context.Context, r *connect.Request[accounts.GetMembershipStateRequest]) (*connect.Response[accounts.GetMembershipStateResponse], error) {
	m := r.Msg
	err := d.lookup(ctx, r.Header(), "GetMembershipState", m.UserId, m.OrganizationId, m.Product)
	if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	result := &accounts.GetMembershipStateResponse{State: accounts.MembershipState_MEMBERSHIP_STATE_ABSENT}
	if len(d.members[m.OrganizationId]) == 0 {
		result.State = accounts.MembershipState_MEMBERSHIP_STATE_ORGANIZATION_DELETED
	} else if id := d.ids[m.OrganizationId][m.UserId]; err == nil && id != "" {
		result.State = accounts.MembershipState_MEMBERSHIP_STATE_CURRENT
		result.MembershipId = id
	}
	return connect.NewResponse(result), nil
}

func (d directory) ListProductOrganizations(ctx context.Context, r *connect.Request[accounts.ListProductOrganizationsRequest]) (*connect.Response[accounts.ListProductOrganizationsResponse], error) {
	m := r.Msg
	if err := d.lookup(ctx, r.Header(), "ListProductOrganizations", m.UserId, "", m.Product); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var orgs []*accounts.ProductOrganization
	for id, members := range d.members {
		if role, ok := members[m.UserId]; ok {
			grant := accounts.ProductRole_PRODUCT_ROLE_MEMBER
			if role != run.Role_ROLE_MEMBER {
				grant = accounts.ProductRole_PRODUCT_ROLE_ADMIN
			}
			orgs = append(orgs, &accounts.ProductOrganization{OrganizationId: id, MembershipId: d.ids[id][m.UserId], Name: "org", CreateTime: timestamppb.Now(), Role: grant, Owner: role == run.Role_ROLE_OWNER})
		}
	}
	slices.SortFunc(orgs, func(a, b *accounts.ProductOrganization) int {
		return strings.Compare(a.OrganizationId, b.OrganizationId)
	})
	orgs, next := page(orgs, m.PageSize, m.PageToken, d.maxPage)
	return connect.NewResponse(&accounts.ListProductOrganizationsResponse{Organizations: orgs, NextPageToken: next}), nil
}

func (d directory) RecordProductActivation(_ context.Context, r *connect.Request[accounts.RecordProductActivationRequest]) (*connect.Response[accounts.RecordProductActivationResponse], error) {
	return connect.NewResponse(&accounts.RecordProductActivationResponse{Activation: &accounts.ProductActivation{Product: r.Msg.Product, ActivateTime: timestamppb.Now()}}), nil
}
