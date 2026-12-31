// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	pb "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
	"github.com/delinoio/mono/servers/sandrun-api/internal/authz"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

type runDirectory struct {
	grant productaccess.Grant
	err   error
}

func (directory *runDirectory) Check(_ context.Context, user, org string) (productaccess.Grant, error) {
	if user != "viewer" || org != directory.grant.OrganizationID {
		return productaccess.Grant{}, productaccess.ErrDenied
	}
	return directory.grant, directory.err
}
func (directory *runDirectory) CheckDelegated(_ context.Context, user, org, client string) (productaccess.Grant, error) {
	if client != "workflow" || user != "viewer" || org != directory.grant.OrganizationID {
		return productaccess.Grant{}, productaccess.ErrDenied
	}
	grant := directory.grant
	grant.Role = accounts.ProductRole_PRODUCT_ROLE_MEMBER
	return grant, nil
}
func (directory *runDirectory) List(context.Context, string, int32, string) ([]productaccess.Grant, string, error) {
	return []productaccess.Grant{directory.grant}, "next", nil
}
func (directory *runDirectory) Membership(context.Context, string, string) (productaccess.Membership, error) {
	return productaccess.Membership{ID: directory.grant.MembershipID}, nil
}
func (directory *runDirectory) Activate(context.Context, string, string) error { return nil }

func TestSharedRunDirectory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	org := api.NewID()
	directory := &runDirectory{grant: productaccess.Grant{OrganizationID: org, MembershipID: api.NewID(), Name: "Studio", Created: time.Now(), Role: accounts.ProductRole_PRODUCT_ROLE_ADMIN}}
	env := testenv.New(t, func(options *app.Options) { options.Directory = directory; options.SandCrewClientID = "crew" })
	env.StopBackground()
	client := env.User("viewer").Organization
	if _, err := client.CreateOrganization(ctx, connect.NewRequest(&pb.CreateOrganizationRequest{Name: "local"})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("local create: %v", err)
	}
	if _, err := env.User("viewer").Member.ListMembers(ctx, connect.NewRequest(&pb.ListMembersRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("local membership: %v", err)
	}
	page, err := client.ListOrganizations(ctx, connect.NewRequest(&pb.ListOrganizationsRequest{}))
	if err != nil || len(page.Msg.Organizations) != 1 || page.Msg.NextPageToken != "next" || page.Msg.Organizations[0].CallerRole != pb.Role_ROLE_ADMIN {
		t.Fatalf("directory page: %v %v", page, err)
	}
	var count int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM organizations").Scan(&count); err != nil || count != 0 {
		t.Fatalf("listing provisioned resources: %d %v", count, err)
	}
	request := connect.NewRequest(&pb.GetOrganizationRequest{OrganizationId: org})
	request.Header().Set("Delino-Origin-Client", "workflow")
	if _, err := client.GetOrganization(ctx, request); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("user origin: %v", err)
	}
	request.Header().Del("Delino-Origin-Client")
	response, err := client.GetOrganization(ctx, request)
	if err != nil || response.Msg.Organization.CallerRole != pb.Role_ROLE_ADMIN {
		t.Fatalf("admin: %v %v", response, err)
	}
	keyID, _ := env.NewAPIKey(org, "viewer")
	directory.err = productaccess.ErrDenied
	if _, err := client.GetOrganization(ctx, request); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("revoked user: %v", err)
	}
	delegated := auth.WithPrincipal(ctx, auth.Principal{Kind: auth.PrincipalDelegated, UserID: "viewer", ClientID: "crew", OriginClientID: "workflow"})
	caller, err := env.App.Service.Authorize(delegated, env.DB.Pool, org, authz.ActionUseDevSessions)
	if err != nil || caller.Role != pb.Role_ROLE_MEMBER {
		t.Fatalf("delegation: %v %v", caller, err)
	}
	directory.err = productaccess.ErrUnavailable
	if _, err := client.GetOrganization(ctx, request); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("outage: %v", err)
	}
	directory.err = nil
	directory.grant.MembershipID = api.NewID()
	directory.grant.Role = accounts.ProductRole_PRODUCT_ROLE_MEMBER
	response, err = client.GetOrganization(ctx, request)
	if err != nil || response.Msg.Organization.CallerRole != pb.Role_ROLE_MEMBER {
		t.Fatalf("rejoin: %v %v", response, err)
	}
	var revoked bool
	if err := env.DB.Pool.QueryRow(ctx, "SELECT revoke_time IS NOT NULL FROM api_keys WHERE api_key_id=$1", keyID).Scan(&revoked); err != nil || !revoked {
		t.Fatalf("key survived membership: %v %v", revoked, err)
	}
}
