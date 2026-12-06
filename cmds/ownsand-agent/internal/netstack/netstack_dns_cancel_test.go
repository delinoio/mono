// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
)

// blockingResolver answers lookups of "slow.test." only when the lookup
// context ends, like a host resolver waiting on an unreachable name server,
// and answers every other name immediately.
type blockingResolver struct {
	started chan struct{}
	// ended receives the error of each blocked lookup once its context ends.
	ended chan error
}

func (r *blockingResolver) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	if host != "slow.test." {
		return []net.IPAddr{{IP: net.IPv4(203, 0, 113, 7)}}, nil
	}
	r.started <- struct{}{}
	<-ctx.Done()
	r.ended <- ctx.Err()
	return nil, ctx.Err()
}

func (*blockingResolver) LookupCNAME(context.Context, string) (string, error) { return "", nil }
func (*blockingResolver) LookupMX(context.Context, string) ([]*net.MX, error) { return nil, nil }
func (*blockingResolver) LookupNS(context.Context, string) ([]*net.NS, error) { return nil, nil }
func (*blockingResolver) LookupSRV(context.Context, string, string, string) (string, []*net.SRV, error) {
	return "", nil, nil
}
func (*blockingResolver) LookupTXT(context.Context, string) ([]string, error) { return nil, nil }

// dnsQuery packs an A query of name.
func dnsQuery(t *testing.T, name string) []byte {
	t.Helper()
	msg := dnsmessage.Message{
		Header: dnsmessage.Header{ID: 0x2692, RecursionDesired: true},
		Questions: []dnsmessage.Question{{
			Name:  dnsmessage.MustNewName(name),
			Type:  dnsmessage.TypeA,
			Class: dnsmessage.ClassINET,
		}},
	}
	packed, err := msg.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return packed
}

// startDNSNetwork starts a sandbox network with the given resolver and
// attaches a guest to it. The test closes the network itself.
func startDNSNetwork(t *testing.T, resolver upstreamResolver) (*Network, *guest) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	link, _ := netpolicy.LinkFor(1)
	mac, _ := RandomMAC()
	n, err := New(Options{SandboxID: "test", Link: link, GuestMAC: mac, Filter: allowAllFilter(t, logger),
		Logger: logger, resolver: resolver})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Close)
	agentSide, guestSide := net.Pipe()
	go n.Serve(context.Background(), agentSide, FramingLengthPrefixed)
	return n, newGuest(t, link, mac, guestSide)
}

func TestGatewayDNSAnswersThroughTheResolver(t *testing.T) {
	t.Parallel()
	n, g := startDNSNetwork(t, &blockingResolver{})
	c := g.dialUDP(t, n.opts.Link.Gateway.String()+":53")
	if _, err := c.Write(dnsQuery(t, "fast.test.")); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 512)
	size, err := c.Read(buf)
	if err != nil {
		t.Fatalf("DNS answer: %v", err)
	}
	var reply dnsmessage.Message
	if err := reply.Unpack(buf[:size]); err != nil {
		t.Fatal(err)
	}
	if len(reply.Answers) != 1 {
		t.Fatalf("answers = %d, want 1", len(reply.Answers))
	}
}

func TestNetworkCloseCancelsPendingGatewayDNSLookup(t *testing.T) {
	t.Parallel()
	resolver := &blockingResolver{started: make(chan struct{}, 1), ended: make(chan error, 1)}
	n, g := startDNSNetwork(t, resolver)
	c := g.dialUDP(t, n.opts.Link.Gateway.String()+":53")
	if _, err := c.Write(dnsQuery(t, "slow.test.")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-resolver.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the gateway DNS server never started the lookup")
	}

	closed := make(chan struct{})
	go func() {
		n.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return while a gateway DNS lookup was pending")
	}
	select {
	case err := <-resolver.ended:
		if err != context.Canceled {
			t.Fatalf("lookup ended with %v, want %v", err, context.Canceled)
		}
	default:
		t.Fatal("the pending lookup was not canceled before Close returned")
	}
}
