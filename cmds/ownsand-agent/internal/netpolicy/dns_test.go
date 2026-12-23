// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/internal/backoff"
)

func TestDNSForwarder(t *testing.T) {
	// Upstream: UDP and TCP echo with a marker, answering at once. The helpers
	// retry with another candidate port when one of the two listeners cannot
	// bind it.
	up := startGatedUpstream(t)
	up.open()
	f := startTestDNS(t, up.addr, slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: DefaultDNSMaxUDPQueries, maxTCPConns: DefaultDNSMaxTCPConns})
	defer f.Close()
	c, err := net.Dial("udp", f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write([]byte("query"))
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err != nil || string(buf[:n]) != "ok:query" {
		t.Fatalf("udp answer %q %v", buf[:n], err)
	}
	tc, err := net.Dial("tcp", f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer tc.Close()
	tc.SetDeadline(time.Now().Add(5 * time.Second))
	tc.Write([]byte{0, 3, 'a', 'b', 'c'})
	got := make([]byte, 5)
	if _, err := io.ReadFull(tc, got); err != nil || string(got[2:]) != "abc" {
		t.Fatalf("tcp answer %q %v", got, err)
	}
}

func TestHostResolver(t *testing.T) {
	p := filepath.Join(t.TempDir(), "resolv.conf")
	os.WriteFile(p, []byte("# x\nsearch lan\nnameserver 192.0.2.53\nnameserver 192.0.2.54\n"), 0o644)
	if got := HostResolver(p); got != "192.0.2.53:53" {
		t.Fatalf("resolver %s", got)
	}
	for _, c := range []struct{ conf, want string }{
		{"nameserver fe80::53%eth-test\nnameserver 192.0.2.54\n", "[fe80::53%eth-test]:53"},
		{"nameserver 2001:db8::53\nnameserver 192.0.2.54\n", "[2001:db8::53]:53"},
		{"nameserver invalid\nnameserver 192.0.2.54\n", "192.0.2.54:53"},
	} {
		os.WriteFile(p, []byte(c.conf), 0o644)
		if got := HostResolver(p); got != c.want {
			t.Fatalf("resolver %q: got %s want %s", c.conf, got, c.want)
		}
	}
	if got := HostResolver(filepath.Join(t.TempDir(), "missing")); got != "127.0.0.53:53" {
		t.Fatalf("fallback %s", got)
	}
}

func TestDNSForwarderKeepsAdmittedUpstream(t *testing.T) {
	first, second := startGatedUpstream(t), startGatedUpstream(t)
	second.open()
	hook, paused, resume := pauseAfterAdmit()
	f := startTestDNS(t, first.addr, slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{
		maxUDPQueries: 2, maxTCPConns: 2, afterAdmit: hook,
	})
	t.Cleanup(f.Close)
	t.Cleanup(resume)

	udp := dnsUDPQuery(t, f, "old-udp")
	waitForCount(t, "first upstream UDP queries", &first.udpQueries, 1)
	tcp := dnsTCPConn(t, f, "old-tcp")
	requireClosedWithin(t, "first TCP admission", paused, 5*time.Second)
	f.setUpstream(second.addr)
	resume()
	waitForCount(t, "first upstream TCP connections", &first.tcpConns, 1)

	checkUDP := func(c net.Conn, want string) {
		t.Helper()
		buf := make([]byte, 32)
		n, err := c.Read(buf)
		if err != nil || string(buf[:n]) != want {
			t.Fatalf("UDP response = %q, %v, want %q", buf[:n], err, want)
		}
	}
	checkUDP(dnsUDPQuery(t, f, "new-udp"), "ok:new-udp")
	requireDNSAnswer(t, dnsTCPConn(t, f, "new-tcp"), "new-tcp")
	waitForCount(t, "second upstream UDP queries", &second.udpQueries, 1)
	waitForCount(t, "second upstream TCP connections", &second.tcpConns, 1)

	first.open()
	checkUDP(udp, "ok:old-udp")
	requireDNSAnswer(t, tcp, "old-tcp")
}

// gatedUpstream is a fake upstream whose UDP and TCP handlers block until
// release is closed, and that counts the work it receives.
type gatedUpstream struct {
	addr       string
	release    chan struct{}
	once       sync.Once
	udpQueries atomic.Int32
	tcpConns   atomic.Int32
}

func startGatedUpstream(t *testing.T) *gatedUpstream {
	t.Helper()
	// The UDP and TCP listeners need the same port number, which can be taken
	// or excluded for one of them: retry with another candidate port.
	var up *net.UDPConn
	var upTCP net.Listener
	for attempt := 0; ; attempt++ {
		var err error
		upTCP, err = net.Listen("tcp", candidateAddr().String())
		if err == nil {
			if up, err = net.ListenUDP("udp", net.UDPAddrFromAddrPort(upTCP.Addr().(*net.TCPAddr).AddrPort())); err == nil {
				break
			}
			upTCP.Close()
		}
		if attempt == 20 {
			t.Fatal(err)
		}
	}
	g := &gatedUpstream{addr: up.LocalAddr().String(), release: make(chan struct{})}
	t.Cleanup(func() {
		g.open()
		up.Close()
		upTCP.Close()
	})
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := up.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			g.udpQueries.Add(1)
			msg := append([]byte("ok:"), buf[:n]...)
			go func() {
				<-g.release
				up.WriteToUDPAddrPort(msg, from)
			}()
		}
	}()
	go func() {
		for {
			c, err := upTCP.Accept()
			if err != nil {
				return
			}
			g.tcpConns.Add(1)
			go func() {
				defer c.Close()
				var l [2]byte
				if _, err := io.ReadFull(c, l[:]); err != nil {
					return
				}
				msg := make([]byte, binary.BigEndian.Uint16(l[:]))
				if _, err := io.ReadFull(c, msg); err != nil {
					return
				}
				<-g.release
				c.Write(append(l[:], msg...))
			}()
		}
	}()
	return g
}

