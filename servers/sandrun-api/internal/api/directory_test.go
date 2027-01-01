// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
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
	grant         productaccess.Grant
	err           error
	membershipErr error
	activateErr   error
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
	if directory.membershipErr != nil {
		return productaccess.Membership{}, directory.membershipErr
	}
	return productaccess.Membership{ID: directory.grant.MembershipID}, nil
}
func (directory *runDirectory) Activate(context.Context, string, string) error {
	return directory.activateErr
}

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

type directorySyncWarning struct {
	Step           string `json:"step"`
	Error          string `json:"error"`
	OrganizationID string `json:"organization_id"`
	MembershipID   string `json:"membership_id"`
}

func newDirectoryWorkerEnv(t *testing.T, directory *runDirectory) (*testenv.Env, string) {
	t.Helper()
	env := testenv.New(t, func(options *app.Options) { options.Directory = directory; options.SandCrewClientID = "crew" })
	env.StopBackground()
	org := directory.grant.OrganizationID
	env.NewAPIKey(org, "viewer")
	return env, org
}

func directorySyncWarnings(t *testing.T, logs string) []directorySyncWarning {
	t.Helper()
	var warnings []directorySyncWarning
	for _, line := range strings.Split(logs, "\n") {
		if !strings.Contains(line, `"msg":"sandrun_directory_sync_failed"`) {
			continue
		}
		var warning directorySyncWarning
		if err := json.Unmarshal([]byte(line), &warning); err != nil {
			t.Fatalf("parse log record %q: %v", line, err)
		}
		warnings = append(warnings, warning)
	}
	return warnings
}

func runDirectoryWorkerUntilWarning(t *testing.T, env *testenv.Env) []directorySyncWarning {
	t.Helper()
	workerCtx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- env.App.Service.DirectoryWorker(workerCtx) }()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(env.Logs.String(), `"msg":"sandrun_directory_sync_failed"`) {
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("directory worker did not log a sync failure")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("directory worker: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("directory worker did not stop")
	}
	return directorySyncWarnings(t, env.Logs.String())
}

func TestDirectoryWorkerLogsMembershipFailure(t *testing.T) {
	t.Parallel()
	directory := &runDirectory{grant: productaccess.Grant{OrganizationID: api.NewID(), MembershipID: api.NewID(), Name: "Studio", Created: time.Now(), Role: accounts.ProductRole_PRODUCT_ROLE_ADMIN}}
	env, org := newDirectoryWorkerEnv(t, directory)
	ctx := t.Context()
	if _, err := env.DB.Pool.Exec(ctx, "UPDATE memberships SET check_after = now() - interval '1 minute' WHERE organization_id = $1 AND user_id = $2", org, "viewer"); err != nil {
		t.Fatal(err)
	}
	directory.membershipErr = errors.New("membership lookup failed")
	warnings := runDirectoryWorkerUntilWarning(t, env)
	if len(warnings) != 1 {
		t.Fatalf("warnings = %+v, want 1", warnings)
	}
	warning := warnings[0]
	if warning.Step != "reconcile_member" || warning.Error != "membership lookup failed" || warning.OrganizationID != org || warning.MembershipID != directory.grant.MembershipID {
		t.Fatalf("warning = %+v", warning)
	}
}

func TestDirectoryWorkerLogsActivationFailure(t *testing.T) {
	t.Parallel()
	directory := &runDirectory{grant: productaccess.Grant{OrganizationID: api.NewID(), MembershipID: api.NewID(), Name: "Studio", Created: time.Now(), Role: accounts.ProductRole_PRODUCT_ROLE_ADMIN}}
	env, org := newDirectoryWorkerEnv(t, directory)
	ctx := t.Context()
	if _, err := env.DB.Pool.Exec(ctx, "UPDATE memberships SET check_after = now() + interval '1 minute' WHERE organization_id = $1", org); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO sandrun_activations (organization_id, membership_id) VALUES ($1, $2)", org, directory.grant.MembershipID); err != nil {
		t.Fatal(err)
	}
	directory.activateErr = errors.New("activation failed")
	warnings := runDirectoryWorkerUntilWarning(t, env)
	if len(warnings) != 1 {
		t.Fatalf("warnings = %+v, want 1", warnings)
	}
	warning := warnings[0]
	if warning.Step != "activate" || warning.Error != "activation failed" || warning.OrganizationID != org || warning.MembershipID != directory.grant.MembershipID {
		t.Fatalf("warning = %+v", warning)
	}
}

func TestDirectoryWorkerIdleWritesNoWarning(t *testing.T) {
	t.Parallel()
	directory := &runDirectory{grant: productaccess.Grant{OrganizationID: api.NewID(), MembershipID: api.NewID(), Name: "Studio", Created: time.Now(), Role: accounts.ProductRole_PRODUCT_ROLE_ADMIN}}
	env, org := newDirectoryWorkerEnv(t, directory)
	ctx := t.Context()
	if _, err := env.DB.Pool.Exec(ctx, "UPDATE memberships SET check_after = now() + interval '1 minute' WHERE organization_id = $1", org); err != nil {
		t.Fatal(err)
	}
	workerCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- env.App.Service.DirectoryWorker(workerCtx) }()
	time.Sleep(150 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("directory worker: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("directory worker did not stop")
	}
	if warnings := directorySyncWarnings(t, env.Logs.String()); len(warnings) != 0 {
		t.Fatalf("warnings = %+v, want none", warnings)
	}
}
