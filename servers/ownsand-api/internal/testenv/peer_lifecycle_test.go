// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"syscall"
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
	dialer := net.Dialer{Timeout: time.Second}
	refusal, err := probePeerAddressRefusal(address, dialer.Dial)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("old peer address refused TCP: %v", refusal)
}

// Winsock reports WSAECONNREFUSED. On Windows syscall.ECONNREFUSED is a
// synthetic error code and does not match the error returned by connect.
const winsockConnRefused syscall.Errno = 10061

func tcpRefusalCode() syscall.Errno {
	if runtime.GOOS == "windows" {
		return winsockConnRefused
	}
	return syscall.ECONNREFUSED
}

// probePeerAddressRefusal dials address once. Only a TCP refusal shows that the
// listener is closed, and it is returned as refusal. Every other outcome is an
// error: a local failure such as socket allocation never reaches the listener.
func probePeerAddressRefusal(address string, dial func(network, address string) (net.Conn, error)) (refusal, err error) {
	conn, dialErr := dial("tcp", address)
	if dialErr == nil {
		_ = conn.Close()
		return nil, fmt.Errorf("old peer address %s still accepts TCP connections", address)
	}
	if errors.Is(dialErr, tcpRefusalCode()) {
		return dialErr, nil
	}
	var netErr net.Error
	if errors.As(dialErr, &netErr) && netErr.Timeout() {
		return nil, fmt.Errorf("dial of old peer address %s timed out instead of being refused: %w", address, dialErr)
	}
	return nil, fmt.Errorf("dial of old peer address %s failed without a TCP refusal: %w", address, dialErr)
}

func TestPeerAddressRefusalProbe(t *testing.T) {
	t.Parallel()
	const address = "127.0.0.1:12345"
	for _, tc := range []struct {
		name  string
		cause error  // nil means that the dial succeeds.
		want  string // Empty means that the probe accepts the outcome.
	}{
		{name: "refused", cause: os.NewSyscallError("connect", tcpRefusalCode())},
		{name: "accepted", want: "still accepts TCP connections"},
		{name: "timeout", cause: context.DeadlineExceeded, want: "timed out instead of being refused"},
		{name: "socket allocation", cause: os.NewSyscallError("socket", syscall.EMFILE), want: "failed without a TCP refusal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var dialErr error
			if tc.cause != nil {
				dialErr = &net.OpError{Op: "dial", Net: "tcp", Err: tc.cause}
			}
			refusal, err := probePeerAddressRefusal(address, func(_, _ string) (net.Conn, error) {
				if dialErr != nil {
					return nil, dialErr
				}
				conn, other := net.Pipe()
				_ = other.Close()
				return conn, nil
			})
			if tc.want == "" {
				if err != nil || !errors.Is(refusal, dialErr) {
					t.Fatalf("probe = (%v, %v), want the refusal %v", refusal, err, dialErr)
				}
				return
			}
			if refusal != nil || err == nil {
				t.Fatalf("probe = (%v, %v), want a failure", refusal, err)
			}
			if !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), address) {
				t.Errorf("diagnostic = %q, want %q and the address %s", err, tc.want, address)
			}
			if dialErr != nil && !errors.Is(err, dialErr) {
				t.Errorf("diagnostic = %v, want the original dial error %v", err, dialErr)
			}
		})
	}
}