// startTestDNS is startDNS with retries: the forwarder listens on one port
// number for UDP and TCP, and a candidate port can be taken or excluded for
// one of them.
func startTestDNS(t *testing.T, upstream string, logger *slog.Logger, limits dnsLimits) *DNSForwarder {
	t.Helper()
	for attempt := 0; ; attempt++ {
		f, err := startDNS(candidateAddr(), upstream, logger, limits)
		if err == nil {
			return f
		}
		if attempt == 20 {
			t.Fatal(err)
		}
	}
}

// candidateAddr returns a loopback address with a random port of the dynamic
// range (49152-65535) for a test listener that needs the same port number for
// UDP and TCP. A kernel-chosen port is no good candidate on Windows: Windows
// hands out ephemeral ports in sequence, and Hyper-V, WSL and WinNAT exclude
// blocks of port numbers from that range (netsh int ipv4 show
// excludedportrange protocol=tcp, and protocol=udp), so once one candidate
// falls into such a block, every following kernel-chosen candidate fails with
// an access error in the same block.
func candidateAddr() netip.AddrPort {
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), uint16(49152+rand.IntN(65536-49152)))
}

func (g *gatedUpstream) open() { g.once.Do(func() { close(g.release) }) }

func waitForCount(t *testing.T, what string, c *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for c.Load() != want {
		if time.Now().After(deadline) {
			t.Fatalf("%s: got %d want %d", what, c.Load(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func dnsUDPQuery(t *testing.T, f *DNSForwarder, q string) net.Conn {
	t.Helper()
	c, err := net.Dial("udp", f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte(q)); err != nil {
		t.Fatal(err)
	}
	return c
}

func dnsTCPConn(t *testing.T, f *DNSForwarder, q string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write(append([]byte{0, byte(len(q))}, q...)); err != nil {
		t.Fatal(err)
	}
	return c
}

// tryDNSTCPQuery sends q over a new TCP connection and reads one answer
// frame. It closes the connection before it returns, whether the read
// succeeds, fails or times out, so a retry loop that calls it holds at most
// one probe socket at a time and registers no per-attempt cleanup. Use
// dnsTCPConn for a connection that the test holds on purpose.
func tryDNSTCPQuery(t *testing.T, f *DNSForwarder, q string) ([]byte, error) {
	t.Helper()
	c, err := net.Dial("tcp", f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write(append([]byte{0, byte(len(q))}, q...)); err != nil {
		t.Fatal(err)
	}
	return readDNSFrame(c)
}

func TestDNSForwarderBoundsUDPQueries(t *testing.T) {
	g := startGatedUpstream(t)
	var logs syncBuffer
	f := startTestDNS(t, g.addr, slog.New(slog.NewJSONHandler(&logs, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1})
	defer f.Close()

	first := dnsUDPQuery(t, f, "first")
	waitForCount(t, "first udp query", &g.udpQueries, 1)

	// Keep the first reply gated until both excess queries are rejected.
	dropped := dnsUDPQuery(t, f, "secret-payload-1")
	dnsUDPQuery(t, f, "secret-payload-2")
	// Leave time for the admitted queries to finish before the UDP timeout.
	deadline := time.Now().Add(2 * time.Second)
	for {
		f.udpRej.mu.Lock()
		firstLogged, pending := !f.udpRej.last.IsZero(), f.udpRej.rejected
		f.udpRej.mu.Unlock()
		if firstLogged && pending == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for both UDP rejections (first logged: %t, pending: %d)", firstLogged, pending)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if n := g.udpQueries.Load(); n != 1 {
		t.Fatalf("upstream udp queries while at capacity: %d", n)
	}

	// The first rejection produces a warning. The second falls within the
	// same log interval.
	out := logs.String()
	if got := strings.Count(out, "rejected work"); got != 1 {
		t.Fatalf("rejection log records: %d\n%s", got, out)
	}
	if !strings.Contains(out, `"transport":"udp"`) || !strings.Contains(out, `"rejected":1`) {
		t.Fatalf("rejection log lacks transport or count: %s", out)
	}
	if strings.Contains(out, "secret-payload") {
		t.Fatalf("rejection log contains a payload: %s", out)
	}

	// The TCP limit is separate: a TCP connection still reaches the upstream.
	tcp := dnsTCPConn(t, f, "tcp")
	waitForCount(t, "tcp conns", &g.tcpConns, 1)

	g.open()
	buf := make([]byte, 64)
	if n, err := first.Read(buf); err != nil || string(buf[:n]) != "ok:first" {
		t.Fatalf("admitted udp answer %q %v", buf[:n], err)
	}
	requireDNSAnswer(t, tcp, "tcp")
	dropped.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if n, err := dropped.Read(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("dropped query read %q, want timeout: %v", buf[:n], err)
	}

	// The worker can release its slot after the client receives the reply.
	deadline = time.Now().Add(5 * time.Second)
	for len(f.udpSlots) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("UDP slot was not released")
		}
		time.Sleep(5 * time.Millisecond)
	}
	after := dnsUDPQuery(t, f, "after")
	if n, err := after.Read(buf); err != nil || string(buf[:n]) != "ok:after" {
		t.Fatalf("answer after release %q %v", buf[:n], err)
	}
}

func TestDNSForwarderBoundsTCPConns(t *testing.T) {
	g := startGatedUpstream(t)
	f := startTestDNS(t, g.addr, slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1})
	defer f.Close()

	first := dnsTCPConn(t, f, "first")
	waitForCount(t, "first tcp conn", &g.tcpConns, 1)

	// The slot is held: the next connection is closed and the upstream sees
	// no dial.
	excess, err := net.Dial("tcp", f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer excess.Close()
	excess.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := excess.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("excess connection was not closed: %v", err)
	}
	if n := g.tcpConns.Load(); n != 1 {
		t.Fatalf("upstream tcp dials while at capacity: %d", n)
	}

	// The UDP limit is separate: a UDP query still reaches the upstream.
	udp := dnsUDPQuery(t, f, "udp")
	waitForCount(t, "udp queries", &g.udpQueries, 1)

	g.open()
	got := make([]byte, 7)
	if _, err := io.ReadFull(first, got); err != nil || string(got[2:]) != "first" {
		t.Fatalf("admitted tcp answer %q %v", got, err)
	}
	buf := make([]byte, 64)
	if n, err := udp.Read(buf); err != nil || string(buf[:n]) != "ok:udp" {
		t.Fatalf("admitted udp answer %q %v", buf[:n], err)
	}

	// A TCP slot is held until the guest closes the connection. After that
	// the next connection forwards.
	first.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if got, err := tryDNSTCPQuery(t, f, "after"); err == nil {
			if string(got) != "after" {
				t.Fatalf("answer after release %q", got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no answer after the slot was released")
		}
	}
}

// startTCPUpstream starts a TCP-only fake upstream that runs handle for each
// connection. The cleanup closes the listener and every connection, so a
// handler that blocks ends with the test.
func startTCPUpstream(t *testing.T, handle func(c net.Conn)) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(serveTCPUpstream(l, handle))
	return l.Addr().String()
}

func serveTCPUpstream(l net.Listener, handle func(net.Conn)) func() {
	var conns []net.Conn
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			conns = append(conns, c)
			go handle(c)
		}
	}()
	return func() {
		l.Close()
		// An in-flight Accept can still return a connection during Close.
		<-acceptDone
		for _, c := range conns {
			c.Close()
		}
	}
}

type tcpUpstreamTestListener struct {
	accept func() (net.Conn, error)
	closed chan struct{}
	once   sync.Once
}

func (l *tcpUpstreamTestListener) Accept() (net.Conn, error) { return l.accept() }
func (l *tcpUpstreamTestListener) Addr() net.Addr            { return &net.TCPAddr{} }
func (l *tcpUpstreamTestListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func TestTCPUpstreamCleanupClosesLateConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, peer := net.Pipe()
		defer server.Close()
		defer peer.Close()

		accepting := make(chan struct{})
		returnConn := make(chan struct{})
		returnClosed := make(chan struct{})
		releaseConn := sync.OnceFunc(func() { close(returnConn) })
		releaseClosed := sync.OnceFunc(func() { close(returnClosed) })
		defer releaseConn()
		defer releaseClosed()

		pending := server
		l := &tcpUpstreamTestListener{
			closed: make(chan struct{}),
			accept: func() (net.Conn, error) {
				if pending == nil {
					<-returnClosed
					return nil, net.ErrClosed
				}
				c := pending
				pending = nil
				close(accepting)
				<-returnConn
				return c, nil
			},
		}

		handlerStarted := make(chan struct{})
		handlerRead := make(chan error, 1)
		cleanup := serveTCPUpstream(l, func(c net.Conn) {
			close(handlerStarted)
			_, err := c.Read(make([]byte, 1))
			handlerRead <- err
		})
		<-accepting
		cleanupDone := make(chan struct{})
		go func() {
			cleanup()
			close(cleanupDone)
		}()
		synctest.Wait()
		select {
		case <-l.closed:
		default:
			t.Fatal("cleanup did not close the listener")
		}
		select {
		case <-cleanupDone:
			t.Fatal("cleanup returned while Accept still held a connection")
		default:
		}

		// Hold the next Accept so the handler blocks in Read before cleanup
		// can close its connection.
		releaseConn()
		synctest.Wait()
		select {
		case <-handlerStarted:
		default:
			t.Fatal("the accepted connection did not reach its handler")
		}
		select {
		case err := <-handlerRead:
			t.Fatalf("handler read returned before cleanup closed the connection: %v", err)
		default:
		}

		releaseClosed()
		synctest.Wait()
		select {
		case <-cleanupDone:
		default:
			t.Fatal("cleanup did not return after Accept reported closure")
		}
		select {
		case err := <-handlerRead:
			if err != io.ErrClosedPipe {
				t.Errorf("handler read error = %v, want %v", err, io.ErrClosedPipe)
			}
		default:
			t.Error("handler read stayed blocked after cleanup")
		}
		peerRead := make(chan error, 1)
		go func() {
			_, err := peer.Read(make([]byte, 1))
			peerRead <- err
		}()
		synctest.Wait()
		select {
		case err := <-peerRead:
			if err != io.EOF {
				t.Errorf("peer read error = %v, want EOF", err)
			}
		default:
			t.Error("peer read stayed blocked after cleanup")
		}
	})
}

