// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// TestServiceInternalErrorMapping checks how Service.internal maps an error
// to a Connect error: context errors keep their own status, an existing
// Connect error passes through unchanged, and anything else is logged and
// redacted as internal.
func TestServiceInternalErrorMapping(t *testing.T) {
	t.Parallel()
	detail, err := connect.NewErrorDetail(wrapperspb.String("kept"))
	if err != nil {
		t.Fatal(err)
	}
	withDetail := connect.NewError(connect.CodeNotFound, errors.New("no such thing"))
	withDetail.AddDetail(detail)

	cases := []struct {
		name    string
		err     error
		want    connect.Code
		message string
		logged  bool
	}{
		{"raw deadline", context.DeadlineExceeded, connect.CodeDeadlineExceeded, "request deadline exceeded", false},
		{"wrapped deadline", fmt.Errorf("query: %w", context.DeadlineExceeded), connect.CodeDeadlineExceeded, "request deadline exceeded", false},
		{"raw canceled", context.Canceled, connect.CodeCanceled, "request canceled", false},
		{"wrapped canceled", fmt.Errorf("query: %w", context.Canceled), connect.CodeCanceled, "request canceled", false},
		{"connect error", withDetail, connect.CodeNotFound, "no such thing", false},
		{"plain error", errors.New("secret database detail"), connect.CodeInternal, "internal error", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			s := &Service{Logger: slog.New(slog.NewJSONHandler(&logs, nil))}
			got := s.internal(context.Background(), "test op", tc.err)
			var ce *connect.Error
			if !errors.As(got, &ce) {
				t.Fatalf("internal(%v) = %T, want *connect.Error", tc.err, got)
			}
			if ce.Code() != tc.want {
				t.Fatalf("code = %v, want %v", ce.Code(), tc.want)
			}
			if ce.Message() != tc.message {
				t.Fatalf("message = %q, want %q", ce.Message(), tc.message)
			}
			if tc.err == error(withDetail) {
				if got != tc.err || len(ce.Details()) != 1 {
					t.Fatalf("connect error was not passed through unchanged: %v with %d details", got, len(ce.Details()))
				}
			}
			if strings.Contains(ce.Message(), "secret") {
				t.Fatalf("message %q leaks the cause", ce.Message())
			}
			if tc.logged != strings.Contains(logs.String(), "internal_error") {
				t.Fatalf("logged = %v, want %v; log: %s", !tc.logged, tc.logged, logs.String())
			}
		})
	}
}

// TestServiceInternalConnectTimeout checks that a database connection attempt
// that reached its own connect timeout is not reported as the request
// deadline while the request context is live, and that the status of an
// ended request context wins over the connect timeout.
func TestServiceInternalConnectTimeout(t *testing.T) {
	t.Parallel()
	// The error comes from a real pgx connection attempt to a silent
	// loopback server, so the test covers how pgx wraps the timeout.
	timeout := connectTimeoutError(t)
	if !isConnectTimeout(timeout) {
		t.Fatalf("pgx returned %T %v, want a connect timeout", timeout, timeout)
	}

	// A refused connection is a connect error whose cause is not a deadline.
	lc := net.ListenConfig{}
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	cfg, err := pgconn.ParseConfig("postgres://u:p@" + addr + "/db?sslmode=disable&connect_timeout=5")
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}
	refused, err := pgconn.ConnectConfig(t.Context(), cfg)
	if err == nil {
		_ = refused.Close(t.Context())
		t.Fatal("connect to a closed port succeeded")
	}
	var connectErr *pgconn.ConnectError
	if !errors.As(err, &connectErr) || isConnectTimeout(err) {
		t.Fatalf("pgx returned %T %v, want a connect error that is not a timeout", err, err)
	}
	refusedErr := err

	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	canceled, cancelCanceled := context.WithCancel(context.Background())
	cancelCanceled()

	cases := []struct {
		name    string
		ctx     context.Context
		err     error
		want    connect.Code
		message string
		logged  bool
	}{
		{"connect timeout with live context", context.Background(), timeout, connect.CodeInternal, "internal error", true},
		{"wrapped connect timeout with live context", context.Background(), fmt.Errorf("list organizations: %w", timeout), connect.CodeInternal, "internal error", true},
		{"connect timeout after request deadline", expired, timeout, connect.CodeDeadlineExceeded, "request deadline exceeded", false},
		{"wrapped connect timeout after request deadline", expired, fmt.Errorf("list organizations: %w", timeout), connect.CodeDeadlineExceeded, "request deadline exceeded", false},
		{"connect timeout after request cancellation", canceled, timeout, connect.CodeCanceled, "request canceled", false},
		{"wrapped connect timeout after request cancellation", canceled, fmt.Errorf("list organizations: %w", timeout), connect.CodeCanceled, "request canceled", false},
		{"raw deadline with live context", context.Background(), context.DeadlineExceeded, connect.CodeDeadlineExceeded, "request deadline exceeded", false},
		{"connect error without a deadline", context.Background(), refusedErr, connect.CodeInternal, "internal error", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			s := &Service{Logger: slog.New(slog.NewJSONHandler(&logs, nil))}
			got := s.internal(tc.ctx, "list organizations", tc.err)
			var ce *connect.Error
			if !errors.As(got, &ce) {
				t.Fatalf("internal(%v) = %T, want *connect.Error", tc.err, got)
			}
			if ce.Code() != tc.want || ce.Message() != tc.message {
				t.Fatalf("got %v %q, want %v %q", ce.Code(), ce.Message(), tc.want, tc.message)
			}
			if strings.Contains(ce.Message(), "127.0.0.1") {
				t.Fatalf("message %q leaks the connection details", ce.Message())
			}
			lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
			if !tc.logged {
				if logs.Len() != 0 {
					t.Fatalf("unexpected log: %s", logs.String())
				}
				return
			}
			if len(lines) != 1 {
				t.Fatalf("got %d log lines, want one internal_error event: %s", len(lines), logs.String())
			}
			var record struct {
				Msg   string `json:"msg"`
				Op    string `json:"op"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal([]byte(lines[0]), &record); err != nil {
				t.Fatalf("decode log %q: %v", lines[0], err)
			}
			if record.Msg != "internal_error" || record.Op != "list organizations" || record.Error != tc.err.Error() {
				t.Fatalf("log = %+v, want internal_error for the operation with the cause %q", record, tc.err)
			}
		})
	}
}
