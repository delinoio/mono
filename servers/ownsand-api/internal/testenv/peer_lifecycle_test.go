// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

func TestPeerStopClosesListener(t *testing.T) {
	t.Parallel()
	peer := New(t).StartPeer()
	checkPeerHealth(t, peer)
	address := peer.Server.Listener.Addr().String()

	peer.Stop()
	checkPeerAddressClosed(t, address)
	peer.Stop()
	checkPeerAddressClosed(t, address)
}

func TestPeerRestartClosesOldListenerAndKeepsWorkersStopped(t *testing.T) {
	t.Parallel()
	env := New(t)
	env.WaitForLease()
	peer := env.StartPeer()
	checkPeerHealth(t, peer)
	oldServer := peer.Server
	oldAddress := oldServer.Listener.Addr().String()
	env.Stop() // Leave the lease free so an accidentally started worker can take it.

	peer.Restart()
	if peer.Server == oldServer {
		t.Fatal("peer restart kept the old HTTP server")
	}
	// The OS may assign the closed port to the replacement server.
	if oldAddress != peer.Server.Listener.Addr().String() {
		checkPeerAddressClosed(t, oldAddress)
	}
	checkPeerHealth(t, peer)

	waitCtx, cancelWait := context.WithTimeout(t.Context(), time.Second)
	defer cancelWait()
	if err := peer.App.Lease.Wait(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("restarted peer lease wait returned %v, want deadline exceeded", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var held bool
	if err := peer.DB.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM instance_leases WHERE lease_name = $1)", lease.Name).Scan(&held); err != nil {
		t.Fatalf("query lease after peer restart: %v", err)
	}
	if held {
		t.Fatal("a lease was written after the peer restarted")
	}
	t.Log("the restarted peer served HTTPS with a free lease and left it unclaimed")
}

func checkPeerHealth(t *testing.T, peer *Env) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, peer.Server.URL+"/healthz", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := peer.Server.Client().Do(req)
	if err != nil {
		t.Fatalf("peer health request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || resp.ProtoMajor != 2 {
		t.Fatalf("peer health returned %s over %s, want 200 over HTTP/2", resp.Status, resp.Proto)
	}
	t.Logf("peer %s served /healthz over TLS HTTP/2", peer.Server.URL)
}

func checkPeerAddressClosed(t *testing.T, address string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", address, time.Second)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("old peer address %s still accepts TCP connections", address)
	}
	var opErr *net.OpError
	if !errors.As(err, &opErr) || opErr.Timeout() {
		t.Fatalf("expected immediate refusal at the old peer address %s, got %v", address, err)
	}
	t.Logf("old peer address refused TCP: %v", err)
}
