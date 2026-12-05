// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"context"
	"net"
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
			d, err := openWithDial(context.Background(), url, "", dial)
			if err != nil {
				t.Fatalf("openWithDial() error = %v", err)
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
	})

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
	_ = server.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := server.Read(make([]byte, 1)); err == nil {
		t.Fatal("peer read succeeded, want the socket closed")
	}
}
