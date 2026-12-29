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

// The record counts of mid.test. and big.test.
const (
	midAnswers = 12
	bigAnswers = 20
)

// fakeHostDNS is the host nameserver of the tests. It answers over UDP and
// TCP on one loopback port:
//
//	example.test.  SOA and CAA records
//	nodata.test.   NOERROR without answers, with the SOA in the authority
//	missing.test.  NXDOMAIN
//	broken.test.   SERVFAIL
//	mid.test.      CAA records between 512 and 1232 bytes; the UDP answer is
//	               truncated and the TCP answer is complete
//	big.test.      CAA records that exceed 1232 bytes; the UDP answer is
//	               truncated and the TCP answer is complete
//	silent.test.   no answer
//	signed.test.   SOA and CAA records, each with its RRSIG when the query has
//	               the DO bit
//	signedbig.test. a CAA record, with an RRSIG beyond 1232 bytes when the
//	               query has the DO bit; the UDP answer is then truncated
type fakeHostDNS struct {
	addr string
	udp  atomic.Int64
	tcp  atomic.Int64
	// opt counts the queries with an OPT record and do those with the DO bit;
	// optSize is the UDP size of the last OPT record.
	opt, do, optSize atomic.Int64
	// These controls are set before the server starts.
	udpDelay         time.Duration
	silentTCP        bool
	truncatedTCP     bool
	incompleteAnswer bool
}

// typeRRSIG is the DNSSEC signature record type, which dnsmessage reads as an
// unknown type.
const typeRRSIG dnsmessage.Type = 46

func rrsigResource(owner string, size int) dnsmessage.Resource {
	return dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{Name: dnsName(owner), Type: typeRRSIG, Class: dnsmessage.ClassINET, TTL: 60},
		Body:   &dnsmessage.UnknownResource{Type: typeRRSIG, Data: make([]byte, size)},
	}
}

func (f *fakeHostDNS) respond(req []byte, tcp bool) []byte {
	var msg dnsmessage.Message
	if msg.Unpack(req) != nil || len(msg.Questions) != 1 {
		return nil
	}
	q := msg.Questions[0]
	var opt *dnsmessage.ResourceHeader
	for i := range msg.Additionals {
		if msg.Additionals[i].Header.Type == dnsmessage.TypeOPT {
			opt = &msg.Additionals[i].Header
		}
	}
	do := opt != nil && opt.DNSSECAllowed()
	if opt != nil {
		f.opt.Add(1)
		f.optSize.Store(int64(opt.Class))
	}
	if do {
		f.do.Add(1)
	}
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
	case "mid.test.", "big.test.":
		if !tcp || f.truncatedTCP {
			resp.Truncated = true
			break
		}
		count := midAnswers
		if q.Name.String() == "big.test." {
			count = bigAnswers
		}
		for i := range count {
			resp.Answers = append(resp.Answers, caaResource(q.Name.String(), caaPayload(string(rune('a'+i))+"-"+string(make([]byte, 40)))))
		}
	case "silent.test.":
		return nil
	case "signed.test.":
		if q.Type == dnsmessage.TypeSOA {
			resp.Answers = []dnsmessage.Resource{soaResource("signed.test.")}
		} else {
			resp.Answers = []dnsmessage.Resource{caaResource("signed.test.", caaPayload("ca.signed.test"))}
		}
		if do {
			resp.Answers = append(resp.Answers, rrsigResource("signed.test.", 96))
		}
	case "signedbig.test.":
		if do && !tcp {
			resp.Truncated = true
			break
		}
		resp.Answers = []dnsmessage.Resource{caaResource("signedbig.test.", caaPayload("ca.signed.test"))}
		if do {
			resp.Answers = append(resp.Answers, rrsigResource("signedbig.test.", 1500))
		}
	}
	if opt != nil {
		var h dnsmessage.ResourceHeader
		if h.SetEDNS0(dnsEDNSSize, dnsmessage.RCodeSuccess, do) != nil {
			return nil
		}
		resp.Additionals = []dnsmessage.Resource{{Header: h, Body: &dnsmessage.OPTResource{}}}
	}
	packed, err := resp.Pack()
	if err != nil {
		return nil
	}
	if f.incompleteAnswer && len(resp.Answers) > 0 {
		return packed[:len(packed)-1]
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
	return serveFakeHostDNS(t, &fakeHostDNS{})
}