func TestTCPUpstreamCleanupWithNoConnections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		accepting := make(chan struct{})
		closed := make(chan struct{})
		l := &tcpUpstreamTestListener{
			closed: closed,
			accept: func() (net.Conn, error) {
				close(accepting)
				<-closed
				return nil, net.ErrClosed
			},
		}
		defer l.Close()

		cleanup := serveTCPUpstream(l, func(net.Conn) {
			t.Error("handler received a connection")
		})
		<-accepting
		cleanupDone := make(chan struct{})
		go func() {
			cleanup()
			close(cleanupDone)
		}()
		synctest.Wait()
		select {
		case <-cleanupDone:
		default:
			t.Fatal("cleanup did not return with no connections")
		}
	})
}

// readDNSFrame reads one length-prefixed message and returns its payload.
func readDNSFrame(c net.Conn) ([]byte, error) {
	var l [2]byte
	if _, err := io.ReadFull(c, l[:]); err != nil {
		return nil, err
	}
	msg := make([]byte, binary.BigEndian.Uint16(l[:]))
	_, err := io.ReadFull(c, msg)
	return msg, err
}

// requireDNSAnswer reads one length-prefixed answer from the guest side.
func requireDNSAnswer(t *testing.T, c net.Conn, want string) {
	t.Helper()
	got, err := readDNSFrame(c)
	if err != nil || string(got) != want {
		t.Fatalf("answer %q %v, want %q", got, err, want)
	}
}

