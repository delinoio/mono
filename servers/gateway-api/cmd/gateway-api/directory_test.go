// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/internal/usage"
)

const (
	testOrg     = "01977670-155b-7000-a000-000000000011"
	otherOrg    = "01977670-155b-7000-a000-000000000012"
	aliceMember = "01977670-155b-7000-a000-000000000013"
)

func grants() testDirectory {
	return testDirectory{
		"alice": {OrganizationID: testOrg, MembershipID: aliceMember, Role: accounts.ProductRole_PRODUCT_ROLE_ADMIN},
		"bob":   {OrganizationID: otherOrg, MembershipID: "01977670-155b-7000-a000-000000000014", Role: accounts.ProductRole_PRODUCT_ROLE_ADMIN},
	}
}

type testDirectory map[string]productaccess.Grant

func (directory testDirectory) Check(_ context.Context, user, org string) (productaccess.Grant, error) {
	grant, ok := directory[user]
	if !ok || org != grant.OrganizationID {
		return productaccess.Grant{}, productaccess.ErrDenied
	}
	return grant, nil
}

func (testDirectory) Activate(context.Context, string, string) error { return nil }

func TestSelectedRejectsInvalidOrganizationHeader(t *testing.T) {
	t.Parallel()
	var api server
	for _, tc := range []struct {
		name string
		ids  []string
	}{
		{name: "missing"},
		{name: "repeated", ids: []string{testOrg, testOrg}},
		{name: "invalid", ids: []string{"not-a-uuid"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			header := make(http.Header)
			for _, id := range tc.ids {
				header.Add(productaccess.OrganizationHeader, id)
			}
			if _, err := api.selected(t.Context(), "alice", header); connect.CodeOf(err) != connect.CodePermissionDenied {
				t.Fatalf("selected returned %v, want permission_denied", err)
			}
		})
	}
}

