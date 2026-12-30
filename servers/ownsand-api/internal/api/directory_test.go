// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type testDirectory struct {
	org, owner, member, replacement                  string
	revoked, rejoined, deleted, offline, denyService atomic.Bool
	activation                                       atomic.Int32
}

func (d *testDirectory) Membership(_ context.Context, user, org string) (productaccess.Membership, error) {
	if d.offline.Load() || org != d.org {
		return productaccess.Membership{}, productaccess.ErrUnavailable
	}
	if d.deleted.Load() {
		return productaccess.Membership{OrganizationDeleted: true}, nil
	}
	switch user {
	case "alice":
		return productaccess.Membership{ID: d.owner}, nil
	case "bob":
		if d.rejoined.Load() {
			return productaccess.Membership{ID: d.replacement}, nil
		}
		return productaccess.Membership{ID: d.member}, nil
	}
	return productaccess.Membership{}, nil
}
func (d *testDirectory) Check(ctx context.Context, user, org string) (productaccess.Grant, error) {
	m, err := d.Membership(ctx, user, org)
	if err != nil {
		return productaccess.Grant{}, err
	}
	if m.ID == "" || user == "bob" && d.revoked.Load() {
		return productaccess.Grant{}, productaccess.ErrDenied
	}
	g := productaccess.Grant{MembershipID: m.ID, OrganizationID: org, Name: "Studio", Created: time.Now(), Role: accounts.ProductRole_PRODUCT_ROLE_MEMBER}
	if user == "alice" {
		g.Owner = true
		g.Role = accounts.ProductRole_PRODUCT_ROLE_ADMIN
	}
	return g, nil
}
func (d *testDirectory) List(ctx context.Context, user string, _ int32, _ string) ([]productaccess.Grant, string, error) {
	g, err := d.Check(ctx, user, d.org)
	return []productaccess.Grant{g}, "next", err
}
func (d *testDirectory) CheckService(_ context.Context, org, id string) error {
	if org != d.org || id != "run" || d.deleted.Load() || d.denyService.Load() {
		return productaccess.ErrDenied
	}
	return nil
}
func (d *testDirectory) Activate(_ context.Context, org, member string) error {
	if org != d.org || member != d.owner {
		return productaccess.ErrDenied
	}
	if d.activation.Add(1) == 1 {
		return productaccess.ErrUnavailable
	}
	return nil
}

type machineValidator struct{ api.TokenValidator }

func (machineValidator) ValidateManaged(_ context.Context, raw, client string) error {
	if raw != "machine-token" || client != "run" {
		return auth.ErrInvalidToken
	}
	return nil
}

func sharedEnv(t *testing.T, extra ...testenv.Option) (*testenv.Env, *testDirectory) {
	d := &testDirectory{org: newUUID(t), owner: newUUID(t), member: newUUID(t), replacement: newUUID(t)}
	env := testenv.New(t, append([]testenv.Option{func(opts *app.Options) {
		opts.Directory = d
		opts.SandRunClientID = "run"
		opts.Logto = machineValidator{opts.Logto}
	}}, extra...)...)
	return env, d
}

