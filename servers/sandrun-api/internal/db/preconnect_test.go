// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/internal/dbtesturl"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

// stalledEndpoint accepts TCP connections and never answers, like an
// endpoint that stalls the PostgreSQL handshake. It records each connection
// that sends a startup message.
type stalledEndpoint struct {
	ln       net.Listener
	accepted atomic.Int32
	// startups counts the connections that sent a PostgreSQL startup message.
	startups atomic.Int32

	mu     sync.Mutex
	closed bool
	conns  []net.Conn
}

// newStalledEndpoint starts the endpoint.
func newStalledEndpoint(t *testing.T) *stalledEndpoint {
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
			go e.drain(conn)
		}
	}()
	t.Cleanup(e.close)
	return e
}

// drain records whether the client sent a startup message and then reads until
// the connection closes, without ever replying.
func (e *stalledEndpoint) drain(conn net.Conn) {
	if dbtest.ReadStartup(conn) {
		e.startups.Add(1)
	}
	_, _ = io.Copy(io.Discard, conn)
}

// startupSettle bounds how long awaitStartups waits for startup bytes that a
// finished client sent and that are still in flight to the endpoint.
const startupSettle = 2 * time.Second

// awaitStartups waits up to startupSettle for want connections to have sent a
// startup message and reports the count it saw last. The client has already
// finished or abandoned its attempt, so the bytes are in flight to the
// endpoint at most.
func (e *stalledEndpoint) awaitStartups(want int32) int32 {
	deadline := time.Now().Add(startupSettle)
	for e.startups.Load() < want && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	return e.startups.Load()
}

// stalledSetup bounds how long a test waits for the client to reach the stall
// before it cancels the open.
const stalledSetup = 10 * time.Second

// waitForStartups waits up to timeout for want connections to have sent a
// startup message, without replying to any of them. It fails when the timeout
// passes first or abort closes first, for example because the open returned.
// It returns an error instead of failing a test, so a test can check the
// readiness failure itself.
func (e *stalledEndpoint) waitForStartups(want int32, timeout time.Duration, abort <-chan struct{}) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for e.startups.Load() < want {
		select {
		case <-deadline.C:
			return fmt.Errorf("startup messages = %d after %v, want %d", e.startups.Load(), timeout, want)
		case <-abort:
			return fmt.Errorf("the open returned with startup messages = %d, want %d first", e.startups.Load(), want)
		case <-tick.C:
		}
	}
	return nil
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

// stalledWatchdog bounds a stalled open independently of the context that the
// open receives, so an open that ignores its deadline still fails the test.
const stalledWatchdog = 10 * time.Second

// stalledListener returns a database URL for a stalled endpoint and the
// endpoint itself.
func stalledListener(t *testing.T) (string, *stalledEndpoint) {
	t.Helper()
	e := newStalledEndpoint(t)
	return "postgres://sandrun:fixture-password@" + e.ln.Addr().String() + "/sandrun?sslmode=disable", e
}

// openUnderWatchdog runs db.Open and fails the test when it does not return
// within stalledWatchdog. The watchdog closes the endpoint sockets so the
// abandoned open can finish, and it closes a pool that the late open returns.
func openUnderWatchdog(t *testing.T, ctx context.Context, e *stalledEndpoint, url string) (*db.DB, error) {
	t.Helper()
	type result struct {
		database *db.DB
		err      error
	}
	done := make(chan result, 1)
	go func() {
		database, err := db.Open(ctx, url)
		done <- result{database, err}
	}()
	timer := time.NewTimer(stalledWatchdog)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.database, r.err
	case <-timer.C:
		e.close()
		go func() {
			if r := <-done; r.database != nil {
				r.database.Close()
			}
		}()
		t.Fatalf("Open did not return within %v of the watchdog start", stalledWatchdog)
		return nil, nil
	}
}

// openCanceledAfterStartups runs db.Open with a context that only the test
// cancels. It waits up to stalledSetup until want distinct connections sent a
// startup message without a reply, then cancels the context and returns the
// open result with the time from the cancellation to the return. When the
// setup fails, or the open does not return within stalledWatchdog of the
// cancellation, it closes the endpoint sockets so the abandoned open can
// finish, closes a pool that the late open returns, and fails the test.
func openCanceledAfterStartups(t *testing.T, e *stalledEndpoint, url string, want int32) (*db.DB, time.Duration, error) {
	t.Helper()
	type result struct {
		database *db.DB
		err      error
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan result, 1)
	returned := make(chan struct{})
	go func() {
		database, err := db.Open(ctx, url)
		done <- result{database, err}
		close(returned)
	}()
	abandon := func() {
		cancel()
		e.close()
		go func() {
			if r := <-done; r.database != nil {
				r.database.Close()
			}
		}()
	}
	if err := e.waitForStartups(want, stalledSetup, returned); err != nil {
		abandon()
		t.Fatalf("setup failed before the cancellation: %v", err)
	}
	start := time.Now()
	cancel()
	timer := time.NewTimer(stalledWatchdog)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.database, time.Since(start), r.err
	case <-timer.C:
		abandon()
		t.Fatalf("Open did not return within %v of the cancellation", stalledWatchdog)
		return nil, 0, nil
	}
}

