// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
)

// stubPolicy is an in-memory Policy: tests deny addresses and signal the
// change themselves.
type stubPolicy struct {
	mu      sync.Mutex
	denied  map[netip.Addr]bool
	changed chan struct{}
}

func newStubPolicy() *stubPolicy {
	return &stubPolicy{denied: map[netip.Addr]bool{}, changed: make(chan struct{})}
}

func (p *stubPolicy) Allows(addr netip.Addr) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.denied[addr]
}

func (p *stubPolicy) AllowsDial(addr netip.Addr) bool { return p.Allows(addr) }

func (p *stubPolicy) Changed() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.changed
}

// deny blocks addrs and signals the change, like a refresh of the filter.
func (p *stubPolicy) deny(addrs ...netip.Addr) {
	p.mu.Lock()
	for _, a := range addrs {
		p.denied[a] = true
	}
	close(p.changed)
	p.changed = make(chan struct{})
	p.mu.Unlock()
}

func newStubPolicyNetwork(t *testing.T, policy Policy, logger *slog.Logger,
	dial func(ctx context.Context, network, address string) (net.Conn, error)) *Network {
	t.Helper()
	link, _ := netpolicy.LinkFor(1)
	mac, _ := RandomMAC()
	n, err := New(Options{SandboxID: "test", Link: link, GuestMAC: mac, Filter: policy, Logger: logger, dial: dial})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Close)
	return n
}

// startInertFlow tracks a flow to dst, holds a TCP slot for it and starts a
// relay that ends when the inert connection closes. The relay releases the
// slot, as the production relay does.
func startInertFlow(t *testing.T, n *Network, dst netip.Addr) (*flow, *closeRecorder, <-chan struct{}) {
	t.Helper()
	release, ok := n.limiter.acquire(TransportTCP)
	if !ok {
		t.Fatal("no TCP slot")
	}
	n.mu.Lock()
	f := n.trackFlowLocked(TransportTCP, dst, 443, nil)
	n.mu.Unlock()
	if f == nil {
		t.Fatalf("the policy blocked %s before the test changed it", dst)
	}
	conn := &closeRecorder{closed: make(chan struct{})}
	ended := make(chan struct{})
	if !n.startProxy(f, nil, func() {
		defer release()
		defer close(ended)
		<-conn.closed
	}, conn) {
		t.Fatal("startProxy refused an allowed flow")
	}
	return f, conn, ended
}

// abortRecorder is a closeRecorder that also records a reset, like the guest
// side of a TCP flow.
type abortRecorder struct {
	closeRecorder
	aborted atomic.Bool
}

func (c *abortRecorder) Abort() { c.aborted.Store(true) }

func isClosed(c *closeRecorder) bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

