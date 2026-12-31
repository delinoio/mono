// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func (machineValidator) ValidateDelegated(_ context.Context, raw string) (string, error) {
	switch raw {
	case "crew", "flow", "unconfigured":
		return raw, nil
	case testenv.UserToken("alice"):
		return "", auth.ErrUserToken
	}
	return "", auth.ErrInvalidToken
}

func TestDelegatedOwnSand(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env, d := sharedEnv(t, func(o *app.Options) { o.ActForUserClientIDs = []string{"crew", "flow"} })
	header := http.Header{"Delino-Acting-User": {"bob"}}
	c := env.ClientsWith("crew", header)
	owner := env.User("alice")
	check := func(code connect.Code) func(any, error) {
		return func(_ any, err error) {
			t.Helper()
			if testenv.Code(err) != code {
				t.Fatalf("want %v, got %v", code, err)
			}
		}
	}
	ok := check(0)
	deny := check(connect.CodePermissionDenied)
	list := func(c *testenv.Clients, code connect.Code) {
		t.Helper()
		check(code)(c.Device.ListDevices(ctx, connect.NewRequest(&pb.ListDevicesRequest{OrganizationId: d.org})))
	}
	list(env.Clients("crew"), connect.CodeUnauthenticated)
	list(env.ClientsWith("unconfigured", header), connect.CodePermissionDenied)
	for _, bad := range []http.Header{{"Delino-Acting-User": {""}}, {"Delino-Acting-User": {"alice", "bob"}}, {"Delino-Acting-User": {"alice,bob"}}, {"Delino-Acting-User": {strings.Repeat("a", 129)}}} {
		list(env.ClientsWith("crew", bad), connect.CodeUnauthenticated)
	}
	list(env.ClientsWith("crew", http.Header{"Delino-Acting-User": {"bob"}, productaccess.ManagedOrganizationHeader: {d.org}}), connect.CodeInvalidArgument)
	list(env.ClientsWith(testenv.UserToken("alice"), header), connect.CodeInvalidArgument)
	key, err := owner.APIKey.CreateApiKey(ctx, connect.NewRequest(&pb.CreateApiKeyRequest{OrganizationId: d.org, Name: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	list(env.ClientsWith(key.Msg.ApiKeySecret, header), connect.CodeInvalidArgument)
	env.AllowBilling(ctx, d.org)
	dev, agent := setupAgent(t, env, &testenv.Org{ID: d.org, OwnerClient: owner}, nil)
	list(env.ClientsWith(env.SessionCredential(dev), header), connect.CodeInvalidArgument)
	agent.ConnectRelay(serveExec)
	list(c, 0)
	list(env.ClientsWith("flow", header), 0)
	ok(c.Device.GetDevice(ctx, connect.NewRequest(&pb.GetDeviceRequest{OrganizationId: d.org, DeviceId: dev.ID})))
	ok(c.Organization.ListOrganizations(ctx, connect.NewRequest(&pb.ListOrganizationsRequest{})))
	ok(c.Organization.GetOrganization(ctx, connect.NewRequest(&pb.GetOrganizationRequest{OrganizationId: d.org})))
	ok(c.Snapshot.ListTemplates(ctx, connect.NewRequest(&pb.ListTemplatesRequest{OrganizationId: d.org})))
	admin := env.ClientsWith("crew", http.Header{"Delino-Acting-User": {"alice"}})
	deny(admin.APIKey.CreateApiKey(ctx, connect.NewRequest(&pb.CreateApiKeyRequest{OrganizationId: d.org, Name: "test"})))
	deny(admin.Device.RemoveDevice(ctx, connect.NewRequest(&pb.RemoveDeviceRequest{OrganizationId: d.org, DeviceId: dev.ID})))
	deny(admin.Device.ReplaceDeviceLimits(ctx, connect.NewRequest(&pb.ReplaceDeviceLimitsRequest{OrganizationId: d.org, DeviceId: dev.ID})))
	deny(admin.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&pb.CreateEnrollmentTokenRequest{OrganizationId: d.org})))
	deny(admin.Billing.GetBillingStatus(ctx, connect.NewRequest(&pb.GetBillingStatusRequest{OrganizationId: d.org})))
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(d.org)))
	if err != nil || created.Msg.Sandbox.CreatedBy.GetId() != "bob" {
		t.Fatal(created, err)
	}
	id := created.Msg.Sandbox.SandboxId
	waitState(t, owner, d.org, id, pb.SandboxState_SANDBOX_STATE_RUNNING)
	managed := env.ClientsWith("machine-token", http.Header{productaccess.ManagedOrganizationHeader: {d.org}})
	check(connect.CodeNotFound)(managed.Sandbox.GetSandbox(ctx, connect.NewRequest(&pb.GetSandboxRequest{OrganizationId: d.org, SandboxId: id})))
	exec := newExec(d.org, id)
	grant, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(membershipGrantRequest(exec)))
	if err != nil {
		t.Fatal(err)
	}
	relay := grantHeader(grant.Msg.GrantId)
	relay.Set("Delino-Acting-User", "bob")
	stream, err := env.ClientsWith("crew", relay).Relay.Exec(ctx, connect.NewRequest(exec))
	if err != nil {
		t.Fatal(err)
	}
	if events, err := collectExec(t, stream); err != nil || len(events) == 0 {
		t.Fatalf("delegated exec: %v", err)
	}
	d.revoked.Store(true)
	list(c, connect.CodeNotFound)
	check(connect.CodeNotFound)(c.Sandbox.GetSandbox(ctx, connect.NewRequest(&pb.GetSandboxRequest{OrganizationId: d.org, SandboxId: id})))
	d.revoked.Store(false)
	ok(c.Sandbox.DeleteSandbox(ctx, connect.NewRequest(&pb.DeleteSandboxRequest{OrganizationId: d.org, SandboxId: id})))
	var n int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE target_id=$1 AND actor_id='bob' AND client_id='crew'", id).Scan(&n); err != nil || n != 2 {
		t.Fatalf("delegated create/delete audit count %d: %v", n, err)
	}
	logs := env.Logs.String()
	if !strings.Contains(logs, "acting_user") || !strings.Contains(logs, "client_id") {
		t.Fatal("missing delegation log fields")
	}
}

