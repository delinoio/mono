// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

func testEnvironment() map[string]string {
	return map[string]string{
		"ACCOUNTS_API_URL":        "https://accounts.api.delino.io",
		"LOGTO_M2M_CLIENT_ID":     "gateway",
		"LOGTO_M2M_CLIENT_SECRET": "test",
		"ADDR":                    ":8080", "MASTER_KEY": base64.StdEncoding.EncodeToString(make([]byte, 32)), "DATABASE_URL": "postgres://test", "LOGTO_ISSUER": "https://example.org/oidc"}
}

func TestAPIListenerAddressFamily(t *testing.T) {
	for _, tc := range []struct {
		name, app, addr, wantHost string
	}{
		{"Fly IPv4 wildcard", "gateway-test", "0.0.0.0:0", "0.0.0.0"},
		{"Fly rejects IPv6", "gateway-test", "[::1]:0", ""},
		{"local IPv4", "", "127.0.0.1:0", "127.0.0.1"},
		{"off Fly IPv6", "", "[::1]:0", "::1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FLY_APP_NAME", tc.app)
			listener, err := listenAPI(t.Context(), tc.addr)
			if listener != nil {
				t.Cleanup(func() { _ = listener.Close() })
			}
			if tc.wantHost == "" {
				if err == nil {
					t.Fatalf("listenAPI accepted %s on Fly", tc.addr)
				}
				return
			}
			if tc.wantHost == "::1" && (errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL)) {
				t.Skipf("IPv6 loopback is unavailable: %v", err)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := listener.Addr().(*net.TCPAddr).IP.String(); got != tc.wantHost {
				t.Errorf("listener host = %q, want %q", got, tc.wantHost)
			}
		})
	}
}

func TestConfiguration(t *testing.T) {
	t.Parallel()
	env := testEnvironment()
	delete(env, "ADDR")
	get := func(key string) string { return env[key] }
	c, err := load(get, true)
	if err != nil || !c.providers["https://api.openai.com"] || c.addr != "127.0.0.1:18800" {
		t.Fatal("development defaults")
	}
	if _, err := load(get, false); err == nil {
		t.Error("production needs ADDR")
	}
	env["ADDR"] = ":8080"
	if c.limits.installations != defaultMaxInstallations {
		t.Error("default installation limit")
	}
	env["MAX_INSTALLATIONS_PER_USER"] = "3"
	if c, err = load(get, false); err != nil || c.limits.installations != 3 {
		t.Fatal("configured installation limit", err)
	}
	for _, value := range []string{"0", "-1", "1.5", "many", "9223372036854775808"} {
		env["MAX_INSTALLATIONS_PER_USER"] = value
		if _, err := load(get, false); err == nil {
			t.Errorf("accepted installation limit %q", value)
		}
	}
	delete(env, "MAX_INSTALLATIONS_PER_USER")
	if c.limits.receipts != defaultMaxReceipts {
		t.Error("default receipt limit")
	}
	env["MAX_RECEIPTS_PER_INSTALLATION"] = "7"
	if c, err = load(get, false); err != nil || c.limits.receipts != 7 {
		t.Fatal("configured receipt limit", err)
	}
	env["MAX_RECEIPTS_PER_INSTALLATION"] = "0"
	if _, err := load(get, false); err == nil {
		t.Error("accepted an empty receipt capacity")
	}
	delete(env, "MAX_RECEIPTS_PER_INSTALLATION")
	for _, value := range []string{"http://localhost", "https://user@api.example", "https://api.example?q", "https://api.example/path", "https://api.example,"} {
		env["PROVIDER_ORIGINS"] = value
		if _, err := load(get, false); err == nil {
			t.Error("accepted invalid provider origin")
		}
	}
}

