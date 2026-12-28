// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"context"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
)

// gatedResolver answers every name at once except the names that start with
// "block", which wait until release is called or the lookup context ends. It
// counts the blocked lookups that started.
type gatedResolver struct {
	started atomic.Int64
	gate    chan struct{}
}

func newGatedResolver(t *testing.T) *gatedResolver {
	t.Helper()
	r := &gatedResolver{gate: make(chan struct{})}
	t.Cleanup(r.release)
	return r
}

func (r *gatedResolver) release() {
	select {
	case <-r.gate:
	default:
		close(r.gate)
	}
}

func (r *gatedResolver) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	if len(host) >= 5 && host[:5] == "block" {
		r.started.Add(1)
		select {
		case <-r.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return []net.IPAddr{{IP: net.IPv4(203, 0, 113, 7)}}, nil
}

func (*gatedResolver) LookupCNAME(context.Context, string) (string, error) { return "", nil }
func (*gatedResolver) LookupMX(context.Context, string) ([]*net.MX, error) { return nil, nil }
func (*gatedResolver) LookupNS(context.Context, string) ([]*net.NS, error) { return nil, nil }
func (*gatedResolver) LookupSRV(context.Context, string, string, string) (string, []*net.SRV, error) {
	return "", nil, nil
}
func (*gatedResolver) LookupTXT(context.Context, string) ([]string, error) { return nil, nil }

// hostWithoutNameservers starts a sandbox network on a host that has no
// nameserver source, as macOS: the DNS service answers every query through
// resolver.
func hostWithoutNameservers(t *testing.T, limits flowLimits, resolver upstreamResolver) (*Network, *guest) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	link, _ := netpolicy.LinkFor(1)
	mac, _ := RandomMAC()
	n, err := New(Options{SandboxID: "test", Link: link, GuestMAC: mac, Filter: allowAllFilter(t, logger),
		Logger: logger, resolver: resolver, limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Close)
	agentSide, guestSide := net.Pipe()
	go n.Serve(context.Background(), agentSide, FramingLengthPrefixed)
	return n, newGuest(t, link, mac, guestSide)
}

func sendQuery(t *testing.T, c net.Conn, id uint16, name string) {
	t.Helper()
	if _, err := c.Write(packQuery(t, id, name, dnsmessage.TypeA, 0)); err != nil {
		t.Fatal(err)
	}
}

// expectNoReply checks that no datagram arrives within wait.
func expectNoReply(t *testing.T, c net.Conn, wait time.Duration) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(wait))
	if n, err := c.Read(make([]byte, 65535)); err == nil {
		t.Fatalf("got a %d byte DNS reply, want none", n)
	}
}

// The DNS service answers queries through the host resolver. Queries beyond
// the limit are dropped before the resolver sees them, a response returns the
// slot of its query, and the flow limits are not involved.
func TestGatewayDNSBoundsUDPQueriesInFlight(t *testing.T) {
	t.Parallel()
	resolver := newGatedResolver(t)
	n, g := hostWithoutNameservers(t, flowLimits{maxDNSQueries: 2}, resolver)
	c := g.dialUDP(t, n.opts.Link.Gateway.String()+":53")

	// Resolve the gateway address first, so that the datagrams below keep
	// their order.
	sendQuery(t, c, 0xff, "fast.test.")
	if reply := readUDPReply(t, c); reply.ID != 0xff {
		t.Fatalf("first answer = %+v", reply)
	}
	for id := uint16(1); id <= 3; id++ {
		sendQuery(t, c, id, "block.test.")
	}
	waitFor(t, "two lookups to start", func() bool { return resolver.started.Load() == 2 })
	expectNoReply(t, c, 500*time.Millisecond)
	if got := resolver.started.Load(); got != 2 {
		t.Fatalf("lookups = %d, want the third query dropped before the resolver", got)
	}
	if got := n.dnsFwd.limits.inUse(TransportUDP); got != 2 {
		t.Fatalf("UDP queries in use = %d, want 2", got)
	}
	if got := n.limiter.inUse(TransportUDP); got != 0 {
		t.Fatalf("UDP flows in use = %d, want the DNS limit apart from the flows", got)
	}

	resolver.release()
	answered := map[uint16]bool{}
	for range 2 {
		answered[readUDPReply(t, c).ID] = true
	}
	if !answered[1] || !answered[2] {
		t.Fatalf("answered ids = %v, want the first two queries", answered)
	}
	waitFor(t, "the slots to return", func() bool { return n.dnsFwd.limits.inUse(TransportUDP) == 0 })
	sendQuery(t, c, 4, "block.test.")
	if reply := readUDPReply(t, c); reply.ID != 4 {
		t.Fatalf("answer after release = %+v, want id 4", reply)
	}
}

// A query without a response returns its slot after the query timeout.
func TestGatewayDNSUDPSlotExpires(t *testing.T) {
	t.Parallel()
	resolver := newGatedResolver(t)
	n, g := hostWithoutNameservers(t, flowLimits{maxDNSQueries: 1, dnsQueryTimeout: 200 * time.Millisecond, dnsLookupTimeout: time.Hour}, resolver)
	c := g.dialUDP(t, n.opts.Link.Gateway.String()+":53")
	sendQuery(t, c, 0xff, "fast.test.")
	readUDPReply(t, c)
	sendQuery(t, c, 1, "block.test.")
	waitFor(t, "the first lookup to start", func() bool { return resolver.started.Load() == 1 })
	time.Sleep(400 * time.Millisecond)
	sendQuery(t, c, 2, "block.test.")
	waitFor(t, "the second lookup to start after the first slot expired", func() bool { return resolver.started.Load() == 2 })
}

