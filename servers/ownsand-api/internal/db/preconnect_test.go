// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/internal/dbtesturl"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
)

// stalledEndpoint accepts TCP connections and never answers, like an
// endpoint that stalls the PostgreSQL handshake.
type stalledEndpoint struct {
	ln       net.Listener
	accepted atomic.Int32

	mu     sync.Mutex
	closed bool
	conns  []net.Conn
}

// newStalledEndpoint starts the endpoint. afterAccept, when it is not nil,
// runs in the accept goroutine after each accepted connection and before the
// endpoint registers it, so a test can hold that window open.
func newStalledEndpoint(t *testing.T, afterAccept func()) *stalledEndpoint {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e := &stalledEndpoint{ln: ln}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			e.accepted.Add(1)
			if afterAccept != nil {
				afterAccept()
			}
			// A connection accepted while close runs is not in conns yet, so
			// close would miss it. The closed flag makes the loop close it.
			e.mu.Lock()
			if e.closed {
				e.mu.Unlock()
				_ = conn.Close()
				return
			}
			e.conns = append(e.conns, conn)
			e.mu.Unlock()
		}
	}()
	t.Cleanup(e.close)
	return e
}

// close stops the listener and closes every registered connection. It does
// not wait for the accept goroutine, which closes a late connection itself.
func (e *stalledEndpoint) close() {
	_ = e.ln.Close()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	for _, conn := range e.conns {
		_ = conn.Close()
	}
	e.conns = nil
}

// stalledListener returns a database URL for a stalled endpoint and the
// number of accepted connections.
func stalledListener(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	e := newStalledEndpoint(t, nil)
	return "postgres://ownsand:fixture-password@" + e.ln.Addr().String() + "/ownsand?sslmode=disable", &e.accepted
}

