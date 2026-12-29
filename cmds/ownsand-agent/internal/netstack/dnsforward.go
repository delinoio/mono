// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// Gateway DNS forwarding of record types that the host resolver API cannot
// look up.
//
// The DNS service of gvisor-tap-vsock answers A, AAAA, CNAME, MX, NS, SRV
// and TXT queries through the host resolver. Its generic forwarding uses
// /etc/resolv.conf and only sends upstream UDP queries. The readers below
// forward standard IN queries for generic types (SOA, CAA, PTR, ...) to the
// configured host nameservers, retrying truncated answers over TCP. They
// pass other queries to the DNS service.
//
// The readers also bound the DNS work of one sandbox. The DNS service starts
// a goroutine for each UDP datagram and each TCP connection. One sandbox has
// separate limits for UDP queries in flight and open TCP connections. A UDP
// query holds its slot until the response is written or dnsQueryTimeout
// passes. A TCP connection ends dnsConnDeadline after its admission. A UDP
// query beyond the limit is dropped (the guest
// resolver retries) and a TCP connection beyond the limit is closed right
// after it is accepted; neither starts upstream work.
//
// WORKAROUND: the userspace gateway on macOS and Windows forwards generic
// records here until gvisor-tap-vsock supports TCP retries and both hosts'
// nameserver sources. Remove the admission limits when the dependency
// bounds its own DNS concurrency.

const (
	// dnsForwardTimeout bounds the whole forwarding of one query over all
	// host nameservers.
	dnsForwardTimeout = 5 * time.Second
	// dnsAttemptTimeout bounds everything spent on one host nameserver: the
	// UDP exchange and any TCP retry, with their connection setup.
	dnsAttemptTimeout = 2 * time.Second
	// dnsMinUDPSize is the response size of a UDP client without EDNS.
	dnsMinUDPSize = 512
	// dnsHeaderSize is the size of the fixed DNS message header.
	dnsHeaderSize = 12
	// dnsTruncated is the TC bit in the first DNS flags byte.
	dnsTruncated = 0x02
	// dnsEDNSSize is the UDP size that the gateway puts in its own OPT
	// records. It avoids IP fragmentation (DNS Flag Day 2020); a larger
	// answer of a host nameserver arrives over TCP.
	dnsEDNSSize = 1232
)

// typeIXFR is the incremental zone transfer type, which dnsmessage does not name.
const typeIXFR dnsmessage.Type = 251

// handledByResolver reports whether the DNS service answers the type through
// the host resolver API (and so through the upstreamResolver) and not by
// forwarding the raw query.
func handledByResolver(t dnsmessage.Type) bool {
	switch t {
	case dnsmessage.TypeA, dnsmessage.TypeAAAA, dnsmessage.TypeCNAME, dnsmessage.TypeMX,
		dnsmessage.TypeNS, dnsmessage.TypeSRV, dnsmessage.TypeTXT:
		return true
	}
	return false
}

// forwardedQuery is a guest DNS query that dnsForwarder answers.
type forwardedQuery struct {
	id       uint16
	rd       bool
	question dnsmessage.Question
	// udpSize is the largest UDP response that the client accepts.
	udpSize int
	// dnssecOK is the DO bit of the query: the client wants the DNSSEC records
	// of the answer (RFC 3225).
	dnssecOK bool
}

// parseForwardedQuery returns the query when msg is a standard IN query with
// one question of a type that the DNS service would forward by raw query,
// and reports false for everything else, which then goes to the DNS service.
func parseForwardedQuery(msg []byte) (*forwardedQuery, bool) {
	var p dnsmessage.Parser
	h, err := p.Start(msg)
	if err != nil || h.Response || h.OpCode != 0 {
		return nil, false
	}
	q, err := p.Question()
	if err != nil || q.Class != dnsmessage.ClassINET || handledByResolver(q.Type) {
		return nil, false
	}
	if _, err := p.Question(); !errors.Is(err, dnsmessage.ErrSectionDone) {
		return nil, false
	}
	switch q.Type {
	case dnsmessage.TypeAXFR, typeIXFR:
		// Zone transfers are multi-message streams that one forwarded
		// response cannot represent.
		return nil, false
	}
	size, dnssecOK := dnsMinUDPSize, false
	if p.SkipAllAnswers() == nil && p.SkipAllAuthorities() == nil {
		for {
			rh, err := p.AdditionalHeader()
			if err != nil {
				break
			}
			if rh.Type == dnsmessage.TypeOPT {
				size = max(size, int(rh.Class))
				dnssecOK = dnssecOK || rh.DNSSECAllowed()
			}
			if p.SkipAdditional() != nil {
				break
			}
		}
	}
	return &forwardedQuery{id: h.ID, rd: h.RecursionDesired, question: q, udpSize: size, dnssecOK: dnssecOK}, true
}

