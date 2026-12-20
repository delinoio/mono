// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
)

// typeCAA is the CAA record type, which dnsmessage reads as an unknown type.
const typeCAA dnsmessage.Type = 257

func dnsName(name string) dnsmessage.Name { return dnsmessage.MustNewName(name) }

func soaResource(owner string) dnsmessage.Resource {
	return dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{Name: dnsName(owner), Type: dnsmessage.TypeSOA, Class: dnsmessage.ClassINET, TTL: 60},
		Body: &dnsmessage.SOAResource{NS: dnsName("ns." + owner), MBox: dnsName("hostmaster." + owner),
			Serial: 7, Refresh: 1, Retry: 2, Expire: 3, MinTTL: 4},
	}
}

func caaResource(owner string, payload []byte) dnsmessage.Resource {
	return dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{Name: dnsName(owner), Type: typeCAA, Class: dnsmessage.ClassINET, TTL: 60},
		Body:   &dnsmessage.UnknownResource{Type: typeCAA, Data: payload},
	}
}

// caaPayload is one CAA record: flags 0, tag "issue" and a value.
func caaPayload(value string) []byte {
	return append([]byte{0, 5, 'i', 's', 's', 'u', 'e'}, value...)
}

// fakeHostDNS is the host nameserver of the tests. It answers over UDP and
// TCP on one loopback port:
//
//	example.test.  SOA and CAA records
//	nodata.test.   NOERROR without answers, with the SOA in the authority
//	missing.test.  NXDOMAIN
//	broken.test.   SERVFAIL
//	big.test.      CAA records that exceed 512 bytes; the UDP answer is
//	               truncated and the TCP answer is complete
//	silent.test.   no answer
type fakeHostDNS struct {
	addr string
	udp  atomic.Int64
	tcp  atomic.Int64
}

func (f *fakeHostDNS) respond(req []byte, tcp bool) []byte {
	var msg dnsmessage.Message
	if msg.Unpack(req) != nil || len(msg.Questions) != 1 {
		return nil
	}
	q := msg.Questions[0]
	resp := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: msg.ID, Response: true, RecursionDesired: true, RecursionAvailable: true},
		Questions: msg.Questions,
	}
	switch q.Name.String() {
	case "example.test.":
		switch q.Type {
		case dnsmessage.TypeSOA:
			resp.Answers = []dnsmessage.Resource{soaResource("example.test.")}
		case typeCAA:
			resp.Answers = []dnsmessage.Resource{caaResource("example.test.", caaPayload("ca.example.test"))}
		default:
			resp.Authorities = []dnsmessage.Resource{soaResource("example.test.")}
		}
	case "nodata.test.":
		resp.Authorities = []dnsmessage.Resource{soaResource("nodata.test.")}
	case "missing.test.":
		resp.RCode = dnsmessage.RCodeNameError
		resp.Authorities = []dnsmessage.Resource{soaResource("test.")}
	case "broken.test.":
		resp.RCode = dnsmessage.RCodeServerFailure
	case "big.test.":
		if !tcp {
			resp.Truncated = true
			break
		}
		for i := range 20 {
			resp.Answers = append(resp.Answers, caaResource("big.test.", caaPayload(string(rune('a'+i))+"-"+string(make([]byte, 40)))))
		}
	case "silent.test.":
		return nil
	}
	packed, err := resp.Pack()
	if err != nil {
		return nil
	}
	return packed
}

// Ports of the dynamic range (IANA), from which the retry picks its candidates.
const (
	dynamicPortFirst = 49152
	dynamicPortLast  = 65535
)