// stalledStartupEvidence reports why a failed startup does not show that the
// deadline ended a stalled attempt: err is not the context deadline, or the
// endpoint accepted fewer than want connections. It waits for the count up to
// wait, because the accept goroutine can run after the startup returned.
func stalledStartupEvidence(err error, accepted *atomic.Int32, want int32, wait time.Duration) error {
	if !errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("error = %v, want the context deadline", err)
	}
	deadline := time.Now().Add(wait)
	for accepted.Load() < want {
		if time.Now().After(deadline) {
			return fmt.Errorf("accepted connections = %d, want at least %d", accepted.Load(), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

// A failure before the first dial must not pass as a canceled stalled startup.
func TestStalledStartupEvidenceRejectsFailureBeforeDial(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		params  string
		timeout time.Duration
		// wantDeadline tells whether the failure carries the deadline, so that
		// only the missing connection can reject it.
		wantDeadline bool
	}{
		{name: "configuration failure", params: "pool_max_conns=1", timeout: time.Minute},
		{name: "expired deadline", params: "pool_min_conns=0&pool_min_idle_conns=0", timeout: -time.Second, wantDeadline: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			url, accepted := stalledListener(t)
			url = dbtesturl.AppendParams(url, tc.params)
			ctx, cancel := context.WithTimeout(t.Context(), tc.timeout)
			defer cancel()
			database, err := db.Open(ctx, url)
			if err == nil {
				database.Close()
				t.Fatal("Open succeeded before it dialed")
			}
			if got := errors.Is(err, context.DeadlineExceeded); got != tc.wantDeadline {
				t.Fatalf("error = %v, deadline attribution = %t, want %t", err, got, tc.wantDeadline)
			}
			if stalledStartupEvidence(err, accepted, 1, 100*time.Millisecond) == nil {
				t.Fatalf("error = %v with %d accepted connections passed as a stalled startup", err, accepted.Load())
			}
		})
	}
}

// A connection that is accepted but not registered yet when the endpoint
// closes must still be closed.
func TestStalledEndpointClosesConnectionAcceptedDuringClose(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{})
	release := make(chan struct{})
	e := newStalledEndpoint(t, func() {
		close(entered)
		<-release
	})
	client, err := net.Dial("tcp", e.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the endpoint did not accept the connection")
	}

	e.close()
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

func TestOpenStalledPreconnectIsCanceledPromptly(t *testing.T) {
	t.Parallel()
	// Close must return long before this connect timeout.
	const connectTimeout = "connect_timeout=60"
	const bound = 10 * time.Second
	for _, tc := range []struct {
		name   string
		params string
		// accepted is the number of connections that the startup opens: the
		// preconnect of a positive minimum and the ping.
		accepted int32
	}{
		{name: "pool_min_conns", params: "pool_min_conns=1", accepted: 2},
		{name: "pool_min_idle_conns", params: "pool_min_idle_conns=1", accepted: 2},
		{name: "zero minimums", params: "pool_min_conns=0&pool_min_idle_conns=0", accepted: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			url, accepted := stalledListener(t)
			url = dbtesturl.AppendParams(url, connectTimeout+"&"+tc.params)

			// The shutdown signal arrives while the handshake stalls.
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			start := time.Now()
			database, err := db.Open(ctx, url)
			if err == nil {
				database.Close()
				t.Fatal("Open succeeded against a stalled endpoint")
			}
			if elapsed := time.Since(start); elapsed > bound {
				t.Fatalf("Open returned after %v, want under %v", elapsed, bound)
			}
			if err := stalledStartupEvidence(err, accepted, tc.accepted, bound); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestOpenWithDirectStalledDirectPreconnectIsCanceledPromptly(t *testing.T) {
	t.Parallel()
	const bound = 10 * time.Second
	// The request pool answers; only the optional direct session pool stalls.
	url := dbtesturl.AppendParams(dbtest.NewURL(t), "pool_min_conns=1")
	directURL, accepted := stalledListener(t)
	directURL = dbtesturl.AppendParams(directURL, "connect_timeout=60&pool_min_conns=1")

	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	database, err := db.OpenWithDirect(ctx, url, directURL)
	if err == nil {
		database.Close()
		t.Fatal("OpenWithDirect succeeded against a stalled direct endpoint")
	}
	if elapsed := time.Since(start); elapsed > bound {
		t.Fatalf("OpenWithDirect returned after %v, want under %v", elapsed, bound)
	}
	// The direct pool opens the preconnect and the ping.
	if err := stalledStartupEvidence(err, accepted, 2, bound); err != nil {
		t.Errorf("direct pool: %v", err)
	}
}

// waitForReadyConns waits until the pool holds want idle connections. A
// connection that is still connecting counts in TotalConns but not in
// IdleConns.
func waitForReadyConns(pool *pgxpool.Pool, want int32, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		stat := pool.Stat()
		if stat.IdleConns() >= want {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("ready connections = %d (constructing %d), want %d",
				stat.IdleConns(), stat.ConstructingConns(), want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// useConnsConcurrently holds want connections of the pool at the same time and
// checks that each one answers from its own server session.
func useConnsConcurrently(ctx context.Context, pool *pgxpool.Pool, want int) error {
	held := make([]*pgxpool.Conn, 0, want)
	defer func() {
		for _, conn := range held {
			conn.Release()
		}
	}()
	sessions := make(map[uint32]bool, want)
	for range want {
		conn, err := pool.Acquire(ctx)
		if err != nil {
			return fmt.Errorf("acquire connection %d: %w", len(held)+1, err)
		}
		held = append(held, conn)
	}
	for _, conn := range held {
		var pid uint32
		if err := conn.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			return fmt.Errorf("query: %w", err)
		}
		sessions[pid] = true
	}
	if len(sessions) != want {
		return fmt.Errorf("server sessions = %d, want %d", len(sessions), want)
	}
	return nil
}

var responsiveMinimums = []string{"pool_min_conns=2", "pool_min_idle_conns=2"}

func TestOpenResponsivePreconnectHonorsMinimums(t *testing.T) {
	t.Parallel()
	for _, params := range responsiveMinimums {
		t.Run(params, func(t *testing.T) {
			t.Parallel()
			url := dbtesturl.AppendParams(dbtest.NewURL(t), params)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			// A direct session pool with the same minimum is tracked too.
			database, err := db.OpenWithDirect(ctx, url, url)
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			if !database.SeparateSession() {
				t.Fatal("the direct URL did not open a session pool of its own")
			}
			for _, p := range []struct {
				name string
				pool *pgxpool.Pool
			}{
				{name: "request", pool: database.Pool},
				{name: "direct session", pool: database.SessionPool()},
			} {
				if err := waitForReadyConns(p.pool, 2, 10*time.Second); err != nil {
					t.Fatalf("%s pool: %v", p.name, err)
				}
				// Established connections stay usable until Close.
				if err := useConnsConcurrently(ctx, p.pool, 2); err != nil {
					t.Fatalf("%s pool: %v", p.name, err)
				}
			}
		})
	}
}

// One ready connection and one that has started but is not ready must not pass
// the readiness check of the responsive preconnect test.
func TestResponsivePreconnectReadinessRejectsUnfinishedConnection(t *testing.T) {
	t.Parallel()
	for _, params := range responsiveMinimums {
		t.Run(params, func(t *testing.T) {
			t.Parallel()
			cfg, err := pgxpool.ParseConfig(dbtesturl.AppendParams(dbtest.NewURL(t), params))
			if err != nil {
				t.Fatal("parse the fixture url failed")
			}
			release := make(chan struct{})
			finish := sync.OnceFunc(func() { close(release) })
			var attempts atomic.Int32
			// The second connection stays in construction until finish.
			cfg.BeforeConnect = func(ctx context.Context, _ *pgx.ConnConfig) error {
				if attempts.Add(1) != 2 {
					return nil
				}
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			// No ping: the preconnects are the only connection attempts.
			pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			// Close waits for constructors, so finish runs first.
			defer finish()

			if err := waitForReadyConns(pool, 1, 10*time.Second); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(10 * time.Second)
			for attempts.Load() < 2 {
				if time.Now().After(deadline) {
					t.Fatalf("connection attempts = %d, want 2", attempts.Load())
				}
				time.Sleep(10 * time.Millisecond)
			}
			if stat := pool.Stat(); stat.TotalConns() != 2 || stat.IdleConns() != 1 || stat.ConstructingConns() != 1 {
				t.Fatalf("total, ready, constructing = %d, %d, %d, want 2, 1, 1",
					stat.TotalConns(), stat.IdleConns(), stat.ConstructingConns())
			}
			if waitForReadyConns(pool, 2, 200*time.Millisecond) == nil {
				t.Fatal("the readiness check passed with an unfinished connection")
			}

			finish()
			if err := waitForReadyConns(pool, 2, 10*time.Second); err != nil {
				t.Fatal(err)
			}
		})
	}
}