// requireTCPSlotFree checks that a one-slot forwarder admits and answers a
// new connection, which proves the slot of an earlier connection is free.
func requireTCPSlotFree(t *testing.T, f *DNSForwarder) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if got, err := tryDNSTCPQuery(t, f, "next"); err == nil {
			if string(got) != "ok:next" {
				t.Fatalf("answer on the freed slot %q", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("tcp slot was not released")
		}
	}
}

// answerThenClose reads one query, answers it with "ok:" plus the query and
// closes the connection, like an upstream that closes first.
func answerThenClose(c net.Conn) {
	defer c.Close()
	msg, err := readDNSFrame(c)
	if err != nil {
		return
	}
	answerFrame(c, msg)
}

// answerFrame writes the answer "ok:" plus the query as one length-prefixed
// message.
func answerFrame(c net.Conn, query []byte) {
	ans := append([]byte("ok:"), query...)
	c.Write(append([]byte{byte(len(ans) >> 8), byte(len(ans))}, ans...))
}

func TestDNSForwarderUpstreamClosesFirst(t *testing.T) {
	// The default 30-second deadline stays in place: the guest must see EOF
	// long before it.
	up := startTCPUpstream(t, answerThenClose)
	f := startTestDNS(t, up, slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1})
	defer f.Close()

	c := dnsTCPConn(t, f, "first")
	requireDNSAnswer(t, c, "ok:first")
	// The guest keeps its side open and sends nothing more; the upstream
	// closing ends the connection toward the guest.
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("guest connection did not end after the upstream closed: %v", err)
	}
	requireTCPSlotFree(t, f)
}

// closeGatedDNSConn ends the reply stream once the request write starts.
// Closing the connection unblocks the write, which can then finish when the
// test releases it.
type closeGatedDNSConn struct {
	net.Conn
	writeStarted   chan struct{}
	writeUnblocked chan struct{}
	finishWrite    chan struct{}
	closed         chan struct{}
	closeOnce      sync.Once
}

func (c *closeGatedDNSConn) Read([]byte) (int, error) {
	select {
	case <-c.writeStarted:
		return 0, io.EOF
	case <-c.closed:
		return 0, net.ErrClosed
	}
}

func (c *closeGatedDNSConn) Write([]byte) (int, error) {
	close(c.writeStarted)
	<-c.closed
	close(c.writeUnblocked)
	<-c.finishWrite
	return 0, net.ErrClosed
}

func (c *closeGatedDNSConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

func TestDNSForwarderUpstreamEOFUnblocksRequestWrite(t *testing.T) {
	const bound = 2 * time.Second
	pipe, peer := net.Pipe()
	defer pipe.Close()
	defer peer.Close()
	blocked := &closeGatedDNSConn{
		Conn:           pipe,
		writeStarted:   make(chan struct{}),
		writeUnblocked: make(chan struct{}),
		finishWrite:    make(chan struct{}),
		closed:         make(chan struct{}),
	}
	finishWrite := sync.OnceFunc(func() { close(blocked.finishWrite) })

	up := startTCPUpstream(t, answerThenClose)
	var firstDial atomic.Bool
	var dialer net.Dialer
	f := startTestDNS(t, up, slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{
		maxUDPQueries: 1,
		maxTCPConns:   1,
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			if !firstDial.Swap(true) {
				return blocked, nil
			}
			return dialer.DialContext(ctx, network, address)
		},
	})
	defer f.Close()
	defer finishWrite()

	c := dnsTCPConn(t, f, "first")
	c.SetReadDeadline(time.Now().Add(bound))
	if _, err := c.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("guest read = %v, want EOF", err)
	}
	requireClosedWithin(t, "upstream write unblock on close", blocked.writeUnblocked, bound)
	if n := len(f.tcpSlots); n != 1 {
		t.Fatalf("TCP slots in use while the request copy is still running = %d, want 1", n)
	}
	finishWrite()
	requireTCPSlotFree(t, f)
}

func TestDNSForwarderGuestClosesFirst(t *testing.T) {
	sawEOF := make(chan struct{}, 1)
	up := startTCPUpstream(t, func(c net.Conn) {
		defer c.Close()
		msg, err := readDNSFrame(c)
		if err != nil {
			return
		}
		// The follow-up query of requireTCPSlotFree gets its answer at once.
		if string(msg) != "first" {
			answerFrame(c, msg)
			return
		}
		// Wait for the forwarder to half-close the upstream, then answer:
		// the guest's half-close must not drop this pending answer.
		if _, err := io.Copy(io.Discard, c); err != nil {
			return
		}
		sawEOF <- struct{}{}
		answerFrame(c, msg)
	})
	f := startTestDNS(t, up, slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1})
	defer f.Close()

	c := dnsTCPConn(t, f, "first")
	c.(*net.TCPConn).CloseWrite()
	select {
	case <-sawEOF:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream did not see the guest close")
	}
	requireDNSAnswer(t, c, "ok:first")
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("guest connection did not end after the answer: %v", err)
	}
	requireTCPSlotFree(t, f)
}

