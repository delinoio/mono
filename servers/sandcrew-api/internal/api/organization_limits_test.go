// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	accountsrpc "github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	rpc "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/server"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
)

type limitTestTokens struct{}

func (limitTestTokens) Validate(_ context.Context, token string) (logtojwt.Token, error) {
	return logtojwt.Token{Subject: token}, nil
}

func (limitTestTokens) Token(context.Context) (string, error) { return sandrunfake.Token, nil }

func limitRequest[T any](msg *T, user, address string) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+user)
	req.Header().Set("X-Forwarded-For", address)
	return req
}

func organizationTestServer(t *testing.T, database *db.DB, fake *sandrunfake.Fake, clock func() time.Time) *httptest.Server {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	upstream := sandrun.New(fake.URL, limitTestTokens{}, nil, log)
	service := &Service{
		DB: database, Tokens: limitTestTokens{}, SandRun: upstream, Limits: server.NewLimits(clock), Log: log,
		Directory: &membership.Directory{DB: database, Client: productaccess.New(fake.URL, fake.URL+"/token", "machine", "secret", accounts.Product_PRODUCT_SANDCREW)}, Sessions: &sessions.Service{DB: database},
	}
	httpServer := httptest.NewServer(service.Handler())
	t.Cleanup(httpServer.Close)
	return httpServer
}

