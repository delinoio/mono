// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestOwnSandRollbackReturnsWhileStartupPreconnectStalls(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		close(done)
		_ = ln.Close()
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				<-done
				_ = conn.Close()
			}()
		}
	}()
	url := "postgres://sandrun:fixture-password@" + ln.Addr().String() +
		"/sandrun?sslmode=disable&connect_timeout=60&pool_min_conns=1"

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	result := ownSandRollback(ctx, []string{"status"}, url, "")
	if result != "database-error" {
		t.Errorf("result = %q, want database-error", result)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("ownSandRollback returned after %v, want it before the pool connect timeout", elapsed)
	}
}
