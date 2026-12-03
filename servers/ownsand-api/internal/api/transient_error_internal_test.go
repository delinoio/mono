// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestIsTransientDBError(t *testing.T) {
	t.Parallel()
	pg := func(code string) error { return fmt.Errorf("apply: %w", &pgconn.PgError{Code: code}) }
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"serialization failure", pg("40001"), true},
		{"deadlock", pg("40P01"), true},
		{"connection failure", pg("08006"), true},
		{"admin shutdown", pg("57P01"), true},
		{"read only transaction", pg("25006"), true},
		{"too many connections", pg("53300"), true},
		{"unique violation", pg("23505"), false},
		{"check violation", pg("23514"), false},
		{"syntax error", pg("42601"), false},
		{"unexpected EOF", fmt.Errorf("commit: %w", io.ErrUnexpectedEOF), true},
		{"connect error", &pgconn.ConnectError{}, true},
		{"context canceled", context.Canceled, false},
		{"deadline exceeded", fmt.Errorf("apply: %w", context.DeadlineExceeded), false},
		{"other", errors.New("boom"), false},
	}
	for _, tc := range cases {
		if got := isTransientDBError(tc.err); got != tc.want {
			t.Errorf("%s: isTransientDBError = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// connectTimeoutError returns the error that pgx reports when a server
// accepts the TCP connection but never answers the startup message and the
// connect timeout ends the attempt. It is built by a real connection attempt
// so the test covers how pgx wraps the timeout.
func connectTimeoutError(t *testing.T) error {
	t.Helper()
	lc := net.ListenConfig{}
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	t.Cleanup(func() {
		select {
		case conn := <-accepted:
			_ = conn.Close()
		default:
		}
	})
	cfg, err := pgconn.ParseConfig("postgres://u:p@" + ln.Addr().String() + "/db?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}
	conn, err := pgconn.ConnectConfig(t.Context(), cfg)
	if err == nil {
		_ = conn.Close(t.Context())
		t.Fatal("connect to a silent server succeeded")
	}
	return err
}

func TestIsTransientDBErrorConnectTimeout(t *testing.T) {
	t.Parallel()
	timeout := connectTimeoutError(t)
	var connectErr *pgconn.ConnectError
	if !errors.As(timeout, &connectErr) || !errors.Is(timeout, context.DeadlineExceeded) {
		t.Fatalf("pgx returned %T %v, want a *pgconn.ConnectError whose cause is context.DeadlineExceeded", timeout, timeout)
	}
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"connect error with deadline cause", timeout, true},
		{"wrapped connect error with deadline cause", fmt.Errorf("apply: %w", timeout), true},
		{"bare deadline", context.DeadlineExceeded, false},
		{"wrapped non-connection deadline", fmt.Errorf("apply: %w", context.DeadlineExceeded), false},
		{"bare cancel", context.Canceled, false},
	}
	for _, tc := range cases {
		if got := isTransientDBError(tc.err); got != tc.want {
			t.Errorf("%s: isTransientDBError = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A connect timeout is retried while the retry context is live and stops at
// once when that context has ended, without sleeping.
func TestRetryTransientDBConnectTimeout(t *testing.T) {
	t.Parallel()
	timeout := connectTimeoutError(t)
	s := &Service{
		Timing: Timing{ExportApplyRetryBackoff: time.Millisecond},
		Logger: slog.New(slog.DiscardHandler),
	}
	calls := 0
	attempts, err := s.retryTransientDB(t.Context(), "db_retry", nil, func(context.Context) error {
		calls++
		if calls < 3 {
			return timeout
		}
		return nil
	})
	if attempts != 3 || err != nil {
		t.Fatalf("live context: got %d attempts and %v, want three attempts and no error", attempts, err)
	}

	expired, cancel := context.WithCancel(t.Context())
	cancel()
	s.Timing.ExportApplyRetryBackoff = time.Hour
	start := time.Now()
	calls = 0
	attempts, err = s.retryTransientDB(expired, "db_retry", nil, func(context.Context) error {
		calls++
		return timeout
	})
	if calls != 1 || attempts != 1 || err != timeout {
		t.Fatalf("expired context: got %d calls, %d attempts and %v, want one call, one attempt and the connect error", calls, attempts, err)
	}
	if time.Since(start) > time.Minute {
		t.Errorf("expired context slept for %s", time.Since(start))
	}
}
