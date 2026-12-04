// SPDX-License-Identifier: FSL-1.1-ALv2

package db_test

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/internal/dbtesturl"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

// stalledListener accepts TCP connections and never answers, like an
// endpoint that stalls the PostgreSQL handshake. It returns a database URL
// and the number of accepted connections.
func stalledListener(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var accepted atomic.Int32
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	return "postgres://sandrun:fixture-password@" + ln.Addr().String() + "/sandrun?sslmode=disable", &accepted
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

func TestOpenResponsivePreconnectHonorsMinimums(t *testing.T) {
	t.Parallel()
	for _, params := range []string{"pool_min_conns=2", "pool_min_idle_conns=2"} {
		t.Run(params, func(t *testing.T) {
			t.Parallel()
			url := dbtesturl.AppendParams(dbtest.NewURL(t), params)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			database, err := db.Open(ctx, url)
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			deadline := time.Now().Add(10 * time.Second)
			for database.Pool.Stat().TotalConns() < 2 {
				if time.Now().After(deadline) {
					t.Fatalf("total connections = %d, want the configured minimum 2", database.Pool.Stat().TotalConns())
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