func TestPublicOriginConfiguration(t *testing.T) {
	t.Parallel()
	env := testEnvironment()
	env["ADDR"] = ":8080"
	get := func(key string) string { return env[key] }
	if c, err := load(get, false); err != nil || c.publicOrigin != resource {
		t.Fatalf("production default: %q, %v", c.publicOrigin, err)
	}
	if c, err := load(get, true); err != nil || c.publicOrigin != "" {
		t.Fatalf("development default: %q, %v", c.publicOrigin, err)
	}
	env["PUBLIC_ORIGIN"] = "https://gateway.example"
	if c, err := load(get, false); err != nil || c.publicOrigin != "https://gateway.example" {
		t.Fatalf("configured origin: %q, %v", c.publicOrigin, err)
	}
	for _, value := range []string{"http://gateway.example", "https://gateway.example/", "https://gateway.example/base", "https://user@gateway.example", "gateway.example"} {
		env["PUBLIC_ORIGIN"] = value
		if _, err := load(get, false); err == nil {
			t.Errorf("accepted public origin %q", value)
		}
	}
	env["PUBLIC_ORIGIN"] = "http://127.0.0.1:18800"
	if _, err := load(get, false); err == nil {
		t.Error("production accepted a plain HTTP public origin")
	}
	if c, err := load(get, true); err != nil || c.publicOrigin != "http://127.0.0.1:18800" {
		t.Errorf("development loopback origin: %q, %v", c.publicOrigin, err)
	}
}

func TestProviderApproval(t *testing.T) {
	t.Parallel()
	env := testEnvironment()
	delete(env, "ADDR")
	c, err := load(func(key string) string { return env[key] }, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range catalog.Search("") {
		if p.ProviderDefaults == nil {
			continue
		}
		if local := strings.HasPrefix(p.BaseURL, "http://"); c.approves(p.BaseURL) == local {
			t.Errorf("%s: unexpected approval of %s", p.ID, p.BaseURL)
		}
	}
	for base, want := range map[string]bool{
		"https://api.openai.com":                     true,
		"https://api.openai.com/":                    true,
		"https://api.openai.com/v1":                  true,
		"https://opencode.ai/inference/go/openai/v1": true,
		"http://api.openai.com":                      false,
		"https://api.openai.com:443":                 false,
		"https://api.openai.com:8443":                false,
		"https://api.openai.com.":                    false,
		"https://API.openai.com":                     false,
		"HTTPS://api.openai.com":                     false,
		"https://user@api.openai.com":                false,
		"https://api.openai.com@example.org":         false,
		"https://api.openai.com.example.org":         false,
		"https://example.org/https://api.openai.com": false,
		"https://example.org\\@api.openai.com":       false,
		"https://api.openai.com?host=x":              false,
		"https://api.openai.com?":                    false,
		"https://api.openai.com#x":                   false,
		"https://api.openai.com/a/../b":              false,
		"https://api.openai.com/%2e%2e/b":            false,
		"https://api.openai.com//example.org":        false,
		"https://api.openai.com/a\\b":                false,
		"//api.openai.com":                           false,
		"https:api.openai.com":                       false,
		"http://127.0.0.1:11434":                     false,
		"https://127.0.0.1":                          false,
		"":                                           false,
	} {
		if c.approves(base) != want {
			t.Errorf("approval of %q is not %t", base, want)
		}
	}
	env["PROVIDER_ORIGINS"] = "https://llm.example.org, https://other.example.org:8443"
	if c, err = load(func(key string) string { return env[key] }, true); err != nil {
		t.Fatal(err)
	}
	if c.approves("https://api.openai.com") || !c.approves("https://llm.example.org/openai") || !c.approves("https://other.example.org:8443/v1") || c.approves("https://other.example.org/v1") {
		t.Fatal("PROVIDER_ORIGINS did not replace the defaults")
	}
}

func testAuth(t *testing.T) (*logtojwt.Validator, func(string, string) string) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key := jose.JSONWebKey{Key: private, KeyID: "test", Use: "sig"}
	keys := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{key.Public()}})
	}))
	t.Cleanup(keys.Close)
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: key}, (&jose.SignerOptions{}).WithType("at+jwt"))
	if err != nil {
		t.Fatal(err)
	}
	validator := logtojwt.NewValidator(logtojwt.Config{Issuer: keys.URL, Audience: resource, JWKSURL: keys.URL})
	return validator, func(subject, scope string) string {
		token, err := jwt.Signed(signer).Claims(map[string]any{"iss": keys.URL, "aud": resource, "sub": subject, "scope": scope, "client_id": "client", "exp": time.Now().Add(time.Minute).Unix()}).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
}