func TestDNSForwarderEndsSilentConnAtDeadline(t *testing.T) {
	const deadline = 300 * time.Millisecond
	// The upstream reads the query and then stays silent and open.
	up := startTCPUpstream(t, func(c net.Conn) {
		readDNSFrame(c)
		io.Copy(io.Discard, c)
	})
	f := startTestDNS(t, up, slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1, tcpDeadline: deadline})
	defer f.Close()

	start := time.Now()
	c := dnsTCPConn(t, f, "silent")
	c.SetReadDeadline(time.Now().Add(deadline + 2*time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("silent connection delivered data")
	}
	elapsed := time.Since(start)
	if elapsed < deadline {
		t.Fatalf("connection ended after %v, before the %v deadline", elapsed, deadline)
	}
	if elapsed > deadline+2*time.Second {
		t.Fatalf("connection ended after %v, long after the %v deadline", elapsed, deadline)
	}
}

func TestDNSForwarderLimitsAreIndependentPerForwarder(t *testing.T) {
	g := startGatedUpstream(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	a := startTestDNS(t, g.addr, logger, dnsLimits{maxUDPQueries: 1, maxTCPConns: 1})
	defer a.Close()
	b := startTestDNS(t, g.addr, logger, dnsLimits{maxUDPQueries: 1, maxTCPConns: 1})
	defer b.Close()

	dnsUDPQuery(t, a, "a1")
	waitForCount(t, "udp queries", &g.udpQueries, 1)
	dnsUDPQuery(t, b, "b1")
	waitForCount(t, "udp queries of the other forwarder", &g.udpQueries, 2)
	g.open()
}

// pauseAfterAdmit returns a dnsLimits hook that blocks the first admitted
// connection in serveTCP until resume is called, and a channel that reports
// the pause.
func pauseAfterAdmit() (hook func(), paused <-chan struct{}, resume func()) {
	p := make(chan struct{})
	r := make(chan struct{})
	var once, rOnce sync.Once
	hook = func() {
		once.Do(func() {
			close(p)
			<-r
		})
	}
	return hook, p, func() { rOnce.Do(func() { close(r) }) }
}

// registerDNSShutdown gives the test body and cleanup the same Close result.
// Cleanup releases any phase that can block Close before it waits.
func registerDNSShutdown(t *testing.T, closeForwarder func(), bound time.Duration, release func()) func() <-chan struct{} {
	t.Helper()
	startClose := sync.OnceValue(func() <-chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			closeForwarder()
		}()
		return done
	})
	t.Cleanup(func() {
		if release != nil {
			release()
		}
		requireClosedWithin(t, "Close during cleanup", startClose(), bound)
	})
	return startClose
}

func TestDNSForwarderCloseFixtureJoinsAfterEarlyExit(t *testing.T) {
	const bound = 3 * time.Second
	for _, tc := range []struct {
		name       string
		beginClose bool
	}{
		{name: "before Close"},
		{name: "during Close", beginClose: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hook, paused, resume := pauseAfterAdmit()
			f := startTestDNS(t, "127.0.0.1:1", slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1, afterAdmit: hook})
			var calls atomic.Int32
			var returned atomic.Bool
			// This check runs after the shutdown cleanup.
			t.Cleanup(func() {
				if !returned.Load() {
					t.Error("fixture cleanup returned before Close")
				}
				if n := calls.Load(); n != 1 {
					t.Errorf("Close calls = %d, want 1", n)
				}
			})
			startClose := registerDNSShutdown(t, func() {
				calls.Add(1)
				f.Close()
				returned.Store(true)
			}, bound, resume)

			dnsTCPConn(t, f, "held")
			requireClosedWithin(t, "serveTCP admission", paused, bound)
			if tc.beginClose {
				done := startClose()
				requireClosedWithin(t, "forwarder cancellation", f.ctx.Done(), bound)
				select {
				case <-done:
					t.Fatal("Close returned while serveTCP was paused")
				default:
				}
			}
			// Leave the hook blocked for cleanup to release.
		})
	}
}

func TestDNSForwarderRefusesConnAcceptedDuringClose(t *testing.T) {
	// A silent upstream would hold a registered connection for the whole
	// default 30-second deadline.
	up := startTCPUpstream(t, func(c net.Conn) { io.Copy(io.Discard, c) })
	hook, paused, resume := pauseAfterAdmit()
	f := startTestDNS(t, up, slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 2, afterAdmit: hook})
	startClose := registerDNSShutdown(t, f.Close, 5*time.Second, resume)

	c, err := net.Dial("tcp", f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case <-paused:
	case <-time.After(5 * time.Second):
		t.Fatal("serveTCP did not admit the connection")
	}
	// Close runs while the accept path holds an admitted, unregistered
	// connection. Once Close has closed the listener, let the accept path go on.
	done := startClose()
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case <-f.closed:
		default:
			if time.Now().After(deadline) {
				t.Fatal("Close did not start")
			}
			time.Sleep(time.Millisecond)
			continue
		}
		break
	}
	resume()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close waited for a connection accepted during Close")
	}
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("connection accepted during Close stayed open: %v", err)
	}
	if n := len(f.tcpSlots); n != 0 {
		t.Fatalf("tcp slots in use after Close: %d", n)
	}
}

func TestDNSForwarderRefusesConnAcceptedDuringCloseAtCapacity(t *testing.T) {
	up := startTCPUpstream(t, func(c net.Conn) { io.Copy(io.Discard, c) })
	hook, paused, resume := pauseAfterAdmit()
	f := startTestDNS(t, up, slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1, afterAdmit: hook})
	startClose := registerDNSShutdown(t, f.Close, 5*time.Second, resume)

	// The paused connection holds the only TCP slot.
	first, err := net.Dial("tcp", f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	select {
	case <-paused:
	case <-time.After(5 * time.Second):
		t.Fatal("serveTCP did not admit the connection")
	}
	// The second connection stays in the listener's queue until shutdown.
	second, err := net.Dial("tcp", f.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	done := startClose()
	select {
	case <-f.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not start")
	}
	resume()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close waited for connections accepted during Close")
	}
	for name, c := range map[string]net.Conn{"first": first, "second": second} {
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Fatalf("%s connection delivered data", name)
		} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
			t.Fatalf("%s connection stayed open after Close: %v", name, err)
		}
	}
	if n := len(f.tcpSlots); n != 0 {
		t.Fatalf("tcp slots in use after Close: %d", n)
	}
}

