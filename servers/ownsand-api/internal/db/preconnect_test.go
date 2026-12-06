// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
			if tc.preconnect && accepted.Load() < 2 {
				// One connection is the preconnect, one is the Ping.
				t.Errorf("accepted connections = %d, want the preconnect and the ping", accepted.Load())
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
	if accepted.Load() < 2 {
		t.Errorf("accepted direct connections = %d, want the preconnect and the ping", accepted.Load())
	}
}

func TestOpenResponsivePreconnectHonorsMinimums(t *testing.T) {
	t.Parallel()
	for _, params := range []string{"pool_min_conns=2", "pool_min_idle_conns=2"} {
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
			deadline := time.Now().Add(10 * time.Second)
			for database.Pool.Stat().TotalConns() < 2 || database.SessionPool().Stat().TotalConns() < 2 {
				if time.Now().After(deadline) {
					t.Fatalf("total connections = %d and %d, want the configured minimum 2",
						database.Pool.Stat().TotalConns(), database.SessionPool().Stat().TotalConns())
				}
				time.Sleep(20 * time.Millisecond)
			}
			// Established connections stay usable until Close.
			var one int
			if err := database.Pool.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
				t.Fatalf("query = %d, %v", one, err)
			}
		})
	}
}