func TestAllowRunnerProfileQueuesActivation(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	fake := sandrunfake.New(t)
	org, profile := dbtest.ID(t), dbtest.ID(t)
	fake.SetMember(org, "alice", sandrunv1.Role_ROLE_OWNER)
	fake.SetProfiles(org, sandrunfake.Profile(profile))
	httpServer := organizationTestServer(t, database, fake, time.Now)
	organizations := rpc.NewOrganizationServiceClient(httpServer.Client(), httpServer.URL)
	ctx := t.Context()
	allow := func(id string) error {
		_, err := organizations.AllowRunnerProfile(ctx, limitRequest(&pb.AllowRunnerProfileRequest{OrganizationId: org, RunnerProfileId: id}, "alice", "198.51.100.1"))
		return err
	}
	check := func(want bool) {
		t.Helper()
		var queued bool
		err := database.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM directory_activations JOIN directory_members USING(membership_id)
 WHERE organization_id=$1 AND user_id='alice')`, org).Scan(&queued)
		if err != nil || queued != want {
			t.Fatalf("activation queued = %v, want %v: %v", queued, want, err)
		}
	}
	if err := allow(dbtest.ID(t)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("unknown profile: %v", err)
	}
	check(false)
	if err := allow(profile); err != nil {
		t.Fatal(err)
	}
	check(true)
	// Simulate the activation worker consuming the entry before a repeat.
	if _, err := database.Pool.Exec(ctx, "DELETE FROM directory_activations"); err != nil {
		t.Fatal(err)
	}
	if err := allow(profile); err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestOrganizationPassThroughLimit(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	fake := sandrunfake.New(t)
	org, profile := dbtest.ID(t), dbtest.ID(t)
	fake.SetMember(org, "alice", sandrunv1.Role_ROLE_OWNER)
	fake.SetMember(org, "bob", sandrunv1.Role_ROLE_MEMBER)
	fake.SetProfiles(org, sandrunfake.Profile(profile))
	var seconds atomic.Int64
	clock := func() time.Time { return time.Unix(seconds.Load(), 0) }
	httpServer := organizationTestServer(t, database, fake, clock)
	organizations := rpc.NewOrganizationServiceClient(httpServer.Client(), httpServer.URL)
	sessionClient := rpc.NewSessionServiceClient(httpServer.Client(), httpServer.URL)
	ctx := t.Context()
	const firstAddress, secondAddress = "198.51.100.1", "198.51.100.2"
	listOrganizations := func(user, address string) error {
		_, err := organizations.ListOrganizations(ctx, limitRequest(&pb.ListOrganizationsRequest{}, user, address))
		return err
	}
	calls := []struct {
		name string
		call func(string) error
	}{
		{"ListOrganizations", func(address string) error { return listOrganizations("alice", address) }},
		{"ListRunnerProfiles", func(address string) error {
			_, err := organizations.ListRunnerProfiles(ctx, limitRequest(&pb.ListRunnerProfilesRequest{OrganizationId: org}, "alice", address))
			return err
		}},
		{"UpdateOrganizationSettings", func(address string) error {
			_, err := organizations.UpdateOrganizationSettings(ctx, limitRequest(&pb.UpdateOrganizationSettingsRequest{
				OrganizationId: org,
				Settings:       &pb.OrganizationSettings{AllowedRunnerProfileIds: []string{profile}},
				UpdateMask:     &fieldmaskpb.FieldMask{Paths: []string{"allowed_runner_profile_ids"}},
			}, "alice", address))
			return err
		}},
	}
	for range 10 {
		for _, rpc := range calls {
			if err := rpc.call(firstAddress); err != nil {
				t.Fatalf("%s within the burst: %v", rpc.name, err)
			}
		}
	}
	for _, rpc := range calls {
		if err := rpc.call(secondAddress); connect.CodeOf(err) != connect.CodeResourceExhausted {
			t.Fatalf("%s after the burst: got %v, want resource_exhausted", rpc.name, err)
		}
	}
	if got := len(fake.Calls("ListProductOrganizations", "ListDevSessionProfiles")); got != 30 {
		t.Fatalf("Product and profile calls: got %d, want 30", got)
	}
	if err := listOrganizations("bob", secondAddress); err != nil {
		t.Fatalf("ListOrganizations for a different user: %v", err)
	}
	if _, err := sessionClient.ListSessions(ctx, limitRequest(&pb.ListSessionsRequest{OrganizationId: org}, "alice", secondAddress)); err != nil {
		t.Fatalf("ListSessions after the pass-through burst: %v", err)
	}
	if got := len(fake.Calls("CheckProductAccess")); got != 23 {
		t.Fatalf("Accounts grant checks: got %d, want 23", got)
	}
	allow := func(address string) error {
		_, err := organizations.AllowRunnerProfile(ctx, limitRequest(&pb.AllowRunnerProfileRequest{OrganizationId: org, RunnerProfileId: profile}, "alice", address))
		return err
	}
	if err := allow(secondAddress); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("AllowRunnerProfile after the shared burst: got %v, want resource_exhausted", err)
	}
	seconds.Add(1)
	if err := allow(secondAddress); err != nil {
		t.Fatalf("AllowRunnerProfile after one second: %v", err)
	}
	if err := listOrganizations("alice", firstAddress); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("ListOrganizations after spending the refilled token: got %v, want resource_exhausted", err)
	}
}

type limitTestDirectory struct {
	accountsrpc.UnimplementedProductAccessServiceHandler
	lookups atomic.Int32
}

func (d *limitTestDirectory) ListProductOrganizations(context.Context, *connect.Request[accounts.ListProductOrganizationsRequest]) (*connect.Response[accounts.ListProductOrganizationsResponse], error) {
	d.lookups.Add(1)
	return connect.NewResponse(&accounts.ListProductOrganizationsResponse{}), nil
}

func TestListOrganizationsPassThroughLimitInDirectoryMode(t *testing.T) {
	t.Parallel()
	directory := new(limitTestDirectory)
	mux := http.NewServeMux()
	mux.Handle(accountsrpc.NewProductAccessServiceHandler(directory))
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"machine","expires_in":3600,"token_type":"Bearer"}`)
	})
	upstream := httptest.NewServer(mux)
	defer upstream.Close()
	var seconds atomic.Int64
	limits := server.NewLimits(func() time.Time { return time.Unix(seconds.Load(), 0) })
	for range 30 {
		if err := limits.RPC(rpc.OrganizationServiceListRunnerProfilesProcedure, "alice", "org"); err != nil {
			t.Fatal(err)
		}
	}
	service := &Service{
		Tokens: limitTestTokens{}, Limits: limits, Log: slog.New(slog.DiscardHandler),
		Directory: &membership.Directory{Client: productaccess.New(upstream.URL, upstream.URL+"/token", "crew", "secret", accounts.Product_PRODUCT_SANDCREW)},
	}
	httpServer := httptest.NewServer(service.Handler())
	defer httpServer.Close()
	client := rpc.NewOrganizationServiceClient(httpServer.Client(), httpServer.URL)
	req := func() *connect.Request[pb.ListOrganizationsRequest] {
		return limitRequest(&pb.ListOrganizationsRequest{}, "alice", "198.51.100.1")
	}
	if _, err := client.ListOrganizations(t.Context(), req()); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("ListOrganizations at the limit: got %v, want resource_exhausted", err)
	}
	if got := directory.lookups.Load(); got != 0 {
		t.Fatalf("Accounts business calls at the limit: got %d, want 0", got)
	}
	seconds.Add(1)
	if _, err := client.ListOrganizations(t.Context(), req()); err != nil {
		t.Fatalf("ListOrganizations after one second: %v", err)
	}
	if got := directory.lookups.Load(); got != 1 {
		t.Fatalf("Accounts business calls after refill: got %d, want 1", got)
	}
}
