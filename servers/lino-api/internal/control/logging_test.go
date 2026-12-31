// SPDX-License-Identifier: FSL-1.1-ALv2

package control

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	v1 "github.com/delinoio/mono/protos/delino/lino/v1"
	"github.com/delinoio/mono/protos/delino/lino/v1/linov1connect"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/lino-api/internal/assistant"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type loggingValidator struct {
	token logtojwt.Token
	err   error
}

func (v loggingValidator) Validate(context.Context, string) (logtojwt.Token, error) {
	return v.token, v.err
}

// redirectLogs sends the default logger to w until the test ends. SetDefault
// also redirects the log package, and restoring the previous logger does not
// undo that redirect. Without restoring the log writer, later tests keep
// writing to w, and they block forever if w needs a reader.
func redirectLogs(t *testing.T, w io.Writer) {
	t.Helper()
	logger, writer, flags := slog.Default(), log.Writer(), log.Flags()
	t.Cleanup(func() {
		slog.SetDefault(logger)
		log.SetOutput(writer)
		log.SetFlags(flags)
	})
	slog.SetDefault(slog.New(slog.NewJSONHandler(w, nil)))
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	logs := new(bytes.Buffer)
	redirectLogs(t, logs)
	return logs
}

func TestCaptureLogsRestoresLogPackage(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	writer, flags := log.Writer(), log.Flags()
	t.Run("capture", func(t *testing.T) { captureLogs(t) })
	if log.Writer() != writer || log.Flags() != flags {
		t.Fatal("the log package still writes to the captured logger")
	}
}

