// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtest

import (
	"io"
	"net"
	"testing"
	"time"
)

// TestOpenWithinBoundsStalledServer uses a listener that accepts connections
// and never answers the PostgreSQL startup message, like a server that is not
// ready. The open must fail near its deadline instead of waiting forever. It
// needs no database.
func TestOpenWithinBoundsStalledServer(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			// Read until the client gives up, and never reply.
			go func() {
				defer func() { _ = c.Close() }()
				_, _ = io.Copy(io.Discard, c)
			}()
		}
	}()

	const timeout = 300 * time.Millisecond
	start := time.Now()
	d, err := OpenWithin(t.Context(), "postgres://u:p@"+ln.Addr().String()+"/db?sslmode=disable", timeout)
	elapsed := time.Since(start)
	if err == nil {
		d.Close()
		t.Fatal("OpenWithin succeeded against a server that never answers")
	}
	if elapsed > 10*time.Second {
		t.Fatalf("OpenWithin took %v, want it to stop near %v", elapsed, timeout)
	}
}
