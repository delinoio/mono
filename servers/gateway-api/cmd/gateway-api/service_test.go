// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"google.golang.org/protobuf/proto"
)

func TestServiceAccess(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	database := fixture.NewEmptyURL(t)
	validator, token := testAuth(t)
	alice, bob := token("alice", "gateway:manage"), token("bob", "gateway:manage")
	key := make([]byte, 32)
	control, err := openControl(ctx, database, key, limits{installations: defaultMaxInstallations, receipts: defaultMaxReceipts})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(control.pool.Close)
	engine, err := gateway.OpenManaged(ctx, database, key, func(origin string) bool { return origin == "https://api.openai.com" })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	api := &server{control: control, engine: engine, validator: validator, directory: grants(), allowUsage: testUsage{}.Allow}
	engine.SetHostedInference(api.infer, api.canStartInference, nil)
	srv := httptest.NewServer(api.handler())
	t.Cleanup(srv.Close)
	client := gatewayv1connect.NewManagementServiceClient(srv.Client(), srv.URL, connect.WithProtoJSON())
	request := func(auth string, msg *v1.ExecuteRequest) *connect.Request[v1.ExecuteRequest] {
		req := authorized(auth, msg)
		if auth == bob {
			req.Header().Set("Delino-Organization-Id", otherOrg)
		}
		return req
	}
	call := func(auth, workspace, action string, input any, want connect.Code) string {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Execute(ctx, request(auth, &v1.ExecuteRequest{Action: action, Workspace: workspace, InputJson: string(raw)}))
		if err != nil {
			if connect.CodeOf(err) != want {
				t.Fatalf("%s returned %v, want %v", action, err, want)
			}
			return ""
		}
		if want != 0 {
			t.Fatalf("%s succeeded, want %v", action, want)
		}
		return res.Msg.ResultJson
	}
	type object = map[string]any
	const denied, unauthenticated = connect.CodePermissionDenied, connect.CodeUnauthenticated
	directory := func(auth string) identity.Directory {
		t.Helper()
		var d identity.Directory
		if err := json.Unmarshal([]byte(call(auth, "", "identity.list", object{}, 0)), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	if d := directory(alice); len(d.Teams) != 0 || len(d.Workspaces) != 0 || len(d.Organizations) != 1 || d.Organizations[0].ID != testOrg {
		t.Fatal("directory lookup must expose only the selected organization before team creation")
	}
	call(alice, "", "team.create", object{"Name": "Studio", "Organization": testOrg}, 0)
	call(bob, "", "team.create", object{"Name": "Other", "Organization": otherOrg}, 0)
	mine, theirs := directory(alice), directory(bob)
	ws, team := mine.Workspaces[0].ID, mine.Teams[0].ID
	issue := func(scope string, expires time.Time) identity.IssuedService {
		t.Helper()
		in := object{"Name": "agent", "Scope": scope, "Role": "member", "Permissions": []string{"view", "use"}}
		if !expires.IsZero() {
			in["ExpiresAt"] = expires
		}
		var issued identity.IssuedService
		if err := json.Unmarshal([]byte(call(alice, "", "service.create", in, 0)), &issued); err != nil {
			t.Fatal(err)
		}
		return issued
	}
	grant := object{"Name": "agent", "Role": "viewer", "Permissions": []string{"view"}}
	for _, scope := range []string{mine.Organizations[0].ID, theirs.Teams[0].ID, theirs.Workspaces[0].ID, "", "unknown"} {
		grant["Scope"] = scope
		call(alice, "", "service.create", grant, denied)
	}
	// A person's own account ID is not a scope a service can have.
	grant["Scope"] = mine.Actor
	call(alice, "", "service.create", grant, connect.CodeInvalidArgument)
	grant["Scope"], grant["ExpiresAt"] = team, time.Now().Add(-time.Minute)
	call(alice, "", "service.create", grant, connect.CodeInvalidArgument)
	// A directory admin cannot delegate an admin role.
	call(alice, "", "service.create", object{"Name": "admin", "Scope": ws, "Role": "admin", "Permissions": []string{"manage"}}, denied)
	agent := issue(ws, time.Now().Add(time.Hour))
	if got := directory(alice); len(got.Services) != 1 || got.Services[0].ID != agent.ID || got.Services[0].ExpiresAt.IsZero() || got.Services[0].Workspace != ws {
		t.Fatalf("unexpected services %+v", got.Services)
	}

	// The hosted limits say what to correct. A scope of another user gives the
	// same answer as an absent one, also when the input has another problem.
	t.Run("denials", func(t *testing.T) {
		failure := func(auth, workspace, action string, input any) *v1.Failure {
			t.Helper()
			raw, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.Execute(ctx, request(auth, &v1.ExecuteRequest{Action: action, Workspace: workspace, InputJson: string(raw)}))
			var rpc *connect.Error
			if !errors.As(err, &rpc) || len(rpc.Details()) != 1 {
				t.Fatalf("%s returned %v", action, err)
			}
			value, err := rpc.Details()[0].Value()
			if err != nil {
				t.Fatal(err)
			}
			f := value.(*v1.Failure)
			f.RequestId = ""
			return f
		}
		service := func(scope string, extra object) object {
			in := object{"Name": "agent", "Scope": scope, "Role": "viewer", "Permissions": []string{"view"}}
			maps.Copy(in, extra)
			return in
		}
		if got := failure(alice, "", "service.create", service(mine.Organizations[0].ID, nil)); got.Code != "permission_denied" || got.Field != "/Scope" || got.Message == "" {
			t.Errorf("unexpected failure %v", got)
		}
		if got := directory(alice); len(got.Services) != 1 {
			t.Error("a refused service stayed in the state")
		}
		if got := failure(alice, "", "service.create", service(team, object{"ExpiresAt": time.Now().Add(-time.Minute)})); got.Code != "invalid_input" || got.Field != "/ExpiresAt" {
			t.Errorf("unexpected failure %v", got)
		}
		for _, extra := range []object{nil, {"Role": "root"}, {"Name": ""}, {"Permissions": "view"}, {"ExpiresAt": "2001-01-01T00:00:00Z"}} {
			absent := failure(alice, "", "service.create", service("019b5c7e-2a41-7c02-8e14-3b9d7f60a5c1", extra))
			if extra == nil && absent.Message != "" {
				t.Errorf("explained an absent scope: %v", absent)
			}
			for _, scope := range []string{theirs.Organizations[0].ID, theirs.Teams[0].ID, theirs.Workspaces[0].ID} {
				if got := failure(alice, "", "service.create", service(scope, extra)); !proto.Equal(got, absent) {
					t.Errorf("a scope of another user returned %v, want %v", got, absent)
				}
			}
		}
		for _, auth := range []string{alice, agent.Token} {
			for _, ws := range []string{theirs.Workspaces[0].ID, "019b5c7e-2a41-7c02-8e14-3b9d7f60a5c1"} {
				if got := failure(auth, ws, "config.preview", object{"YAML": "Health: {ProbeInterval: 1}"}); got.Code != "permission_denied" || got.Message != "" {
					t.Errorf("explained a workspace without access: %v", got)
				}
			}
			got := failure(auth, ws, "config.preview", object{"YAML": "Health: {ProbeInterval: 1}"})
			if auth == agent.Token {
				if got.Code != "permission_denied" || got.Field != "" {
					t.Errorf("disclosed configuration details to a member: %v", got)
				}
			} else if got.Field != "/YAML/Health/ProbeInterval" {
				t.Errorf("unexpected failure %v", got)
			}
			var described struct{ Available bool }
			if err := json.Unmarshal([]byte(call(auth, "", "action.describe", object{"Action": "service.create"}, 0)), &described); err != nil || !described.Available {
				t.Error("service.create is not available", err)
			}
		}
		if got := failure(agent.Token, "", "service.create", service(team, nil)); got.Message != "A service account cannot use this action." {
			t.Errorf("unexpected failure %v", got)
		}
		if got := failure(identity.ServiceTokenPrefix+"unknown", ws, "alias.set", object{"Name": 1}); got.Code != "authentication_required" || got.Message != "" {
			t.Errorf("explained an unknown token: %v", got)
		}
	})

	t.Run("manages its workspace", func(t *testing.T) {
		if got := directory(agent.Token); got.Actor != agent.ID || len(got.Workspaces) != 1 || got.Workspaces[0].ID != ws {
			t.Fatalf("unexpected directory %+v", got)
		}
		const doc = "Providers: {demo: {Name: demo, Mock: true}}\nAliases: {coding: {Name: coding, Routes: [{Provider: demo, Model: demo-v1, Context: 8192, Free: true}]}}\nDefaultAlias: coding"
		call(agent.Token, ws, "config.apply", object{"YAML": doc}, denied)
		call(agent.Token, ws, "key.issue", object{}, denied)
		var preview struct{ Confirmation string }
		if err := json.Unmarshal([]byte(call(alice, ws, "config.preview", object{"YAML": doc}, 0)), &preview); err != nil {
			t.Fatal(err)
		}
		call(alice, ws, "config.apply", object{"YAML": doc, "Confirmation": preview.Confirmation}, 0)
		if history := call(alice, ws, "config.history", object{}, 0); !strings.Contains(history, "coding") {
			t.Fatal("revision missing from history")
		}
		call(alice, ws, "config.rollback", object{"Version": 1}, 0)
		call(alice, ws, "status.get", object{}, 0)
		call(alice, ws, "monitor.configure", object{"Rules": []object{{"Name": "down", "Kind": "incident", "Threshold": 1}}}, 0)
		if got := call(alice, ws, "monitor.get", object{}, 0); !strings.Contains(got, `"Alerts":[]`) || !strings.Contains(got, `"down"`) {
			t.Fatalf("unexpected monitoring %s", got)
		}
		var issued struct{ Token string }
		if err := json.Unmarshal([]byte(call(alice, ws, "key.issue", object{}, 0)), &issued); err != nil {
			t.Fatal(err)
		}
		if status := infer(t, srv, issued.Token); status != http.StatusOK {
			t.Fatalf("inference returned %d", status)
		}
	})

	// The two callers share every hosted restriction.
	t.Run("hosted restrictions", func(t *testing.T) {
		for _, auth := range []string{alice, agent.Token} {
			call(auth, ws, "provider.set", object{"Name": "p", "BaseURL": "https://example.org", "RequiresKey": true}, denied)
			call(auth, ws, "provider.set", object{"Name": "p", "BaseURL": "https://api.openai.com"}, denied)
			call(auth, ws, "provider.set", object{"Name": "p", "BaseURL": "https://api.openai.com", "RequiresKey": true, "Local": true}, denied)
			call(auth, ws, "credential.set", object{"Name": "k", "Provider": "p", "Ref": "local"}, denied)
			call(auth, ws, "config.preview", object{"YAML": "Providers: {p: {Name: p, BaseURL: 'https://example.org', RequiresKey: true}}"}, denied)
			call(auth, ws, "config.apply", object{"YAML": "Providers: {p: {Name: p, BaseURL: 'https://api.openai.com', RequiresKey: true, Local: true}}"}, denied)
			call(auth, ws, "monitor.configure", object{"Rules": []object{{"Name": "down", "Kind": "incident", "Threshold": 1, "Destination": "ops", "MaxAttempts": 1}}}, denied)
			call(auth, ws, "monitor.configure", object{"Publish": []object{{"Label": "Status"}}}, denied)
			for _, action := range []string{"backup.create", "backup.restore", "monitor.replay", "key.schedule", "hybrid.status", "login", "oidc.link", "recover", "organization.create", "invite", "role.bind", "role.remove", "team.transfer", "session.list", "session.revoke", "billing.set", "unknown"} {
				call(auth, ws, action, object{}, denied)
			}
			call(auth, "", "audit.list", object{}, denied)
			call(auth, theirs.Workspaces[0].ID, "config.get", object{}, denied)
		}
	})

	t.Run("service boundaries", func(t *testing.T) {
		call(agent.Token, "", "service.create", object{"Name": "child", "Scope": team, "Role": "viewer", "Permissions": []string{"view"}}, denied)
		call(agent.Token, "", "service.revoke", object{"ID": agent.ID}, denied)
		call(agent.Token, "", "team.create", object{"Name": "x", "Organization": mine.Organizations[0].ID}, denied)
		call(agent.Token, "", "workspace.create", object{"Name": "x", "Team": team}, denied)
		var next identity.Workspace
		if err := json.Unmarshal([]byte(call(alice, "", "workspace.create", object{"Name": "Next", "Team": team}, 0)), &next); err != nil {
			t.Fatal(err)
		}
		call(agent.Token, next.ID, "config.get", object{}, denied)
		call(bob, "", "service.revoke", object{"ID": agent.ID}, denied)

		cloud := gatewayv1connect.NewCloudServiceClient(srv.Client(), srv.URL, connect.WithProtoJSON())
		if _, err := cloud.RegisterInstallation(ctx, authorized(agent.Token, &v1.RegisterInstallationRequest{Name: "edge"})); connect.CodeOf(err) != unauthenticated {
			t.Fatalf("service token registered an installation: %v", err)
		}
		if _, err := cloud.ListInstallations(ctx, authorized(agent.Token, &v1.ListInstallationsRequest{})); connect.CodeOf(err) != unauthenticated {
			t.Fatalf("service token listed installations: %v", err)
		}
		hybrid := gatewayv1connect.NewHybridServiceClient(srv.Client(), srv.URL, connect.WithProtoJSON())
		if _, err := hybrid.Fetch(ctx, authorized(agent.Token, &v1.HybridFetchRequest{InstallationId: "01890a5d-ac96-774b-bcce-b302099a8057"})); connect.CodeOf(err) != unauthenticated {
			t.Fatalf("service token fetched a policy: %v", err)
		}
		if status := infer(t, srv, agent.Token); status != http.StatusUnauthorized {
			t.Fatalf("service token ran inference: %d", status)
		}
	})

	t.Run("credentials", func(t *testing.T) {
		teamwide := issue(team, time.Time{})
		call(identity.ServiceTokenPrefix+"unknown", ws, "config.get", object{}, unauthenticated)
		call(identity.ServiceTokenPrefix, ws, "config.get", object{}, unauthenticated)
		// A Logto machine token has its client as the subject.
		call(token("client", "gateway:manage"), ws, "config.get", object{}, unauthenticated)
		req := authorized(agent.Token, &v1.ExecuteRequest{Action: "config.get", Workspace: ws})
		req.Header().Add("Authorization", "Bearer "+alice)
		if _, err := client.Execute(ctx, req); connect.CodeOf(err) != unauthenticated {
			t.Fatalf("accepted two credentials: %v", err)
		}
		call(teamwide.Token, ws, "config.get", object{}, 0)
		call(alice, "", "service.revoke", object{"ID": teamwide.ID}, 0)
		call(teamwide.Token, ws, "config.get", object{}, unauthenticated)
		brief := issue(ws, time.Now().Add(300*time.Millisecond))
		time.Sleep(400 * time.Millisecond)
		call(brief.Token, ws, "config.get", object{}, unauthenticated)
	})
}

func infer(t *testing.T, srv *httptest.Server, token string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/chat/completions", strings.NewReader(`{"messages":[{"role":"user","content":"hello"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}