// serveFakeHostDNS starts f on a loopback port that it sets in f.addr.
func serveFakeHostDNS(t *testing.T, f *fakeHostDNS) *fakeHostDNS {
	t.Helper()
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
			time.Sleep(f.udpDelay)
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
					if resp := f.respond(req, true); resp != nil && !f.silentTCP {
						_, _ = conn.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(resp))), resp...))
					}
				}
			}()
		}
	}()
	return f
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

// packDOQuery is packQuery with an OPT record that has the DO bit.
func packDOQuery(t *testing.T, id uint16, name string, qtype dnsmessage.Type, edns int) []byte {
	t.Helper()
	var h dnsmessage.ResourceHeader
	if err := h.SetEDNS0(edns, dnsmessage.RCodeSuccess, true); err != nil {
		t.Fatal(err)
	}
	msg := dnsmessage.Message{
		Header:      dnsmessage.Header{ID: id, RecursionDesired: true},
		Questions:   []dnsmessage.Question{{Name: dnsName(name), Type: qtype, Class: dnsmessage.ClassINET}},
		Additionals: []dnsmessage.Resource{{Header: h, Body: &dnsmessage.OPTResource{}}},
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
	reply, _ := queryUDPSize(t, g, gateway, query)
	return reply
}

// queryUDPSize is queryUDP that also returns the wire length of the reply.
func queryUDPSize(t *testing.T, g *guest, gateway string, query []byte) (dnsmessage.Message, int) {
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
	return reply, size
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
	// The unreachable server is a UDP socket that is connected to another peer,
	// here the discard port. It rejects every other sender as a closed port
	// does, and it keeps the port until the subtests end. A closed socket would
	// free the port for a fake nameserver of a parallel test, which then
	// answers these queries.
	loopback := net.IPv4(127, 0, 0, 1)
	dead, err := net.DialUDP("udp4", &net.UDPAddr{IP: loopback}, &net.UDPAddr{IP: loopback, Port: 9})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dead.Close() })
	deadAddr := dead.LocalAddr().String()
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
// gets the whole answer over TCP. The EDNS size of the query raises that limit
// from 512 bytes, so a response that fits it arrives complete over UDP.
func TestGatewayForwardTruncation(t *testing.T) {
	t.Parallel()
	const ednsSize = 1232
	host := startFakeHostDNS(t)
	n, g := forwardNetwork(t, func() []string { return []string{host.addr} })
	gateway := n.opts.Link.Gateway.String()

	// The fixture answers must lie between the two limits and above the
	// larger one, or the cases below prove nothing about the limit.
	midSize := len(host.respond(packQuery(t, 0, "mid.test.", typeCAA, 0), true))
	if midSize <= dnsMinUDPSize || midSize > ednsSize {
		t.Fatalf("mid.test. answer is %d bytes, want more than %d and at most %d", midSize, dnsMinUDPSize, ednsSize)
	}
	if size := len(host.respond(packQuery(t, 0, "big.test.", typeCAA, 0), true)); size <= ednsSize {
		t.Fatalf("big.test. answer is %d bytes, want more than %d", size, ednsSize)
	}

	for i, tc := range []struct {
		name      string
		query     string
		edns      uint16
		truncated bool
		answers   int
	}{
		{name: "between the limits without EDNS", query: "mid.test.", truncated: true},
		{name: "between the limits with EDNS", query: "mid.test.", edns: ednsSize, answers: midAnswers},
		{name: "above the EDNS size", query: "big.test.", edns: ednsSize, truncated: true},
		{name: "above 512 without EDNS", query: "big.test.", truncated: true},
	} {
		id := uint16(0x20 + i)
		reply, size := queryUDPSize(t, g, gateway, packQuery(t, id, tc.query, typeCAA, tc.edns))
		if reply.ID != id || reply.Truncated != tc.truncated || len(reply.Answers) != tc.answers {
			t.Errorf("%s: id %#x, truncated %v, answers %d; want id %#x, truncated %v, answers %d",
				tc.name, reply.ID, reply.Truncated, len(reply.Answers), id, tc.truncated, tc.answers)
		}
		if !tc.truncated && size != midSize {
			t.Errorf("%s: UDP answer is %d bytes, want %d", tc.name, size, midSize)
		}
	}

	tcp := dialGatewayTCP(t, g, gateway)
	for i, tc := range []struct {
		query   string
		answers int
	}{{"mid.test.", midAnswers}, {"big.test.", bigAnswers}} {
		writeTCPQuery(t, tcp, packQuery(t, uint16(0x30+i), tc.query, typeCAA, 0))
		reply := readTCPReply(t, tcp)
		if reply.Truncated || len(reply.Answers) != tc.answers {
			t.Fatalf("%s over TCP: truncated %v, answers %d; want %d complete answers", tc.query, reply.Truncated, len(reply.Answers), tc.answers)
		}
	}
	if host.tcp.Load() == 0 {
		t.Error("the forwarder never repeated a truncated query over TCP")
	}
}