func TestManagementAuthentication(t *testing.T) {
	t.Parallel()
	validator, token := testAuth(t)
	api := server{directory: grants(), validator: validator}
	for _, tc := range []struct {
		raw  string
		want connect.Code
	}{
		{"invalid", connect.CodeUnauthenticated},
		{token("client", "gateway:manage"), connect.CodeUnauthenticated},
		{token("alice", "other"), connect.CodePermissionDenied},
		{token("alice", "other gateway:manage"), 0},
	} {
		h := http.Header{"Authorization": {"Bearer " + tc.raw}, "Delino-Organization-Id": {testOrg}}
		_, err := api.authenticate(t.Context(), h)
		if err == nil && tc.want != 0 || err != nil && connect.CodeOf(err) != tc.want {
			t.Fatalf("authentication returned %v", err)
		}
		h.Add("Authorization", "Bearer another")
		if _, err := api.authenticate(t.Context(), h); err == nil {
			t.Fatal("accepted duplicate authorization")
		}
	}
}

func TestAuthenticationFailureDetails(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	validator, token := testAuth(t)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	// The failures happen before any database use, so empty controls suffice.
	api := server{directory: grants(), validator: validator, control: &controlPlane{}}
	srv := httptest.NewServer(api.handler())
	t.Cleanup(srv.Close)
	management := gatewayv1connect.NewManagementServiceClient(srv.Client(), srv.URL, connect.WithProtoJSON())
	cloud := gatewayv1connect.NewCloudServiceClient(srv.Client(), srv.URL, connect.WithProtoJSON())
	secret := token("alice", "other")
	for _, tc := range []struct {
		name    string
		raw     string
		code    connect.Code
		outcome string
	}{
		{"invalid token", "invalid", connect.CodeUnauthenticated, "authentication_required"},
		{"machine token", token("client", "gateway:manage"), connect.CodeUnauthenticated, "authentication_required"},
		{"missing scope", secret, connect.CodePermissionDenied, "permission_denied"},
	} {
		calls := map[string]func() error{
			"execute": func() error {
				req := connect.NewRequest(&v1.ExecuteRequest{Action: "identity.list", InputJson: "{}"})
				req.Header().Set("Authorization", "Bearer "+tc.raw)
				_, err := management.Execute(t.Context(), req)
				return err
			},
			"register": func() error {
				req := connect.NewRequest(&v1.RegisterInstallationRequest{Name: "home"})
				req.Header().Set("Authorization", "Bearer "+tc.raw)
				_, err := cloud.RegisterInstallation(t.Context(), req)
				return err
			},
		}
		for call, run := range calls {
			err := run()
			var rpc *connect.Error
			if !errors.As(err, &rpc) || rpc.Code() != tc.code {
				t.Fatalf("%s %s returned %v", tc.name, call, err)
			}
			if got := rpc.Meta().Get("Content-Security-Policy"); got != "sandbox" {
				t.Errorf("%s %s Content-Security-Policy = %q, want sandbox", tc.name, call, got)
			}
			id := rpc.Meta().Get("X-Request-ID")
			if id == "" || len(rpc.Details()) != 1 {
				t.Fatalf("%s %s lacks request ID or detail: %v", tc.name, call, err)
			}
			value, err := rpc.Details()[0].Value()
			if err != nil {
				t.Fatal(err)
			}
			failure := value.(*v1.Failure)
			if failure.RequestId != id || failure.Code != tc.outcome || failure.Retryable {
				t.Errorf("%s %s failure %v does not match request ID %s", tc.name, call, failure, id)
			}
			if !strings.Contains(logs.String(), `"request_id":"`+id+`"`) {
				t.Errorf("%s %s did not log request ID %s", tc.name, call, id)
			}
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var entry map[string]any
		if json.Unmarshal([]byte(line), &entry) != nil || entry["msg"] != "auth_rejected" {
			continue
		}
		if entry["request_id"] == "" || entry["outcome"] == nil || entry["retryable"] != false {
			t.Errorf("incomplete log %s", line)
		}
	}
	if strings.Contains(logs.String(), secret) || strings.Contains(logs.String(), "Bearer") {
		t.Error("log contains the credential")
	}
}

func TestAuthenticationAcceptedLogsRequestID(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	validator, token := testAuth(t)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	api := server{directory: grants(), validator: validator}
	raw := token("alice", "gateway:manage")
	if _, err := api.authenticate(t.Context(), http.Header{"Authorization": {"Bearer " + raw}, "Delino-Organization-Id": {testOrg}}); err != nil {
		t.Fatal(err)
	}
	logged := false
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var entry map[string]any
		if json.Unmarshal([]byte(line), &entry) == nil && entry["msg"] == "auth_accepted" {
			logged = entry["request_id"] != nil && entry["request_id"] != ""
		}
	}
	if !logged {
		t.Fatalf("auth_accepted lacks a request ID: %s", logs.String())
	}
	if strings.Contains(logs.String(), raw) {
		t.Error("log contains the token")
	}
}