// A lookup that the host resolver never ends gets a response when the lookup
// timeout passes.
func TestGatewayDNSLookupTimeout(t *testing.T) {
	t.Parallel()
	resolver := newGatedResolver(t)
	n, g := hostWithoutNameservers(t, flowLimits{dnsLookupTimeout: 200 * time.Millisecond}, resolver)
	c := g.dialUDP(t, n.opts.Link.Gateway.String()+":53")
	sendQuery(t, c, 0xff, "fast.test.")
	readUDPReply(t, c)
	sendQuery(t, c, 1, "block.test.")
	start := time.Now()
	if reply := readUDPReply(t, c); reply.ID != 1 {
		t.Fatalf("answer = %+v, want id 1", reply)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("answer after %v, want it after the 200ms lookup timeout", elapsed)
	}
}

// Without a nameserver source, the TCP limit still holds: a connection beyond
// it is closed and a closed connection returns its slot.
func TestGatewayDNSBoundsTCPConnectionsWithoutNameservers(t *testing.T) {
	t.Parallel()
	n, g := hostWithoutNameservers(t, flowLimits{maxDNSConns: 2}, newGatedResolver(t))
	gateway := n.opts.Link.Gateway.String()
	lookup := func(c net.Conn, id uint16) {
		t.Helper()
		writeTCPQuery(t, c, packQuery(t, id, "fast.test.", dnsmessage.TypeA, 0))
		if reply := readTCPReply(t, c); reply.ID != id || len(reply.Answers) != 1 {
			t.Fatalf("TCP answer = %+v", reply)
		}
	}
	first := dialGatewayTCP(t, g, gateway)
	second := dialGatewayTCP(t, g, gateway)
	lookup(first, 1)
	lookup(second, 2)
	expectClosed(t, dialGatewayTCP(t, g, gateway))
	if got := n.limiter.inUse(TransportTCP); got != 0 {
		t.Fatalf("TCP flows in use = %d, want the DNS limit apart from the flows", got)
	}
	first.Close()
	waitFor(t, "the closed connection to return its slot", func() bool { return n.dnsFwd.limits.inUse(TransportTCP) == 1 })
	lookup(dialGatewayTCP(t, g, gateway), 3)
}

// A TCP connection ends at its deadline although it keeps sending queries.
func TestGatewayDNSTCPDeadline(t *testing.T) {
	t.Parallel()
	const deadline = 300 * time.Millisecond
	n, g := hostWithoutNameservers(t, flowLimits{dnsConnDeadline: deadline}, newGatedResolver(t))
	c := dialGatewayTCP(t, g, n.opts.Link.Gateway.String())
	start := time.Now()
	for id := uint16(1); ; id++ {
		if time.Since(start) > deadline+3*time.Second {
			t.Fatal("the connection stayed open after its deadline")
		}
		query := packQuery(t, id, "fast.test.", dnsmessage.TypeA, 0)
		if _, err := c.Write(append([]byte{byte(len(query) >> 8), byte(len(query))}, query...)); err != nil {
			break
		}
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
		var size [2]byte
		if _, err := io.ReadFull(c, size[:]); err != nil {
			break
		}
		if _, err := io.ReadFull(c, make([]byte, int(size[0])<<8|int(size[1]))); err != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if elapsed := time.Since(start); elapsed < deadline-50*time.Millisecond {
		t.Fatalf("connection ended after %v, before its %v deadline", elapsed, deadline)
	}
	waitFor(t, "the slot to return", func() bool { return n.dnsFwd.limits.inUse(TransportTCP) == 0 })
}

// The slots of the queries that the DNS service answers follow the response,
// the query timeout and close; a datagram shorter than a header needs none.
func TestDNSForwarderPendingSlots(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	f := newDNSForwarder(context.Background(), nil, slog.New(slog.NewTextHandler(io.Discard, nil)),
		flowLimits{maxDNSQueries: 3, dnsQueryTimeout: 10 * time.Second})
	f.now = func() time.Time { return now }
	addr := &net.UDPAddr{IP: net.IPv4(172, 30, 0, 6), Port: 4000}
	other := &net.UDPAddr{IP: net.IPv4(172, 30, 0, 6), Port: 4001}
	query := func(id byte) []byte { return append([]byte{0, id}, make([]byte, dnsHeaderSize-2)...) }

	if !f.admitUDP([]byte{1, 2, 3}, addr) || f.limits.inUse(TransportUDP) != 0 {
		t.Fatal("a datagram shorter than a header took a slot")
	}
	for _, a := range []net.Addr{addr, addr, other} {
		if !f.admitUDP(query(1), a) {
			t.Fatal("query rejected below the limit")
		}
	}
	if f.admitUDP(query(2), addr) {
		t.Fatal("query admitted beyond the limit")
	}
	// A response with another ID or for another sender returns nothing.
	f.respond(query(9), addr)
	if got := f.limits.inUse(TransportUDP); got != 3 {
		t.Fatalf("slots after an unrelated response = %d, want 3", got)
	}
	f.respond(query(1), addr)
	if got := f.limits.inUse(TransportUDP); got != 2 {
		t.Fatalf("slots after one response of a repeated query = %d, want 2", got)
	}
	now = now.Add(10 * time.Second)
	f.expirePending()
	if got := f.limits.inUse(TransportUDP); got != 0 {
		t.Fatalf("slots after the query timeout = %d, want 0", got)
	}
	f.admitUDP(query(3), addr)
	f.close()
	if got := f.limits.inUse(TransportUDP); got != 0 {
		t.Fatalf("slots after close = %d, want 0", got)
	}
}