func TestGatewayForwardIncompleteUpstreamTCP(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		silentTCP    bool
		truncatedTCP bool
	}{
		{name: "TCP timeout", silentTCP: true},
		{name: "TCP truncation", truncatedTCP: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			host := serveFakeHostDNS(t, &fakeHostDNS{silentTCP: tc.silentTCP, truncatedTCP: tc.truncatedTCP})
			n, g := forwardNetwork(t, func() []string { return []string{host.addr} })
			gateway := n.opts.Link.Gateway.String()
			udp := queryUDP(t, g, gateway, packQuery(t, 0x40, "big.test.", typeCAA, 1232))
			tcp := dialGatewayTCP(t, g, gateway)
			writeTCPQuery(t, tcp, packQuery(t, 0x41, "big.test.", typeCAA, 0))
			for _, reply := range []dnsmessage.Message{udp, readTCPReply(t, tcp)} {
				if reply.RCode != dnsmessage.RCodeServerFailure || reply.Truncated || len(reply.Answers) != 0 {
					t.Errorf("reply %#x: rcode %v, truncated %t, answers %d; want SERVFAIL", reply.ID, reply.RCode, reply.Truncated, len(reply.Answers))
				}
			}
			if got := host.tcp.Load(); got != 2 {
				t.Errorf("got %d upstream TCP attempts, want one per guest query", got)
			}
		})
	}
}

func TestGatewayForwardMalformedUpstreamAnswer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		query    string
		fallback bool
		answers  int
	}{
		{name: "UDP with another resolver", query: "example.test.", fallback: true, answers: 1},
		{name: "TCP fallback with another resolver", query: "mid.test.", fallback: true, answers: midAnswers},
		{name: "TCP fallback without another resolver", query: "mid.test."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bad := serveFakeHostDNS(t, &fakeHostDNS{incompleteAnswer: true})
			servers := []string{bad.addr}
			wantCode := dnsmessage.RCodeServerFailure
			if tc.fallback {
				servers = append(servers, startFakeHostDNS(t).addr)
				wantCode = dnsmessage.RCodeSuccess
			}
			n, g := forwardNetwork(t, func() []string { return servers })
			gateway := n.opts.Link.Gateway.String()
			check := func(t *testing.T, reply dnsmessage.Message) {
				t.Helper()
				if reply.RCode != wantCode || reply.Truncated || len(reply.Answers) != tc.answers {
					t.Errorf("rcode %v, truncated %t, answers %d; want %v and %d answers", reply.RCode, reply.Truncated, len(reply.Answers), wantCode, tc.answers)
				}
			}
			t.Run("guest UDP", func(t *testing.T) {
				check(t, queryUDP(t, g, gateway, packQuery(t, 0x42, tc.query, typeCAA, 1232)))
			})
			t.Run("guest TCP", func(t *testing.T) {
				tcp := dialGatewayTCP(t, g, gateway)
				writeTCPQuery(t, tcp, packQuery(t, 0x43, tc.query, typeCAA, 0))
				check(t, readTCPReply(t, tcp))
			})
		})
	}
}

