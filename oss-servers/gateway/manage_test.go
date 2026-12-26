// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/store"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"github.com/jackc/pgx/v5"
)

func TestManagementGrants(t *testing.T) {
	t.Parallel()
	if len(actionSpecs)+1 != v1.ManagementAction(0).Descriptor().Values().Len() {
		t.Fatal("missing action spec")
	}
	for _, spec := range actionSpecs {
		if scope, _ := managementGrant(spec.Name); scope == unknownAction {
			t.Fatalf("missing grant for %s", spec.Name)
		}
	}
	for _, action := range []string{"credential.set", "provider.set", "credential.revoke", "config.apply", "backup.restore", "model.sync"} {
		if scope, p := managementGrant(action); scope != workspaceAction || p != identity.ManageKeys {
			t.Fatalf("%s has incorrect grant", action)
		}
	}
	for _, action := range []string{"bootstrap", "service.regenerate", "key.unknown", "model.sync.extra", ""} {
		if scope, _ := managementGrant(action); scope != unknownAction {
			t.Fatalf("permitted unknown action %q", action)
		}
	}
}

func TestManagementConnect(t *testing.T) {
	t.Parallel()
	url := os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	name := newID()
	db, err := store.Open[state](ctx, url, name, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer func() {
		conn, err := pgx.Connect(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(ctx)
		if _, err = conn.Exec(ctx, "DELETE FROM delino_gateway_state WHERE installation=$1", name); err != nil {
			t.Error(err)
		}
	}()
	var owner identity.Session
	var team string
	if err := db.Update(ctx, func(s *state) error {
		var err error
		owner, err = s.Identity.Bootstrap("owner@example.test", "a test password", time.Now())
		team = s.Identity.Workspaces[owner.Workspace].Team
		return err
	}); err != nil {
		t.Fatal(err)
	}
	g := &gateway{db: db}
	_, handler := gatewayv1connect.NewManagementServiceHandler(g)
	server := httptest.NewServer(handler)
	defer server.Close()
	client := gatewayv1connect.NewManagementServiceClient(server.Client(), server.URL, connect.WithProtoJSON())
	calls := 0
	typed := connect.NewRequest(&v1.ExecuteRequest{Operation: v1.ManagementAction_MANAGEMENT_ACTION_IDENTITY_LIST})
	typed.Header().Set("Authorization", "Bearer "+owner.Token)
	if _, err := client.Execute(ctx, typed); err != nil {
		t.Fatal(err)
	}
	calls++
	typed.Msg.Action = "login"
	if _, err := client.Execute(ctx, typed); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal("accepted ambiguous operation")
	}
	calls++
	call := func(token, ws, action, input string, want connect.Code, out any) {
		t.Helper()
		calls++
		req := connect.NewRequest(&v1.ExecuteRequest{Action: action, Workspace: ws, InputJson: input})
		if token != "" {
			req.Header().Set("Authorization", "Bearer "+token)
		}
		res, err := client.Execute(ctx, req)
		if want != 0 {
			var e *connect.Error
			if !errors.As(err, &e) || e.Code() != want || len(e.Details()) != 1 {
				t.Fatalf("%s: got %v, want %s", action, err, want)
			}
			v, err := e.Details()[0].Value()
			detail, ok := v.(*v1.Failure)
			if err != nil || !ok || detail.RequestId == "" || detail.RequestId != e.Meta().Get("X-Request-ID") || detail.Code != e.Message() {
				t.Fatalf("missing failure metadata for %s", action)
			}
			return
		}
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if res.Msg.RequestId == "" || res.Header().Get("X-Request-ID") != res.Msg.RequestId || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("missing response metadata")
		}
		if out != nil && json.Unmarshal([]byte(res.Msg.ResultJson), out) != nil {
			t.Fatalf("invalid response for %s", action)
		}
	}
	ws := owner.Workspace
	var issued keys.Issued
	call(owner.Token, ws, "key.issue", "{}", 0, &issued)
	call(issued.Token, ws, "identity.list", "{}", connect.CodeUnauthenticated, nil)
	call(owner.Token, ws, "key.issue", `{"Owner":"missing"}`, connect.CodePermissionDenied, nil)
	call(owner.Token, ws, "do-not-log-action", `{"Password":"do-not-log-body"}`, connect.CodeInvalidArgument, nil)
	call("", ws, "login", `{"Email":"owner@example.test","Password":"do-not-log-body"}`, connect.CodeUnauthenticated, nil)
	var svc identity.IssuedService
	call(owner.Token, ws, "service.create", `{"Name":"reader","Scope":"`+team+`","Role":"viewer","Permissions":["view"]}`, 0, &svc)
	call(svc.Token, ws, "request.list", "{}", 0, nil)
	call(svc.Token, ws, "provider.set", "{}", connect.CodePermissionDenied, nil)
	call(svc.Token, ws, "key.issue", "{}", connect.CodePermissionDenied, nil)
	call(svc.Token, ws, "hybrid.status", "{}", connect.CodePermissionDenied, nil)
	call(svc.Token, newID(), "request.list", "{}", connect.CodePermissionDenied, nil)
	call(owner.Token, ws, "service.revoke", `{"ID":"`+svc.ID+`"}`, 0, nil)
	call(svc.Token, ws, "request.list", "{}", connect.CodeUnauthenticated, nil)
	// Identity checks purge expired sessions before validating role
	// changes. A rejected grant must roll back that mutation and still
	// retain a separate audit outcome.
	if err := db.Update(ctx, func(s *state) error {
		s.Identity.Sessions["expired"] = identity.Session{Actor: owner.Actor, Expires: time.Unix(1, 0)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	call(owner.Token, ws, "role.bind", `{"User":"missing"}`, connect.CodePermissionDenied, nil)
	if err := db.View(ctx, func(s *state) error {
		if _, ok := s.Identity.Sessions["expired"]; !ok {
			t.Fatal("mutation in rejected request committed")
		}
		if s.Audit[len(s.Audit)-1].Outcome != "permission_denied" {
			t.Fatal("denial was not audited")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var run keys.Run
	call(owner.Token, ws, "run.start", `{"KeyID":"`+issued.KeyID+`","Runtime":"missing"}`, 0, &run)
	queued := newID()
	if err := db.Update(ctx, func(s *state) error {
		s.Requests = map[string]*trace{queued: {ID: queued, Workspace: ws, Run: run.ID, Status: "queued"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var stopped struct{ NotificationFailures []string }
	call(owner.Token, ws, "run.stop", `{"RunID":"`+run.ID+`"}`, 0, &stopped)
	if len(stopped.NotificationFailures) != 1 {
		t.Fatal("missing webhook was ignored")
	}
	var tr trace
	call(owner.Token, ws, "request.get", `{"ID":"`+queued+`"}`, 0, &tr)
	if tr.Status != "cancelled" {
		t.Fatal("queued request survived stop")
	}
	var auditLog []audit
	call(owner.Token, "", "audit.list", "{}", 0, &auditLog)
	auditLog = slices.DeleteFunc(auditLog, func(a audit) bool { return a.Count > 0 })
	if len(auditLog) != calls-1 || auditLog[0].Action != "identity.list" || auditLog[0].Outcome != "success" ||
		auditLog[1].Action != "unknown" || auditLog[1].Outcome != "invalid_input" ||
		auditLog[2].Target != issued.KeyID || auditLog[3].Outcome != "authentication_required" {
		t.Fatalf("audit missing operations or target, got %d entries", len(auditLog))
	}
	raw, _ := json.Marshal(auditLog)
	for _, secret := range []string{owner.Token, issued.Token, svc.Token, "do-not-log"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("sensitive data in audit")
		}
	}
	t.Run("console login and sign-out", func(t *testing.T) {
		login := connect.NewRequest(&v1.ExecuteRequest{Action: "login", InputJson: `{"Email":"owner@example.test","Password":"a test password"}`})
		login.Header().Set(consoleHeader, "login")
		login.Header().Set("Sec-Fetch-Site", "same-origin")
		login.Header().Set("Origin", "https://gateway.example.test")
		response, err := client.Execute(ctx, login)
		if err != nil {
			t.Fatal(err)
		}
		var session identity.Session
		if json.Unmarshal([]byte(response.Msg.ResultJson), &session) != nil || session.Token != "" || session.ID == "" {
			t.Fatal("expected a session ID without a bearer token")
		}
		cookie, err := http.ParseSetCookie(response.Header().Get("Set-Cookie"))
		if err != nil || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode ||
			cookie.Path != gatewayv1connect.ManagementServiceExecuteProcedure || cookie.Domain != "" || !cookie.Expires.Equal(session.Expires.Truncate(time.Second)) {
			t.Fatal("invalid console cookie")
		}
		request := connect.NewRequest(&v1.ExecuteRequest{Action: "identity.list"})
		request.Header().Set("Cookie", cookie.Name+"="+cookie.Value)
		request.Header().Set(consoleHeader, session.ID)
		request.Header().Set("Sec-Fetch-Site", "same-origin")
		if _, err := client.Execute(ctx, request); err != nil {
			t.Fatal(err)
		}
		revoke := connect.NewRequest(&v1.ExecuteRequest{Action: "session.revoke", InputJson: `{"ID":"` + session.ID + `"}`})
		revoke.Header().Set("Cookie", cookie.Name+"="+cookie.Value)
		revoke.Header().Set(consoleHeader, session.ID)
		revoke.Header().Set("Sec-Fetch-Site", "same-origin")
		result, err := client.Execute(ctx, revoke)
		if err != nil {
			t.Fatal(err)
		}
		expired, err := http.ParseSetCookie(result.Header().Get("Set-Cookie"))
		if err != nil || expired.Name != cookie.Name || expired.MaxAge >= 0 || expired.Path != cookie.Path {
			t.Fatal("sign-out did not clear the session cookie")
		}
		if _, err := client.Execute(ctx, request); connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Fatal("signed-out session restored")
		}
	})
}

func TestConsoleSession(t *testing.T) {
	t.Parallel()
	now := time.Now()
	s := new(state)
	session, err := s.Identity.Bootstrap("owner@example.test", "a test password", now)
	if err != nil {
		t.Fatal(err)
	}
	h := make(http.Header)
	h.Set("Origin", "http://127.0.0.1:8080")
	h.Set("Sec-Fetch-Site", "same-origin")
	cookie := consoleCookie(h, session)
	if cookie.Secure {
		t.Fatal("loopback HTTP must be usable")
	}
	h.Set("Cookie", cookie.Name+"="+cookie.Value)
	denied := func(at time.Time) {
		t.Helper()
		if _, err := managementActor(s, h, at); !errors.Is(err, identity.ErrUnauthenticated) {
			t.Fatal("expected an unauthenticated request")
		}
	}
	denied(now)
	h.Set(consoleHeader, session.ID)
	if actor, err := managementActor(s, h, now); err != nil || actor != session.Actor {
		t.Fatal("session did not restore")
	}
	denied(session.Expires)
	h.Set("Sec-Fetch-Site", "same-site")
	denied(now)
	h.Set("Sec-Fetch-Site", "same-origin")
	h.Set("Authorization", "Bearer "+session.Token)
	denied(now)
	h.Del("Authorization")
	h.Set("Cookie", cookie.Name+"="+cookie.Value+"; "+cookie.Name+"="+cookie.Value)
	denied(now)
	other := newID()
	h.Set(consoleHeader, other)
	h.Set("Cookie", "delino_gateway_"+other+"="+cookie.Value)
	denied(now)
}