func TestDNSForwarderSlowDialCountsAgainstDeadline(t *testing.T) {
	const (
		deadline  = 600 * time.Millisecond
		dialDelay = 400 * time.Millisecond
	)
	// The upstream reports when it has read the whole query, then stays
	// silent and open. Receipt proves the delayed dial connected and the
	// forwarder copied the query before the deadline expired.
	received := make(chan time.Time, 1)
	up := startTCPUpstream(t, func(c net.Conn) {
		if _, err := readDNSFrame(c); err != nil {
			return
		}
		received <- time.Now()
		io.Copy(io.Discard, c)
	})
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		select {
		case <-time.After(dialDelay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		var d net.Dialer
		return d.DialContext(ctx, network, address)
	}
	f := startTestDNS(t, up, slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1, tcpDeadline: deadline, dial: dial})
	defer f.Close()

	start := time.Now()
	c := dnsTCPConn(t, f, "slow")
	c.SetReadDeadline(time.Now().Add(deadline + 2*time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("silent connection delivered data")
	}
	elapsed := time.Since(start)
	var receivedAt time.Time
	select {
	case receivedAt = <-received:
	default:
		t.Fatalf("upstream never received the query: the dial did not connect before the %v deadline", deadline)
	}
	// The query reached the upstream after the dial delay and before the
	// deadline, so the copy phase ran with the remaining budget.
	if d := receivedAt.Sub(start); d < dialDelay-50*time.Millisecond || d >= deadline {
		t.Fatalf("upstream received the query after %v, want within [%v, %v)", d, dialDelay, deadline)
	}
	// Without the shared deadline the copy phase would start a fresh budget
	// after the dial and end at dialDelay+deadline.
	if elapsed < deadline-50*time.Millisecond {
		t.Fatalf("connection ended after %v, before the %v deadline", elapsed, deadline)
	}
	if elapsed > deadline+dialDelay/2 {
		t.Fatalf("connection ended after %v: the dial time did not count against the %v deadline", elapsed, deadline)
	}
	requireTCPSlotFreeAfterDial(t, f)
}

// TestDNSForwarderDialFailedBeforeConnectNeverForwards is the control for
// TestDNSForwarderSlowDialCountsAgainstDeadline: a dial that is still pending
// at the deadline ends the guest connection at the same time as a successful
// slow dial does, so only the upstream receipt tells the two apart. Here the
// upstream must see no query.
func TestDNSForwarderDialFailedBeforeConnectNeverForwards(t *testing.T) {
	const deadline = 600 * time.Millisecond
	received := make(chan struct{}, 1)
	up := startTCPUpstream(t, func(c net.Conn) {
		if _, err := readDNSFrame(c); err == nil {
			received <- struct{}{}
		}
		io.Copy(io.Discard, c)
	})
	// The dial never connects: it waits for the admission deadline.
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	f := startTestDNS(t, up, slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1, tcpDeadline: deadline, dial: dial})
	defer f.Close()

	start := time.Now()
	c := dnsTCPConn(t, f, "never")
	c.SetReadDeadline(time.Now().Add(deadline + 2*time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("connection with a failed dial delivered data")
	}
	elapsed := time.Since(start)
	if elapsed < deadline-50*time.Millisecond {
		t.Fatalf("connection ended after %v, before the %v deadline", elapsed, deadline)
	}
	requireTCPSlotFreeAfterDial(t, f)
	select {
	case <-received:
		t.Fatal("upstream received a query although the dial never connected")
	default:
	}
}

// requireTCPSlotFreeAfterDial waits until the one TCP slot of f is free.
func requireTCPSlotFreeAfterDial(t *testing.T, f *DNSForwarder) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(f.tcpSlots) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("tcp slot was not released")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDNSForwarderFailedDialReleasesSlot(t *testing.T) {
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		return nil, errors.New("dial refused")
	}
	f := startTestDNS(t, "127.0.0.1:1", slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1, dial: dial})
	defer f.Close()

	c := dnsTCPConn(t, f, "refused")
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	// The forwarder closes with the query unread, so the guest sees a reset or EOF.
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("guest connection stayed open after a failed dial: %v", err)
	}
	requireTCPSlotFreeAfterDial(t, f)
}

// requireClosedWithin fails unless done closes within d.
func requireClosedWithin(t *testing.T, what string, done <-chan struct{}, d time.Duration) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s did not finish within %v", what, d)
	}
}

func TestDNSForwarderCloseEndsSilentUpstreamConn(t *testing.T) {
	const query = "silent"
	// The default 30-second deadline stays in place: Close must end the
	// connection long before it.
	upstreamReceived := make(chan struct{})
	upstreamEOF := make(chan struct{})
	up := startTCPUpstream(t, func(c net.Conn) {
		frame, err := readDNSFrame(c)
		if err != nil || string(frame) != query {
			return
		}
		close(upstreamReceived)
		// Silent upstream: wait for the forwarder to close its side.
		io.Copy(io.Discard, c)
		close(upstreamEOF)
	})
	f := startTestDNS(t, up, slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1})
	startClose := registerDNSShutdown(t, f.Close, 3*time.Second, nil)

	c := dnsTCPConn(t, f, query)
	requireClosedWithin(t, "upstream query", upstreamReceived, 5*time.Second)
	start := time.Now()
	requireClosedWithin(t, "Close", startClose(), 3*time.Second)
	t.Logf("Close returned after %v", time.Since(start))
	requireClosedWithin(t, "upstream EOF", upstreamEOF, 2*time.Second)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("guest connection stayed open after Close: %v", err)
	}
	if n := len(f.tcpSlots); n != 0 {
		t.Fatalf("tcp slots in use after Close: %d", n)
	}
}