// bindLoopbackPair binds a UDP socket and a TCP listener to one loopback
// port. The host nameserver list of the code under test has one address for
// both transports, so the fake nameserver needs the same port number twice.
//
// Workaround: the first attempt lets the OS pick the UDP port, and every
// later attempt tries a random port of the dynamic range. Windows hands out
// the ports of port 0 binds one after the other from a random start, and the
// runners reserve blocks of 100 or more TCP ports (Hyper-V and WinNAT; `netsh
// int ipv4 show excludedportrange protocol=tcp`, for example 49697-49896),
// which the UDP allocator does not skip. A UDP port inside such a block
// cannot be bound for TCP (WSAEACCES, "forbidden by its access permissions"),
// and a loop of port 0 binds then walks along the block, so a plain retry
// fails every time and parallel tests share the walk. Random candidates leave
// the block at once. Remove the random retry when the tests need no port
// shared by UDP and TCP, for example when the forwarder accepts a dialer.
// listenUDP and listenTCP are the binds, which a test replaces.
func bindLoopbackPair(
	listenUDP func(addr string) (net.PacketConn, error),
	listenTCP func(addr string) (net.Listener, error),
	attempts int,
) (net.PacketConn, net.Listener, error) {
	var failures []error
	for attempt := range attempts {
		addr := "127.0.0.1:0"
		if attempt > 0 {
			addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(dynamicPortFirst+rand.IntN(dynamicPortLast-dynamicPortFirst+1)))
		}
		pc, err := listenUDP(addr)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		ln, err := listenTCP(pc.LocalAddr().String())
		if err == nil {
			return pc, ln, nil
		}
		pc.Close()
		failures = append(failures, err)
	}
	return nil, nil, errors.Join(failures...)
}

func startFakeHostDNS(t *testing.T) *fakeHostDNS {
	t.Helper()
	f := &fakeHostDNS{}
	pc, ln, err := bindLoopbackPair(
		func(addr string) (net.PacketConn, error) { return net.ListenPacket("udp4", addr) },
		func(addr string) (net.Listener, error) { return net.Listen("tcp4", addr) },
		50)
	if err != nil {
		t.Fatalf("no loopback port is free for both UDP and TCP: %v", err)
	}
	f.addr = pc.LocalAddr().String()
	t.Cleanup(func() { pc.Close(); ln.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			f.udp.Add(1)
			if resp := f.respond(buf[:n], false); resp != nil {
				_, _ = pc.WriteTo(resp, from)
			}
		}
	}()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				for {
					var size [2]byte
					if _, err := io.ReadFull(conn, size[:]); err != nil {
						return
					}
					req := make([]byte, binary.BigEndian.Uint16(size[:]))
					if _, err := io.ReadFull(conn, req); err != nil {
						return
					}
					f.tcp.Add(1)
					if resp := f.respond(req, true); resp != nil {
						_, _ = conn.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(resp))), resp...))
					}
				}
			}()
		}
	}()
	return f
}

// A UDP port that TCP cannot bind, as inside the reserved port blocks of the
// Windows runners, does not fail the helper: the retry leaves the block. The
// fake TCP bind rejects the 200 ports from the first UDP port, which is where
// a sequential allocator walks, and the helper must still find a free pair.
func TestBindLoopbackPairLeavesReservedBlock(t *testing.T) {
	t.Parallel()
	errReserved := errors.New("bind: an attempt was made to access a socket in a way forbidden by its access permissions")
	var blockFirst atomic.Int64
	rejected := 0
	pc, ln, err := bindLoopbackPair(
		func(addr string) (net.PacketConn, error) { return net.ListenPacket("udp4", addr) },
		func(addr string) (net.Listener, error) {
			_, portText, _ := net.SplitHostPort(addr)
			port, _ := strconv.Atoi(portText)
			blockFirst.CompareAndSwap(0, int64(port))
			if first := int(blockFirst.Load()); port >= first && port < first+200 {
				rejected++
				return nil, errReserved
			}
			return net.Listen("tcp4", addr)
		}, 50)
	if err != nil {
		t.Fatalf("bindLoopbackPair: %v", err)
	}
	defer pc.Close()
	defer ln.Close()
	if rejected == 0 {
		t.Error("the fake reserved block rejected no port, so the test covered nothing")
	}
	if pc.LocalAddr().String() != ln.Addr().String() {
		t.Errorf("UDP %v and TCP %v use different addresses", pc.LocalAddr(), ln.Addr())
	}
}

// When no pair is free, the error carries the cause of every attempt, so a
// failure on a runner names the bind error and not only the attempt count.
func TestBindLoopbackPairReportsEveryFailure(t *testing.T) {
	t.Parallel()
	errTCP := errors.New("tcp bind refused")
	// The UDP bind ignores the address and lets the OS pick a port: a random
	// port of the dynamic range can be taken by a parallel test, and that UDP
	// failure would replace one of the three TCP failures the test counts.
	_, _, err := bindLoopbackPair(
		func(string) (net.PacketConn, error) { return net.ListenPacket("udp4", "127.0.0.1:0") },
		func(string) (net.Listener, error) { return nil, errTCP },
		3)
	if !errors.Is(err, errTCP) || strings.Count(err.Error(), errTCP.Error()) != 3 {
		t.Fatalf("error = %v, want three tcp bind failures", err)
	}
}