func assertLog(t *testing.T, logs *bytes.Buffer, want map[string]string) {
	t.Helper()
	scanner := bufio.NewScanner(bytes.NewReader(logs.Bytes()))
	if !scanner.Scan() {
		t.Fatal("missing log record")
	}
	var got map[string]string
	if err := json.Unmarshal(scanner.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	delete(got, "time")
	if scanner.Scan() || scanner.Err() != nil || !maps.Equal(got, want) {
		t.Fatalf("logs = %q, want exactly one record with %v", logs.String(), want)
	}
}

func TestAuthenticationRejectionLogging(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	const getHome = linov1connect.LinoServiceGetHomeProcedure
	const getMemory = linov1connect.LinoServiceGetMemoryProcedure
	const shareClient = "share-client"
	const unauthenticated = "a Lino user token is required"
	const forbidden = "this credential cannot use Lino"

	user := logtojwt.Token{Subject: "fixture-user", ClientID: "desktop-client", Scopes: []string{"lino:use"}}
	share := logtojwt.Token{Subject: user.Subject, ClientID: shareClient, Scopes: []string{"lino:share", "lino:use"}}
	machine := logtojwt.Token{Subject: "fixture-machine", ClientID: "fixture-machine"}

	for _, tc := range []struct {
		name, procedure, reason, userID string
		configure                       func(http.Header)
		validator                       loggingValidator
		message                         string
		status                          int
	}{
		{name: "absent", procedure: getHome, reason: "missing_token", status: 401, message: unauthenticated,
			configure: func(h http.Header) { h.Del("Authorization") }},
		{name: "duplicate", procedure: getHome, reason: "missing_token", status: 401, message: unauthenticated,
			configure: func(h http.Header) { h.Add("Authorization", "Bearer fixture-duplicate") }},
		{name: "invalid token", procedure: getHome, reason: "signature", status: 401, message: unauthenticated,
			validator: loggingValidator{user, fmt.Errorf("fixture-error: %w", &logtojwt.InvalidTokenError{Reason: logtojwt.RejectSignature})}},
		{name: "unknown validator reason", procedure: getHome, reason: "malformed", status: 401, message: unauthenticated,
			validator: loggingValidator{user, &logtojwt.InvalidTokenError{Reason: "fixture-error"}}},
		{name: "invalid subject", procedure: getHome, reason: "invalid_subject", status: 401, message: unauthenticated,
			validator: loggingValidator{token: logtojwt.Token{Subject: "fixture-invalid-subject\n"}}},
		{name: "machine token", procedure: getHome, reason: "machine_token", status: 403, message: forbidden,
			validator: loggingValidator{token: machine}},
		{name: "acting-user header", procedure: getHome, reason: "acting_user_header", userID: user.Subject, status: 403, message: forbidden,
			validator: loggingValidator{token: user}, configure: func(h http.Header) { h.Set("Delino-Acting-User", "fixture-acting-user") }},
		{name: "share mismatch", procedure: getHome, reason: "share_restriction", userID: user.Subject, status: 403, message: forbidden,
			validator: loggingValidator{token: logtojwt.Token{Subject: user.Subject, ClientID: shareClient, Scopes: user.Scopes}}},
		{name: "share procedure", procedure: getMemory, reason: "share_restriction", userID: user.Subject, status: 403, message: forbidden,
			validator: loggingValidator{token: share}},
		{name: "missing scope", procedure: getHome, reason: "missing_scope", userID: user.Subject, status: 403, message: forbidden,
			validator: loggingValidator{token: logtojwt.Token{Subject: user.Subject, ClientID: user.ClientID}}},
		{name: "unrecognized procedure", procedure: "/" + linov1connect.LinoServiceName + "/fixture-private-path", reason: "missing_token", status: 401, message: unauthenticated,
			configure: func(h http.Header) { h.Del("Authorization") }},
		{name: "authorized", procedure: getHome, status: 200, validator: loggingValidator{token: share}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			r := httptest.NewRequest(http.MethodPost, tc.procedure+"?fixture-query=private", strings.NewReader(`{"fixtureBody":"private"}`))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Connect-Protocol-Version", "1")
			r.Header.Set("Authorization", "Bearer fixture-secret-token")
			if tc.configure != nil {
				tc.configure(r.Header)
			}
			w := httptest.NewRecorder()
			Handler(nil, tc.validator, shareClient).ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("HTTP status = %d, want %d: %s", w.Code, tc.status, w.Body)
			}
			if tc.reason == "" {
				if logs.Len() != 0 {
					t.Fatalf("unexpected logs for authorized request: %s", logs)
				}
				return
			}
			var body struct{ Code, Message string }
			code := "permission_denied"
			if tc.status == http.StatusUnauthorized {
				code = "unauthenticated"
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Code != code || body.Message != tc.message {
				t.Fatalf("Connect response = %s, want %s %q", w.Body, code, tc.message)
			}
			procedure := tc.procedure
			if tc.name == "unrecognized procedure" {
				procedure = "unknown"
			}
			want := map[string]string{"level": "INFO", "msg": "auth_rejected", "procedure": procedure,
				"api_resource": "https://lino.api.delino.io", "reason": tc.reason}
			if tc.userID != "" {
				want["user_id"] = tc.userID
			}
			assertLog(t, logs, want)
		})
	}
}