func TestOpenStalledPreconnectIsCanceledPromptly(t *testing.T) {
	t.Parallel()
	// Close must return long before this connect timeout.
	const connectTimeout = "connect_timeout=60"
	const bound = 10 * time.Second
	for _, tc := range []struct {
		name       string
		params     string
		preconnect bool
	}{
		{name: "pool_min_conns", params: "pool_min_conns=1", preconnect: true},
		{name: "pool_min_idle_conns", params: "pool_min_idle_conns=1", preconnect: true},
		{name: "zero minimums", params: "pool_min_conns=0&pool_min_idle_conns=0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			url, e := stalledListener(t)
			url = dbtesturl.AppendParams(url, connectTimeout+"&"+tc.params)

			if tc.preconnect {
				// The pool preconnect and the ping must both reach the stalled
				// handshake before the shutdown signal arrives. The signal is a
				// cancellation after that point, not a deadline that starts
				// with the open.
				database, elapsed, err := openCanceledAfterStartups(t, e, url, 2)
				if err == nil {
					database.Close()
					t.Fatal("Open succeeded against a stalled endpoint")
				}
				if elapsed > bound {
					t.Fatalf("Open returned %v after the cancellation, want under %v", elapsed, bound)
				}
				if !errors.Is(err, context.Canceled) {
					t.Errorf("Open error = %v, want one that wraps context.Canceled", err)
				}
				return
			}

			// The shutdown signal arrives while the handshake stalls.
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			start := time.Now()
			database, err := openUnderWatchdog(t, ctx, e, url)
			elapsed := time.Since(start)
			if err == nil {
				database.Close()
				t.Fatal("Open succeeded against a stalled endpoint")
			}
			if elapsed > bound {
				t.Fatalf("Open returned after %v, want under %v", elapsed, bound)
			}
			// The ping connects in every case.
			const wantStartups = 1
			if got := e.awaitStartups(wantStartups); got < wantStartups {
				t.Fatalf("startup messages = %d, want %d: the open failed before it reached the endpoint: %v",
					got, wantStartups, err)
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("Open error = %v, want one that wraps context.DeadlineExceeded", err)
			}
		})
	}
}

// preconnectWarmup bounds how long the responsive preconnect test waits for the
// pool to establish its minimum connections.
const preconnectWarmup = 10 * time.Second

// minPreconnectConns is the pool minimum that the responsive preconnect test
// configures and then waits for.
const minPreconnectConns = 2

// withRoomForConns returns url with pool_max_conns raised to at least n for the
// pool under test. The generated child database URL inherits the settings of
// SANDRUN_TEST_DATABASE_URL, and a pool_max_conns below n caps the pool under
// the minimum that the test requests. A larger or omitted maximum keeps its
// effective value, and every other setting stays in place. pgx uses the last
// value of a repeated query parameter. The failure never prints the URL or the
// parser error, which can hold credentials.
func withRoomForConns(t *testing.T, url string, n int32) string {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal("fixture configuration error: the test database URL is not a valid pgx connection string")
	}
	if cfg.MaxConns >= n {
		return url
	}
	return dbtesturl.AppendParams(url, "pool_max_conns="+strconv.Itoa(int(n)))
}

func TestOpenResponsivePreconnectHonorsMinimums(t *testing.T) {
	t.Parallel()
	for _, params := range []string{"pool_min_conns=2", "pool_min_idle_conns=2"} {
		t.Run(params, func(t *testing.T) {
			t.Parallel()
			// The capacity override applies after the child database setup,
			// to the pool under test only.
			url := withRoomForConns(t, dbtest.NewURL(t), minPreconnectConns)
			url = dbtesturl.AppendParams(url, params)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			database, err := db.Open(ctx, url)
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			if got := database.Pool.Config().MaxConns; got < minPreconnectConns {
				t.Fatalf("pool maximum = %d, want room for the configured minimum %d", got, minPreconnectConns)
			}
			// TotalConns also counts connections that are still under
			// construction, so wait for established idle connections.
			var stat *pgxpool.Stat
			deadline := time.Now().Add(preconnectWarmup)
			for {
				stat = database.Pool.Stat()
				if stat.IdleConns() >= minPreconnectConns {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("idle connections = %d, constructing = %d, want %d established idle connections",
						stat.IdleConns(), stat.ConstructingConns(), minPreconnectConns)
				}
				time.Sleep(20 * time.Millisecond)
			}
			// Hold two separate connections at once, so one connection
			// cannot serve both queries. Both are released before the
			// deferred Close.
			for i := range minPreconnectConns {
				conn, err := database.Pool.Acquire(ctx)
				if err != nil {
					t.Fatalf("acquire connection %d: %v", i+1, err)
				}
				defer conn.Release()
				var one int
				if err := conn.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
					t.Fatalf("query on connection %d = %d, %v", i+1, one, err)
				}
			}
		})
	}
}