// forwardNetwork starts a sandbox network whose gateway forwards the generic
// record types to servers, with the typed lookups answered by a resolver that
// knows every name.
func forwardNetwork(t *testing.T, servers func() []string) (*Network, *guest) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	link, _ := netpolicy.LinkFor(1)
	mac, _ := RandomMAC()
	n, err := New(Options{SandboxID: "test", Link: link, GuestMAC: mac, Filter: allowAllFilter(t, logger),
		Logger: logger, resolver: &blockingResolver{}, nameservers: servers})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Close)
	agentSide, guestSide := net.Pipe()
	go n.Serve(context.Background(), agentSide, FramingLengthPrefixed)
	return n, newGuest(t, link, mac, guestSide)
}

func packQuery(t *testing.T, id uint16, name string, qtype dnsmessage.Type, edns uint16) []byte {
	t.Helper()
	msg := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: id, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: dnsName(name), Type: qtype, Class: dnsmessage.ClassINET}},
	}
	if edns != 0 {
		var opt dnsmessage.Resource
		opt.Header.Name = dnsName(".")
		opt.Header.Type = dnsmessage.TypeOPT
		opt.Header.Class = dnsmessage.Class(edns)
		opt.Body = &dnsmessage.OPTResource{}
		msg.Additionals = []dnsmessage.Resource{opt}
	}
	packed, err := msg.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return packed
}

// queryUDP asks the gateway over UDP and returns the reply.
func queryUDP(t *testing.T, g *guest, gateway string, query []byte) dnsmessage.Message {
	t.Helper()
	c := g.dialUDP(t, gateway+":53")
	if _, err := c.Write(query); err != nil {
		t.Fatal(err)
	}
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

func writeTCPQuery(t *testing.T, c net.Conn, query []byte) {
	t.Helper()
	if _, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(query))), query...)); err != nil {
		t.Fatal(err)
	}
}

func readTCPReply(t *testing.T, c net.Conn) dnsmessage.Message {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	var size [2]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		t.Fatalf("TCP DNS answer length: %v", err)
	}
	buf := make([]byte, binary.BigEndian.Uint16(size[:]))
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatalf("TCP DNS answer: %v", err)
	}
	var reply dnsmessage.Message
	if err := reply.Unpack(buf); err != nil {
		t.Fatalf("unpack TCP DNS answer: %v", err)
	}
	return reply
}

