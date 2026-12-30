// SPDX-License-Identifier: FSL-1.1-ALv2

package consolefixture

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	v1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	rpc "github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
)

// Directory serves immutable grants scoped to one product and fixture user.
type Directory struct {
	rpc.UnimplementedProductAccessServiceHandler
	product v1.Product
	token   string
	mu      sync.RWMutex
	grants  map[string][]*v1.ProductOrganization
}

func RegisterDirectory(mux *http.ServeMux, product v1.Product, token string) *Directory {
	d := &Directory{product: product, token: token, grants: make(map[string][]*v1.ProductOrganization)}
	mux.Handle(rpc.NewProductAccessServiceHandler(d))
	return d
}

func (d *Directory) Grant(user, name string, role v1.ProductRole, owner bool) string {
	org, err := uuidv7.NewString()
	if err != nil {
		panic(err)
	}
	member, err := uuidv7.NewString()
	if err != nil {
		panic(err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.grants[user] = append(d.grants[user], &v1.ProductOrganization{OrganizationId: org, MembershipId: member, Name: name, CreateTime: timestamppb.Now(), Role: role, Owner: owner})
	return org
}

func (d *Directory) list(h http.Header, product v1.Product, user string) ([]*v1.ProductOrganization, error) {
	if product != d.product || h.Get("Authorization") != "Bearer "+d.token || h.Get("Delino-Acting-User") != "" {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("invalid machine request"))
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.grants[user], nil
}

func (d *Directory) ListProductOrganizations(_ context.Context, r *connect.Request[v1.ListProductOrganizationsRequest]) (*connect.Response[v1.ListProductOrganizationsResponse], error) {
	items, err := d.list(r.Header(), r.Msg.Product, r.Msg.UserId)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ListProductOrganizationsResponse{Organizations: items}), nil
}

func (d *Directory) CheckProductAccess(_ context.Context, r *connect.Request[v1.CheckProductAccessRequest]) (*connect.Response[v1.CheckProductAccessResponse], error) {
	items, err := d.list(r.Header(), r.Msg.Product, r.Msg.UserId)
	if err != nil {
		return nil, err
	}
	for _, g := range items {
		if g.OrganizationId == r.Msg.OrganizationId {
			return connect.NewResponse(&v1.CheckProductAccessResponse{Name: g.Name, CreateTime: g.CreateTime, MembershipId: g.MembershipId, Role: g.Role, Owner: g.Owner}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, errors.New("no grant"))
}

func (d *Directory) GetMembershipState(_ context.Context, r *connect.Request[v1.GetMembershipStateRequest]) (*connect.Response[v1.GetMembershipStateResponse], error) {
	items, err := d.list(r.Header(), r.Msg.Product, r.Msg.UserId)
	if err != nil {
		return nil, err
	}
	for _, g := range items {
		if g.OrganizationId == r.Msg.OrganizationId {
			return connect.NewResponse(&v1.GetMembershipStateResponse{State: v1.MembershipState_MEMBERSHIP_STATE_CURRENT, MembershipId: g.MembershipId}), nil
		}
	}
	return connect.NewResponse(&v1.GetMembershipStateResponse{State: v1.MembershipState_MEMBERSHIP_STATE_ABSENT}), nil
}

func (d *Directory) RecordProductActivation(_ context.Context, r *connect.Request[v1.RecordProductActivationRequest]) (*connect.Response[v1.RecordProductActivationResponse], error) {
	if _, err := d.list(r.Header(), r.Msg.Product, ""); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RecordProductActivationResponse{Activation: &v1.ProductActivation{Product: r.Msg.Product, ActivateTime: timestamppb.Now()}}), nil
}
