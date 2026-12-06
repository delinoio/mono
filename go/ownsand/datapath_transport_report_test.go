// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestTransportReportsInstalledPeerAfterTransientRelay checks that a relay
// attempt that outlives a peer installed by another caller does not make the
// handle report the relay: the first operation uses the relay once (the
// sandbox is paused), a second caller installs the peer while the relay
// attempt is held, and the relay attempt then retries and records the relay
// again after the install.
func TestTransportReportsInstalledPeerAfterTransientRelay(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)

	held := make(chan struct{})
	release := make(chan struct{})
	returned := make(chan struct{})
	// The relay callback blocks on release synchronously and does not observe
	// the request context, so every exit path must open the gate, or a failed
	// assertion would leave the callback blocked through the fake's shutdown.
	// The release is idempotent so the success path and the cleanup can both
	// call it.
	var releaseOnce sync.Once
	releaseGate := func() { releaseOnce.Do(func() { close(release) }) }
	var once sync.Once
	cp.relayScript = func(method string, n int) relayAction {
		if method == "Exec" && n == 1 {
			defer close(returned)
			once.Do(func() { close(held) })
			<-release
			// A retryable failure before acceptance: the operation records
			// the relay again on its next relay attempt.
			return relayAction{err: connect.NewError(connect.CodeUnavailable, errors.New("transient relay failure"))}
		}
		return relayAction{}
	}
	// Registered after newFakeCP, so it runs before the fake shuts down. It
	// releases the gate on early exits and checks that a started callback
	// returns within the bound instead of leaking.
	t.Cleanup(func() {
		releaseGate()
		select {
		case <-held:
		default:
			return
		}
		select {
		case <-returned:
		case <-time.After(10 * time.Second):
			t.Error("the held relay callback did not return after the gate was released")
		}
	})
	s := cp.handle(t, cp.client(t, TransportAuto))

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	first := startExec(ctx, s)
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("the first operation did not reach the relay")
	}

	// A second caller installs the peer while the relay attempt is held.
	cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if res, err := execOnce(t, s); err != nil || res.Transport != p2pTransport {
		t.Fatalf("second operation: result %+v, error %v, want peer-to-peer", res, err)
	}
	releaseGate()
	if r := waitExec(t, first); r.err != nil {
		t.Fatalf("first operation: %v", r.err)
	}

	if s.usesRelay() {
		t.Fatal("a transient relay attempt moved the handle to the relay")
	}
	if got := s.Transport(); got != p2pTransport {
		t.Fatalf("transport %v after the overlapping operations, want peer-to-peer", got)
	}
	if res, err := execOnce(t, s); err != nil || res.Transport != p2pTransport {
		t.Fatalf("cached peer operation: result %+v, error %v", res, err)
	}
	if got := s.Transport(); got != p2pTransport {
		t.Fatalf("transport %v after the cached peer operation, want peer-to-peer", got)
	}
}

// TestSetInUseKeepsInstalledPeer checks the handle state rules directly: a
// transient relay record does not hide a live installed session, and a
// persistent relay fallback still reports the relay.
func TestSetInUseKeepsInstalledPeer(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	s := cp.handle(t, cp.client(t, TransportAuto))
	if res, err := execOnce(t, s); err != nil || res.Transport != p2pTransport {
		t.Fatalf("peer operation: result %+v, error %v", res, err)
	}
	s.dp.setInUse(relayTransport)
	if got := s.Transport(); got != p2pTransport {
		t.Fatalf("transport %v after a transient relay record, want peer-to-peer", got)
	}
}

// TestTransportReportsPersistentRelayFallback is the control: a persistent
// relay fallback keeps reporting the relay.
func TestTransportReportsPersistentRelayFallback(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	cp.iceGate = make(chan struct{})
	cp.gateErr = failedPrecondition()
	s := cp.handle(t, cp.client(t, TransportAuto))
	for i := range 2 {
		if res, err := execOnce(t, s); err != nil || res.Transport != relayTransport {
			t.Fatalf("operation %d: result %+v, error %v, want relay", i, res, err)
		}
	}
	if !s.usesRelay() || s.Transport() != relayTransport {
		t.Fatalf("transport %v, want relay", s.Transport())
	}
}