// dnsForwarder answers the queries that parseForwardedQuery accepts.
type dnsForwarder struct {
	// ctx ends when the network closes, which ends every exchange.
	ctx         context.Context
	nameservers func() []string
	logger      *slog.Logger
	// limits holds the slots of the forwarded UDP queries and of the TCP
	// connections.
	limits *flowLimiter
	// writeTimeout bounds one reply write on a TCP connection.
	writeTimeout time.Duration
	// queryTimeout releases the slot of a UDP query without a response.
	queryTimeout time.Duration
	// connDeadline ends a TCP connection after its admission.
	connDeadline time.Duration
	now          func() time.Time

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup

	// pending holds the slots of the UDP queries that the DNS service
	// answers, by guest address and message ID. Each entry is released by
	// the response, by its expiry or by close; pendingMu guards it.
	pendingMu sync.Mutex
	pending   map[pendingKey][]pendingQuery
}

// pendingKey identifies a query of the DNS service by its sender and message ID.
type pendingKey struct {
	addr string
	id   uint16
}

// pendingQuery is the slot of one admitted query.
type pendingQuery struct {
	release func()
	expires time.Time
}

// newDNSForwarder returns a forwarder with the DNS limits of limits, whose
// zero fields select the defaults.
func newDNSForwarder(ctx context.Context, nameservers func() []string, logger *slog.Logger, limits flowLimits) *dnsForwarder {
	limits = limits.withDefaults()
	slots := newFlowLimiter(logger, flowLimits{maxUDPFlows: limits.maxDNSQueries, maxTCPConns: limits.maxDNSConns}, time.Now)
	slots.rejectMessage = "gateway DNS forwarder at capacity; rejected work"
	return &dnsForwarder{ctx: ctx, nameservers: nameservers, logger: logger, limits: slots, writeTimeout: limits.dnsWrite,
		queryTimeout: limits.dnsQueryTimeout, connDeadline: limits.dnsConnDeadline, now: time.Now,
		pending: map[pendingKey][]pendingQuery{}}
}

// forwards reports whether the forwarder answers the generic record types
// itself, which needs a nameserver source.
func (f *dnsForwarder) forwards() bool { return f.nameservers != nil }

// admitUDP takes a slot for the datagram of the DNS service from addr and
// reports whether the datagram is admitted. The slot returns when the DNS
// service writes the response (respond), after queryTimeout, or on close. A
// datagram shorter than a DNS header is not a query: the DNS service drops it
// at once, so it needs no slot.
func (f *dnsForwarder) admitUDP(msg []byte, addr net.Addr) bool {
	if len(msg) < dnsHeaderSize {
		return true
	}
	f.expirePending()
	release, ok := f.limits.acquire(TransportUDP)
	if !ok {
		return false
	}
	key := pendingKey{addr: addr.String(), id: binary.BigEndian.Uint16(msg[:2])}
	f.pendingMu.Lock()
	f.pending[key] = append(f.pending[key], pendingQuery{release: release, expires: f.now().Add(f.queryTimeout)})
	f.pendingMu.Unlock()
	return true
}

// respond returns the slot of the query that the response msg to addr answers.
func (f *dnsForwarder) respond(msg []byte, addr net.Addr) {
	f.expirePending()
	if len(msg) < 2 {
		return
	}
	key := pendingKey{addr: addr.String(), id: binary.BigEndian.Uint16(msg[:2])}
	f.pendingMu.Lock()
	queries := f.pending[key]
	if len(queries) == 0 {
		f.pendingMu.Unlock()
		return
	}
	first := queries[0]
	if len(queries) == 1 {
		delete(f.pending, key)
	} else {
		f.pending[key] = queries[1:]
	}
	f.pendingMu.Unlock()
	first.release()
}

// expirePending returns the slots of the queries that waited longer than
// queryTimeout. It runs on every datagram in either direction, so no timer or
// goroutine is needed; the table holds at most the UDP limit.
func (f *dnsForwarder) expirePending() {
	now := f.now()
	var expired []func()
	f.pendingMu.Lock()
	for key, queries := range f.pending {
		kept := queries[:0]
		for _, q := range queries {
			if now.Before(q.expires) {
				kept = append(kept, q)
			} else {
				expired = append(expired, q.release)
			}
		}
		if len(kept) == 0 {
			delete(f.pending, key)
		} else {
			f.pending[key] = kept
		}
	}
	f.pendingMu.Unlock()
	for _, release := range expired {
		release()
	}
}