func TestRPCFailureLogging(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	const procedure = linov1connect.LinoServiceGetHomeProcedure
	const publicMessage = "could not access your assistant"
	_, decodeErr := decodeState([]byte(`{"Messages":[{"CreatedAt":"fixture-private-timestamp"}]}`))
	for _, tc := range []struct {
		name, class, sqlstate, code, message string
		err                                  error
	}{
		{name: "postgres", class: "database", sqlstate: "23505", code: "internal", message: publicMessage,
			err: fmt.Errorf("fixture wrapper: %w", &pgconn.PgError{Code: "23505", Message: "fixture database secret", Detail: "fixture private details"})},
		{name: "invalid sqlstate", class: "database", code: "internal", message: publicMessage, err: &pgconn.PgError{Code: "[bad]"}},
		{name: "database connection", class: "database", code: "internal", message: publicMessage, err: &pgconn.ConnectError{}},
		{name: "state decode", class: "state_decode", code: "internal", message: publicMessage, err: decodeErr},
		{name: "deadline", class: "deadline", code: "deadline_exceeded", message: "context deadline exceeded", err: fmt.Errorf("fixture wait: %w", context.DeadlineExceeded)},
		{name: "other", class: "other", code: "internal", message: publicMessage, err: errors.New("fixture secret")},
		{name: "non-database read", class: "other", code: "internal", message: publicMessage, err: fmt.Errorf("fixture private file: %w", io.ErrUnexpectedEOF)},
		{name: "cancellation", code: "canceled", message: "context canceled", err: context.Canceled},
		{name: "invalid input", code: "invalid_argument", message: "invalid request", err: assistant.ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			handler := connect.NewUnaryHandler(procedure,
				func(context.Context, *connect.Request[v1.GetHomeRequest]) (*connect.Response[v1.GetHomeResponse], error) {
					return nil, tc.err
				}, connect.WithInterceptors(connect.UnaryInterceptorFunc(mapErrors)))
			r := httptest.NewRequest(http.MethodPost, procedure, strings.NewReader(`{}`))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			var body struct{ Code, Message string }
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Code != tc.code || body.Message != tc.message {
				t.Fatalf("Connect response = %s, want %s %q", w.Body, tc.code, tc.message)
			}
			if tc.class == "" {
				if logs.Len() != 0 {
					t.Fatalf("unexpected failure logs: %s", logs)
				}
				return
			}
			want := map[string]string{"level": "ERROR", "msg": "lino_rpc_failed", "procedure": procedure, "class": tc.class}
			if tc.sqlstate != "" {
				want["sqlstate"] = tc.sqlstate
			}
			assertLog(t, logs, want)
		})
	}
}

type interruptedDatabaseConn struct {
	net.Conn
	interrupt *atomic.Bool
}

func (c interruptedDatabaseConn) Read(b []byte) (int, error) {
	if c.interrupt.Swap(false) {
		return 0, fmt.Errorf("fixture private transport detail: %w", io.ErrUnexpectedEOF)
	}
	return c.Conn.Read(b)
}

func TestRPCDatabaseReadFailureLogging(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	fixture := database(t)
	cfg := fixture.Config()
	cfg.MaxConns = 1
	var interrupt atomic.Bool
	cfg.ConnConfig.AfterNetConnect = func(_ context.Context, _ *pgconn.Config, conn net.Conn) (net.Conn, error) {
		return interruptedDatabaseConn{Conn: conn, interrupt: &interrupt}, nil
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	handler := Handler(pool, fakeIssuer{}, "")

	for _, tc := range []struct{ procedure, body string }{
		{linov1connect.LinoServiceGetHomeProcedure, `{}`},
		{linov1connect.LinoServiceGetMemoryProcedure, fmt.Sprintf(`{"memoryId":%q}`, id(t))},
		{linov1connect.LinoServiceUpdateSettingsProcedure, `{"settings":{}}`},
	} {
		t.Run(tc.procedure, func(t *testing.T) {
			// Warm the pool before interrupting the next database response.
			if err := pool.Ping(t.Context()); err != nil {
				t.Fatal(err)
			}
			logs := captureLogs(t)
			interrupt.Store(true)
			r := httptest.NewRequest(http.MethodPost, tc.procedure, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer fixture-user")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if interrupt.Load() {
				t.Fatal("the RPC did not read a database response")
			}
			var body struct{ Code, Message string }
			if err := json.Unmarshal(w.Body.Bytes(), &body); w.Code != http.StatusInternalServerError || err != nil ||
				body.Code != "internal" || body.Message != "could not access your assistant" {
				t.Fatalf("unexpected Connect response: %d %s", w.Code, w.Body)
			}
			assertLog(t, logs, map[string]string{
				"level": "ERROR", "msg": "lino_rpc_failed", "procedure": tc.procedure, "class": "database",
			})
		})
	}
}