// The 2-second limit of one host nameserver covers its UDP exchange and its
// TCP retry together. A stalled server answers a truncated UDP response late and
// then nothing over TCP.
func TestForwardDeadlinePerServer(t *testing.T) {
	t.Parallel()
	const delay = 1100 * time.Millisecond
	stalled := func(t *testing.T) *fakeHostDNS {
		return serveFakeHostDNS(t, &fakeHostDNS{udpDelay: delay, silentTCP: true})
	}
	ask := func(t *testing.T, servers ...*fakeHostDNS) (dnsmessage.Message, time.Duration) {
		t.Helper()
		addrs := make([]string, len(servers))
		for i, s := range servers {
			addrs[i] = s.addr
		}
		f := newDNSForwarder(context.Background(), func() []string { return addrs }, slog.New(slog.DiscardHandler), flowLimits{})
		q, ok := parseForwardedQuery(packQuery(t, 7, "big.test.", typeCAA, 0))
		if !ok {
			t.Fatal("the query is not forwarded")
		}
		start := time.Now()
		resp := f.answer(q, true)
		elapsed := time.Since(start)
		var reply dnsmessage.Message
		if err := reply.Unpack(resp); err != nil {
			t.Fatal(err)
		}
		return reply, elapsed
	}

	// Two stalled servers take 4 seconds, which leaves time for the third.
	t.Run("next server", func(t *testing.T) {
		t.Parallel()
		reply, elapsed := ask(t, stalled(t), stalled(t), startFakeHostDNS(t))
		if reply.RCode != dnsmessage.RCodeSuccess || len(reply.Answers) != bigAnswers {
			t.Fatalf("rcode %v, answers %d after %v; want the answers of the third server", reply.RCode, len(reply.Answers), elapsed)
		}
	})
	t.Run("TCP retry within the deadline", func(t *testing.T) {
		t.Parallel()
		slow := serveFakeHostDNS(t, &fakeHostDNS{udpDelay: delay / 2})
		reply, elapsed := ask(t, slow)
		if reply.RCode != dnsmessage.RCodeSuccess || len(reply.Answers) != bigAnswers || slow.tcp.Load() != 1 {
			t.Fatalf("rcode %v, answers %d, TCP queries %d after %v; want the TCP answer", reply.RCode, len(reply.Answers), slow.tcp.Load(), elapsed)
		}
	})
	t.Run("overall deadline", func(t *testing.T) {
		t.Parallel()
		last := stalled(t)
		reply, elapsed := ask(t, stalled(t), stalled(t), last)
		if reply.RCode != dnsmessage.RCodeServerFailure || last.udp.Load() != 1 {
			t.Fatalf("rcode %v, queries of the third server %d; want SERVFAIL after it was tried", reply.RCode, last.udp.Load())
		}
		if elapsed < dnsForwardTimeout || elapsed >= dnsForwardTimeout+dnsAttemptTimeout {
			t.Errorf("answered after %v, want %v", elapsed, dnsForwardTimeout)
		}
	})
}