func dialGatewayTCP(t *testing.T, g *guest, gateway string) net.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := g.dial(ctx, gateway+":53")
	if err != nil {
		t.Fatalf("dial the gateway DNS over TCP: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

type forwardCase struct {
	name      string
	query     string
	qtype     dnsmessage.Type
	rcode     dnsmessage.RCode
	answers   int
	authority int
}

var forwardCases = []forwardCase{
	{name: "SOA exists", query: "example.test.", qtype: dnsmessage.TypeSOA, answers: 1},
	{name: "CAA exists", query: "example.test.", qtype: typeCAA, answers: 1},
	{name: "NODATA keeps the zone SOA", query: "nodata.test.", qtype: typeCAA, authority: 1},
	{name: "NXDOMAIN", query: "missing.test.", qtype: dnsmessage.TypeSOA, rcode: dnsmessage.RCodeNameError, authority: 1},
	{name: "SERVFAIL from the nameserver", query: "broken.test.", qtype: typeCAA, rcode: dnsmessage.RCodeServerFailure},
}

func checkForwardReply(t *testing.T, c forwardCase, id uint16, reply dnsmessage.Message) {
	t.Helper()
	if reply.ID != id || !reply.Response || !reply.RecursionAvailable || !reply.RecursionDesired {
		t.Errorf("%s: header = %+v, want a response with id %#x, RD and RA", c.name, reply.Header, id)
	}
	if reply.RCode != c.rcode || len(reply.Answers) != c.answers || len(reply.Authorities) != c.authority {
		t.Errorf("%s: rcode %v, answers %d, authority %d; want rcode %v, answers %d, authority %d",
			c.name, reply.RCode, len(reply.Answers), len(reply.Authorities), c.rcode, c.answers, c.authority)
	}
	if len(reply.Questions) != 1 || reply.Questions[0].Type != c.qtype {
		t.Errorf("%s: questions = %+v", c.name, reply.Questions)
	}
}

// The gateway resolves the generic record types through the host
// nameservers and keeps the meaning of negative and failed answers.
func TestGatewayForwardsGenericRecordTypes(t *testing.T) {
	t.Parallel()
	host := startFakeHostDNS(t)
	n, g := forwardNetwork(t, func() []string { return []string{host.addr} })
	gateway := n.opts.Link.Gateway.String()
	for i, c := range forwardCases {
		id := uint16(0x4000 + i)
		checkForwardReply(t, c, id, queryUDP(t, g, gateway, packQuery(t, id, c.query, c.qtype, 0)))
	}
	if host.udp.Load() != int64(len(forwardCases)) || host.tcp.Load() != 0 {
		t.Errorf("host nameserver queries: UDP %d, TCP %d; want %d, 0", host.udp.Load(), host.tcp.Load(), len(forwardCases))
	}
	tcp := dialGatewayTCP(t, g, gateway)
	for i, c := range forwardCases {
		id := uint16(0x5000 + i)
		writeTCPQuery(t, tcp, packQuery(t, id, c.query, c.qtype, 0))
		checkForwardReply(t, c, id, readTCPReply(t, tcp))
	}
}

// The CAA payload of the host answer reaches the guest unchanged.
func TestGatewayForwardKeepsRecordData(t *testing.T) {
	t.Parallel()
	host := startFakeHostDNS(t)
	n, g := forwardNetwork(t, func() []string { return []string{host.addr} })
	reply := queryUDP(t, g, n.opts.Link.Gateway.String(), packQuery(t, 1, "example.test.", typeCAA, 0))
	if len(reply.Answers) != 1 {
		t.Fatalf("answers = %d, want 1", len(reply.Answers))
	}
	body, ok := reply.Answers[0].Body.(*dnsmessage.UnknownResource)
	if !ok || string(body.Data) != string(caaPayload("ca.example.test")) {
		t.Fatalf("answer body = %#v, want the CAA payload", reply.Answers[0].Body)
	}
}

// With no host nameserver, or none that answers, the guest gets SERVFAIL and
// not an empty success. Typed lookups keep using the resolver, and the TCP
// reader hands them to the DNS service in order with forwarded queries.
func TestGatewayForwardUnavailableServers(t *testing.T) {
	t.Parallel()
	closed, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := closed.LocalAddr().String()
	closed.Close()
	for _, tc := range []struct {
		name    string
		servers func() []string
	}{
		{"no servers", func() []string { return nil }},
		{"unreachable server", func() []string { return []string{deadAddr} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			n, g := forwardNetwork(t, tc.servers)
			gateway := n.opts.Link.Gateway.String()
			soa := forwardCase{name: "SOA", query: "example.test.", qtype: dnsmessage.TypeSOA, rcode: dnsmessage.RCodeServerFailure}
			checkForwardReply(t, soa, 0x10, queryUDP(t, g, gateway, packQuery(t, 0x10, soa.query, soa.qtype, 0)))

			tcp := dialGatewayTCP(t, g, gateway)
			a := packQuery(t, 0x11, "fast.test.", dnsmessage.TypeA, 0)
			writeTCPQuery(t, tcp, a)
			if reply := readTCPReply(t, tcp); reply.ID != 0x11 || reply.RCode != dnsmessage.RCodeSuccess || len(reply.Answers) != 1 {
				t.Errorf("typed A lookup on the forwarding connection = %+v", reply)
			}
			writeTCPQuery(t, tcp, packQuery(t, 0x12, soa.query, soa.qtype, 0))
			checkForwardReply(t, soa, 0x12, readTCPReply(t, tcp))
			writeTCPQuery(t, tcp, packQuery(t, 0x13, "fast.test.", dnsmessage.TypeA, 0))
			if reply := readTCPReply(t, tcp); reply.ID != 0x13 || len(reply.Answers) != 1 {
				t.Errorf("typed A lookup after a forwarded query = %+v", reply)
			}
		})
	}
}

// A response beyond the UDP size of the client is truncated, and the client
// gets the whole answer over TCP; an EDNS size that fits avoids the truncation.
func TestGatewayForwardTruncation(t *testing.T) {
	t.Parallel()
	host := startFakeHostDNS(t)
	n, g := forwardNetwork(t, func() []string { return []string{host.addr} })
	gateway := n.opts.Link.Gateway.String()

	reply := queryUDP(t, g, gateway, packQuery(t, 0x20, "big.test.", typeCAA, 0))
	if !reply.Truncated || len(reply.Answers) != 0 {
		t.Fatalf("UDP answer without EDNS: truncated %v, answers %d; want a truncated answer without records", reply.Truncated, len(reply.Answers))
	}
	reply = queryUDP(t, g, gateway, packQuery(t, 0x21, "big.test.", typeCAA, 1232))
	if !reply.Truncated {
		// The host nameserver truncates its own UDP answer, and the
		// forwarder repeats the query over TCP, so the answer is complete.
		if len(reply.Answers) != 20 {
			t.Fatalf("UDP answer with EDNS: %d answers, want 20", len(reply.Answers))
		}
	}
	tcp := dialGatewayTCP(t, g, gateway)
	writeTCPQuery(t, tcp, packQuery(t, 0x22, "big.test.", typeCAA, 0))
	reply = readTCPReply(t, tcp)
	if reply.Truncated || len(reply.Answers) != 20 {
		t.Fatalf("TCP answer: truncated %v, answers %d; want 20 complete answers", reply.Truncated, len(reply.Answers))
	}
	if host.tcp.Load() == 0 {
		t.Error("the forwarder never repeated a truncated query over TCP")
	}
}

// Closing the network ends a forwarded query that waits for a silent host
// nameserver, and Close does not wait for the exchange timeout.
func TestNetworkCloseCancelsForwardedQuery(t *testing.T) {
	t.Parallel()
	host := startFakeHostDNS(t)
	n, g := forwardNetwork(t, func() []string { return []string{host.addr} })
	c := g.dialUDP(t, n.opts.Link.Gateway.String()+":53")
	if _, err := c.Write(packQuery(t, 0x30, "silent.test.", dnsmessage.TypeSOA, 0)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the host nameserver to receive the query", func() bool { return host.udp.Load() == 1 })
	closed := make(chan struct{})
	go func() {
		n.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(4 * time.Second):
		t.Fatal("Close did not return while a forwarded DNS query was pending")
	}
}

func TestParseForwardedQuery(t *testing.T) {
	t.Parallel()
	query := func(qtype dnsmessage.Type, edns uint16) []byte { return packQuery(t, 9, "example.test.", qtype, edns) }
	for _, tc := range []struct {
		name string
		msg  []byte
		want bool
		size int
	}{
		{"SOA", query(dnsmessage.TypeSOA, 0), true, 512},
		{"CAA with EDNS", query(typeCAA, 4096), true, 4096},
		{"EDNS below 512", query(typeCAA, 100), true, 512},
		{"PTR", query(dnsmessage.TypePTR, 0), true, 512},
		{"A", query(dnsmessage.TypeA, 0), false, 0},
		{"AAAA", query(dnsmessage.TypeAAAA, 0), false, 0},
		{"CNAME", query(dnsmessage.TypeCNAME, 0), false, 0},
		{"MX", query(dnsmessage.TypeMX, 0), false, 0},
		{"NS", query(dnsmessage.TypeNS, 0), false, 0},
		{"SRV", query(dnsmessage.TypeSRV, 0), false, 0},
		{"TXT", query(dnsmessage.TypeTXT, 0), false, 0},
		{"AXFR", query(dnsmessage.TypeAXFR, 0), false, 0},
		{"IXFR", query(typeIXFR, 0), false, 0},
		{"short", []byte{1, 2, 3}, false, 0},
	} {
		got, ok := parseForwardedQuery(tc.msg)
		if ok != tc.want || (ok && (got.udpSize != tc.size || got.id != 9 || !got.rd)) {
			t.Errorf("%s: parse = %+v, %v; want %v with size %d", tc.name, got, ok, tc.want, tc.size)
		}
	}
	// A response and a query of another class are not forwarded.
	resp := query(dnsmessage.TypeSOA, 0)
	resp[2] |= 0x80
	if _, ok := parseForwardedQuery(resp); ok {
		t.Error("a response was parsed as a forwarded query")
	}
	chaos := dnsmessage.Message{Questions: []dnsmessage.Question{{Name: dnsName("version.bind."), Type: dnsmessage.TypeTXT, Class: dnsmessage.ClassCHAOS}}}
	packed, _ := chaos.Pack()
	if _, ok := parseForwardedQuery(packed); ok {
		t.Error("a CHAOS query was parsed as a forwarded query")
	}
}
