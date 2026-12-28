// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
)

// limitedForwardNetwork is forwardNetwork with explicit limits.
func limitedForwardNetwork(t *testing.T, limits flowLimits, servers func() []string) (*Network, *guest) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	link, _ := netpolicy.LinkFor(1)
	mac, _ := RandomMAC()
	n, err := New(Options{SandboxID: "test", Link: link, GuestMAC: mac, Filter: allowAllFilter(t, logger),
		Logger: logger, resolver: &blockingResolver{}, nameservers: servers, limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Close)
	agentSide, guestSide := net.Pipe()
	go n.Serve(context.Background(), agentSide, FramingLengthPrefixed)
	return n, newGuest(t, link, mac, guestSide)
}

// heldNameservers is a nameserver source that holds every exchange that
// reaches it until release is called, which makes the exchange answer
// SERVFAIL. It counts the exchanges that started.
func heldNameservers(t *testing.T) (servers func() []string, started *atomic.Int64, release func()) {
	t.Helper()
	gate := make(chan struct{})
	var released atomic.Bool
	release = func() {
		if released.CompareAndSwap(false, true) {
			close(gate)
		}
	}
	// Cleanups run last in first out: this one runs before the network
	// closes, which would otherwise wait for the held exchanges.
	t.Cleanup(release)
	started = &atomic.Int64{}
	return func() []string {
		started.Add(1)
		<-gate
		return nil
	}, started, release
}

func readUDPReply(t *testing.T, c net.Conn) dnsmessage.Message {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 65535)
	size, err := c.Read(buf)
	if err != nil {
		t.Fatalf("UDP DNS answer: %v", err)
	}
	var reply dnsmessage.Message
	if err := reply.Unpack(buf[:size]); err != nil {
		t.Fatalf("unpack UDP DNS answer: %v", err)
	}
	return reply
}

func expectClosed(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read on a rejected connection = %v, want the connection closed", err)
	}
}

func TestGatewayDNSDefaultLimits(t *testing.T) {
	t.Parallel()
	f := newDNSForwarder(context.Background(), nil, slog.New(slog.NewTextHandler(io.Discard, nil)), flowLimits{})
	for transport, limit := range map[Transport]int{TransportUDP: 64, TransportTCP: 32} {
		for range limit {
			if _, ok := f.limits.acquire(transport); !ok {
				t.Fatalf("%s: rejected below %d", transport, limit)
			}
		}
		if _, ok := f.limits.acquire(transport); ok {
			t.Errorf("%s: admitted more than %d", transport, limit)
		}
	}
}

// UDP queries beyond the limit are dropped without upstream work, forwarded
// and typed queries share the limit, and finished queries return their slots.
func TestGatewayDNSBoundsForwardedUDPQueries(t *testing.T) {
	t.Parallel()
	servers, started, release := heldNameservers(t)
	n, g := limitedForwardNetwork(t, flowLimits{maxDNSQueries: 2}, servers)
	c := g.dialUDP(t, n.opts.Link.Gateway.String()+":53")
	send := func(query []byte) {
		t.Helper()
		if _, err := c.Write(query); err != nil {
			t.Fatal(err)
		}
	}
	// Datagrams that wait for the guest's ARP resolution can be overtaken by
	// later ones, so resolve the gateway first to keep the queries in order.
	send(packQuery(t, 0xff, "fast.test.", dnsmessage.TypeA, 0))
	if reply := readUDPReply(t, c); reply.ID != 0xff {
		t.Fatalf("first typed lookup = %+v", reply)
	}
	for id := range uint16(5) {
		send(packQuery(t, id+1, "example.test.", dnsmessage.TypeSOA, 0))
	}
	// A typed lookup at the limit is dropped like the forwarded queries: the
	// DNS service answers it through the same limit.
	send(packQuery(t, 0x100, "fast.test.", dnsmessage.TypeA, 0))
	expectNoReply(t, c, 500*time.Millisecond)
	waitFor(t, "two admitted exchanges", func() bool { return started.Load() == 2 })
	if got := n.dnsFwd.limits.inUse(TransportUDP); got != 2 {
		t.Fatalf("UDP queries in use = %d, want 2", got)
	}

	release()
	answered := map[uint16]bool{}
	for range 2 {
		reply := readUDPReply(t, c)
		if reply.RCode != dnsmessage.RCodeServerFailure {
			t.Fatalf("admitted query answer = %+v", reply)
		}
		answered[reply.ID] = true
	}
	if !answered[1] || !answered[2] {
		t.Fatalf("answered ids = %v, want the first two queries", answered)
	}
	waitFor(t, "the slots to return", func() bool { return n.dnsFwd.limits.inUse(TransportUDP) == 0 })
	send(packQuery(t, 6, "example.test.", dnsmessage.TypeSOA, 0))
	if reply := readUDPReply(t, c); reply.ID != 6 {
		t.Fatalf("answer after release = %+v, want id 6", reply)
	}
	send(packQuery(t, 0x101, "fast.test.", dnsmessage.TypeA, 0))
	if reply := readUDPReply(t, c); reply.ID != 0x101 || len(reply.Answers) != 1 {
		t.Fatalf("typed lookup after release = %+v", reply)
	}
	if got := started.Load(); got != 3 {
		t.Errorf("exchanges = %d, want 3", got)
	}
}

