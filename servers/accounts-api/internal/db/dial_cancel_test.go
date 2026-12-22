// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestCloseCancelsInFlightDial uses a dial function that blocks until its
// context ends and never returns a socket, like a connect to an address that
// never completes the TCP handshake. A positive pool_min_conns or
// pool_min_idle_conns starts that dial during pool creation, and Close must
// cancel it instead of waiting for connect_timeout. Each minimum runs on its
// own, because pgxpool starts the background dial through a different path
// for each of them.
func TestCloseCancelsInFlightDial(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query string
	}{
		{name: "pool_min_conns", query: "pool_min_conns=1"},
		{name: "pool_min_idle_conns", query: "pool_min_idle_conns=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PGSERVICE", "")
			entered := make(chan struct{}, 8)
			canceled := make(chan struct{}, 8)
			dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
				entered <- struct{}{}
				<-ctx.Done()
				canceled <- struct{}{}
				return nil, ctx.Err()
			}
			// connect_timeout is far above the test bounds, so only the Close
			// cancel can end the dial in time.
			url := "postgres://user@127.0.0.1:1/none?sslmode=disable&connect_timeout=300&pool_max_conns=2&" + tc.query
			d, err := OpenWithDial(context.Background(), url, "", dial)
			if err != nil {
				t.Fatalf("OpenWithDial() error = %v", err)
			}
			select {
			case <-entered:
			case <-time.After(10 * time.Second):
				d.Close()
				t.Fatal("pool did not start a preconnect dial")
			}

			start := time.Now()
			closed := make(chan struct{})
			go func() {
				d.Close()
				close(closed)
			}()
			select {
			case <-closed:
			case <-time.After(10 * time.Second):
				t.Fatalf("Close still blocked %v after it started, want it to cancel the in-flight dial", time.Since(start))
			}
			select {
			case <-canceled:
			default:
				t.Fatal("the in-flight dial did not observe cancellation")
			}
		})
	}
}

// TestDialReturningAfterCloseClosesItsSocket covers a dial function that
// ignores its context and returns a socket after closeAll ran. The tracker
// must close that socket and refuse it.
func TestDialReturningAfterCloseClosesItsSocket(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	entered := make(chan struct{})
	release := make(chan struct{})
	dialer := newTrackingDialer(func(context.Context, string, string) (net.Conn, error) {
		close(entered)
		<-release
		return client, nil
	}, nil)

	type result struct {
		conn net.Conn
		err  error
	}
	done := make(chan result, 1)
	go func() {
		conn, err := dialer.dial(context.Background(), "tcp", "example.invalid:5432")
		done <- result{conn, err}
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("dial did not start")
	}
	dialer.closeAll()
	close(release)

	select {
	case r := <-done:
		if r.conn != nil || r.err == nil {
			t.Fatalf("dial after closeAll = (%v, %v), want an error and no connection", r.conn, r.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("dial did not return after its inner dial returned")
	}
	// The peer sees EOF only when the tracker closed the socket.
	if err := expectPeerClosed(server, 10*time.Second); err != nil {
		t.Fatal(err)
	}
}

// expectPeerClosed reads from conn for at most timeout and returns nil only for
// io.EOF. A read timeout means that the other end is still open.
func expectPeerClosed(conn net.Conn, timeout time.Duration) error {
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("peer read error = %v, want io.EOF from a closed socket", err)
	}
	return nil
}

// TestExpectPeerClosedRejectsOpenSocket keeps the closure assertion from
// passing for a socket that stays open until the read deadline.
func TestExpectPeerClosedRejectsOpenSocket(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()
	if err := expectPeerClosed(server, 50*time.Millisecond); err == nil {
		t.Fatal("expectPeerClosed() = nil for an open idle pipe, want a read timeout error")
	}
}

// TestCloseCancelsPendingLookup uses a lookup function that blocks until its
// context ends, like a hostname resolution that never answers. A positive
// pool_min_conns or pool_min_idle_conns starts the lookup during pool
// creation, and Close must cancel it instead of waiting for connect_timeout.
func TestCloseCancelsPendingLookup(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query string
	}{
		{name: "pool_min_conns", query: "pool_min_conns=1"},
		{name: "pool_min_idle_conns", query: "pool_min_idle_conns=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PGSERVICE", "")
			entered := make(chan struct{}, 8)
			canceled := make(chan struct{}, 8)
			lookup := func(ctx context.Context, _ string) ([]string, error) {
				entered <- struct{}{}
				<-ctx.Done()
				canceled <- struct{}{}
				return nil, ctx.Err()
			}
			var dialed bool
			var dialedMu sync.Mutex
			dial := func(context.Context, string, string) (net.Conn, error) {
				dialedMu.Lock()
				dialed = true
				dialedMu.Unlock()
				return nil, errors.New("dial must not run before the lookup ends")
			}
			// connect_timeout is far above the test bounds, so only the Close
			// cancel can end the lookup in time.
			url := "postgres://user@db.invalid:5432/none?sslmode=disable&connect_timeout=300&pool_max_conns=2&" + tc.query
			d, err := openWithHooks(context.Background(), url, "", dial, lookup)
			if err != nil {
				t.Fatalf("openWithHooks() error = %v", err)
			}
			select {
			case <-entered:
			case <-time.After(10 * time.Second):
				d.Close()
				t.Fatal("pool did not start a preconnect lookup")
			}

			start := time.Now()
			closed := make(chan struct{})
			go func() {
				d.Close()
				close(closed)
			}()
			select {
			case <-closed:
			case <-time.After(10 * time.Second):
				t.Fatalf("Close still blocked %v after it started, want it to cancel the pending lookup", time.Since(start))
			}
			select {
			case <-canceled:
			default:
				t.Fatal("the pending lookup did not observe cancellation")
			}
			dialedMu.Lock()
			defer dialedMu.Unlock()
			if dialed {
				t.Fatal("the pool dialed although its lookup was canceled")
			}
		})
	}
}