func awaitClosed(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// A policy change closes only the tracked flow whose destination is now
// blocked, releases its slot and logs the destination without anything else.
func TestPolicyRefreshClosesOnlyDeniedFlow(t *testing.T) {
	t.Parallel()
	policy := newStubPolicy()
	logger, records := newCaptureLogger()
	n := newStubPolicyNetwork(t, policy, logger, nil)
	denied := netip.MustParseAddr("203.0.113.10")
	allowed := netip.MustParseAddr("203.0.113.20")
	_, deniedConn, deniedEnded := startInertFlow(t, n, denied)
	_, allowedConn, allowedEnded := startInertFlow(t, n, allowed)
	if got := n.limiter.inUse(TransportTCP); got != 2 {
		t.Fatalf("TCP slots in use = %d, want 2", got)
	}

	policy.deny(denied)
	awaitClosed(t, "the denied connection to close", deniedConn.closed)
	awaitClosed(t, "the denied relay to end", deniedEnded)
	waitFor(t, "the denied slot release", func() bool { return n.limiter.inUse(TransportTCP) == 1 })
	if isClosed(allowedConn) {
		t.Fatal("the policy change closed a flow whose destination is still allowed")
	}
	select {
	case <-allowedEnded:
		t.Fatal("the relay of the allowed flow ended")
	default:
	}

	// The network logs after it closed the connections.
	closeRecords := func() []capturedRecord {
		var out []capturedRecord
		for _, r := range records() {
			if r.message == "closed a relay flow after the network policy changed" {
				out = append(out, r)
			}
		}
		return out
	}
	waitFor(t, "the close record", func() bool { return len(closeRecords()) > 0 })
	closedRecords := closeRecords()
	if len(closedRecords) != 1 {
		t.Fatalf("got %d close records, want 1: %v", len(closedRecords), closedRecords)
	}
	attrs := closedRecords[0].attrs
	if len(attrs) != 4 || attrs["sandbox_id"] != "test" || attrs["transport"] != "tcp" || attrs["destination"] != "203.0.113.10" || attrs["port"] != uint64(443) {
		t.Fatalf("close record attributes = %v, want the sandbox, transport, destination and port only", attrs)
	}

	// Close still closes the allowed flow once and releases its slot.
	n.Close()
	awaitClosed(t, "the allowed connection to close at shutdown", allowedConn.closed)
	if got := n.limiter.inUse(TransportTCP); got != 0 {
		t.Fatalf("TCP slots in use after Close = %d, want 0", got)
	}
}

// A policy change that blocks nothing in use leaves every flow open.
func TestPolicyRefreshKeepsAllowedFlows(t *testing.T) {
	t.Parallel()
	policy := newStubPolicy()
	n := newStubPolicyNetwork(t, policy, nil, nil)
	_, conn, _ := startInertFlow(t, n, netip.MustParseAddr("203.0.113.20"))
	policy.deny(netip.MustParseAddr("203.0.113.99"))
	// A second change proves that the first one was processed.
	policy.deny(netip.MustParseAddr("203.0.113.98"))
	time.Sleep(100 * time.Millisecond)
	if isClosed(conn) {
		t.Fatal("a policy change closed a flow whose destination is still allowed")
	}
}

// A flow that starts after the policy blocked its destination is refused and
// closed, even when its allow check came before the change.
func TestPolicyRefreshRefusesFlowThatPredatesChange(t *testing.T) {
	t.Parallel()
	policy := newStubPolicy()
	n := newStubPolicyNetwork(t, policy, nil, nil)
	dst := netip.MustParseAddr("203.0.113.10")
	n.mu.Lock()
	f := n.trackFlowLocked(TransportTCP, dst, 80, nil)
	n.mu.Unlock()
	if f == nil {
		t.Fatal("the policy blocked the flow before the change")
	}
	policy.deny(dst)
	waitFor(t, "the flow to be revoked", func() bool { return n.flowRevoked(f) })

	conn := &abortRecorder{closeRecorder: closeRecorder{closed: make(chan struct{})}}
	ran := false
	if n.startProxy(f, nil, func() { ran = true }, conn) {
		t.Fatal("startProxy started a revoked flow")
	}
	if !isClosed(&conn.closeRecorder) || ran {
		t.Fatalf("a revoked flow left its connection open or ran its relay: closed=%v ran=%v", isClosed(&conn.closeRecorder), ran)
	}
	if !conn.aborted.Load() {
		t.Fatal("a revoked flow closed its guest connection without a reset")
	}
	n.mu.Lock()
	tracked := len(n.flows)
	n.mu.Unlock()
	if tracked != 0 {
		t.Fatalf("%d flows remain tracked after the refusal", tracked)
	}

	// An admission after the change sees the new policy under the lock.
	n.mu.Lock()
	again := n.trackFlowLocked(TransportTCP, dst, 80, nil)
	n.mu.Unlock()
	if again != nil {
		t.Fatal("a blocked destination was admitted")
	}
}

// A policy change cancels a host dial that is still running and returns its
// slot, so the guest gets a reset.
func TestPolicyRefreshCancelsPendingDial(t *testing.T) {
	t.Parallel()
	policy := newStubPolicy()
	dialing := make(chan struct{})
	n := newStubPolicyNetwork(t, policy, nil, func(ctx context.Context, _, _ string) (net.Conn, error) {
		close(dialing)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	dst := netip.MustParseAddr("203.0.113.10")
	result := make(chan *pendingTCP, 1)
	go func() { result <- n.dialTCP(dst, 80) }()
	awaitClosed(t, "the dial to start", dialing)
	if got := n.limiter.inUse(TransportTCP); got != 1 {
		t.Fatalf("TCP slots during the dial = %d, want 1", got)
	}
	policy.deny(dst)
	select {
	case p := <-result:
		if p != nil {
			t.Fatal("dialTCP returned a connection for a blocked destination")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the policy change did not cancel the pending dial")
	}
	if got := n.limiter.inUse(TransportTCP); got != 0 {
		t.Fatalf("TCP slots after the cancelled dial = %d, want 0", got)
	}
	n.mu.Lock()
	tracked := len(n.flows)
	n.mu.Unlock()
	if tracked != 0 {
		t.Fatalf("%d flows remain tracked after the cancelled dial", tracked)
	}
}

// A policy change closes the host connection that waits for the guest
// handshake. The slot stays held until the forwarder drops the connection,
// and a second release does nothing.
func TestPolicyRefreshClosesConnectionAwaitingHandshake(t *testing.T) {
	t.Parallel()
	policy := newStubPolicy()
	client, server := net.Pipe()
	defer client.Close()
	n := newStubPolicyNetwork(t, policy, nil, func(context.Context, string, string) (net.Conn, error) {
		return server, nil
	})
	dst := netip.MustParseAddr("203.0.113.10")
	pending := n.dialTCP(dst, 80)
	if pending == nil {
		t.Fatal("dialTCP refused an allowed destination")
	}
	policy.deny(dst)
	waitFor(t, "the pending flow to be revoked", func() bool { return n.flowRevoked(pending.flow) })
	// net.Pipe fails the peer's read once the host connection closed.
	_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := client.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("read of the closed host connection = %v, want EOF", err)
	}
	n.dropPending(pending)
	pending.release()
	if got := n.limiter.inUse(TransportTCP); got != 0 {
		t.Fatalf("TCP slots after the drop = %d, want 0", got)
	}
}

// A refresh of the real filter that blocks a destination closes the open TCP
// connection and the UDP flow to it, ends the guest side of the TCP
// connection and returns both slots. Flows to a destination that stays
// allowed keep relaying, and a new flow to the blocked destination is refused.
func TestPolicyRefreshClosesBlockedRelayFlowsEndToEnd(t *testing.T) {
	t.Parallel()
	srv, accepted := silentTCPServer(t)
	sink := udpEchoSink(t)
	rd := &routeDial{tcpAddr: srv.Addr().String(), udpAddr: sink.LocalAddr().String()}
	logger, records := newCaptureLogger()

	routes := []netpolicy.Route{{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Interface: "en0"}}
	var routesMu sync.Mutex
	var inventoryErr error
	var links []netip.Prefix
	filter := netpolicy.NewFilter(logger)
	filter.SetRoutesForTest(func() ([]netpolicy.Route, []netip.Prefix, error) {
		routesMu.Lock()
		defer routesMu.Unlock()
		return append([]netpolicy.Route(nil), routes...), links, inventoryErr
	})
	if err := filter.Refresh(); err != nil {
		t.Fatal(err)
	}
	link, _ := netpolicy.LinkFor(1)
	mac, _ := RandomMAC()
	n, err := New(Options{SandboxID: "test", Link: link, GuestMAC: mac, Filter: filter, Logger: logger, dial: rd.dial})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Close)
	agentSide, guestSide := net.Pipe()
	go n.Serve(context.Background(), agentSide, FramingLengthPrefixed)
	g := newGuest(t, link, mac, guestSide)
	warmUp(t, g)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()

	// relayed opens a TCP connection and moves one byte across the relay, so
	// that the relay is active, and returns both ends.
	relayed := func(addr string) (guestConn, hostConn net.Conn) {
		t.Helper()
		c, err := g.dial(ctx, addr)
		if err != nil {
			t.Fatalf("dial %s: %v", addr, err)
		}
		t.Cleanup(func() { c.Close() })
		var h net.Conn
		select {
		case h = <-accepted:
		case <-ctx.Done():
			t.Fatalf("host did not accept the connection to %s", addr)
		}
		t.Cleanup(func() { h.Close() })
		_ = c.SetWriteDeadline(deadline)
		_ = h.SetReadDeadline(deadline)
		if _, err := c.Write([]byte("x")); err != nil {
			t.Fatalf("write to %s: %v", addr, err)
		}
		var b [1]byte
		if _, err := io.ReadFull(h, b[:]); err != nil || b[0] != 'x' {
			t.Fatalf("relay to %s carried %q, %v", addr, b[:], err)
		}
		_ = h.SetReadDeadline(time.Time{})
		return c, h
	}
	const blockedHost, keptHost = "203.0.113.10", "198.18.0.9"
	blockedTCP, blockedHostTCP := relayed(blockedHost + ":80")
	keptTCP, keptHostTCP := relayed(keptHost + ":80")
	blockedUDP := g.dialUDP(t, blockedHost+":9000")
	keptUDP := g.dialUDP(t, keptHost+":9000")
	if !echoed(t, blockedUDP, 2*time.Second) || !echoed(t, keptUDP, 2*time.Second) {
		t.Fatal("a UDP flow was not relayed before the refresh")
	}
	if tcpUse, udpUse := n.limiter.inUse(TransportTCP), n.limiter.inUse(TransportUDP); tcpUse != 2 || udpUse != 2 {
		t.Fatalf("slots before the refresh: tcp=%d udp=%d, want 2 and 2", tcpUse, udpUse)
	}

	// An interface gained a global address since the last refresh. Both
	// transports must check the live address list before a host dial.
	routesMu.Lock()
	links = []netip.Prefix{netip.MustParsePrefix("192.0.2.8/24")}
	routesMu.Unlock()
	tcpBefore, udpBefore := rd.tcp.Load(), rd.udp.Load()
	live, liveErr := g.dial(ctx, "192.0.2.8:80")
	requireTCPReset(t, "new host address", live, liveErr)
	if echoed(t, g.dialUDP(t, "192.0.2.9:9000"), 500*time.Millisecond) {
		t.Fatal("UDP reached the new host network")
	}
	if rd.tcp.Load() != tcpBefore || rd.udp.Load() != udpBefore {
		t.Fatal("a new host or on-link address reached the host dialer")
	}

	// A new host route blocks 203.0.113.0/24.
	routesMu.Lock()
	routes = append(routes, netpolicy.Route{Prefix: netip.MustParsePrefix("203.0.113.0/24"), Interface: "utun4"})
	routesMu.Unlock()
	if err := filter.Refresh(); err != nil {
		t.Fatal(err)
	}

	// The host connection of the blocked flow ends, and so does the guest's.
	_ = blockedHostTCP.SetReadDeadline(deadline)
	if k, err := blockedHostTCP.Read(make([]byte, 1)); err == nil {
		t.Fatalf("host connection of the blocked flow stayed open and carried %d bytes", k)
	}
	_ = blockedTCP.SetReadDeadline(deadline)
	if k, err := blockedTCP.Read(make([]byte, 1)); err == nil {
		t.Fatalf("guest connection of the blocked flow stayed open and carried %d bytes", k)
	} else if want := (&tcpip.ErrConnectionReset{}).String(); !strings.Contains(err.Error(), want) {
		// gonet keeps only the text of the gVisor error in the cause.
		t.Fatalf("guest read after the refresh = %v, want a TCP reset (%q)", err, want)
	}
	waitFor(t, "the blocked flows to release their slots", func() bool {
		return n.limiter.inUse(TransportTCP) == 1 && n.limiter.inUse(TransportUDP) == 1
	})

	// The flows to the destination that stays allowed keep relaying.
	_ = keptTCP.SetWriteDeadline(deadline)
	_ = keptHostTCP.SetReadDeadline(deadline)
	if _, err := keptTCP.Write([]byte("y")); err != nil {
		t.Fatalf("write to the allowed connection: %v", err)
	}
	var b [1]byte
	if _, err := io.ReadFull(keptHostTCP, b[:]); err != nil || b[0] != 'y' {
		t.Fatalf("allowed connection carried %q, %v after the refresh", b[:], err)
	}
	if !echoed(t, keptUDP, 2*time.Second) {
		t.Fatal("the allowed UDP flow stopped relaying")
	}
	if echoed(t, blockedUDP, 500*time.Millisecond) {
		t.Fatal("the blocked UDP flow still relays")
	}

	// A new connection to the blocked destination is reset without a dial.
	dials := rd.tcp.Load()
	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	c, err := g.dial(dialCtx, blockedHost+":80")
	dialCancel()
	requireTCPReset(t, "new connection after the refresh", c, err)
	if got := rd.tcp.Load(); got != dials {
		t.Fatalf("host dials after the refresh = %d, want %d", got, dials)
	}

	closedFlows := map[string]bool{}
	waitFor(t, "the close records of both flows", func() bool {
		closedFlows = map[string]bool{}
		for _, r := range records() {
			if r.message == "closed a relay flow after the network policy changed" {
				closedFlows[r.attrs["transport"].(string)+" "+r.attrs["destination"].(string)] = true
			}
		}
		return len(closedFlows) >= 2
	})
	if len(closedFlows) != 2 || !closedFlows["tcp "+blockedHost] || !closedFlows["udp "+blockedHost] {
		t.Fatalf("closed flow records = %v, want the TCP and UDP flows of %s", closedFlows, blockedHost)
	}

	// Losing the route inventory revokes the remaining flows. Once a
	// complete inventory returns, a new public connection can succeed.
	routesMu.Lock()
	inventoryErr = errors.New("unavailable routes")
	routesMu.Unlock()
	if err := filter.Refresh(); err == nil {
		t.Fatal("missing inventory error")
	}
	waitFor(t, "all flows to close on inventory failure", func() bool {
		return n.limiter.inUse(TransportTCP) == 0 && n.limiter.inUse(TransportUDP) == 0
	})
	if echoed(t, keptUDP, 500*time.Millisecond) {
		t.Fatal("UDP flow survived a failed refresh")
	}
	c, err = g.dial(ctx, keptHost+":80")
	requireTCPReset(t, "new connection without a route inventory", c, err)
	routesMu.Lock()
	inventoryErr = nil
	routesMu.Unlock()
	if err := filter.Refresh(); err != nil {
		t.Fatal(err)
	}
	relayed(keptHost + ":80")
}