func TestSharedOwnSandKeys(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env, d := sharedEnv(t)
	owner := env.User("alice")
	page, err := owner.Organization.ListOrganizations(ctx, connect.NewRequest(&pb.ListOrganizationsRequest{}))
	if err != nil || len(page.Msg.Organizations) != 1 || page.Msg.Organizations[0].CallerRole != pb.Role_ROLE_OWNER || page.Msg.NextPageToken != "next" {
		t.Fatalf("list: %v %v", page, err)
	}
	var count int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM organizations").Scan(&count); err != nil || count != 0 {
		t.Fatalf("provisioned on list: %d %v", count, err)
	}
	_, err = owner.Organization.DeleteOrganization(ctx, connect.NewRequest(&pb.DeleteOrganizationRequest{OrganizationId: d.org}))
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("local deletion: %v", err)
	}
	if _, err := owner.Member.ListMembers(ctx, connect.NewRequest(&pb.ListMembersRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("local membership: %v", err)
	}
	key := connect.NewRequest(&pb.CreateApiKeyRequest{OrganizationId: d.org, Name: "test"})
	_, err = env.User("bob").APIKey.CreateApiKey(ctx, key)
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("member created organization key: %v", err)
	}
	orgKey, err := owner.APIKey.CreateApiKey(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	bob := env.ClientsWith(testenv.UserToken("bob"), http.Header{"Delino-Key-Scope": {"personal"}})
	personal, err := bob.APIKey.CreateApiKey(ctx, connect.NewRequest(&pb.CreateApiKeyRequest{OrganizationId: d.org, Name: "personal"}))
	if err != nil {
		t.Fatal(err)
	}
	keys, err := owner.APIKey.ListApiKeys(ctx, connect.NewRequest(&pb.ListApiKeysRequest{OrganizationId: d.org}))
	if err != nil || len(keys.Msg.ApiKeys) != 1 || keys.Msg.ApiKeys[0].ApiKeyId != orgKey.Msg.ApiKey.ApiKeyId {
		t.Fatalf("keys: %v %v", keys, err)
	}
	check := func(secret string, want connect.Code) {
		t.Helper()
		_, err := env.Clients(secret).Device.ListDevices(ctx, connect.NewRequest(&pb.ListDevicesRequest{OrganizationId: d.org}))
		if testenv.Code(err) != want {
			t.Fatalf("key: %v want %v", err, want)
		}
	}
	check(personal.Msg.ApiKeySecret, 0)
	d.revoked.Store(true)
	check(personal.Msg.ApiKeySecret, connect.CodeNotFound)
	check(orgKey.Msg.ApiKeySecret, 0)
	d.offline.Store(true)
	check(orgKey.Msg.ApiKeySecret, connect.CodeUnavailable)
	d.offline.Store(false)
	d.revoked.Store(false)
	check(personal.Msg.ApiKeySecret, 0)
	d.rejoined.Store(true)
	check(personal.Msg.ApiKeySecret, connect.CodeUnauthenticated)
	if _, err := bob.Organization.GetOrganization(ctx, connect.NewRequest(&pb.GetOrganizationRequest{OrganizationId: d.org})); err != nil {
		t.Fatal(err)
	}
	var revoked bool
	if err := env.DB.Pool.QueryRow(ctx, "SELECT revoke_time IS NOT NULL FROM api_keys WHERE api_key_id=$1", personal.Msg.ApiKey.ApiKeyId).Scan(&revoked); err != nil || !revoked {
		t.Fatalf("old membership key retained: %v", err)
	}
	if d.activation.Load() != 0 {
		t.Fatal("activated before enrollment")
	}
	d.deleted.Store(true)
	check(orgKey.Msg.ApiKeySecret, connect.CodeNotFound)
	if _, err := env.DB.Pool.Exec(ctx, "UPDATE memberships SET check_after=now()"); err != nil {
		t.Fatal(err)
	}
	testenv.Eventually(t, "cleanup", func() bool {
		return env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM organizations").Scan(&count) == nil && count == 0
	})
}

type enrollmentDirectory struct {
	*testDirectory
	deny chan struct{}
}

func (d *enrollmentDirectory) Check(ctx context.Context, user, org string) (productaccess.Grant, error) {
	g, err := d.testDirectory.Check(ctx, user, org)
	if err == nil && user == "bob" {
		g.Role = accounts.ProductRole_PRODUCT_ROLE_ADMIN
	}
	return g, err
}