// releasePending returns every slot of the queries that the DNS service answers.
func (f *dnsForwarder) releasePending() {
	f.pendingMu.Lock()
	pending := f.pending
	f.pending = map[pendingKey][]pendingQuery{}
	f.pendingMu.Unlock()
	for _, queries := range pending {
		for _, q := range queries {
			q.release()
		}
	}
}

// run starts the UDP query fn in a goroutine that close waits for, unless
// close ran or the limit of UDP queries is reached. fn holds its slot until
// it returns.
func (f *dnsForwarder) run(fn func()) {
	release, ok := f.limits.acquire(TransportUDP)
	if !ok {
		return
	}
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		release()
		return
	}
	f.wg.Add(1)
	f.mu.Unlock()
	go func() {
		defer f.wg.Done()
		defer release()
		fn()
	}()
}

// close stops new work and waits for the running exchanges. The caller
// ended the context, so they end promptly.
func (f *dnsForwarder) close() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	f.wg.Wait()
	f.releasePending()
}

// answer returns the packed response to q. tcp selects the response size
// limit. A query that no nameserver answers gets SERVFAIL, so a client sees
// an unavailable resolver and not an empty success. The nameserver reply
// keeps its meaning: NXDOMAIN, NODATA (NOERROR without answers, with the
// SOA of the zone) and every other response code pass through unchanged.
func (f *dnsForwarder) answer(q *forwardedQuery, tcp bool) []byte {
	ctx, cancel := context.WithTimeout(f.ctx, dnsForwardTimeout)
	defer cancel()
	servers := f.nameservers()
	if len(servers) == 0 {
		f.logger.Debug("no host DNS server for a forwarded gateway DNS query", "type", q.question.Type.String())
		return servfail(q)
	}
	var lastErr error
	for _, server := range servers {
		resp, err := exchangeDNS(ctx, server, q.question, q.dnssecOK)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				break
			}
			continue
		}
		return finishResponse(q, resp, tcp)
	}
	f.logger.Debug("no host DNS server answered a forwarded gateway DNS query",
		"type", q.question.Type.String(), "servers", len(servers), "error", lastErr)
	return servfail(q)
}

// replyHeader is the header of the gateway's own response to q.
func replyHeader(q *forwardedQuery, rcode dnsmessage.RCode) dnsmessage.Header {
	return dnsmessage.Header{ID: q.id, Response: true, RecursionDesired: q.rd, RecursionAvailable: true, RCode: rcode}
}

func servfail(q *forwardedQuery) []byte {
	msg := dnsmessage.Message{Header: replyHeader(q, dnsmessage.RCodeServerFailure), Questions: []dnsmessage.Question{q.question}}
	packed, err := msg.Pack()
	if err != nil {
		return nil
	}
	return packed
}

// finishResponse turns the nameserver response into the response to q: it
// carries the id and the recursion flag of the query, and a UDP response
// beyond the size that the client accepts becomes a truncated one without
// records, which makes the client retry over TCP.
func finishResponse(q *forwardedQuery, upstream []byte, tcp bool) []byte {
	resp := append([]byte(nil), upstream...)
	binary.BigEndian.PutUint16(resp[0:2], q.id)
	// Flags byte 2: QR AA TC RD in the high-order bits; byte 3 starts with RA.
	if q.rd {
		resp[2] |= 0x01
	} else {
		resp[2] &^= 0x01
	}
	resp[3] |= 0x80
	if tcp || len(resp) <= q.udpSize {
		return resp
	}
	var p dnsmessage.Parser
	h, err := p.Start(resp)
	if err != nil {
		return servfail(q)
	}
	header := replyHeader(q, h.RCode)
	header.Truncated = true
	msg := dnsmessage.Message{Header: header, Questions: []dnsmessage.Question{q.question}}
	if q.dnssecOK {
		// A truncated response to an EDNS query keeps an OPT record (RFC 6891
		// section 7). Without it, a validating client can conclude that the
		// server has no EDNS support and retry without the DO bit.
		opt, err := dnssecOKRecord()
		if err != nil {
			return servfail(q)
		}
		msg.Additionals = []dnsmessage.Resource{opt}
	}
	packed, err := msg.Pack()
	if err != nil {
		return servfail(q)
	}
	return packed
}

