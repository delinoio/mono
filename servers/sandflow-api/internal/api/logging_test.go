// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	rpc "github.com/delinoio/mono/protos/delino/sandflow/v1/sandflowv1connect"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/sandflow-api/internal/db"
)

type loggingValidator struct {
	token logtojwt.Token
	err   error
}

func (v loggingValidator) Validate(context.Context, string) (logtojwt.Token, error) {
	return v.token, v.err
}

func captureRPCLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &out
}

func findRPCLog(t *testing.T, out *bytes.Buffer, message string) map[string]any {
	t.Helper()
	var found map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(out.Bytes()), []byte{'\n'}) {
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		if record["msg"] == message {
			if found != nil {
				t.Fatalf("duplicate %s log", message)
			}
			found = record
		}
	}
	if found == nil {
		t.Fatalf("missing %s log\n%s", message, out)
	}
	return found
}

func assertRPCLog(t *testing.T, record, want map[string]any) {
	t.Helper()
	for key, value := range want {
		if record[key] != value {
			t.Errorf("log %s = %v, want %v", key, record[key], value)
		}
	}
}

func TestAuthRejectionLogging(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	const dummyBearer = "Bearer dummy-bearer-value"
	for _, tc := range []struct {
		name, auth, actingUser, reason string
		validator                      loggingValidator
		userID                         any
		message                        string
	}{
		{name: "missing bearer", reason: "missing_bearer", message: "a user access token is required"},
		{name: "acting user", auth: dummyBearer, actingUser: "dummy-header-value", reason: "acting_user_header", message: "a user access token is required"},
		{name: "validator reason", auth: dummyBearer, reason: "claims", validator: loggingValidator{err: &logtojwt.InvalidTokenError{Reason: logtojwt.RejectClaims}}, message: "invalid user access token"},
		{name: "unrecognized validator reason", auth: dummyBearer, reason: "invalid_token", validator: loggingValidator{err: &logtojwt.InvalidTokenError{Reason: "dummy-validator-error"}}, message: "invalid user access token"},
		{name: "unexpected validator error", auth: dummyBearer, reason: "invalid_token", validator: loggingValidator{err: errors.New("dummy-validator-error")}, message: "invalid user access token"},
		{name: "empty subject", auth: dummyBearer, reason: "claims", message: "invalid user access token"},
		{name: "machine token", auth: dummyBearer, reason: "machine_token", validator: loggingValidator{token: logtojwt.Token{Subject: "dummy-machine-subject", ClientID: "dummy-machine-subject"}}, message: "invalid user access token"},
		{name: "missing scope", auth: dummyBearer, reason: "missing_scope", validator: loggingValidator{token: logtojwt.Token{Subject: "dummy-logto-user"}}, userID: "dummy-logto-user", message: "invalid user access token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureRPCLogs(t)
			server := httptest.NewServer((&Service{}).Handler(tc.validator))
			defer server.Close()
			c := rpc.NewWorkflowServiceClient(server.Client(), server.URL)
			r := connect.NewRequest(&v1.ListWorkflowsRequest{PageToken: "dummy-page-content"})
			r.Header().Set("Authorization", tc.auth)
			if tc.actingUser != "" {
				r.Header().Set("Delino-Acting-User", tc.actingUser)
			}
			_, err := c.ListWorkflows(t.Context(), r)
			var public *connect.Error
			if !errors.As(err, &public) || public.Code() != connect.CodeUnauthenticated || public.Message() != tc.message {
				t.Fatalf("unexpected response: %v", err)
			}
			summary := findRPCLog(t, logs, "sandflow_request")
			if id, _ := summary["request_id"].(string); !validID(id) {
				t.Errorf("invalid request ID: %v", id)
			}
			assertRPCLog(t, summary, map[string]any{"status": "unauthenticated", "user_id": tc.userID})
			assertRPCLog(t, findRPCLog(t, logs, "sandflow_auth_rejected"), map[string]any{
				"procedure": rpc.WorkflowServiceListWorkflowsProcedure, "request_id": summary["request_id"],
				"resource": Audience, "reason": tc.reason, "user_id": tc.userID,
			})
			for _, private := range []string{"dummy-bearer-value", "dummy-header-value", "dummy-machine-subject", "dummy-validator-error", "dummy-page-content"} {
				if strings.Contains(logs.String(), private) {
					t.Errorf("logged private fixture value %q", private)
				}
			}
		})
	}
}