var fixture = dbfixture.Fixture{EnvVar: "GATEWAY_API_TEST_DATABASE_URL", NamePrefix: "gateway_api_"}

func TestHostedInference(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	database := fixture.NewEmptyURL(t)
	validator, token := testAuth(t)
	alice, bob := token("alice", "gateway:manage"), token("bob", "gateway:manage")
	var replicas []*httptest.Server
	for range 2 {
		engine, err := gateway.OpenManaged(ctx, database, make([]byte, 32), func(string) bool { return false })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(engine.Close)
		api := server{engine: engine, validator: validator, directory: grants(), allowUsage: testUsage{}.Allow}
		engine.SetHostedInference(api.infer, api.canStartInference, nil)
		srv := httptest.NewServer(api.handler())
		t.Cleanup(srv.Close)
		replicas = append(replicas, srv)
	}
	call := func(i int, auth, workspace, action, input string) (string, error) {
		srv := replicas[i]
		client := gatewayv1connect.NewManagementServiceClient(srv.Client(), srv.URL, connect.WithProtoJSON())
		req := connect.NewRequest(&v1.ExecuteRequest{Action: action, Workspace: workspace, InputJson: input})
		req.Header().Set("Authorization", "Bearer "+auth)
		org := testOrg
		if auth == bob {
			org = otherOrg
		}
		req.Header().Set("Delino-Organization-Id", org)
		res, err := client.Execute(ctx, req)
		if err != nil {
			return "", err
		}
		if got := res.Header().Get("Content-Security-Policy"); got != "sandbox" {
			t.Errorf("%s Content-Security-Policy = %q, want sandbox", action, got)
		}
		return res.Msg.ResultJson, nil
	}
	if _, err := call(0, alice, "", "team.create", `{"Organization":"`+testOrg+`","Name":"Studio"}`); err != nil {
		t.Fatal(err)
	}
	results := make(chan string, 2)
	for i := range replicas {
		go func() {
			result, err := call(i, alice, "", "identity.list", "{}")
			if err != nil {
				t.Error(err)
			}
			results <- result
		}()
	}
	var directory identity.Directory
	first, second := <-results, <-results
	if first != second || json.Unmarshal([]byte(first), &directory) != nil || len(directory.Workspaces) != 1 {
		t.Fatal("replicas did not return the same team workspace")
	}
	ws := directory.Workspaces[0].ID
	failure := func(err error) *v1.Failure {
		t.Helper()
		var rpc *connect.Error
		if !errors.As(err, &rpc) || len(rpc.Details()) != 1 {
			t.Fatalf("no failure details: %v", err)
		}
		value, err := rpc.Details()[0].Value()
		if err != nil {
			t.Fatal(err)
		}
		return value.(*v1.Failure)
	}
	var empty identity.Directory
	if first, err := call(0, bob, "", "identity.list", "{}"); err != nil || json.Unmarshal([]byte(first), &empty) != nil || len(empty.Workspaces) != 0 {
		t.Fatal("listing provisioned a workspace", err)
	}
	if _, err := call(0, bob, "", "team.create", `{"Organization":"`+otherOrg+`","Name":"Other"}`); err != nil {
		t.Fatal(err)
	}
	for action, available := range map[string]bool{"alias.set": true, "backup.restore": false} {
		var described struct {
			Name        string
			InputSchema map[string]any
			Available   bool
		}
		result, err := call(1, bob, "", "action.describe", `{"Action":"`+action+`"}`)
		if err != nil || json.Unmarshal([]byte(result), &described) != nil || described.Name != action || described.InputSchema["type"] != "object" || described.Available != available {
			t.Fatalf("unexpected description %s, %v", result, err)
		}
	}
	if _, err := call(0, alice, ws, "backup.restore", "{}"); failure(err).Message != "This action is not available on this deployment." {
		t.Fatal("unsupported action is not explained", err)
	}
	if _, err := call(0, alice, ws, "alias.set", `{"Name":"a","Routes":[{"Provider":"absent","Model":"m"}]}`); failure(err).Code != "invalid_input" || failure(err).Field != "/Routes/0/Provider" {
		t.Fatal("input problem is not located", err)
	}
	if _, err := call(1, bob, ws, "key.issue", "{}"); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("cross-user grant")
	}
	if _, err := call(1, alice, "", "login", "{}"); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal("local login exposed")
	}
	manage := func(action, input string) string {
		t.Helper()
		result, err := call(0, alice, ws, action, input)
		if err != nil {
			t.Fatal(action, err)
		}
		return result
	}
	const videoBytes = "\x00\x01fixture\r\n"
	const settings = `DefaultAlias: coding
Providers:
  demo:
    Name: demo
    Mock: true
    Steps:
      - {}
      - Body: '{"id":"video-fixture","status":"completed"}'
      - ContentType: application/octet-stream
        Body: "\u0000\u0001fixture\r\n"
Aliases:
  coding:
    Name: coding
    Routes: [{Provider: demo, Model: demo-v1, Context: 8192, Free: true}]
`
	var preview struct{ Confirmation string }
	if err := json.Unmarshal([]byte(manage("config.preview", fmt.Sprintf(`{"YAML":%q}`, settings))), &preview); err != nil || preview.Confirmation == "" {
		t.Fatalf("missing settings confirmation: %v", err)
	}
	manage("config.apply", fmt.Sprintf(`{"YAML":%q,"Confirmation":%q}`, settings, preview.Confirmation))
	var issued struct{ Token, KeyID string }
	if json.Unmarshal([]byte(manage("key.issue", "{}")), &issued) != nil || issued.Token == "" {
		t.Fatal("key issue failed")
	}
	if _, err := call(0, issued.Token, ws, "key.list", "{}"); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatal("inference token authorized management")
	}
	send := func(method, path, input string, status int, contentType string) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, replicas[1].URL+path, strings.NewReader(input))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+issued.Token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://console.example")
		resp, err := replicas[1].Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status {
			t.Fatalf("%s %s returned %d: %s, %v", method, path, resp.StatusCode, body, err)
		}
		if resp.Header.Get("Content-Type") != contentType || resp.Header.Get("Content-Security-Policy") != "sandbox" || resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s %s returned headers %v", method, path, resp.Header)
		}
		return string(body)
	}
	const chat = `{"model":"coding","messages":[{"role":"user","content":"hello"}]}`
	if body := send(http.MethodPost, "/v1/chat/completions", chat, http.StatusOK, "application/json"); !strings.Contains(body, "Mock") {
		t.Fatalf("unexpected mock response %s", body)
	}
	var video struct{ ID string }
	created := send(http.MethodPost, "/api/v1/videos", `{"model":"coding","prompt":"clip"}`, http.StatusOK, "application/json")
	if err := json.Unmarshal([]byte(created), &video); err != nil || video.ID == "" {
		t.Fatalf("missing video ID in %s: %v", created, err)
	}
	if body := send(http.MethodGet, "/api/v1/videos/"+video.ID+"/content", "", http.StatusOK, "application/octet-stream"); body != videoBytes {
		t.Errorf("video download returned bytes %q, want %q", body, videoBytes)
	}
	manage("key.revoke", `{"KeyID":"`+issued.KeyID+`"}`)
	send(http.MethodPost, "/v1/chat/completions", chat, http.StatusUnauthorized, "application/json")
}

func TestRequiredAccountsSettings(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"ACCOUNTS_API_URL", "LOGTO_M2M_CLIENT_ID", "LOGTO_M2M_CLIENT_SECRET"} {
		values := testEnvironment()
		delete(values, key)
		if _, err := load(func(key string) string { return values[key] }, false); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("missing %s: %v", key, err)
		}
	}
}