// dnssecOKRecord is the OPT record of the gateway's own messages that carry the
// DO bit.
func dnssecOKRecord() (dnsmessage.Resource, error) {
	var h dnsmessage.ResourceHeader
	if err := h.SetEDNS0(dnsEDNSSize, dnsmessage.RCodeSuccess, true); err != nil {
		return dnsmessage.Resource{}, err
	}
	return dnsmessage.Resource{Header: h, Body: &dnsmessage.OPTResource{}}, nil
}

// exchangeDNS sends a recursive query of question to server ("ip:port") over
// UDP and repeats it over TCP when the response is truncated, all within
// dnsAttemptTimeout. With dnssecOK, the query carries the DO bit on both
// transports. It returns a packed response with the matching question and
// all declared records present.
func exchangeDNS(ctx context.Context, server string, question dnsmessage.Question, dnssecOK bool) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, dnsAttemptTimeout)
	defer cancel()
	var idBytes [2]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return nil, err
	}
	id := binary.BigEndian.Uint16(idBytes[:])
	query := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: id, RecursionDesired: true},
		Questions: []dnsmessage.Question{question},
	}
	if dnssecOK {
		opt, err := dnssecOKRecord()
		if err != nil {
			return nil, err
		}
		query.Additionals = []dnsmessage.Resource{opt}
	}
	packed, err := query.Pack()
	if err != nil {
		return nil, err
	}
	resp, err := exchangeOverConn(ctx, "udp", server, packed, id, question)
	if err != nil {
		return nil, err
	}
	if resp[2]&dnsTruncated != 0 {
		resp, err = exchangeOverConn(ctx, "tcp", server, packed, id, question)
		if err != nil {
			return nil, err
		}
		if resp[2]&dnsTruncated != 0 {
			return nil, errors.New("upstream DNS response truncated over TCP")
		}
	}
	if err := checkDNSResponseSections(resp); err != nil {
		return nil, fmt.Errorf("incomplete upstream DNS response: %w", err)
	}
	return resp, nil
}

// checkDNSResponseSections checks that each declared question and record fits
// in the response. The gateway can forward record types that it cannot decode.
func checkDNSResponseSections(resp []byte) error {
	var p dnsmessage.Parser
	if _, err := p.Start(resp); err != nil {
		return err
	}
	if err := p.SkipAllQuestions(); err != nil {
		return err
	}
	if err := p.SkipAllAnswers(); err != nil {
		return err
	}
	if err := p.SkipAllAuthorities(); err != nil {
		return err
	}
	return p.SkipAllAdditionals()
}

// exchangeOverConn exchanges query with server over one socket, until ctx ends.
func exchangeOverConn(ctx context.Context, network, server string, query []byte, id uint16, question dnsmessage.Question) ([]byte, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, network, server)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	// A deadline does not observe the context, so close the socket when it ends.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if network == "tcp" {
		framed := binary.BigEndian.AppendUint16(nil, uint16(len(query)))
		if _, err := conn.Write(append(framed, query...)); err != nil {
			return nil, err
		}
		reader := bufio.NewReader(conn)
		var size [2]byte
		if _, err := io.ReadFull(reader, size[:]); err != nil {
			return nil, err
		}
		resp := make([]byte, binary.BigEndian.Uint16(size[:]))
		if _, err := io.ReadFull(reader, resp); err != nil {
			return nil, err
		}
		if !matchesQuery(resp, id, question) {
			return nil, errors.New("response does not match the query")
		}
		return resp, nil
	}
	if _, err := conn.Write(query); err != nil {
		return nil, err
	}
	buf := make([]byte, 65535)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return nil, err
		}
		// Ignore a datagram that is not the answer to this query, as a
		// spoofed or late response, until the deadline.
		if matchesQuery(buf[:n], id, question) {
			return append([]byte(nil), buf[:n]...), nil
		}
	}
}

// matchesQuery reports whether resp is a response with the id and the
// single question of the query.
func matchesQuery(resp []byte, id uint16, question dnsmessage.Question) bool {
	if len(resp) < dnsHeaderSize {
		return false
	}
	var p dnsmessage.Parser
	h, err := p.Start(resp)
	if err != nil || !h.Response || h.ID != id {
		return false
	}
	got, err := p.Question()
	if err != nil {
		return false
	}
	return got.Type == question.Type && got.Class == question.Class &&
		strings.EqualFold(got.Name.String(), question.Name.String())
}

// forwardPacketConn is the UDP listener of the gateway DNS service. It
// answers the queries of dnsForwarder itself and returns every other
// datagram to the DNS service while a slot is free. It returns each slot when
// the DNS service writes the response.
type forwardPacketConn struct {
	net.PacketConn
	forwarder *dnsForwarder
}