func TestAuthKeySetFailureLogging(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	for _, tc := range []struct {
		name, reason string
		status       int
	}{
		{name: "failed fetch", status: http.StatusServiceUnavailable, reason: "jwks_unavailable"},
		{name: "unknown key", status: http.StatusOK, reason: "unknown_key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureRPCLogs(t)
			var fetches atomic.Int32
			keys := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fetches.Add(1)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"keys":[]}`))
			}))
			defer keys.Close()
			token := signedLoggingToken(t)
			now := time.Now()
			validator := logtojwt.NewValidator(logtojwt.Config{Audience: Audience, JWKSURL: keys.URL, Now: func() time.Time { return now }})
			server := httptest.NewServer((&Service{}).Handler(validator))
			defer server.Close()
			c := rpc.NewWorkflowServiceClient(server.Client(), server.URL)
			for range 2 {
				r := request(&v1.ListWorkflowsRequest{})
				r.Header().Set("Authorization", "Bearer "+token)
				if _, err := c.ListWorkflows(t.Context(), r); connect.CodeOf(err) != connect.CodeUnauthenticated {
					t.Fatalf("unexpected response: %v", err)
				}
				assertRPCLog(t, findRPCLog(t, logs, "sandflow_auth_rejected"), map[string]any{"reason": tc.reason, "user_id": nil})
				if strings.Contains(logs.String(), token) || strings.Contains(logs.String(), "dummy-unvalidated-subject") {
					t.Fatal("logged unvalidated credential data")
				}
				logs.Reset()
			}
			if count := fetches.Load(); count != 1 {
				t.Errorf("JWKS fetches = %d, want 1", count)
			}
		})
	}
}

func TestAuthKeySetWaitCancellationLogging(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	logs := captureRPCLogs(t)
	started, release := make(chan struct{}), make(chan struct{})
	keys := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer keys.Close()
	defer close(release)
	// The fetch continues after the request ends. Discard its own logs so the
	// request log assertions can run while the fetch is still blocked.
	validator := logtojwt.NewValidator(logtojwt.Config{Audience: Audience, JWKSURL: keys.URL, Logger: slog.New(slog.DiscardHandler)})
	handler := (&Service{}).Handler(validator)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	token := signedLoggingToken(t)
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, rpc.WorkflowServiceListWorkflowsProcedure, strings.NewReader(`{}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(response, r)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("JWKS fetch did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not return after cancellation")
	}
	if response.Code != http.StatusUnauthorized || !strings.Contains(response.Body.String(), "invalid user access token") {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body)
	}
	assertRPCLog(t, findRPCLog(t, logs, "sandflow_auth_rejected"), map[string]any{"reason": "jwks_wait_interrupted", "user_id": nil})
}

func signedLoggingToken(t *testing.T) string {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: key}, (&jose.SignerOptions{}).WithType("at+jwt"))
	if err != nil {
		t.Fatal(err)
	}
	token, err := jwt.Signed(signer).Claims(jwt.Claims{Subject: "dummy-unvalidated-subject"}).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestInternalDatabaseErrorLogging(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	logs := captureRPCLogs(t)
	const private = "dummy-database-message"
	config, err := pgxpool.ParseConfig("postgres://dummy:dummy@127.0.0.1/dummy?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	// Fail the pool's connection setup before it can open a socket.
	config.BeforeConnect = func(context.Context, *pgx.ConnConfig) error {
		return &pgconn.PgError{Code: "42P01", Message: private, Detail: private}
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	c := client(t, &Service{DB: &db.DB{Pool: pool}})
	_, err = c.ListWorkflows(t.Context(), request(&v1.ListWorkflowsRequest{}))
	var public *connect.Error
	if !errors.As(err, &public) || public.Code() != connect.CodeInternal || public.Message() != "SandFlow could not process this request" {
		t.Fatalf("unexpected response: %v", err)
	}
	summary := findRPCLog(t, logs, "sandflow_request")
	assertRPCLog(t, summary, map[string]any{"status": "internal", "user_id": "owner"})
	assertRPCLog(t, findRPCLog(t, logs, "sandflow_rpc_failed"), map[string]any{
		"procedure": rpc.WorkflowServiceListWorkflowsProcedure, "request_id": summary["request_id"],
		"error_type": "*pgconn.PgError", "sqlstate": "42P01",
	})
	if strings.Contains(logs.String(), private) {
		t.Fatal("logged database error text")
	}
}

type profileLogTokenSource struct{ err error }

func (s profileLogTokenSource) Token(context.Context) (string, error) {
	return "dummy-machine-bearer", s.err
}

func TestRunnerProfileFailureLogging(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	const private = "dummy-profile-error"
	for _, tc := range []struct {
		name     string
		tokenErr error

		step, code string
	}{
		{name: "machine token", tokenErr: errors.New(private), step: "token", code: "unknown"},

		{name: "SandRun profiles", step: "list_dev_session_profiles", code: "permission_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureRPCLogs(t)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.tokenErr != nil {
					t.Error("called SandRun after a token error")
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"code":"permission_denied","message":"` + private + `"}`))
			}))
			defer upstream.Close()
			c := client(t, &Service{Profiles: NewProfiles(upstream.URL, profileLogTokenSource{err: tc.tokenErr})})
			msg := &v1.ListRunnerProfilesRequest{PageToken: "dummy-page-content"}
			msg.OrganizationId = actor.OrganizationID
			_, err := c.ListRunnerProfiles(t.Context(), request(msg))
			var public *connect.Error
			if !errors.As(err, &public) || public.Code() != connect.CodeUnavailable || public.Message() != "could not list SandRun profiles" {
				t.Fatalf("unexpected response: %v", err)
			}
			summary := findRPCLog(t, logs, "sandflow_request")
			assertRPCLog(t, summary, map[string]any{"status": "unavailable", "user_id": "owner"})
			assertRPCLog(t, findRPCLog(t, logs, "sandflow_list_runner_profiles_failed"), map[string]any{
				"request_id": summary["request_id"], "step": tc.step, "code": tc.code,
			})
			for _, value := range []string{private, "dummy-machine-bearer", msg.PageToken} {
				if strings.Contains(logs.String(), value) {
					t.Errorf("logged private fixture value %q", value)
				}
			}
		})
	}
}