// TestCloseCancelsDialAfterLookup resolves the host to a synthetic address
// and then blocks the dial until its context ends. It is the dial half of the
// two-stage connect: the lookup completes, the dial is pending, and Close
// must still return promptly.
func TestCloseCancelsDialAfterLookup(t *testing.T) {
	t.Setenv("PGSERVICE", "")
	lookup := func(context.Context, string) ([]string, error) {
		return []string{"192.0.2.1"}, nil
	}
	entered := make(chan string, 8)
	canceled := make(chan struct{}, 8)
	dial := func(ctx context.Context, _, addr string) (net.Conn, error) {
		entered <- addr
		<-ctx.Done()
		canceled <- struct{}{}
		return nil, ctx.Err()
	}
	url := "postgres://user@db.invalid:5432/none?sslmode=disable&connect_timeout=300&pool_max_conns=2&pool_min_conns=1"
	d, err := openWithHooks(context.Background(), url, "", dial, lookup)
	if err != nil {
		t.Fatalf("openWithHooks() error = %v", err)
	}
	select {
	case addr := <-entered:
		if addr != "192.0.2.1:5432" {
			t.Errorf("dialed address = %q, want the looked up address", addr)
		}
	case <-time.After(10 * time.Second):
		d.Close()
		t.Fatal("pool did not start a preconnect dial")
	}
	closed := make(chan struct{})
	go func() {
		d.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return while the dial after the lookup was pending")
	}
	select {
	case <-canceled:
	default:
		t.Fatal("the pending dial did not observe cancellation")
	}
}

// TestLookupAfterCloseIsRejected covers the wrappers once closing began: a
// new lookup or dial returns net.ErrClosed without calling the inner
// function, and a lookup that ignores its context and returns after closeAll
// does not lead to a dial.
func TestLookupAfterCloseIsRejected(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	dialer := newTrackingDialer(
		func(context.Context, string, string) (net.Conn, error) {
			calls.Add(1)
			return nil, errors.New("unexpected dial")
		},
		func(context.Context, string) ([]string, error) {
			if calls.Add(1) == 1 {
				close(entered)
				<-release
			}
			return []string{"192.0.2.1"}, nil
		},
	)
	type result struct {
		addrs []string
		err   error
	}
	done := make(chan result, 1)
	go func() {
		addrs, err := dialer.lookup(context.Background(), "db.invalid")
		done <- result{addrs, err}
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("lookup did not start")
	}
	dialer.closeAll()
	close(release)
	select {
	case r := <-done:
		if !errors.Is(r.err, net.ErrClosed) || r.addrs != nil {
			t.Fatalf("lookup returning after closeAll = (%v, %v), want net.ErrClosed and no addresses", r.addrs, r.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("lookup did not return after its inner lookup returned")
	}

	before := calls.Load()
	if addrs, err := dialer.lookup(context.Background(), "db.invalid"); !errors.Is(err, net.ErrClosed) || addrs != nil {
		t.Fatalf("lookup after closeAll = (%v, %v), want net.ErrClosed and no addresses", addrs, err)
	}
	if conn, err := dialer.dial(context.Background(), "tcp", "192.0.2.1:5432"); !errors.Is(err, net.ErrClosed) || conn != nil {
		t.Fatalf("dial after closeAll = (%v, %v), want net.ErrClosed and no connection", conn, err)
	}
	if got := calls.Load(); got != before {
		t.Fatalf("inner functions ran %d times after closeAll, want none", got-before)
	}
}