// A guest that sets the DO bit gets the DNSSEC records of the host nameserver,
// over UDP and over a TCP retry. A query without the bit reaches the host
// nameserver without an OPT record.
func TestGatewayForwardDNSSEC(t *testing.T) {
	t.Parallel()
	host := startFakeHostDNS(t)
	n, g := forwardNetwork(t, func() []string { return []string{host.addr} })
	gateway := n.opts.Link.Gateway.String()

	signatures := func(reply dnsmessage.Message) (count int) {
		for _, r := range reply.Answers {
			if r.Header.Type == typeRRSIG {
				count++
			}
		}
		return count
	}
	hasDO := func(reply dnsmessage.Message) bool {
		return len(reply.Additionals) == 1 && reply.Additionals[0].Header.Type == dnsmessage.TypeOPT &&
			reply.Additionals[0].Header.DNSSECAllowed()
	}

	for i, edns := range []uint16{0, 4096} {
		reply := queryUDP(t, g, gateway, packQuery(t, uint16(0x60+i), "signed.test.", typeCAA, edns))
		if len(reply.Answers) != 1 || len(reply.Additionals) != 0 {
			t.Errorf("DO clear, EDNS %d: answers %d, additionals %d; want 1 and 0", edns, len(reply.Answers), len(reply.Additionals))
		}
	}
	if host.opt.Load() != 0 {
		t.Errorf("queries without DO reached the host with an OPT record %d times", host.opt.Load())
	}

	for i, qtype := range []dnsmessage.Type{dnsmessage.TypeSOA, typeCAA} {
		reply := queryUDP(t, g, gateway, packDOQuery(t, uint16(0x70+i), "signed.test.", qtype, 4096))
		if signatures(reply) != 1 || !hasDO(reply) {
			t.Errorf("%v with DO: reply = %+v, want the signature and an OPT record with DO", qtype, reply)
		}
	}
	if host.do.Load() != 2 || host.optSize.Load() != dnsEDNSSize {
		t.Errorf("host queries with DO %d, UDP size %d; want 2 and %d", host.do.Load(), host.optSize.Load(), dnsEDNSSize)
	}

	reply := queryUDP(t, g, gateway, packDOQuery(t, 0x80, "signedbig.test.", typeCAA, 4096))
	if reply.Truncated || signatures(reply) != 1 {
		t.Errorf("UDP after the upstream TCP retry: truncated %v, signatures %d; want the signature", reply.Truncated, signatures(reply))
	}
	if host.tcp.Load() != 1 || host.do.Load() != 4 {
		t.Errorf("host TCP queries %d, queries with DO %d; want 1 and 4", host.tcp.Load(), host.do.Load())
	}
	reply = queryUDP(t, g, gateway, packDOQuery(t, 0x81, "signedbig.test.", typeCAA, 1232))
	if !reply.Truncated || len(reply.Answers) != 0 || !hasDO(reply) {
		t.Errorf("UDP beyond the client size: reply = %+v, want a truncated answer with an OPT record with DO", reply)
	}
	tcp := dialGatewayTCP(t, g, gateway)
	writeTCPQuery(t, tcp, packDOQuery(t, 0x82, "signedbig.test.", typeCAA, 1232))
	if reply := readTCPReply(t, tcp); reply.Truncated || signatures(reply) != 1 || !hasDO(reply) {
		t.Errorf("TCP with DO: truncated %v, signatures %d; want the signature", reply.Truncated, signatures(reply))
	}
}

// Closing the network cancels a forwarded query that waits for a silent host
// nameserver, so Close does not wait for the exchange timeout.
func TestNetworkCloseCancelsForwardedQuery(t *testing.T) {
	t.Parallel()
	host := startFakeHostDNS(t)
	n, g := forwardNetwork(t, func() []string { return []string{host.addr} })
	c := g.dialUDP(t, n.opts.Link.Gateway.String()+":53")
	// The exchange starts after this time and its socket deadline is
	// dnsAttemptTimeout later, so an exchange that ends before
	// sent+dnsAttemptTimeout was canceled.
	sent := time.Now()
	if _, err := c.Write(packQuery(t, 0x30, "silent.test.", dnsmessage.TypeSOA, 0)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the host nameserver to receive the query", func() bool { return host.udp.Load() == 1 })
	ended := make(chan time.Duration, 1)
	go func() {
		n.Close()
		n.dnsFwd.wg.Wait()
		ended <- time.Since(sent)
	}()
	select {
	case elapsed := <-ended:
		if elapsed >= dnsAttemptTimeout {
			t.Fatalf("the forwarded exchange ended %v after the query, want less than its %v socket deadline", elapsed, dnsAttemptTimeout)
		}
	case <-time.After(2 * dnsAttemptTimeout):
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
	// Only the DO bit of the OPT record asks for DNSSEC records.
	for _, tc := range []struct {
		name string
		msg  []byte
		want bool
	}{
		{"no EDNS", query(typeCAA, 0), false},
		{"EDNS without DO", query(typeCAA, 4096), false},
		{"EDNS with DO", packDOQuery(t, 9, "example.test.", typeCAA, 4096), true},
	} {
		if got, ok := parseForwardedQuery(tc.msg); !ok || got.dnssecOK != tc.want {
			t.Errorf("%s: parse = %+v, %v; want dnssecOK %v", tc.name, got, ok, tc.want)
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