func TestDelegatedSandboxLifetime(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"revoked", "rejoined"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			env, d := sharedEnv(t, func(o *app.Options) { o.ActForUserClientIDs = []string{"crew"} })
			c := env.ClientsWith("crew", http.Header{"Delino-Acting-User": {"bob"}})
			owner := env.User("alice")
			if _, err := owner.Organization.GetOrganization(ctx, connect.NewRequest(&pb.GetOrganizationRequest{OrganizationId: d.org})); err != nil {
				t.Fatal(err)
			}
			env.AllowBilling(ctx, d.org)
			setupAgent(t, env, &testenv.Org{ID: d.org, OwnerClient: owner}, nil)
			req := createReq(d.org)
			req.MaxTtl = nil
			req.LifetimeMembershipId = d.owner
			if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req)); connect.CodeOf(err) != connect.CodePermissionDenied {
				t.Fatalf("other membership: %v", err)
			}
			req.LifetimeMembershipId = d.member
			created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
			if err != nil {
				t.Fatal(err)
			}
			id := created.Msg.Sandbox.SandboxId
			waitState(t, owner, d.org, id, pb.SandboxState_SANDBOX_STATE_RUNNING)
			other, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(d.org)))
			if err != nil {
				t.Fatal(err)
			}
			otherID := other.Msg.Sandbox.SandboxId
			waitState(t, owner, d.org, otherID, pb.SandboxState_SANDBOX_STATE_RUNNING)
			if scenario == "revoked" {
				d.revoked.Store(true)
			} else {
				d.rejoined.Store(true)
			}
			if _, err := env.DB.Pool.Exec(ctx, "UPDATE sandboxes SET access_check_after=now() WHERE sandbox_id=$1", id); err != nil {
				t.Fatal(err)
			}
			waitState(t, owner, d.org, id, pb.SandboxState_SANDBOX_STATE_DELETED)
			if sb := getSandbox(t, owner, d.org, otherID); sb.State != pb.SandboxState_SANDBOX_STATE_RUNNING {
				t.Fatalf("unbound sandbox changed: %v", sb)
			}
		})
	}
}