func (d *enrollmentDirectory) Activate(ctx context.Context, org, member string) error {
	if org != d.org || (member != d.owner && member != d.member) {
		return productaccess.ErrDenied
	}
	if d.activation.Add(1) > 1 {
		return nil
	}
	select {
	case <-d.deny:
		return productaccess.ErrDenied
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestSharedOwnSandActivationSurvivesStaleDenial(t *testing.T) {
	t.Parallel()
	for _, user := range []string{"alice", "bob"} {
		t.Run("next enrollment by "+user, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			d := &enrollmentDirectory{
				testDirectory: &testDirectory{org: newUUID(t), owner: newUUID(t), member: newUUID(t)},
				deny:          make(chan struct{}),
			}
			env := testenv.New(t, func(opts *app.Options) { opts.Directory = d })
			owner := env.User("alice")
			if _, err := owner.Organization.GetOrganization(ctx, connect.NewRequest(&pb.GetOrganizationRequest{OrganizationId: d.org})); err != nil {
				t.Fatal(err)
			}
			env.AllowBilling(ctx, d.org)
			env.EnrollDevice(d.org, env.User("bob"), pb.HostOs_HOST_OS_LINUX, pb.Arch_ARCH_AMD64)
			testenv.Eventually(t, "Bob's activation in flight", func() bool { return d.activation.Load() == 1 })
			env.EnrollDevice(d.org, env.User(user), pb.HostOs_HOST_OS_LINUX, pb.Arch_ARCH_AMD64)
			close(d.deny)

			want := d.owner
			if user == "bob" {
				want = d.member
			}
			testenv.Eventually(t, "second activation acknowledged", func() bool {
				var acknowledged bool
				err := env.DB.Pool.QueryRow(ctx, `SELECT retry_at IS NULL FROM ownsand_activations
					WHERE organization_id=$1 AND membership_id=$2`, d.org, want).Scan(&acknowledged)
				return err == nil && acknowledged
			})
		})
	}
}

func TestSharedOwnSandManagedSandbox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env, d := sharedEnv(t)
	owner := env.User("alice")
	status, err := owner.Billing.GetBillingStatus(ctx, connect.NewRequest(&pb.GetBillingStatusRequest{OrganizationId: d.org}))
	if err != nil || status.Msg.GetBilling().GetReason() != pb.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED {
		t.Fatalf("new billing status: %v %v", status, err)
	}
	env.AllowBilling(ctx, d.org)
	_, agent := setupAgent(t, env, &testenv.Org{ID: d.org, OwnerClient: owner}, nil)
	agent.ConnectRelay(serveExec)
	testenv.Eventually(t, "activation attempted", func() bool { return d.activation.Load() == 1 })
	if _, err := env.DB.Pool.Exec(ctx, "UPDATE ownsand_activations SET retry_at=now()"); err != nil {
		t.Fatal(err)
	}
	testenv.Eventually(t, "activation retried", func() bool { return d.activation.Load() == 2 })
	header := http.Header{productaccess.ManagedOrganizationHeader: {d.org}}
	managed := env.ClientsWith("machine-token", header)
	list := connect.NewRequest(&pb.ListDevicesRequest{OrganizationId: d.org})
	if _, err := env.ClientsWith(testenv.UserToken("alice"), header).Device.ListDevices(ctx, list); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("user as machine: %v", err)
	}
	if _, err := managed.Device.ListDevices(ctx, connect.NewRequest(&pb.ListDevicesRequest{OrganizationId: newUUID(t)})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("wrong organization: %v", err)
	}
	if _, err := managed.APIKey.ListApiKeys(ctx, connect.NewRequest(&pb.ListApiKeysRequest{OrganizationId: d.org})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("service management: %v", err)
	}
	request := createReq(d.org)
	created, err := managed.Sandbox.CreateSandbox(ctx, connect.NewRequest(request))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.Sandbox.SandboxId
	waitState(t, managed, d.org, id, pb.SandboxState_SANDBOX_STATE_RUNNING)
	page, err := owner.Sandbox.ListSandboxes(ctx, connect.NewRequest(&pb.ListSandboxesRequest{OrganizationId: d.org}))
	if err != nil || len(page.Msg.Sandboxes) != 0 {
		t.Fatalf("direct list: %v %v", page, err)
	}
	hidden := func(err error) {
		t.Helper()
		if connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("managed sandbox visible: %v", err)
		}
	}
	_, err = owner.Sandbox.GetSandbox(ctx, connect.NewRequest(&pb.GetSandboxRequest{OrganizationId: d.org, SandboxId: id}))
	hidden(err)
	_, err = owner.Sandbox.GetSandboxByCreateRequest(ctx, connect.NewRequest(&pb.GetSandboxByCreateRequestRequest{CreateRequest: request}))
	hidden(err)
	_, err = owner.Sandbox.CreateSandbox(ctx, connect.NewRequest(request))
	hidden(err)
	_, err = owner.Snapshot.CreateSnapshot(ctx, connect.NewRequest(&pb.CreateSnapshotRequest{OrganizationId: d.org, SandboxId: id}))
	hidden(err)
	_, err = owner.DataPath.OpenSession(ctx, connect.NewRequest(&pb.OpenSessionRequest{OrganizationId: d.org, SandboxId: id, SdpOffer: "v=0"}))
	hidden(err)
	_, err = owner.DataPath.AuthorizeRelay(ctx, connect.NewRequest(membershipGrantRequest(newExec(d.org, id))))
	hidden(err)
	exec := newExec(d.org, id)
	grant, err := managed.DataPath.AuthorizeRelay(ctx, connect.NewRequest(membershipGrantRequest(exec)))
	if err != nil {
		t.Fatal(err)
	}
	relayHeader := grantHeader(grant.Msg.GrantId)
	relayHeader.Set(productaccess.ManagedOrganizationHeader, d.org)
	stream, err := env.ClientsWith("machine-token", relayHeader).Relay.Exec(ctx, connect.NewRequest(exec))
	if err != nil {
		t.Fatal(err)
	}
	if events, err := collectExec(t, stream); err != nil || len(events) == 0 {
		t.Fatalf("managed exec: %v", err)
	}
	grant, err = managed.DataPath.AuthorizeRelay(ctx, connect.NewRequest(membershipGrantRequest(newExec(d.org, id))))
	if err != nil {
		t.Fatal(err)
	}
	d.denyService.Store(true)
	env.App.Plane.CheckStreams(ctx)
	if env.App.Plane.Grants.Get(grant.Msg.GrantId) != nil {
		t.Fatal("service grant retained")
	}
	d.denyService.Store(false)
	direct, err := owner.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(d.org)))
	if err != nil {
		t.Fatal(err)
	}
	id = direct.Msg.Sandbox.SandboxId
	waitState(t, owner, d.org, id, pb.SandboxState_SANDBOX_STATE_RUNNING)
	_, err = managed.Sandbox.GetSandbox(ctx, connect.NewRequest(&pb.GetSandboxRequest{OrganizationId: d.org, SandboxId: id}))
	hidden(err)
	if _, err := env.User("bob").DataPath.OpenSession(ctx, connect.NewRequest(&pb.OpenSessionRequest{OrganizationId: d.org, SandboxId: id, SdpOffer: "v=0"})); err != nil {
		t.Fatal(err)
	}
	d.revoked.Store(true)
	env.App.Plane.CheckStreams(ctx)
	if env.App.Plane.OpenSessionCount() != 0 {
		t.Fatal("revoked session retained")
	}
}

