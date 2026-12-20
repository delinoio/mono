// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"testing/synctest"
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
		{"connection closed while reading the reply", fmt.Errorf("commit: %w", pgconn.ErrConnClosed), true},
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

// silentServer accepts TCP connections and never answers.
type silentServer struct {
	ln net.Listener

	mu     sync.Mutex
	closed bool
	conns  []net.Conn
}

// newSilentServer starts the server and closes it when the test ends.
// afterAccept, when it is not nil, runs in the accept goroutine after each
// accepted connection and before the server registers it, so a test can hold
// that window open.
func newSilentServer(t *testing.T, afterAccept func()) *silentServer {
	t.Helper()
	lc := net.ListenConfig{}
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &silentServer{ln: ln}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			if afterAccept != nil {
				afterAccept()
			}
			// A connection accepted while close runs is not in conns yet, so
			// close would miss it. The closed flag makes the loop close it.
			s.mu.Lock()
			if s.closed {
				s.mu.Unlock()
				_ = conn.Close()
				return
			}
			s.conns = append(s.conns, conn)
			s.mu.Unlock()
		}
	}()
	t.Cleanup(s.close)
	return s
}

// close stops the listener and closes every registered connection. It does
// not wait for the accept goroutine, which closes a late connection itself.
func (s *silentServer) close() {
	_ = s.ln.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for _, conn := range s.conns {
		_ = conn.Close()
	}
	s.conns = nil
}

// A connection that is accepted but not registered yet when the server closes
// must still be closed.
func TestSilentServerClosesConnectionAcceptedDuringClose(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{})
	release := make(chan struct{})
	s := newSilentServer(t, func() {
		close(entered)
		<-release
	})
	client, err := net.Dial("tcp", s.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not accept the connection")
	}

	s.close()
	close(release)

	if err := client.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	_, err = client.Read(make([]byte, 1))
	var netErr net.Error
	if err == nil || (errors.As(err, &netErr) && netErr.Timeout()) {
		t.Fatalf("read after close = %v, want the server to have closed the connection", err)
	}
}

// connectTimeoutError returns the error that pgx reports when a server
// accepts the TCP connection but never answers the startup message and the
// connect timeout ends the attempt. It is built by a real connection attempt
// so the test covers how pgx wraps the timeout.
func connectTimeoutError(t *testing.T) error {
	t.Helper()
	ln := newSilentServer(t, nil).ln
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
	// The pgx error comes from a real connection attempt over loopback, which
	// the fake clock of a synctest bubble cannot drive, so build it first.
	timeout := connectTimeoutError(t)
	t.Run("live context", func(t *testing.T) {
		t.Parallel()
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
	})
	t.Run("canceled context", func(t *testing.T) {
		t.Parallel()
		// The fake clock advances only while every goroutine of the bubble
		// waits, so any backoff wait shows up as elapsed simulated time no
		// matter the jitter or the machine load.
		synctest.Test(t, func(t *testing.T) {
			s := &Service{
				Timing: Timing{ExportApplyRetryBackoff: time.Hour},
				Logger: slog.New(slog.DiscardHandler),
			}
			expired, cancel := context.WithCancel(t.Context())
			cancel()
			start := time.Now()
			calls := 0
			attempts, err := s.retryTransientDB(expired, "db_retry", nil, func(context.Context) error {
				calls++
				return timeout
			})
			if calls != 1 || attempts != 1 || err != timeout {
				t.Fatalf("canceled context: got %d calls, %d attempts and %v, want one call, one attempt and the connect error", calls, attempts, err)
			}
			if elapsed := time.Since(start); elapsed != 0 {
				t.Errorf("canceled context waited %s of simulated time, want none", elapsed)
			}
		})
	})
}