func TestDNSForwarderCloseEndsBlockedDial(t *testing.T) {
	dialing := make(chan struct{})
	var once sync.Once
	// The dial blocks until its context ends, like a connect to an address
	// that never answers.
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		once.Do(func() { close(dialing) })
		<-ctx.Done()
		return nil, ctx.Err()
	}
	f := startTestDNS(t, "127.0.0.1:1", slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1, dial: dial})
	startClose := registerDNSShutdown(t, f.Close, 3*time.Second, nil)

	c := dnsTCPConn(t, f, "blocked")
	requireClosedWithin(t, "dial start", dialing, 5*time.Second)
	requireClosedWithin(t, "Close", startClose(), 3*time.Second)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("guest connection stayed open after Close: %v", err)
	}
	if n := len(f.tcpSlots); n != 0 {
		t.Fatalf("tcp slots in use after Close: %d", n)
	}
}

func TestDNSForwarderCloseDuringDialEndsUpstreamConn(t *testing.T) {
	// The dial finishes while Close runs: the upstream connection that it
	// returns must still be closed.
	upstreamEOF := make(chan struct{})
	up := startTCPUpstream(t, func(c net.Conn) {
		io.Copy(io.Discard, c)
		close(upstreamEOF)
	})
	dialing := make(chan struct{})
	finish := make(chan struct{})
	var finishOnce sync.Once
	release := func() { finishOnce.Do(func() { close(finish) }) }
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		close(dialing)
		<-finish
		// Ignore ctx on purpose: a dial can succeed just as Close cancels it.
		var d net.Dialer
		return d.DialContext(context.Background(), network, address)
	}
	f := startTestDNS(t, up, slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1, dial: dial})
	startClose := registerDNSShutdown(t, f.Close, 3*time.Second, release)

	c := dnsTCPConn(t, f, "late")
	requireClosedWithin(t, "dial start", dialing, 5*time.Second)
	done := startClose()
	// Wait until Close has cancelled the forwarder context, then let the dial
	// return a live connection.
	deadline := time.Now().Add(5 * time.Second)
	for f.ctx.Err() == nil {
		if time.Now().After(deadline) {
			t.Fatal("Close did not cancel the forwarder context")
		}
		time.Sleep(time.Millisecond)
	}
	release()
	requireClosedWithin(t, "Close", done, 3*time.Second)
	requireClosedWithin(t, "upstream EOF", upstreamEOF, 2*time.Second)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("guest connection stayed open after Close: %v", err)
	}
}

// syncBuffer is a log sink that tests read while the forwarder writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// socketErrorRecords returns the retry log records of one transport.
func (b *syncBuffer) socketErrorRecords(transport DNSTransport) []map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(b.buf.String(), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if rec["level"] == "ERROR" && rec["transport"] == string(transport) {
			out = append(out, rec)
		}
	}
	return out
}