// A query to a silent nameserver returns its slot when its attempt expires.
func TestGatewayDNSExpiredQueryReturnsItsSlot(t *testing.T) {
	t.Parallel()
	host := startFakeHostDNS(t)
	n, g := limitedForwardNetwork(t, flowLimits{maxDNSQueries: 1}, func() []string { return []string{host.addr} })
	gateway := n.opts.Link.Gateway.String()
	c := g.dialUDP(t, gateway+":53")
	if _, err := c.Write(packQuery(t, 1, "silent.test.", dnsmessage.TypeSOA, 0)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the host nameserver to receive the query", func() bool { return host.udp.Load() == 1 })
	if reply := readUDPReply(t, c); reply.ID != 1 || reply.RCode != dnsmessage.RCodeServerFailure {
		t.Fatalf("expired query answer = %+v", reply)
	}
	waitFor(t, "the slot to return", func() bool { return n.dnsFwd.limits.inUse(TransportUDP) == 0 })
	if reply := queryUDP(t, g, gateway, packQuery(t, 2, "example.test.", dnsmessage.TypeSOA, 0)); len(reply.Answers) != 1 {
		t.Fatalf("query after expiry = %+v", reply)
	}
}

// A TCP connection beyond the limit is closed, the admitted ones and UDP keep
// working, and a closed connection returns its slot.
func TestGatewayDNSBoundsTCPConnections(t *testing.T) {
	t.Parallel()
	host := startFakeHostDNS(t)
	n, g := limitedForwardNetwork(t, flowLimits{maxDNSConns: 2}, func() []string { return []string{host.addr} })
	gateway := n.opts.Link.Gateway.String()
	lookup := func(c net.Conn, id uint16) {
		t.Helper()
		writeTCPQuery(t, c, packQuery(t, id, "example.test.", dnsmessage.TypeSOA, 0))
		if reply := readTCPReply(t, c); reply.ID != id || len(reply.Answers) != 1 {
			t.Fatalf("TCP answer = %+v", reply)
		}
	}
	first := dialGatewayTCP(t, g, gateway)
	second := dialGatewayTCP(t, g, gateway)
	lookup(first, 1)
	lookup(second, 2)

	expectClosed(t, dialGatewayTCP(t, g, gateway))
	if got := n.dnsFwd.limits.inUse(TransportTCP); got != 2 {
		t.Fatalf("TCP connections in use = %d, want 2", got)
	}
	lookup(first, 3)
	if reply := queryUDP(t, g, gateway, packQuery(t, 4, "example.test.", dnsmessage.TypeSOA, 0)); len(reply.Answers) != 1 {
		t.Fatalf("UDP answer with the TCP limit reached = %+v", reply)
	}

	first.Close()
	waitFor(t, "the closed connection to return its slot", func() bool { return n.dnsFwd.limits.inUse(TransportTCP) == 1 })
	lookup(dialGatewayTCP(t, g, gateway), 5)
}

// An idle connection returns its slot when the DNS service's read deadline
// passes.
func TestGatewayDNSIdleConnectionReturnsItsSlot(t *testing.T) {
	t.Parallel()
	n, g := limitedForwardNetwork(t, flowLimits{maxDNSConns: 1}, func() []string { return nil })
	c := dialGatewayTCP(t, g, n.opts.Link.Gateway.String())
	waitFor(t, "the connection to take its slot", func() bool { return n.dnsFwd.limits.inUse(TransportTCP) == 1 })
	expectClosed(t, c)
	waitFor(t, "the slot to return", func() bool { return n.dnsFwd.limits.inUse(TransportTCP) == 0 })
}

// Closing the network with both limits reached cancels the exchanges and
// returns every slot.
func TestGatewayDNSCloseReturnsSlots(t *testing.T) {
	t.Parallel()
	host := startFakeHostDNS(t)
	n, g := limitedForwardNetwork(t, flowLimits{maxDNSQueries: 1, maxDNSConns: 1},
		func() []string { return []string{host.addr} })
	gateway := n.opts.Link.Gateway.String()
	udp := g.dialUDP(t, gateway+":53")
	if _, err := udp.Write(packQuery(t, 1, "silent.test.", dnsmessage.TypeSOA, 0)); err != nil {
		t.Fatal(err)
	}
	writeTCPQuery(t, dialGatewayTCP(t, g, gateway), packQuery(t, 2, "silent.test.", dnsmessage.TypeSOA, 0))
	waitFor(t, "both queries to reach the host nameserver", func() bool { return host.udp.Load() == 2 })

	closed := make(chan struct{})
	go func() {
		n.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(4 * time.Second):
		t.Fatal("Close did not return with the DNS limits reached")
	}
	for _, transport := range []Transport{TransportUDP, TransportTCP} {
		if got := n.dnsFwd.limits.inUse(transport); got != 0 {
			t.Errorf("%s slots in use after Close = %d", transport, got)
		}
	}
}

// A guest that does not read its replies cannot keep the connection slot.
func TestGatewayDNSStalledReplyReturnsItsSlot(t *testing.T) {
	t.Parallel()
	f := newDNSForwarder(context.Background(), nil, slog.New(slog.NewTextHandler(io.Discard, nil)),
		flowLimits{maxDNSConns: 1, dnsWrite: 50 * time.Millisecond})
	release, ok := f.limits.acquire(TransportTCP)
	if !ok {
		t.Fatal("no slot")
	}
	agentSide, guestSide := net.Pipe()
	defer guestSide.Close()
	c := &forwardConn{Conn: agentSide, forwarder: f, release: release}
	if _, err := c.Write([]byte("reply")); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("write to a guest that does not read = %v, want a deadline error", err)
	}
	if got := f.limits.inUse(TransportTCP); got != 0 {
		t.Errorf("slots in use after the failed write = %d", got)
	}
	// The DNS service closes the connection too; the slot returns once.
	_ = c.Close()
	if got := f.limits.inUse(TransportTCP); got != 0 {
		t.Errorf("slots in use after a second close = %d", got)
	}
}