func TestDirectoryWorkspaces(t *testing.T) {
	t.Parallel()
	const org = "01977670-155b-7000-a000-000000000001"
	const admin = "01977670-155b-7000-a000-000000000002"
	const member = "01977670-155b-7000-a000-000000000003"
	const other = "01977670-155b-7000-a000-000000000004"
	ctx := t.Context()
	engine, err := gateway.OpenManaged(ctx, fixture.NewEmptyURL(t), make([]byte, 32), func(url string) bool { return url == "https://provider.example" })
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	validator, token := testAuth(t)
	directory := testDirectory{
		"alice": {OrganizationID: org, MembershipID: admin, Role: accounts.ProductRole_PRODUCT_ROLE_ADMIN},
		"bob":   {OrganizationID: org, MembershipID: member, Role: accounts.ProductRole_PRODUCT_ROLE_MEMBER},
		"carol": {OrganizationID: other, MembershipID: "01977670-155b-7000-a000-000000000005", Role: accounts.ProductRole_PRODUCT_ROLE_ADMIN},
	}
	api := server{engine: engine, validator: validator, directory: directory}
	call := func(user, organization, workspace, action, input string, want connect.Code) string {
		t.Helper()
		request := connect.NewRequest(&v1.ExecuteRequest{Workspace: workspace, Action: action, InputJson: input})
		auth := user
		if !strings.HasPrefix(auth, identity.ServiceTokenPrefix) {
			auth = token(user, "gateway:manage")
		}
		request.Header().Set("Authorization", "Bearer "+auth)
		if organization != "" {
			request.Header().Set(productaccess.OrganizationHeader, organization)
		}
		result, err := api.Execute(ctx, request)
		if err != nil {
			if connect.CodeOf(err) != want {
				t.Fatalf("%s: %v", action, err)
			}
			return ""
		}
		if want != 0 {
			t.Fatalf("unexpected success: %s", action)
		}
		return result.Msg.ResultJson
	}
	deliver := func(want int, complete bool) {
		t.Helper()
		count := 0
		err := engine.DeliverActivations(ctx, func(_ context.Context, organization, membership string) bool {
			count++
			if organization != org || membership != admin {
				t.Error("incorrect attribution")
			}
			return complete
		})
		if err != nil || count != want {
			t.Fatalf("deliveries: %d, %v", count, err)
		}
	}
	call("alice", "", "", "identity.list", "{}", connect.CodePermissionDenied)
	call("alice", other, "", "identity.list", "{}", connect.CodePermissionDenied)
	for _, organization := range []string{strings.ToUpper(org), org} {
		var result identity.Directory
		if err := json.Unmarshal([]byte(call("alice", organization, "", "identity.list", "{}", 0)), &result); err != nil || len(result.Workspaces) != 0 || len(result.Organizations) != 1 || result.Organizations[0].ID != org {
			t.Fatalf("identity.list with %q returned organizations %v and workspaces %v, error %v", organization, result.Organizations, result.Workspaces, err)
		}
	}
	input := `{"Organization":"` + org + `","Name":"Studio"}`
	call("bob", org, "", "team.create", input, connect.CodePermissionDenied)
	deliver(0, true)
	call("alice", strings.ToUpper(org), "", "team.create", input, 0)
	deliver(1, false)
	deliver(1, true)
	deliver(0, true)
	var result identity.Directory
	if err := json.Unmarshal([]byte(call("bob", org, "", "identity.list", "{}", 0)), &result); err != nil || len(result.Teams) != 1 || result.Teams[0].Name != "Studio" || result.Teams[0].Organization != org || len(result.Workspaces) != 1 {
		t.Fatalf("identity.list returned teams %v and workspaces %v, error %v", result.Teams, result.Workspaces, err)
	}
	workspace := result.Workspaces[0].ID
	call("bob", org, workspace, "usage.get", "{}", 0)
	call("carol", other, workspace, "usage.get", "{}", connect.CodePermissionDenied)
	call("bob", org, workspace, "key.issue", "{}", connect.CodePermissionDenied)
	var issued struct{ Token string }
	if err := json.Unmarshal([]byte(call("alice", org, workspace, "key.issue", "{}", 0)), &issued); err != nil || issued.Token == "" {
		t.Fatal("key not issued")
	}
	var service struct{ Token string }
	if err := json.Unmarshal([]byte(call("alice", org, "", "service.create", `{"Name":"read","Role":"viewer","Scope":"`+workspace+`","Permissions":["view"]}`, 0)), &service); err != nil || service.Token == "" {
		t.Fatal("service not issued")
	}
	call(service.Token, "", workspace, "usage.get", "{}", 0)
	call("alice", org, workspace, "provider.set", `{"Name":"test","BaseURL":"https://provider.example","RequiresKey":true}`, 0)
	call("alice", org, workspace, "credential.set", `{"Name":"cred","Provider":"test","Secret":"fixture"}`, 0)
	call("alice", org, workspace, "alias.set", `{"Name":"chat","Routes":[{"Provider":"test","Model":"model","Key":"cred","Context":4096,"Free":true}]}`, 0)
	call("alice", org, workspace, "provider.set", `{"Name":"demo","Mock":true}`, 0)
	call("alice", org, workspace, "alias.set", `{"Name":"mock","Routes":[{"Provider":"demo","Model":"test","Context":4096,"Free":true}]}`, 0)
	engine.SetHostedInference(api.infer, api.canStartInference, nil)
	checked := false
	api.allowUsage = func(_ context.Context, id string) error {
		checked = id == org
		return usage.ErrBlocked
	}
	blocked := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"chat","messages":[]}`))
	blocked.Header.Set("Authorization", "Bearer "+issued.Token)
	denied := httptest.NewRecorder()
	api.infer(denied, blocked)
	if !checked || denied.Code != http.StatusForbidden {
		t.Fatalf("billing gate: checked=%v status=%d", checked, denied.Code)
	}
	for _, op := range []struct{ method, path string }{
		{"GET", "/v1/batches/id"},
		{"GET", "/v1/files/id/content"},
		{"POST", "/v1/batches/id/cancel"},
		{"DELETE", "/v1/responses/id"},
	} {
		checked = false
		req := httptest.NewRequest(op.method, op.path, nil)
		req.Header.Set("Authorization", "Bearer "+issued.Token)
		resp := httptest.NewRecorder()
		api.infer(resp, req)
		if checked || resp.Code != http.StatusNotFound {
			t.Errorf("%s %s: billing checked=%v status=%d", op.method, op.path, checked, resp.Code)
		}
	}
	// Use the Connect handler so Playground receives the network peer.
	srv := httptest.NewServer(api.handler())
	defer srv.Close()
	client := gatewayv1connect.NewManagementServiceClient(srv.Client(), srv.URL)
	playground := connect.NewRequest(&v1.ExecuteRequest{Workspace: workspace, Action: "playground", InputJson: `{"Confirm":true,"Models":["chat","mock"],"Text":"hi","Token":"` + issued.Token + `"}`})
	playground.Header().Set("Authorization", "Bearer "+token("bob", "gateway:manage"))
	playground.Header().Set(productaccess.OrganizationHeader, org)
	resultCall, err := client.Execute(ctx, playground)
	if err != nil {
		t.Fatal(err)
	}
	var outcomes []struct{ Status int }
	if err := json.Unmarshal([]byte(resultCall.Msg.ResultJson), &outcomes); err != nil || !checked || len(outcomes) != 2 || outcomes[0].Status != http.StatusForbidden || outcomes[1].Status != http.StatusOK {
		t.Fatalf("playground results: %v %v", outcomes, err)
	}
	call("alice", org, workspace, "usage.get", "{}", 0)
	delete(directory, "alice")
	call("alice", org, workspace, "usage.get", "{}", connect.CodePermissionDenied)
	call(service.Token, "", workspace, "usage.get", "{}", connect.CodePermissionDenied)
	directory["alice"] = productaccess.Grant{OrganizationID: org, MembershipID: "01977670-155b-7000-a000-000000000006", Role: accounts.ProductRole_PRODUCT_ROLE_ADMIN}
	call(service.Token, "", workspace, "usage.get", "{}", connect.CodePermissionDenied)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer "+issued.Token)
	response := httptest.NewRecorder()
	api.infer(response, req)
	if response.Code != http.StatusForbidden {
		t.Fatalf("old key returned %d", response.Code)
	}
}
