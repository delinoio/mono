// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtest

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

// stalledWatchdog bounds the open independently of its own deadline, so an
// open that ignores the deadline still fails the test.
const stalledWatchdog = 10 * time.Second

// startupSettle bounds how long the test waits for startup bytes that the
// finished client sent and that are still in flight to the listener.
const startupSettle = 2 * time.Second

// TestOpenWithinBoundsStalledServer uses a listener that accepts connections
// and never answers the PostgreSQL startup message, like a server that is not
// ready. The open must fail near its deadline instead of waiting forever, and
// the listener must have received the startup message, so a configuration
// error before the dial cannot pass for a deadline. It needs no database.
func TestOpenWithinBoundsStalledServer(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		startups atomic.Int32
		mu       sync.Mutex
		conns    []net.Conn
		closed   bool
	)
	// closeAll stops the listener and closes every accepted socket. The
	// watchdog and the cleanup both call it.
	closeAll := func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		closed = true
		for _, c := range conns {
			_ = c.Close()
		}
		conns = nil
	}
	t.Cleanup(closeAll)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			if closed {
				mu.Unlock()
				_ = c.Close()
				return
			}
			conns = append(conns, c)
			mu.Unlock()
			// Record the startup message, read until the client gives up, and
			// never reply.
			go func() {
				defer func() { _ = c.Close() }()
				if ReadStartup(c) {
					startups.Add(1)
				}
				_, _ = io.Copy(io.Discard, c)
			}()
		}
	}()

	const timeout = 300 * time.Millisecond
	type result struct {
		database *db.DB
		err      error
	}
	done := make(chan result, 1)
	start := time.Now()
	go func() {
		database, err := OpenWithin(t.Context(), "postgres://u:p@"+ln.Addr().String()+"/db?sslmode=disable", timeout)
		done <- result{database, err}
	}()
	var r result
	timer := time.NewTimer(stalledWatchdog)
	defer timer.Stop()
	select {
	case r = <-done:
	case <-timer.C:
		closeAll()
		go func() {
			if late := <-done; late.database != nil {
				late.database.Close()
			}
		}()
		t.Fatalf("OpenWithin did not return within %v, want it to stop near %v", stalledWatchdog, timeout)
	}
	elapsed := time.Since(start)
	if r.err == nil {
		r.database.Close()
		t.Fatal("OpenWithin succeeded against a server that never answers")
	}
	if elapsed > stalledWatchdog {
		t.Fatalf("OpenWithin took %v, want it to stop near %v", elapsed, timeout)
	}
	deadline := time.Now().Add(startupSettle)
	for startups.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if startups.Load() < 1 {
		t.Fatalf("startup messages = 0, want 1: the open failed before it reached the listener: %v", r.err)
	}
	if !errors.Is(r.err, context.DeadlineExceeded) {
		t.Errorf("OpenWithin error = %v, want one that wraps context.DeadlineExceeded", r.err)
	}
}