func (c *forwardPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		n, addr, err := c.PacketConn.ReadFrom(p)
		if err != nil {
			return n, addr, err
		}
		if !c.forwarder.forwards() {
			if c.forwarder.admitUDP(p[:n], addr) {
				return n, addr, nil
			}
			continue
		}
		q, ok := parseForwardedQuery(p[:n])
		if !ok {
			if c.forwarder.admitUDP(p[:n], addr) {
				return n, addr, nil
			}
			continue
		}
		c.forwarder.run(func() {
			if resp := c.forwarder.answer(q, false); resp != nil {
				_, _ = c.PacketConn.WriteTo(resp, addr)
			}
		})
	}
}

// WriteTo sends a response of the DNS service and returns the slot of its query.
func (c *forwardPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	c.forwarder.respond(p, addr)
	return c.PacketConn.WriteTo(p, addr)
}

// forwardListener is the TCP listener of the gateway DNS service.
type forwardListener struct {
	net.Listener
	forwarder *dnsForwarder
}

// Accept returns the next connection that fits the limit and closes the ones
// beyond it. The connection holds its slot until it is closed, which the DNS
// service does when the guest closes it, when its read deadline passes and
// when the network closes.
func (l *forwardListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		release, ok := l.forwarder.limits.acquire(TransportTCP)
		if !ok {
			_ = conn.Close()
			continue
		}
		fc := &forwardConn{Conn: conn, reader: bufio.NewReader(conn), forwarder: l.forwarder, release: release,
			deadline: l.forwarder.now().Add(l.forwarder.connDeadline)}
		_ = conn.SetDeadline(fc.deadline)
		return fc, nil
	}
}

// forwardConn is one DNS connection of the gateway. Its reader parses the
// length-prefixed messages: it answers the queries of dnsForwarder inline,
// which orders the response before the next query as in the DNS service, and
// hands every other message to the DNS service with its length prefix.
//
// A forwarded query that takes long uses time of the read deadline that the
// DNS service set for the next message; a client that reuses the connection
// may have to reconnect.
type forwardConn struct {
	net.Conn
	reader    *bufio.Reader
	forwarder *dnsForwarder
	// pending is the part of a message for the DNS service that Read did not
	// hand over yet.
	pending []byte
	// release returns the connection slot.
	release func()
	// deadline is the absolute end of the connection. No deadline that the
	// DNS service sets reaches beyond it.
	deadline time.Time
}

// clamp returns t, or the deadline of the connection when t is zero or later.
// A connection without a deadline leaves t unchanged.
func (c *forwardConn) clamp(t time.Time) time.Time {
	if c.deadline.IsZero() {
		return t
	}
	if t.IsZero() || t.After(c.deadline) {
		return c.deadline
	}
	return t
}

func (c *forwardConn) SetDeadline(t time.Time) error { return c.Conn.SetDeadline(c.clamp(t)) }

func (c *forwardConn) SetReadDeadline(t time.Time) error { return c.Conn.SetReadDeadline(c.clamp(t)) }

func (c *forwardConn) SetWriteDeadline(t time.Time) error { return c.Conn.SetWriteDeadline(c.clamp(t)) }

// Close closes the connection and then returns its slot.
func (c *forwardConn) Close() error {
	defer c.release()
	return c.Conn.Close()
}

// Write sends one reply within the write timeout, for the replies of the
// forwarder and of the DNS service alike. A failed write leaves the stream
// unusable, so it closes the connection.
func (c *forwardConn) Write(p []byte) (int, error) {
	_ = c.SetWriteDeadline(c.forwarder.now().Add(c.forwarder.writeTimeout))
	n, err := c.Conn.Write(p)
	if err != nil {
		_ = c.Close()
	}
	return n, err
}

func (c *forwardConn) Read(p []byte) (int, error) {
	for len(c.pending) == 0 {
		var size [2]byte
		if _, err := io.ReadFull(c.reader, size[:]); err != nil {
			return 0, err
		}
		frame := make([]byte, 2+int(binary.BigEndian.Uint16(size[:])))
		copy(frame, size[:])
		if _, err := io.ReadFull(c.reader, frame[2:]); err != nil {
			return 0, err
		}
		q, ok := parseForwardedQuery(frame[2:])
		if !c.forwarder.forwards() || !ok {
			c.pending = frame
			break
		}
		if resp := c.forwarder.answer(q, true); resp != nil {
			framed := binary.BigEndian.AppendUint16(make([]byte, 0, 2+len(resp)), uint16(len(resp)))
			if _, err := c.Write(append(framed, resp...)); err != nil {
				return 0, err
			}
		}
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}