// refusingAccounts is an Accounts server that refuses the machine-only service
// check with the status in code, or accepts it when code is zero.
type refusingAccounts struct {
	accountsv1connect.UnimplementedProductAccessServiceHandler
	code atomic.Uint32
}

func (a *refusingAccounts) CheckProductAccess(context.Context, *connect.Request[accounts.CheckProductAccessRequest]) (*connect.Response[accounts.CheckProductAccessResponse], error) {
	if code := connect.Code(a.code.Load()); code != 0 {
		return nil, connect.NewError(code, errors.New("refused"))
	}
	return connect.NewResponse(&accounts.CheckProductAccessResponse{CreateTime: timestamppb.Now()}), nil
}

// sharedClientDirectory checks service access through the shared Accounts
// client instead of the in-memory directory.
type sharedClientDirectory struct {
	*testDirectory
	client *productaccess.Client
}

func (d sharedClientDirectory) CheckService(ctx context.Context, org, id string) error {
	return d.client.CheckService(ctx, org, id)
}

func TestSharedOwnSandManagedAccountsRefusal(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	refusing := &refusingAccounts{}
	mux := http.NewServeMux()
	mux.Handle(accountsv1connect.NewProductAccessServiceHandler(refusing))
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"access_token":"test-token","expires_in":3600,"token_type":"Bearer"}`)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	d := sharedClientDirectory{
		testDirectory: &testDirectory{org: newUUID(t)},
		client:        productaccess.New(server.URL, server.URL+"/token", "client", "secret", accounts.Product_PRODUCT_OWNSAND),
	}
	env := testenv.New(t, func(opts *app.Options) {
		opts.Directory = d
		opts.SandRunClientID = "run"
		opts.Logto = machineValidator{opts.Logto}
	})
	managed := env.ClientsWith("machine-token", http.Header{productaccess.ManagedOrganizationHeader: {d.org}})
	for _, c := range []struct{ accounts, want connect.Code }{
		{0, 0},
		{connect.CodePermissionDenied, connect.CodeUnavailable},
		{connect.CodeNotFound, connect.CodeNotFound},
	} {
		refusing.code.Store(uint32(c.accounts))
		_, err := managed.Device.ListDevices(ctx, connect.NewRequest(&pb.ListDevicesRequest{OrganizationId: d.org}))
		if testenv.Code(err) != c.want {
			t.Fatalf("Accounts %v: %v, want %v", c.accounts, err, c.want)
		}
	}
}

func TestSharedOwnSandBilling(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := accountstest.New(t, nil)
	env, d := sharedEnv(t, testenv.WithAccounts(f), func(o *app.Options) { o.ManualBillingLinkPresence = true; o.ManualBillingStatusPoll = true })
	env.WaitForLease()
	client := env.User("alice").Billing
	const service = accounts.ServiceId_SERVICE_ID_OWNSAND
	link := func(id string) {
		t.Helper()
		f.AddAccount(id, "Payer", map[string]accounts.BillingAccountRole{"alice": accounts.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
		_, err := f.Client().LinkOrganization(ctx, connect.NewRequest(&accounts.LinkOrganizationRequest{Service: service, OrganizationId: d.org, BillingAccountId: id, UserId: "alice", OrganizationName: "Studio"}))
		if err != nil {
			t.Fatal(err)
		}
	}
	unlink := func() {
		t.Helper()
		_, err := f.Client().UnlinkOrganization(ctx, connect.NewRequest(&accounts.UnlinkOrganizationRequest{Service: service, OrganizationId: d.org}))
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(id string) {
		t.Helper()
		resp, err := client.GetBillingStatus(ctx, connect.NewRequest(&pb.GetBillingStatusRequest{OrganizationId: d.org}))
		if err != nil {
			t.Fatal(err)
		}
		if resp.Msg.GetBillingAccountId() != id || resp.Msg.Billing.Linked != (id != "") || (resp.Msg.Billing.Phase == pb.BillingPhase_BILLING_PHASE_ALLOWED) != (id != "") {
			t.Fatalf("want payer %q, got %v", id, resp.Msg)
		}
	}
	first, second := newUUID(t), newUUID(t)
	link(first)
	check(first)
	if err := env.App.Billing.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	f.Fail(accountstest.MethodGetOrganizationBilling, connect.NewError(connect.CodeUnavailable, errors.New("offline")))
	check(first)
	env.Clock.Advance(2 * time.Hour)
	// An empty poll cannot confirm the link because the feed omits unlinks.
	if err := env.App.Billing.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	stale, err := client.GetBillingStatus(ctx, connect.NewRequest(&pb.GetBillingStatusRequest{OrganizationId: d.org}))
	if err != nil || !stale.Msg.Billing.Linked || stale.Msg.Billing.Phase != pb.BillingPhase_BILLING_PHASE_BLOCKED {
		t.Fatalf("expired approval: %v %v", stale, err)
	}
	f.Fail(accountstest.MethodGetOrganizationBilling, nil)
	check(first)
	_, err = client.UnlinkBillingAccount(ctx, connect.NewRequest(&pb.UnlinkBillingAccountRequest{OrganizationId: d.org}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("local unlink: %v", err)
	}
	unlink()
	link(second)
	check(second)
	unlink()
	check("")
	_, err = client.LinkBillingAccount(ctx, connect.NewRequest(&pb.LinkBillingAccountRequest{OrganizationId: d.org, BillingAccountId: first}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("local link: %v", err)
	}
	link(first)
	if err := env.App.Billing.CheckLinkPresence(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := env.App.Billing.Load(ctx, env.DB.Pool, d.org)
	if err != nil || st.BillingAccountID != first {
		t.Fatalf("background link: %+v %v", st, err)
	}
}