// waitForSocketError waits until a retry record of the transport satisfies
// match (nil matches every record).
func waitForSocketError(t *testing.T, logs *syncBuffer, transport DNSTransport, timeout time.Duration, match func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		for _, rec := range logs.socketErrorRecords(transport) {
			if match == nil || match(rec) {
				return rec
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no matching %s retry record within %v: %v", transport, timeout, logs.socketErrorRecords(transport))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDNSForwarderTCPSurvivesAcceptError(t *testing.T) {
	up := startGatedUpstream(t)
	up.open()
	logs := &syncBuffer{}
	f := startTestDNS(t, up.addr, slog.New(slog.NewJSONHandler(logs, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1})
	defer f.Close()

	// An expired deadline makes Accept fail with a timeout error, like a
	// transient accept failure; the listener itself stays open.
	if err := f.tcp.SetDeadline(time.Now()); err != nil {
		t.Fatal(err)
	}
	rec := waitForSocketError(t, logs, DNSTransportTCP, 5*time.Second, nil)
	if rec["error"] == nil || rec["retry_in"] == nil {
		t.Fatalf("retry record lacks error or retry_in: %v", rec)
	}
	if err := f.tcp.SetDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}

	c := dnsTCPConn(t, f, "again")
	requireDNSAnswer(t, c, "again")
}

func TestDNSForwarderUDPSurvivesReadError(t *testing.T) {
	up := startGatedUpstream(t)
	up.open()
	logs := &syncBuffer{}
	f := startTestDNS(t, up.addr, slog.New(slog.NewJSONHandler(logs, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1})
	defer f.Close()

	if err := f.udp.SetReadDeadline(time.Now()); err != nil {
		t.Fatal(err)
	}
	rec := waitForSocketError(t, logs, DNSTransportUDP, 5*time.Second, nil)
	if rec["error"] == nil || rec["retry_in"] == nil {
		t.Fatalf("retry record lacks error or retry_in: %v", rec)
	}
	if err := f.udp.SetReadDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}

	// The loop answers again once its back-off wait ends.
	c := dnsUDPQuery(t, f, "again")
	buf := make([]byte, 64)
	if n, err := c.Read(buf); err != nil || string(buf[:n]) != "ok:again" {
		t.Fatalf("udp answer after the error %q %v", buf[:n], err)
	}
}

func TestDNSForwarderCloseDuringBackoff(t *testing.T) {
	up := startGatedUpstream(t)
	up.open()
	logs := &syncBuffer{}
	f := startTestDNS(t, up.addr, slog.New(slog.NewJSONHandler(logs, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1})
	startClose := registerDNSShutdown(t, f.Close, 2*time.Second, nil)

	// Both loops fail on every call, so their back-off reaches its maximum.
	f.tcp.SetDeadline(time.Now())
	f.udp.SetReadDeadline(time.Now())
	waitForSocketError(t, logs, DNSTransportTCP, 10*time.Second, isCappedDNSRetry)
	waitForSocketError(t, logs, DNSTransportUDP, 10*time.Second, isCappedDNSRetry)

	// Both loops now sleep for about a second. Close must end them within
	// its bound. TestDNSForwarderRetryServeCancelsPendingWait checks on a
	// virtual clock that cancellation ends the pending wait itself.
	requireClosedWithin(t, "Close during back-off", startClose(), 2*time.Second)
	// No retry record after Close, even after a full back-off period.
	n := len(logs.socketErrorRecords(DNSTransportTCP)) + len(logs.socketErrorRecords(DNSTransportUDP))
	time.Sleep(dnsServeBackoffMax + 200*time.Millisecond)
	if m := len(logs.socketErrorRecords(DNSTransportTCP)) + len(logs.socketErrorRecords(DNSTransportUDP)); m != n {
		t.Fatalf("retry records after Close: %d before, %d after", n, m)
	}
}

// retryServe must end a pending back-off wait as soon as the forwarder context
// ends, not when the delay has run out. The test runs on a virtual clock, so a
// wait that ignores cancellation either stays pending or ends only after the
// capped delay has passed on that clock. Both fail it.
func TestDNSForwarderRetryServeCancelsPendingWait(t *testing.T) {
	for _, transport := range []DNSTransport{DNSTransportTCP, DNSTransportUDP} {
		t.Run(string(transport), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				logs := &syncBuffer{}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				f := &DNSForwarder{
					logger: slog.New(slog.NewJSONHandler(logs, nil)),
					closed: make(chan struct{}),
					ctx:    ctx,
					cancel: cancel,
				}
				// Advance the back-off to its cap, so the pending wait is the
				// longest one (at least 800 ms with jitter).
				r := &dnsServeRetry{b: backoff.Backoff{Min: dnsServeBackoffMin, Max: dnsServeBackoffMax}}
				for !r.b.AtMax() {
					r.b.Next()
				}

				result := make(chan bool, 1)
				go func() {
					result <- f.retryServe(transport, errors.New("synthetic transient error"), r)
				}()
				synctest.Wait()

				// The loop logged the error and now waits for the delay.
				records := logs.socketErrorRecords(transport)
				if len(records) != 1 {
					t.Fatalf("%s retry records before cancellation: %v, want 1", transport, records)
				}
				if !isCappedDNSRetry(records[0]) {
					t.Fatalf("%s retry record is not at the capped delay: %v", transport, records[0])
				}
				select {
				case ok := <-result:
					t.Fatalf("retryServe returned %v before cancellation", ok)
				default:
				}

				// Cancellation ends the wait with no virtual time passing.
				before := time.Now()
				cancel()
				synctest.Wait()
				select {
				case ok := <-result:
					if ok {
						t.Fatal("retryServe asked to continue after the forwarder context ended")
					}
				default:
					t.Fatal("retryServe is still waiting after the forwarder context ended")
				}
				if elapsed := time.Since(before); elapsed != 0 {
					t.Fatalf("retryServe ended %v of virtual time after cancellation, want 0", elapsed)
				}
			})
		})
	}
}

// The step before the cap is 640 ms, below the shortest capped delay.
func isCappedDNSRetry(rec map[string]any) bool {
	delay, _ := rec["retry_in"].(float64)
	return time.Duration(delay) >= dnsServeBackoffMax*4/5
}

// At the capped delay, one serve loop logs a retry at most once per
// dnsServeBackoffMax and keeps logging while it fails. The waits are 0.8 to
// 1 second, so a loop without the throttle logs records that are closer than
// that. The test calls retryServe on a virtual clock: each wait lasts exactly
// its delay, so the gaps between the record times do not depend on the host.
func TestDNSForwarderThrottlesCappedRetryLogs(t *testing.T) {
	for _, transport := range []DNSTransport{DNSTransportTCP, DNSTransportUDP} {
		t.Run(string(transport), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				logs := &syncBuffer{}
				f := &DNSForwarder{
					logger: slog.New(slog.NewJSONHandler(logs, nil)),
					closed: make(chan struct{}),
					ctx:    context.Background(),
				}
				// Enough consecutive errors to pass the uncapped steps and
				// then wait at the cap many times.
				r := &dnsServeRetry{b: backoff.Backoff{Min: dnsServeBackoffMin, Max: dnsServeBackoffMax}}
				for range 50 {
					if !f.retryServe(transport, errors.New("synthetic transient error"), r) {
						t.Fatal("retryServe asked to stop an open forwarder")
					}
				}

				var last time.Time
				for _, rec := range logs.socketErrorRecords(transport) {
					if !isCappedDNSRetry(rec) {
						continue
					}
					logged, _ := rec["time"].(string)
					at, err := time.Parse(time.RFC3339Nano, logged)
					if err != nil {
						t.Fatalf("%s retry record has no valid time: %v", transport, rec)
					}
					if !last.IsZero() {
						if gap := at.Sub(last); gap < dnsServeBackoffMax || gap > 2*dnsServeBackoffMax {
							t.Fatalf("%s logged capped retries %v apart, want %v to %v", transport, gap, dnsServeBackoffMax, 2*dnsServeBackoffMax)
						}
					}
					last = at
				}
				// The loop must still log at the end of the run.
				if last.IsZero() || time.Since(last) > 2*dnsServeBackoffMax {
					t.Fatalf("%s stopped logging retries at the cap: %v", transport, logs.socketErrorRecords(transport))
				}
			})
		})
	}
}
