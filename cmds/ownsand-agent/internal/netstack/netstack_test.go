// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/link/ethernet"
	"gvisor.dev/gvisor/pkg/tcpip/network/arp"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
)

// guest is a second gVisor stack that plays the sandbox guest: it sends
// its Ethernet frames over a stream with the length-prefixed framing of the
// guest helper's network tunnel.
type guest struct {
	stack *stack.Stack
	ch    *channel.Endpoint
}

func newGuest(t *testing.T, link netpolicy.Link, mac net.HardwareAddr, conn net.Conn) *guest {
	t.Helper()
	ch := channel.New(256, MTU, tcpip.LinkAddress(mac))
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, arp.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	ctx, cancel := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		conn.Close()
		workers.Wait()
		// Destroy closes the link endpoint and releases packets still queued there.
		s.Destroy()
	})
	if err := s.CreateNIC(1, ethernet.New(ch)); err != nil {
		t.Fatal(err)
	}
	if err := s.AddProtocolAddress(1, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddressWithPrefix{Address: tcpip.AddrFrom4(link.Guest.As4()), PrefixLen: link.Bits},
	}, stack.AddressProperties{}); err != nil {
		t.Fatal(err)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, Gateway: tcpip.AddrFrom4(link.Gateway.As4()), NIC: 1}})
	// Outbound frames: guest stack to the stream.
	workers.Go(func() {
		for {
			pkt := ch.ReadContext(ctx)
			if pkt == nil {
				return
			}
			view := pkt.ToView()
			pkt.DecRef()
			payload := view.AsSlice()
			var hdr [4]byte
			binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
			frame := append(hdr[:], payload...)
			view.Release()
			if _, err := conn.Write(frame); err != nil {
				return
			}
		}
	})
	// Inbound frames: the stream to the guest stack.
	workers.Go(func() {
		var hdr [4]byte
		for {
			if _, err := io.ReadFull(conn, hdr[:]); err != nil {
				return
			}
			frame := make([]byte, binary.BigEndian.Uint32(hdr[:]))
			if _, err := io.ReadFull(conn, frame); err != nil {
				return
			}
			pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(frame)})
			ch.InjectInbound(0, pkt)
			pkt.DecRef()
		}
	})
	return &guest{stack: s, ch: ch}
}

type writeStartedConn struct {
	net.Conn
	started chan struct{}
}

func (c writeStartedConn) Write(p []byte) (int, error) {
	// The peer never reads, so this write can only return when the pipe closes.
	close(c.started)
	return c.Conn.Write(p)
}

func TestGuestCleanupReleasesQueuedPackets(t *testing.T) {
	t.Parallel()

	var g *guest
	if !t.Run("blocked-write", func(t *testing.T) {
		link, err := netpolicy.LinkFor(1)
		if err != nil {
			t.Fatal(err)
		}
		peer, conn := net.Pipe()
		t.Cleanup(func() { peer.Close() })
		started := make(chan struct{})
		g = newGuest(t, link, net.HardwareAddr{2, 0, 0, 0, 0, 1}, writeStartedConn{Conn: conn, started: started})

		enqueue := func() {
			t.Helper()
			pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData([]byte("frame"))})
			defer pkt.DecRef()
			var packets stack.PacketBufferList
			packets.PushBack(pkt)
			if n, err := g.ch.WritePackets(packets); err != nil || n != 1 {
				t.Fatalf("enqueue frame: wrote %d packets, error %v", n, err)
			}
		}
		enqueue()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("outbound worker did not start writing")
		}
		enqueue()
		enqueue()
		if got := g.ch.NumQueued(); got != 2 {
			t.Fatalf("queued packets before cleanup = %d, want 2", got)
		}
	}) {
		return
	}
	if got := g.ch.Drain(); got != 0 {
		t.Errorf("queued packet references left after guest cleanup = %d, want 0", got)
	}
}

func (g *guest) dial(ctx context.Context, addr string) (net.Conn, error) {
	ap := netip.MustParseAddrPort(addr)
	return gonet.DialContextTCP(ctx, g.stack, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(ap.Addr().As4()), Port: ap.Port()}, ipv4.ProtocolNumber)
}

func requireTCPReset(t *testing.T, scenario string, conn net.Conn, err error) {
	t.Helper()
	if err == nil {
		if conn != nil {
			conn.Close()
		}
		t.Fatalf("%s: TCP dial succeeded with %T, want connection refusal", scenario, conn)
	}

	// gonet keeps only the text of the gVisor error in the cause.
	want := (&tcpip.ErrConnectionRefused{}).String()
	opErr, ok := errors.AsType[*net.OpError](err)
	if !ok || opErr.Op != "connect" || opErr.Net != "tcp" || opErr.Err == nil || opErr.Err.Error() != want {
		t.Fatalf("%s: TCP dial returned %v (%T), want TCP connect error %q", scenario, err, err, want)
	}
}

// TestNetworkForwardsAllowedAndBlocksPolicyDestinations runs a guest stack
// against a sandbox network over the stream framing: a TCP connection to
// an allowed public address reaches the host dialer, and connections to
// blocked destinations on the guest link are reset without a host dial.
func TestNetworkForwardsAllowedAndBlocksPolicyDestinations(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	filter := netpolicy.NewFilter(logger)
	filter.SetRoutesForTest(func() ([]netpolicy.Route, []netip.Prefix, error) {
		return []netpolicy.Route{{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Interface: "en0"}},
			[]netip.Prefix{netip.MustParsePrefix("198.51.100.7/24")}, nil
	})
	if err := filter.Refresh(); err != nil {
		t.Fatal(err)
	}
	link, _ := netpolicy.LinkFor(1)
	mac, _ := RandomMAC()
	dials := make(chan string, 8)
	n, err := New(Options{SandboxID: "test", Link: link, GuestMAC: mac, Filter: filter, Logger: logger,
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			dials <- address
			if address == "203.0.113.10:80" {
				var d net.Dialer
				return d.DialContext(ctx, network, echo.Addr().String())
			}
			return nil, errors.New("unexpected dial")
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	agentSide, guestSide := net.Pipe()
	go n.Serve(context.Background(), agentSide, FramingLengthPrefixed)
	g := newGuest(t, link, mac, guestSide)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := g.dial(ctx, "203.0.113.10:80")
	if err != nil {
		t.Fatalf("dial allowed destination: %v", err)
	}
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo %q %v", buf, err)
	}
	c.Close()
	if got := <-dials; got != "203.0.113.10:80" {
		t.Fatalf("host dial %q", got)
	}

	// gVisor skips the guest gateway for loopback and drops loopback packets
	// on the agent's Ethernet interface. Check the loopback rule directly.
	if filter.Allows(netip.MustParseAddr("127.0.0.1")) {
		t.Fatal("network policy allowed 127.0.0.1")
	}

	for _, blocked := range []string{"192.168.1.1:80", "100.64.0.1:80", "10.1.2.3:443", "198.51.100.7:22", "198.51.100.99:80", "169.254.169.254:80"} {
		blockedCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		c, err := g.dial(blockedCtx, blocked)
		cancel()
		requireTCPReset(t, blocked, c, err)
	}
	select {
	case got := <-dials:
		t.Fatalf("host dialed blocked destination %s", got)
	default:
	}
}

type closeRecorder struct{ closed chan struct{} }

func (c *closeRecorder) Close() error {
	select {
	case <-c.closed:
	default:
		close(c.closed)
	}
	return nil
}

// Close ends a forwarded connection even if its peer stays open.
// A flow offered after Close gets its connections closed.
func TestNetworkCloseEndsEveryFlow(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	filter := netpolicy.NewFilter(logger)
	filter.SetRoutesForTest(func() ([]netpolicy.Route, []netip.Prefix, error) {
		return []netpolicy.Route{{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Interface: "en0"}}, nil, nil
	})
	if err := filter.Refresh(); err != nil {
		t.Fatal(err)
	}
	// The host side accepts and never writes or closes. The test takes the
	// accepted connection to confirm that the relay is active.
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted, stopSilent := serveSilentTCP(silent, 16)
	t.Cleanup(stopSilent)
	link, _ := netpolicy.LinkFor(1)
	mac, _ := RandomMAC()
	n, err := New(Options{SandboxID: "test", Link: link, GuestMAC: mac, Filter: filter, Logger: logger,
		dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, silent.Addr().String())
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Close)
	agentSide, guestSide := net.Pipe()
	go n.Serve(context.Background(), agentSide, FramingLengthPrefixed)
	g := newGuest(t, link, mac, guestSide)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := g.dial(ctx, "203.0.113.10:80")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()

	// The guest handshake can finish before the TCP relay registers with the
	// network. Move one byte across the relay, then leave the peer idle, so
	// that Close runs while a relay is active.
	var hostConn net.Conn
	select {
	case hostConn = <-accepted:
	case <-ctx.Done():
		t.Fatalf("host did not accept the TCP connection: %v", ctx.Err())
	}
	// The test owns the received socket. Close it on every exit path; the
	// peer stays open until then, so Close below runs with an idle peer.
	defer hostConn.Close()
	deadline, _ := ctx.Deadline()
	_ = c.SetWriteDeadline(deadline)
	_ = hostConn.SetReadDeadline(deadline)
	if _, err := c.Write([]byte("x")); err != nil {
		t.Fatalf("write to TCP relay: %v", err)
	}
	var buf [1]byte
	if _, err := io.ReadFull(hostConn, buf[:]); err != nil || buf[0] != 'x' {
		t.Fatalf("read from TCP relay = %q, %v, want x", buf[:], err)
	}
	_ = hostConn.SetReadDeadline(time.Time{})

	done := make(chan struct{})
	go func() { n.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return while a forwarded connection was open")
	}

	a, b := &closeRecorder{closed: make(chan struct{})}, &closeRecorder{closed: make(chan struct{})}
	ran := false
	if n.startProxy(nil, nil, func() { ran = true }, a, b) {
		t.Fatal("startProxy started a flow on a closed network")
	}
	for _, r := range []*closeRecorder{a, b} {
		select {
		case <-r.closed:
		default:
			t.Fatal("startProxy left a connection of a refused flow open")
		}
	}
	if ran {
		t.Fatal("startProxy ran the relay of a refused flow")
	}
}

// gatedTunnelRead holds a frame that has already been read from the tunnel.
// Closing the tunnel must still allow Serve to finish processing that frame.
type gatedTunnelRead struct {
	net.Conn
	frameReady   chan struct{}
	releaseFrame chan bool
}

func (c *gatedTunnelRead) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err == nil {
		close(c.frameReady)
		if !<-c.releaseFrame {
			return 0, net.ErrClosed
		}
	}
	return n, err
}

func TestNetworkCloseWaitsForServe(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		n := newTestNetwork(t, flowLimits{}, nil, nil)
		agentSide, guestSide := net.Pipe()
		defer guestSide.Close()
		conn := &gatedTunnelRead{Conn: agentSide, frameReady: make(chan struct{}), releaseFrame: make(chan bool)}
		defer close(conn.releaseFrame)
		serveDone := make(chan error, 1)
		go func() { serveDone <- n.Serve(t.Context(), conn, FramingLengthPrefixed) }()

		frame := make([]byte, 4+header.EthernetMinimumSize+header.ARPSize)
		binary.BigEndian.PutUint32(frame, uint32(len(frame)-4))
		header.Ethernet(frame[4:]).Encode(&header.EthernetFields{
			SrcAddr: tcpip.LinkAddress(n.opts.GuestMAC),
			DstAddr: header.EthernetBroadcastAddress,
			Type:    header.ARPProtocolNumber,
		})
		request := header.ARP(frame[4+header.EthernetMinimumSize:])
		request.SetIPv4OverEthernet()
		request.SetOp(header.ARPRequest)
		guestIP, gatewayIP := n.opts.Link.Guest.As4(), n.opts.Link.Gateway.As4()
		copy(request.HardwareAddressSender(), n.opts.GuestMAC)
		copy(request.ProtocolAddressSender(), guestIP[:])
		copy(request.ProtocolAddressTarget(), gatewayIP[:])
		guestDone := make(chan struct{})
		go func() {
			defer close(guestDone)
			for {
				if _, err := guestSide.Write(frame); err != nil {
					return
				}
			}
		}()
		<-conn.frameReady

		closeDone := make(chan struct{})
		go func() { n.Close(); close(closeDone) }()
		synctest.Wait()
		select {
		case <-guestDone:
		default:
			t.Fatal("Close did not close the tunnel")
		}
		select {
		case <-closeDone:
			t.Fatal("Close returned while Serve still had a frame to deliver")
		default:
		}

		conn.releaseFrame <- true
		if err := <-serveDone; err != nil {
			t.Fatalf("Serve returned %v on network shutdown", err)
		}
		<-closeDone
	})
}

func TestNetworkCloseRejectsLateServe(t *testing.T) {
	t.Parallel()
	n := newTestNetwork(t, flowLimits{}, nil, nil)
	n.Close()

	agentSide, guestSide := net.Pipe()
	defer agentSide.Close()
	defer guestSide.Close()
	if err := guestSide.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := n.Serve(ctx, agentSide, FramingLengthPrefixed); err != nil {
		t.Fatalf("Serve after Close returned %v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("Serve after Close waited for context cancellation")
	}
	if _, err := guestSide.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("guest read after late Serve: %v, want EOF", err)
	}
}

func TestNetworkServeReconnectsAfterCancellation(t *testing.T) {
	t.Parallel()
	n := newTestNetwork(t, flowLimits{}, nil, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	agentSide, guestSide := net.Pipe()
	defer guestSide.Close()
	serveDone := make(chan error, 1)
	go func() { serveDone <- n.Serve(ctx, agentSide, FramingLengthPrefixed) }()

	// Send an incomplete length prefix so Serve is reading when canceled.
	if err := guestSide.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := guestSide.Write([]byte{0}); err != nil {
		t.Fatalf("write partial frame: %v", err)
	}
	cancel()
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("Serve returned %v on caller cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return on caller cancellation")
	}
	if _, err := guestSide.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("guest read after cancellation: %v, want EOF", err)
	}

	reconnected, peer := net.Pipe()
	peer.Close()
	if err := n.Serve(t.Context(), reconnected, FramingLengthPrefixed); !errors.Is(err, io.EOF) {
		t.Fatalf("Serve on reconnected tunnel returned %v, want EOF", err)
	}
}

type trackedTCPConn struct {
	net.Conn
	closes atomic.Int32
}

func (c *trackedTCPConn) Close() error {
	c.closes.Add(1)
	return c.Conn.Close()
}

func awaitTCPShutdownStep(t *testing.T, done <-chan struct{}, step string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", step)
	}
}

// tcpShutdownJoinTimeout bounds how long the cleanup of a shutdown test waits
// for one worker goroutine after it released every fixture gate.
const tcpShutdownJoinTimeout = 5 * time.Second

// tcpShutdownWorkers tracks the goroutines a shutdown test starts. Those tests
// leave through t.Fatalf in awaitTCPShutdownStep when a step times out, which
// skips the joins on the success path. The cleanup registered by
// newTCPShutdownWorkers runs on every exit: it releases every fixture gate and
// then waits, with a bounded timeout, for each started worker, so no worker
// outlives the test and reports to a finished testing.T.
type tcpShutdownWorkers struct {
	tb      testing.TB
	timeout time.Duration
	names   []string
	done    []chan struct{}
}

// newTCPShutdownWorkers registers the cleanup right away. A test must create it
// after newLimitedNetwork, because cleanups run last-in first-out and the
// workers have to end before the network cleanup runs. release must be safe to
// call more than once and must unblock every worker the test started.
func newTCPShutdownWorkers(tb testing.TB, release func()) *tcpShutdownWorkers {
	tb.Helper()
	w := &tcpShutdownWorkers{tb: tb, timeout: tcpShutdownJoinTimeout}
	tb.Cleanup(func() {
		release()
		w.join()
	})
	return w
}

// start runs fn in a goroutine that the cleanup waits for. It returns a channel
// that closes when fn returns.
func (w *tcpShutdownWorkers) start(name string, fn func()) <-chan struct{} {
	done := make(chan struct{})
	w.names = append(w.names, name)
	w.done = append(w.done, done)
	go func() {
		defer close(done)
		fn()
	}()
	return done
}

func (w *tcpShutdownWorkers) join() {
	w.tb.Helper()
	timer := time.NewTimer(w.timeout)
	defer timer.Stop()
	for i, done := range w.done {
		select {
		case <-done:
		case <-timer.C:
			// The shared deadline already expired; check the remaining workers
			// without waiting so that the report names every stuck one.
			w.tb.Errorf("worker goroutine %q did not finish within %s after the fixture gates were released", w.names[i], w.timeout)
			for j := i + 1; j < len(w.done); j++ {
				select {
				case <-w.done[j]:
				default:
					w.tb.Errorf("worker goroutine %q did not finish within %s after the fixture gates were released", w.names[j], w.timeout)
				}
			}
			return
		}
	}
}

func assertPendingTCPClosed(t *testing.T, n *Network, host *trackedTCPConn, peer *net.TCPConn) {
	t.Helper()
	if got := host.closes.Load(); got != 1 {
		t.Fatalf("host socket close calls = %d, want 1", got)
	}
	if got := n.limiter.inUse(TransportTCP); got != 0 {
		t.Fatalf("TCP slots in use after Close = %d, want 0", got)
	}
	if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("peer read after Close: %v, want EOF", err)
	}
}

func TestNetworkCloseWaitsForTCPDialResult(t *testing.T) {
	host, peer := tcpLoopbackPair(t)
	out := &trackedTCPConn{Conn: host}
	started := make(chan struct{})
	canceled := make(chan struct{})
	dialResult := make(chan struct{})
	returnDial := sync.OnceFunc(func() { close(dialResult) })
	n, g := newLimitedNetwork(t, flowLimits{maxTCPConns: 1}, nil,
		func(ctx context.Context, _, _ string) (net.Conn, error) {
			close(started)
			<-ctx.Done()
			close(canceled)
			<-dialResult
			return out, nil
		})
	warmUp(t, g)
	ctx, cancel := context.WithCancel(context.Background())
	workers := newTCPShutdownWorkers(t, func() {
		returnDial()
		cancel()
	})
	workers.start("guest dial", func() {
		if c, err := g.dial(ctx, "203.0.113.10:80"); err == nil {
			c.Close()
			t.Error("guest connected despite shutdown during the dial")
		}
	})
	awaitTCPShutdownStep(t, started, "host dial")

	closed := workers.start("network Close", n.Close)
	awaitTCPShutdownStep(t, canceled, "host dial cancellation")
	select {
	case <-closed:
		t.Fatal("Close returned before the canceled dial reported its socket")
	case <-time.After(100 * time.Millisecond):
	}
	returnDial()
	awaitTCPShutdownStep(t, closed, "network shutdown")
	assertPendingTCPClosed(t, n, out, peer)
}

// cleanupRecorder stands in for testing.T so a test can run the cleanup of
// tcpShutdownWorkers, as an early t.Fatalf exit would, and inspect its report.
// Embedding testing.TB satisfies the interface; only the methods the helper
// uses are implemented.
type cleanupRecorder struct {
	testing.TB
	cleanups []func()
	errs     []string
}

func (*cleanupRecorder) Helper() {}

func (r *cleanupRecorder) Cleanup(f func()) { r.cleanups = append(r.cleanups, f) }

func (r *cleanupRecorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

func (r *cleanupRecorder) runCleanups() {
	for i := len(r.cleanups) - 1; i >= 0; i-- {
		r.cleanups[i]()
	}
}

func TestTCPShutdownWorkersJoinOnEarlyExit(t *testing.T) {
	t.Parallel()
	rec := &cleanupRecorder{TB: t}
	gate := make(chan struct{})
	released := atomic.Bool{}
	workers := newTCPShutdownWorkers(rec, func() {
		released.Store(true)
		close(gate)
	})
	var finished atomic.Int32
	for _, name := range []string{"first", "second"} {
		workers.start(name, func() {
			<-gate
			finished.Add(1)
		})
	}
	// The test body "exits early" here without joining anything.
	rec.runCleanups()
	if !released.Load() {
		t.Fatal("cleanup did not release the fixture gates")
	}
	if got := finished.Load(); got != 2 {
		t.Fatalf("workers finished before cleanup returned = %d, want 2", got)
	}
	if len(rec.errs) != 0 {
		t.Fatalf("cleanup reported %v for workers that finished", rec.errs)
	}
}

func TestTCPShutdownWorkersReportStuckWorker(t *testing.T) {
	t.Parallel()
	rec := &cleanupRecorder{TB: t}
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	workers := newTCPShutdownWorkers(rec, func() {})
	workers.timeout = 50 * time.Millisecond
	workers.start("stuck worker", func() { <-stuck })
	workers.start("quick worker", func() {})
	rec.runCleanups()
	if len(rec.errs) != 1 || !strings.Contains(rec.errs[0], `"stuck worker"`) {
		t.Fatalf("cleanup report = %v, want one diagnostic naming the stuck worker", rec.errs)
	}
}

type gatedTCPRequest struct {
	create func()
	reset  bool
}

func (*gatedTCPRequest) ID() stack.TransportEndpointID {
	return stack.TransportEndpointID{LocalAddress: tcpip.AddrFrom4([4]byte{203, 0, 113, 10}), LocalPort: 80}
}

func (r *gatedTCPRequest) CreateEndpoint(*waiter.Queue) (tcpip.Endpoint, tcpip.Error) {
	r.create()
	return nil, &tcpip.ErrConnectionAborted{}
}

func (r *gatedTCPRequest) Complete(reset bool) { r.reset = reset }

func TestNetworkCloseReleasesTCPAwaitingHandshake(t *testing.T) {
	host, peer := tcpLoopbackPair(t)
	out := &trackedTCPConn{Conn: host}
	var dials atomic.Int32
	n, _ := newLimitedNetwork(t, flowLimits{maxTCPConns: 1}, nil,
		func(context.Context, string, string) (net.Conn, error) {
			if dials.Add(1) != 1 {
				return nil, errors.New("unexpected second host dial")
			}
			return out, nil
		})
	handshakeStarted := make(chan struct{})
	handshakeResult := make(chan struct{})
	resumeHandshake := sync.OnceFunc(func() { close(handshakeResult) })
	workers := newTCPShutdownWorkers(t, resumeHandshake)
	r := &gatedTCPRequest{create: func() {
		close(handshakeStarted)
		<-handshakeResult
	}}
	forwarded := workers.start("guest handshake forwardTCP", func() { n.forwardTCP(r) })
	awaitTCPShutdownStep(t, handshakeStarted, "guest handshake")

	closed := workers.start("network Close", n.Close)
	awaitTCPShutdownStep(t, closed, "network shutdown while the handshake is blocked")
	assertPendingTCPClosed(t, n, out, peer)

	refused := &gatedTCPRequest{create: func() { t.Error("guest handshake started after shutdown") }}
	n.forwardTCP(refused)
	if !refused.reset || dials.Load() != 1 {
		t.Fatalf("TCP request after Close: reset = %t, host dials = %d, want true and 1", refused.reset, dials.Load())
	}
	resumeHandshake()
	awaitTCPShutdownStep(t, forwarded, "guest handshake cleanup")
	assertPendingTCPClosed(t, n, out, peer)
}

// peerUDPConn is a loopback UDP socket that sends every datagram to one fixed
// peer address. It stands for a connected socket without calling connect, so
// it needs no port to be released and re-bound, and it works the same on every
// platform. Reads, deadlines and Close come from the embedded socket.
type peerUDPConn struct {
	*net.UDPConn
	peer *net.UDPAddr
}

func (c *peerUDPConn) Write(b []byte) (int, error) { return c.WriteToUDP(b, c.peer) }

func (c *peerUDPConn) RemoteAddr() net.Addr { return c.peer }

// udpPair returns two loopback UDP sockets that send to each other. Both
// sockets stay bound to the port the system assigned them, and a cleanup
// registered right after each bind closes them, also when the setup fails.
func udpPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	bind := func() *net.UDPConn {
		t.Helper()
		c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	a, b := bind(), bind()
	return &peerUDPConn{UDPConn: a, peer: b.LocalAddr().(*net.UDPAddr)},
		&peerUDPConn{UDPConn: b, peer: a.LocalAddr().(*net.UDPAddr)}
}

// A UDP flow whose datagrams go one way stays open while that direction is
// active, and ends after the idle time without traffic in either direction.
func TestProxyUDPIdleCountsBothDirections(t *testing.T) {
	guest, in := udpPair(t)
	out, host := udpPair(t)
	const idle = 300 * time.Millisecond
	ended := make(chan struct{})
	go func() { proxyUDP(in, out, idle); close(ended) }()

	received := make(chan struct{}, 64)
	go func() {
		buf := make([]byte, 16)
		for {
			if _, err := host.Read(buf); err != nil {
				return
			}
			received <- struct{}{}
		}
	}()
	// Send guest-to-host only, for about three idle periods.
	for i := 0; i < 15; i++ {
		if _, err := guest.Write([]byte("ping")); err != nil {
			t.Fatal(err)
		}
		select {
		case <-received:
		case <-time.After(time.Second):
			t.Fatalf("datagram %d was not relayed: the flow ended while it was active", i)
		}
		time.Sleep(60 * time.Millisecond)
	}
	select {
	case <-ended:
		t.Fatal("the flow ended while one direction was active")
	default:
	}
	select {
	case <-ended:
	case <-time.After(5 * idle):
		t.Fatal("the flow did not end after the idle time")
	}
}

// fakeElapsed is an elapsed-time source that a test advances by hand. It
// stands for the monotonic clock: a wall-clock step does not change it.
type fakeElapsed struct{ now atomic.Int64 }

func (f *fakeElapsed) elapsed() time.Duration  { return time.Duration(f.now.Load()) }
func (f *fakeElapsed) advance(d time.Duration) { f.now.Add(int64(d)) }

// The idle time of a flow counts elapsed time since the latest datagram in
// either direction and ends after the configured idle time without traffic.
func TestIdleTimerExpiresAfterIdleWithoutTraffic(t *testing.T) {
	const idle = 90 * time.Second
	clock := &fakeElapsed{}
	timer := newIdleTimer(idle, clock.elapsed)
	clock.advance(idle - time.Nanosecond)
	if timer.remaining() <= 0 {
		t.Fatal("the flow ended before the idle time passed")
	}
	clock.advance(time.Nanosecond)
	if timer.remaining() > 0 {
		t.Fatal("the flow stayed open after the idle time passed")
	}
}

// Every datagram moves the shared deadline; a datagram from either goroutine
// uses the same timer.
func TestIdleTimerTouchMovesDeadline(t *testing.T) {
	const idle = 90 * time.Second
	clock := &fakeElapsed{}
	timer := newIdleTimer(idle, clock.elapsed)
	for i := 0; i < 5; i++ {
		clock.advance(idle - time.Second)
		timer.touch()
		if got := timer.remaining(); got != idle {
			t.Fatalf("remaining after a datagram = %v, want %v", got, idle)
		}
	}
	clock.advance(idle)
	if timer.remaining() > 0 {
		t.Fatal("the flow stayed open after the idle time without traffic")
	}
}

// The flow idle time follows only the injected elapsed source, which stands
// for the monotonic clock: a wall-clock step, forward or backward, changes
// neither the elapsed time nor the idle lifetime. Real time passes here while
// the fake elapsed time stays still, so the flow must stay open; a datagram
// after a partial advance moves the deadline for both directions; and the flow
// ends once the elapsed time passes the idle time without traffic.
func TestProxyUDPIdleFollowsElapsedSource(t *testing.T) {
	guest, in := udpPair(t)
	out, host := udpPair(t)
	const idle = 200 * time.Millisecond
	clock := &fakeElapsed{}
	ended := make(chan struct{})
	go func() { proxyUDPWithClock(in, out, idle, clock.elapsed); close(ended) }()

	relayed := func(src, dst net.Conn, what string) {
		t.Helper()
		if _, err := src.Write([]byte("ping")); err != nil {
			t.Fatal(err)
		}
		_ = dst.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 16)
		if _, err := dst.Read(buf); err != nil {
			t.Fatalf("%s datagram was not relayed: %v", what, err)
		}
	}
	// Real time passes for several idle periods with a still elapsed clock.
	time.Sleep(3 * idle)
	select {
	case <-ended:
		t.Fatal("the flow ended although no elapsed time passed")
	default:
	}
	// Both directions refresh the shared deadline.
	clock.advance(idle - time.Millisecond)
	relayed(guest, host, "guest-to-host")
	clock.advance(idle - time.Millisecond)
	relayed(host, guest, "host-to-guest")
	time.Sleep(3 * idle)
	select {
	case <-ended:
		t.Fatal("the flow ended although each datagram refreshed the deadline")
	default:
	}
	// Without traffic, the passing elapsed time closes the flow.
	clock.advance(idle)
	select {
	case <-ended:
	case <-time.After(5 * idle):
		t.Fatal("the flow did not end after the idle time without traffic")
	}
}

// The monotonic elapsed source ignores wall-clock steps, because the start
// time keeps its monotonic reading and time.Since uses it.
func TestMonotonicElapsedUsesMonotonicReading(t *testing.T) {
	elapsed := newMonotonicElapsed()
	first := elapsed()
	time.Sleep(5 * time.Millisecond)
	second := elapsed()
	if second <= first || second < 5*time.Millisecond {
		t.Fatalf("elapsed went from %v to %v after 5ms", first, second)
	}
}

// An out-of-order touch from a slower goroutine does not move the recorded
// datagram time backward.
func TestIdleTimerTouchNeverMovesBackward(t *testing.T) {
	clock := &fakeElapsed{}
	timer := newIdleTimer(time.Minute, clock.elapsed)
	clock.advance(10 * time.Second)
	timer.touch()
	clock.now.Store(int64(5 * time.Second))
	timer.touch()
	if got := time.Duration(timer.last.Load()); got != 10*time.Second {
		t.Fatalf("last = %v, want 10s", got)
	}
}

// allowAllFilter returns a filter that allows every public destination (the
// private, loopback and host ranges stay blocked, as in production).
func allowAllFilter(t *testing.T, logger *slog.Logger) *netpolicy.Filter {
	t.Helper()
	filter := netpolicy.NewFilter(logger)
	filter.SetRoutesForTest(func() ([]netpolicy.Route, []netip.Prefix, error) {
		return []netpolicy.Route{{Prefix: netip.MustParsePrefix("0.0.0.0/0"), Interface: "en0"}}, nil, nil
	})
	if err := filter.Refresh(); err != nil {
		t.Fatal(err)
	}
	return filter
}

// newLimitedNetwork starts a sandbox network with the given limits and dial
// and attaches a guest stack to it. The network closes with the test.
func newLimitedNetwork(t *testing.T, limits flowLimits, logger *slog.Logger,
	dial func(ctx context.Context, network, address string) (net.Conn, error)) (*Network, *guest) {
	t.Helper()
	n := newTestNetwork(t, limits, logger, dial)
	agentSide, guestSide := net.Pipe()
	go n.Serve(context.Background(), agentSide, FramingLengthPrefixed)
	return n, newGuest(t, n.opts.Link, n.opts.GuestMAC, guestSide)
}

func newTestNetwork(t *testing.T, limits flowLimits, logger *slog.Logger,
	dial func(ctx context.Context, network, address string) (net.Conn, error)) *Network {
	t.Helper()
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	link, _ := netpolicy.LinkFor(1)
	mac, _ := RandomMAC()
	n, err := New(Options{SandboxID: "test", Link: link, GuestMAC: mac, Filter: allowAllFilter(t, logger),
		Logger: logger, dial: dial, limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Close)
	return n
}

// silentTCPServer accepts connections and never writes. The receiver owns
// each connection it receives. Cleanup closes connections still in the fixture.
func silentTCPServer(t *testing.T) (*net.TCPListener, <-chan net.Conn) {
	t.Helper()
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	accepted, cleanup := serveSilentTCP(ln, 16)
	t.Cleanup(cleanup)
	return ln, accepted
}

func serveSilentTCP(ln net.Listener, capacity int) (<-chan net.Conn, func()) {
	accepted := make(chan net.Conn, capacity)
	stop := make(chan struct{})
	var acceptWorker sync.WaitGroup
	acceptWorker.Go(func() {
		defer close(accepted)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			select {
			case accepted <- c:
			case <-stop:
				c.Close()
				return
			}
		}
	})
	return accepted, func() {
		close(stop)
		ln.Close()
		acceptWorker.Wait()
		for c := range accepted {
			c.Close()
		}
	}
}

type gatedTCPListener struct {
	net.Listener
	accept func() (net.Conn, error)
	closed chan struct{}
}

func (l *gatedTCPListener) Accept() (net.Conn, error) { return l.accept() }

func (l *gatedTCPListener) Close() error {
	defer close(l.closed)
	return l.Listener.Close()
}

func TestSilentTCPServerCleanupClosesPendingConnections(t *testing.T) {
	for _, tc := range []struct {
		name   string
		queued int
	}{
		{name: "late_accept", queued: 0},
		{name: "full_channel", queued: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()

			// Establish real connections before entering the synctest bubble.
			var clients, servers []net.Conn
			for range tc.queued + 1 {
				client, err := net.DialTimeout("tcp", ln.Addr().String(), 5*time.Second)
				if err != nil {
					t.Fatal(err)
				}
				defer client.Close()
				server, err := ln.Accept()
				if err != nil {
					t.Fatal(err)
				}
				defer server.Close()
				clients = append(clients, client)
				servers = append(servers, server)
			}

			synctest.Test(t, func(t *testing.T) {
				pending := make(chan struct{})
				release := make(chan struct{})
				l := &gatedTCPListener{Listener: ln, closed: make(chan struct{})}
				next := 0
				l.accept = func() (net.Conn, error) {
					if next == len(servers) {
						<-l.closed
						return nil, net.ErrClosed
					}
					if next == tc.queued {
						close(pending)
						<-release
					}
					c := servers[next]
					next++
					return c, nil
				}

				accepted, cleanup := serveSilentTCP(l, 1)
				<-pending
				if tc.queued > 0 {
					// Let the worker attempt to publish into the full channel.
					close(release)
				}
				synctest.Wait()
				if got := len(accepted); got != tc.queued {
					t.Errorf("queued sockets = %d, want %d", got, tc.queued)
				}

				cleaned := make(chan struct{})
				go func() {
					cleanup()
					close(cleaned)
				}()
				if tc.queued == 0 {
					synctest.Wait()
					select {
					case <-l.closed:
					default:
						t.Error("cleanup did not close the listener")
					}
					select {
					case <-cleaned:
						t.Error("cleanup returned while Accept still held a socket")
					default:
					}
					close(release)
				}
				synctest.Wait()
				select {
				case <-cleaned:
				default:
					t.Fatal("cleanup did not finish without a receiver")
				}
				select {
				case _, ok := <-accepted:
					if ok {
						t.Error("a socket remained queued after cleanup")
					}
				default:
					t.Error("the accept worker did not close the channel")
				}
			})

			for i, client := range clients {
				if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
					t.Fatal(err)
				}
				var b [1]byte
				if _, err := client.Read(b[:]); err != io.EOF {
					t.Errorf("client %d read after cleanup = %v, want EOF", i, err)
				}
			}
		})
	}
}

func TestSilentTCPServerCleanupPreservesReceivedConnection(t *testing.T) {
	var client, server net.Conn
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if !t.Run("receive", func(fixture *testing.T) {
		ln, accepted := silentTCPServer(fixture)
		var err error
		client, err = (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
		if err != nil {
			fixture.Fatal(err)
		}
		t.Cleanup(func() { client.Close() })
		select {
		case server = <-accepted:
			if server == nil {
				fixture.Fatal("accept worker exited before sending the connection")
			}
		case <-ctx.Done():
			fixture.Fatalf("receive connection: %v", ctx.Err())
		}
	}) {
		return
	}
	defer server.Close()

	deadline, _ := ctx.Deadline()
	if err := client.SetWriteDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := server.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if _, err := io.ReadFull(server, b[:]); err != nil || b[0] != 'x' {
		t.Fatalf("read after cleanup = %q, %v, want x", b[:], err)
	}
}

// udpEchoSink echoes every datagram to its sender.
func udpEchoSink(t *testing.T) *net.UDPConn {
	t.Helper()
	sink, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sink.Close() })
	go func() {
		buf := make([]byte, 64)
		for {
			k, from, err := sink.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = sink.WriteToUDP(buf[:k], from)
		}
	}()
	return sink
}

// routeDial dials the silent TCP server for TCP and the echo sink for UDP and
// counts the host dials of each network.
type routeDial struct {
	tcpAddr, udpAddr string
	tcp, udp         atomic.Int64
	failTCP          atomic.Int64
}

func (d *routeDial) dial(ctx context.Context, network, _ string) (net.Conn, error) {
	var nd net.Dialer
	switch network {
	case "tcp":
		d.tcp.Add(1)
		if d.failTCP.Add(-1) >= 0 {
			return nil, errors.New("dial refused by the test")
		}
		return nd.DialContext(ctx, network, d.tcpAddr)
	case "udp":
		d.udp.Add(1)
		return nd.DialContext(ctx, network, d.udpAddr)
	}
	return nil, errors.New("unexpected network " + network)
}

// warmUp makes the guest resolve the ARP entry of the gateway with a TCP
// connection to a blocked destination, which takes no slot and no dial.
func warmUp(t *testing.T, g *guest) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if c, err := g.dial(ctx, "192.168.1.1:80"); err == nil {
		c.Close()
		t.Fatal("guest connected to a blocked destination")
	}
}

func (g *guest) dialUDP(t *testing.T, addr string) net.Conn {
	t.Helper()
	ap := netip.MustParseAddrPort(addr)
	c, err := gonet.DialUDP(g.stack, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(ap.Addr().As4()), Port: ap.Port()}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// echoed sends one datagram and reports whether the echo arrives within wait.
func echoed(t *testing.T, c net.Conn, wait time.Duration) bool {
	t.Helper()
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(wait))
	buf := make([]byte, 16)
	_, err := c.Read(buf)
	return err == nil
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// With the TCP limit at 2, the third guest connection is reset and makes no
// host dial; after one of the first two ends, a new connection is admitted.
func TestTCPFlowLimit(t *testing.T) {
	srv, accepted := silentTCPServer(t)
	rd := &routeDial{tcpAddr: srv.Addr().String()}
	n, g := newLimitedNetwork(t, flowLimits{maxTCPConns: 2, tcpHalfCloseIdle: 200 * time.Millisecond}, nil, rd.dial)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	a, err := g.dial(ctx, "203.0.113.10:80")
	if err != nil {
		t.Fatalf("first connection: %v", err)
	}
	b, err := g.dial(ctx, "203.0.113.10:80")
	if err != nil {
		t.Fatalf("second connection: %v", err)
	}
	defer b.Close()
	hostA := <-accepted
	t.Cleanup(func() { hostA.Close() })

	rejectedCtx, cancelRejected := context.WithTimeout(context.Background(), 5*time.Second)
	c, err := g.dial(rejectedCtx, "203.0.113.10:80")
	cancelRejected()
	requireTCPReset(t, "connection beyond the TCP flow limit", c, err)
	if got := rd.tcp.Load(); got != 2 {
		t.Fatalf("host dials = %d after the rejected connection, want 2", got)
	}
	if got := n.limiter.inUse(TransportTCP); got != 2 {
		t.Fatalf("TCP slots in use = %d, want 2", got)
	}

	// The guest closes A; the host side sees the end, and once the silent
	// remote side idles out, the slot returns.
	a.Close()
	if err := hostA.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set host socket read deadline: %v", err)
	}
	if n, err := hostA.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("read from host socket: got %d bytes and error %v, want 0 bytes and EOF", n, err)
	}
	waitFor(t, "the TCP slot of the closed connection", func() bool { return n.limiter.inUse(TransportTCP) == 1 })
	d, err := g.dial(ctx, "203.0.113.10:80")
	if err != nil {
		t.Fatalf("connection after a slot returned: %v", err)
	}
	d.Close()
	if got := rd.tcp.Load(); got != 3 {
		t.Fatalf("host dials = %d, want 3", got)
	}
}

// Fill the real gVisor forwarder with stalled dials so the next SYN reaches
// its pending-handshake limit before the application can admit another flow.
func TestTCPForwarderLimit(t *testing.T) {
	t.Parallel()

	logger, records := newCaptureLogger()
	clock := &fakeClock{now: time.Unix(1000, 0)}
	started := make(chan struct{}, maxInFlightTCP+1)
	release := make(chan struct{})
	var failNewDials atomic.Bool
	n, g := newLimitedNetwork(t, flowLimits{}, logger, func(ctx context.Context, _, _ string) (net.Conn, error) {
		select {
		case started <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if failNewDials.Load() {
			return nil, errors.New("dial refused by the test")
		}
		select {
		case <-release:
			return nil, errors.New("dial refused by the test")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	n.limiter.now = clock.Now
	warmUp(t, g)

	const addr = "203.0.113.10:80"
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	var guests sync.WaitGroup
	defer func() {
		cancel()
		guests.Wait()
	}()
	finished := make(chan error, maxInFlightTCP)
	for range maxInFlightTCP {
		guests.Go(func() {
			c, err := g.dial(ctx, addr)
			if err == nil {
				c.Close()
			}
			finished <- err
		})
	}
	for range maxInFlightTCP {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("timed out waiting for the forwarder to fill")
		}
	}

	checkReset := func(scenario, addr string) {
		t.Helper()
		rejectedCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		conn, err := g.dial(rejectedCtx, addr)
		requireTCPReset(t, scenario, conn, err)
	}
	checkReset("policy-blocked connection while the forwarder is full", "192.168.1.1:80")
	if got := capacityRecords(records()); len(got) != 0 {
		t.Fatalf("capacity warnings for a policy-blocked connection: %v", got)
	}
	checkReset("first connection beyond the TCP forwarder limit", addr)
	checkReset("second connection beyond the TCP forwarder limit", addr)
	checkWarnings := func(want int, rejected int64) {
		t.Helper()
		got := capacityRecords(records())
		if len(got) != want {
			t.Fatalf("capacity warnings = %v, want %d", got, want)
		}
		rec := got[want-1]
		if rec.level != slog.LevelWarn || rec.attrs["transport"] != "tcp" ||
			rec.attrs["rejected"] != rejected || rec.attrs["limit"] != int64(maxInFlightTCP) {
			t.Fatalf("unexpected TCP capacity warning: %+v", rec)
		}
	}
	checkWarnings(1, 1)
	clock.advance(flowRejectLogInterval)
	checkReset("connection beyond the TCP forwarder limit after the log interval", addr)
	checkWarnings(2, 2)
	if dials := len(started); dials != 0 {
		t.Fatalf("extra host dials while the forwarder was full = %d, want 0", dials)
	}
	if slots := n.limiter.inUse(TransportTCP); slots != maxInFlightTCP {
		t.Fatalf("TCP slots in use = %d, want %d", slots, maxInFlightTCP)
	}
	t.Logf("at %d stalled dials, three over-cap connections received TCP resets, made no host dial, and logged rejection counts 1 and 2", maxInFlightTCP)

	// One completed dial gives the forwarder and the application room again.
	select {
	case release <- struct{}{}:
	case <-ctx.Done():
		t.Fatal("timed out releasing a stalled dial")
	}
	select {
	case err := <-finished:
		requireTCPReset(t, "released dial", nil, err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for the released dial")
	}
	failNewDials.Store(true)
	checkReset("host dial after a slot returned", addr)
	if dials := len(started); dials != 1 {
		t.Fatalf("host dials after a slot returned = %d, want 1", dials)
	}
}

func TestUDPForwarderPacketReferences(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name       string
		requestNIC tcpip.NICID
		admit      bool
		read       bool
	}{
		{name: "rejected", requestNIC: nicID},
		{name: "endpoint error", requestNIC: nicID + 1, admit: true},
		{name: "first datagram read", requestNIC: nicID, admit: true, read: true},
		{name: "endpoint closed with queued datagram", requestNIC: nicID, admit: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			n, _ := newLimitedNetwork(t, flowLimits{}, nil, nil)
			id := stack.TransportEndpointID{
				LocalAddress:  tcpip.AddrFrom4([4]byte{203, 0, 113, 10}),
				LocalPort:     9000,
				RemoteAddress: tcpip.AddrFrom4(n.opts.Link.Guest.As4()),
				RemotePort:    9001,
			}
			const payload = "first datagram"
			released := false
			pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
				ReserveHeaderBytes: header.IPv4MinimumSize + header.UDPMinimumSize,
				Payload:            buffer.MakeWithData([]byte(payload)),
				OnRelease:          func() { released = true },
			})
			releasePacket := sync.OnceFunc(pkt.DecRef)
			defer releasePacket()
			pkt.NICID = test.requestNIC
			pkt.NetworkProtocolNumber = ipv4.ProtocolNumber
			pkt.RXChecksumValidated = true
			udpLength := header.UDPMinimumSize + len(payload)
			header.UDP(pkt.TransportHeader().Push(header.UDPMinimumSize)).Encode(&header.UDPFields{
				SrcPort: id.RemotePort,
				DstPort: id.LocalPort,
				Length:  uint16(udpLength),
			})
			header.IPv4(pkt.NetworkHeader().Push(header.IPv4MinimumSize)).Encode(&header.IPv4Fields{
				TotalLength: uint16(header.IPv4MinimumSize + udpLength),
				Protocol:    uint8(udp.ProtocolNumber),
				SrcAddr:     id.RemoteAddress,
				DstAddr:     id.LocalAddress,
			})

			var wq waiter.Queue
			var ep tcpip.Endpoint
			defer func() {
				if ep != nil {
					ep.Close()
				}
			}()
			handled := withUDPForwarderRequest(n.stack, id, pkt, func(r *udp.ForwarderRequest) bool {
				if got := pkt.ReadRefs(); got != 2 {
					t.Fatalf("packet references during callback = %d, want 2", got)
				}
				if !test.admit {
					return false
				}
				var err tcpip.Error
				ep, err = r.CreateEndpoint(&wq)
				if test.requestNIC != nicID {
					if err == nil {
						t.Fatal("CreateEndpoint succeeded on an unknown NIC")
					}
					return true
				}
				if err != nil {
					t.Fatalf("CreateEndpoint: %v", err)
				}
				return true
			})
			if handled != test.admit {
				t.Fatalf("handled = %t, want %t", handled, test.admit)
			}
			if got := pkt.ReadRefs(); got != 1 {
				t.Fatalf("packet references after callback = %d, want 1", got)
			}
			releasePacket()
			if !released {
				t.Fatal("packet still referenced after caller released it")
			}
			if ep != nil && ep.Readiness(waiter.EventIn)&waiter.EventIn == 0 {
				t.Fatal("first datagram missing from the endpoint queue")
			}
			if test.read {
				var buf bytes.Buffer
				if _, err := ep.Read(&buf, tcpip.ReadOptions{}); err != nil {
					t.Fatalf("read first datagram: %v", err)
				}
				if got := buf.String(); got != payload {
					t.Fatalf("first datagram = %q, want %q", got, payload)
				}
			}
		})
	}
}

// With the UDP limit at 2, datagrams of a third source port make no host dial
// and the first two flows keep relaying; after a flow ends by idle time, a new
// source port is admitted.
func TestUDPFlowLimit(t *testing.T) {
	sink := udpEchoSink(t)
	rd := &routeDial{udpAddr: sink.LocalAddr().String()}
	logger, records := newCaptureLogger()
	n, g := newLimitedNetwork(t, flowLimits{maxUDPFlows: 2, udpIdle: 1500 * time.Millisecond}, logger, rd.dial)
	warmUp(t, g)

	checkAdmittedFlows := func(stage string) {
		t.Helper()
		if got := rd.udp.Load(); got != 2 {
			t.Fatalf("%s: UDP host dials = %d, want 2", stage, got)
		}
		if got := n.limiter.inUse(TransportUDP); got != 2 {
			t.Fatalf("%s: UDP slots in use = %d, want 2", stage, got)
		}
	}

	c1 := g.dialUDP(t, "203.0.113.10:9000")
	c2 := g.dialUDP(t, "203.0.113.10:9000")
	c3 := g.dialUDP(t, "203.0.113.10:9000")
	if !echoed(t, c1, 2*time.Second) || !echoed(t, c2, 2*time.Second) {
		t.Fatal("an admitted UDP flow got no echo")
	}
	checkAdmittedFlows("after admitting the first two UDP flows")

	if _, err := c3.Write([]byte("ping")); err != nil {
		t.Fatalf("write to the third UDP flow: %v", err)
	}
	waitFor(t, "the UDP rejection warning", func() bool { return len(capacityRecords(records())) == 1 })
	record := capacityRecords(records())[0]
	if record.level != slog.LevelWarn || record.attrs["transport"] != "udp" ||
		record.attrs["rejected"] != int64(1) || record.attrs["limit"] != int64(2) {
		t.Fatalf("UDP rejection record = %+v, want warning with transport=udp, rejected=1, limit=2", record)
	}
	if err := c3.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatalf("set read deadline for the third UDP flow: %v", err)
	}
	var buf [16]byte
	_, err := c3.Read(buf[:])
	if err == nil {
		t.Fatal("the flow beyond the limit was relayed")
	}
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("read from the third UDP flow = %v, want a timeout", err)
	}
	checkAdmittedFlows("after rejecting the third UDP flow")

	// The first two flows keep relaying in both directions.
	if !echoed(t, c1, 2*time.Second) || !echoed(t, c2, 2*time.Second) {
		t.Fatal("an admitted UDP flow stopped relaying after a rejection")
	}
	checkAdmittedFlows("after rechecking both admitted UDP flows")

	waitFor(t, "the UDP slots to return", func() bool { return n.limiter.inUse(TransportUDP) == 0 })
	c4 := g.dialUDP(t, "203.0.113.10:9000")
	if !echoed(t, c4, 2*time.Second) {
		t.Fatal("a new UDP flow was not admitted after the idle end")
	}
	if got := rd.udp.Load(); got != 3 {
		t.Fatalf("host dials = %d, want 3", got)
	}
}

// A full TCP table does not block UDP and a full UDP table does not block TCP;
// a second network has its own limits.
func TestFlowLimitsAreSeparatePerTransportAndPerNetwork(t *testing.T) {
	srv, _ := silentTCPServer(t)
	sink := udpEchoSink(t)
	rd := &routeDial{tcpAddr: srv.Addr().String(), udpAddr: sink.LocalAddr().String()}
	limits := flowLimits{maxTCPConns: 1, maxUDPFlows: 1, udpIdle: time.Minute, tcpHalfCloseIdle: 200 * time.Millisecond}
	n, g := newLimitedNetwork(t, limits, nil, rd.dial)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	warmUp(t, g)

	// Fill the TCP table; a UDP flow still dials.
	tcpConn, err := g.dial(ctx, "203.0.113.10:80")
	if err != nil {
		t.Fatal(err)
	}
	udpConn := g.dialUDP(t, "203.0.113.10:9000")
	if !echoed(t, udpConn, 2*time.Second) {
		t.Fatal("a full TCP table blocked a new UDP flow")
	}
	// The UDP table is full now. Free the TCP slot; a new TCP connection is
	// admitted although the UDP table stays full.
	tcpConn.Close()
	waitFor(t, "the TCP slot", func() bool { return n.limiter.inUse(TransportTCP) == 0 })
	if got := n.limiter.inUse(TransportUDP); got != 1 {
		t.Fatalf("UDP slots in use = %d, want 1", got)
	}
	tcp2, err := g.dial(ctx, "203.0.113.10:80")
	if err != nil {
		t.Fatalf("a full UDP table blocked a new TCP connection: %v", err)
	}
	defer tcp2.Close()

	// Both tables of the first network are full; a second network is not
	// affected.
	rd2 := &routeDial{tcpAddr: srv.Addr().String(), udpAddr: sink.LocalAddr().String()}
	_, g2 := newLimitedNetwork(t, limits, nil, rd2.dial)
	tcp3, err := g2.dial(ctx, "203.0.113.10:80")
	if err != nil {
		t.Fatalf("a full network blocked a connection of another network: %v", err)
	}
	defer tcp3.Close()
	if !echoed(t, g2.dialUDP(t, "203.0.113.10:9000"), 2*time.Second) {
		t.Fatal("a full network blocked a UDP flow of another network")
	}
}

// capturedRecord is one log record with the attributes of its handler chain.
type capturedRecord struct {
	level   slog.Level
	message string
	attrs   map[string]any
}

type captureHandler struct {
	mu      *sync.Mutex
	records *[]capturedRecord
	attrs   []slog.Attr
}

func newCaptureLogger() (*slog.Logger, func() []capturedRecord) {
	h := &captureHandler{mu: &sync.Mutex{}, records: &[]capturedRecord{}}
	return slog.New(h), func() []capturedRecord {
		h.mu.Lock()
		defer h.mu.Unlock()
		return append([]capturedRecord(nil), *h.records...)
	}
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	rec := capturedRecord{level: r.Level, message: r.Message, attrs: map[string]any{}}
	for _, a := range h.attrs {
		rec.attrs[a.Key] = a.Value.Any()
	}
	r.Attrs(func(a slog.Attr) bool { rec.attrs[a.Key] = a.Value.Any(); return true })
	h.mu.Lock()
	*h.records = append(*h.records, rec)
	h.mu.Unlock()
	return nil
}

func (h *captureHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &captureHandler{mu: h.mu, records: h.records, attrs: append(append([]slog.Attr(nil), h.attrs...), attrs...)}
}

func (h *captureHandler) WithGroup(string) slog.Handler { return h }

func capacityRecords(records []capturedRecord) []capturedRecord {
	var out []capturedRecord
	for _, r := range records {
		if r.message == "sandbox network stack at capacity; rejected flows" {
			out = append(out, r)
		}
	}
	return out
}

// Blocked destinations take no slot and log no rejection.
func TestBlockedDestinationsTakeNoSlot(t *testing.T) {
	srv, _ := silentTCPServer(t)
	rd := &routeDial{tcpAddr: srv.Addr().String()}
	logger, records := newCaptureLogger()
	n, g := newLimitedNetwork(t, flowLimits{maxTCPConns: 1}, logger, rd.dial)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for i := 0; i < 5; i++ {
		if c, err := g.dial(ctx, "192.168.1.1:80"); err == nil {
			c.Close()
			t.Fatal("guest connected to a blocked destination")
		}
	}
	if got := n.limiter.inUse(TransportTCP); got != 0 {
		t.Fatalf("a blocked destination took %d slots", got)
	}
	c, err := g.dial(ctx, "203.0.113.10:80")
	if err != nil {
		t.Fatalf("an allowed flow after blocked attempts: %v", err)
	}
	c.Close()
	if got := rd.tcp.Load(); got != 1 {
		t.Fatalf("host dials = %d, want 1", got)
	}
	if got := capacityRecords(records()); len(got) != 0 {
		t.Fatalf("blocked destinations logged %d rejection records", len(got))
	}
}

// A failed host dial releases its slot, and after Close no slot is in use.
func TestFlowSlotReleasedOnEveryPath(t *testing.T) {
	srv, accepted := silentTCPServer(t)
	sink := udpEchoSink(t)
	rd := &routeDial{tcpAddr: srv.Addr().String(), udpAddr: sink.LocalAddr().String()}
	rd.failTCP.Store(1)
	n, g := newLimitedNetwork(t, flowLimits{maxTCPConns: 1}, nil, rd.dial)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	warmUp(t, g)

	// The first host dial fails and releases its slot before sending the reset.
	if c, err := g.dial(ctx, "203.0.113.10:80"); err == nil {
		c.Close()
		t.Fatal("the guest connected although the host dial failed")
	}
	if got := rd.tcp.Load(); got != 1 {
		t.Fatalf("host TCP dials after the reset = %d, want 1", got)
	}
	if got := n.limiter.inUse(TransportTCP); got != 0 {
		t.Fatalf("TCP slots after a failed dial = %d, want 0", got)
	}
	// With the limit at 1, a leaked slot would reject this connection.
	tcpConn, err := g.dial(ctx, "203.0.113.10:80")
	if err != nil {
		t.Fatalf("connection after a failed dial: %v", err)
	}
	defer tcpConn.Close()

	// The guest handshake can finish before the TCP relay registers with the
	// network. Wait for a byte to cross the relay before testing Close.
	var hostConn net.Conn
	select {
	case hostConn = <-accepted:
		defer hostConn.Close()
	case <-ctx.Done():
		t.Fatalf("host did not accept the TCP connection: %v", ctx.Err())
	}
	deadline, _ := ctx.Deadline()
	_ = tcpConn.SetWriteDeadline(deadline)
	_ = hostConn.SetReadDeadline(deadline)
	if _, err := tcpConn.Write([]byte("x")); err != nil {
		t.Fatalf("write to TCP relay: %v", err)
	}
	var buf [1]byte
	if _, err := io.ReadFull(hostConn, buf[:]); err != nil || buf[0] != 'x' {
		t.Fatalf("read from TCP relay = %q, %v, want x", buf[:], err)
	}

	if !echoed(t, g.dialUDP(t, "203.0.113.10:9000"), 2*time.Second) {
		t.Fatal("UDP flow was not relayed")
	}
	if tcpUse, udpUse := n.limiter.inUse(TransportTCP), n.limiter.inUse(TransportUDP); tcpUse != 1 || udpUse != 1 {
		t.Fatalf("slots in use before Close: tcp=%d udp=%d, want 1 and 1", tcpUse, udpUse)
	}
	n.Close()
	if tcpUse, udpUse := n.limiter.inUse(TransportTCP), n.limiter.inUse(TransportUDP); tcpUse != 0 || udpUse != 0 {
		t.Fatalf("slots in use after Close: tcp=%d udp=%d, want 0", tcpUse, udpUse)
	}
}

// A slot returns once however often release is called.
func TestFlowSlotReleaseIsIdempotent(t *testing.T) {
	logger, _ := newCaptureLogger()
	l := newFlowLimiter(logger, flowLimits{maxTCPConns: 1, maxUDPFlows: 1}, time.Now)
	release, ok := l.acquire(TransportTCP)
	if !ok {
		t.Fatal("first acquire failed")
	}
	release()
	release()
	if got := l.inUse(TransportTCP); got != 0 {
		t.Fatalf("slots in use = %d after releases, want 0", got)
	}
	second, ok := l.acquire(TransportTCP)
	if !ok {
		t.Fatal("acquire after release failed")
	}
	// A stale release of the first flow runs while the second flow holds the
	// only slot. It must not free the slot of the second flow.
	release()
	if got := l.inUse(TransportTCP); got != 1 {
		t.Fatalf("slots in use = %d after a stale release, want 1", got)
	}
	if _, ok := l.acquire(TransportTCP); ok {
		t.Fatal("a stale release freed a slot that another flow holds")
	}
	// The normal release of the second flow still frees its slot.
	second()
	if got := l.inUse(TransportTCP); got != 0 {
		t.Fatalf("slots in use = %d after the second release, want 0", got)
	}
	third, ok := l.acquire(TransportTCP)
	if !ok {
		t.Fatal("acquire after the second flow released failed")
	}
	third()
}

// tcpLoopbackPair returns the two ends of one loopback TCP connection.
func tcpLoopbackPair(t *testing.T) (client, server *net.TCPConn) {
	t.Helper()
	client, server, err := dialTCPLoopbackPair(func(ln *net.TCPListener) (*net.TCPConn, error) {
		return ln.AcceptTCP()
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close(); server.Close() })
	return client, server
}

// dialTCPLoopbackPair dials one loopback TCP connection and accepts it with
// the injectable accept step. When the dial or the accept fails, it closes
// every connection it opened, so none leaks, and returns the error with nil
// connections.
func dialTCPLoopbackPair(
	accept func(*net.TCPListener) (*net.TCPConn, error),
) (client, server *net.TCPConn, err error) {
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, nil, err
	}
	defer ln.Close()
	type acceptResult struct {
		conn *net.TCPConn
		err  error
	}
	accepted := make(chan acceptResult, 1)
	go func() {
		c, err := accept(ln)
		accepted <- acceptResult{conn: c, err: err}
	}()
	client, err = net.DialTCP("tcp", nil, ln.Addr().(*net.TCPAddr))
	if err != nil {
		// Unblock the accept goroutine before waiting for it, then release a
		// connection it may have accepted anyway.
		ln.Close()
		if result := <-accepted; result.conn != nil {
			result.conn.Close()
		}
		return nil, nil, err
	}
	result := <-accepted
	if result.err != nil {
		client.Close()
		if result.conn != nil {
			result.conn.Close()
		}
		return nil, nil, fmt.Errorf("accept loopback TCP connection: %w", result.err)
	}
	return client, result.conn, nil
}

// A failed accept is reported with its error and closes the dialed client end,
// so the fixture neither hands a nil server end to its caller nor leaks the
// connection.
func TestDialTCPLoopbackPairAcceptErrorClosesClient(t *testing.T) {
	t.Parallel()
	acceptErr := errors.New("injected accept failure")
	var peer *net.TCPConn
	client, server, err := dialTCPLoopbackPair(func(ln *net.TCPListener) (*net.TCPConn, error) {
		// Accept for real so the test can observe whether the client closes,
		// then report a failure.
		c, err := ln.AcceptTCP()
		if err != nil {
			return nil, err
		}
		peer = c
		return nil, acceptErr
	})
	if !errors.Is(err, acceptErr) {
		t.Fatalf("error = %v, want it to wrap %v", err, acceptErr)
	}
	if client != nil || server != nil {
		t.Fatalf("connections = %v, %v, want both nil on an accept error", client, server)
	}
	if peer == nil {
		t.Fatal("the injected accept did not receive the dialed connection")
	}
	defer peer.Close()
	if err := peer.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, err := peer.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("read on the accepted end = %d, %v, want 0, io.EOF after the client closed", n, err)
	}
}

// After one direction ended, proxy ends the flow once the other direction is
// idle for the half-close time, and any data in that direction renews the time.
func TestProxyHalfCloseIdleEndsFlow(t *testing.T) {
	const idle = 300 * time.Millisecond
	t.Run("silent remote side", func(t *testing.T) {
		c1, s1 := tcpLoopbackPair(t)
		c2, s2 := tcpLoopbackPair(t)
		ended := make(chan struct{})
		start := time.Now()
		go func() { proxy(s1, s2, idle); close(ended) }()
		// The guest side ends its direction; the remote side stays silent.
		if err := c1.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ended:
		case <-time.After(idle + time.Second):
			t.Fatal("proxy did not end after the half-close idle time")
		}
		if took := time.Since(start); took < idle/2 {
			t.Fatalf("proxy ended after %v, before the half-close idle time", took)
		}
		// Both outer peers see the end of the flow.
		for name, c := range map[string]*net.TCPConn{"guest side": c1, "remote side": c2} {
			_ = c.SetReadDeadline(time.Now().Add(time.Second))
			if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("%s read after the flow ended = %v, want EOF or a connection error", name, err)
			}
		}
	})
	t.Run("data renews the time", func(t *testing.T) {
		c1, s1 := tcpLoopbackPair(t)
		c2, s2 := tcpLoopbackPair(t)
		ended := make(chan struct{})
		go func() { proxy(s1, s2, idle); close(ended) }()
		if err := c1.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		go io.Copy(io.Discard, c1)
		// The remote side keeps sending for three idle periods.
		for deadline := time.Now().Add(3 * idle); time.Now().Before(deadline); {
			if _, err := c2.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
			select {
			case <-ended:
				t.Fatal("proxy ended while the other direction carried data")
			case <-time.After(idle / 3):
			}
		}
		select {
		case <-ended:
		case <-time.After(idle + time.Second):
			t.Fatal("proxy did not end after the data stopped")
		}
	})
}

// fakeClock is a wall clock that a test advances by hand.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// Rejections log at most once per interval and transport, the first at once,
// with the count since the previous record and no other attributes than the
// sandbox ID of the logger.
func TestFlowRejectLogRateLimit(t *testing.T) {
	logger, records := newCaptureLogger()
	clock := &fakeClock{now: time.Unix(1000, 0)}
	l := newFlowLimiter(logger.With("sandbox_id", "sb"), flowLimits{maxTCPConns: 1, maxUDPFlows: 2}, clock.Now)
	if _, ok := l.acquire(TransportTCP); !ok {
		t.Fatal("first TCP acquire failed")
	}
	for i := 0; i < 100; i++ {
		if _, ok := l.acquire(TransportTCP); ok {
			t.Fatal("acquire beyond the limit succeeded")
		}
	}
	check := func(rec capturedRecord, transport string, rejected, limit int) {
		t.Helper()
		want := map[string]any{"sandbox_id": "sb", "transport": transport, "rejected": int64(rejected), "limit": int64(limit)}
		if rec.level != slog.LevelWarn || len(rec.attrs) != len(want) {
			t.Fatalf("record %+v, want a warning with attributes %v", rec, want)
		}
		for k, v := range want {
			if rec.attrs[k] != v {
				t.Fatalf("record %+v: attribute %s = %v, want %v", rec, k, rec.attrs[k], v)
			}
		}
	}
	got := capacityRecords(records())
	if len(got) != 1 {
		t.Fatalf("%d records after 100 rejections, want 1", len(got))
	}
	check(got[0], "tcp", 1, 1)

	// UDP counts independently and its first rejection logs at once.
	l.acquire(TransportUDP)
	l.acquire(TransportUDP)
	for i := 0; i < 3; i++ {
		l.acquire(TransportUDP)
	}
	got = capacityRecords(records())
	if len(got) != 2 {
		t.Fatalf("%d records after the UDP rejections, want 2", len(got))
	}
	check(got[1], "udp", 1, 2)

	clock.advance(flowRejectLogInterval - time.Nanosecond)
	l.acquire(TransportTCP)
	if got := capacityRecords(records()); len(got) != 2 {
		t.Fatalf("%d records before the interval passed, want 2", len(got))
	}
	clock.advance(time.Nanosecond)
	l.acquire(TransportTCP)
	got = capacityRecords(records())
	if len(got) != 3 {
		t.Fatalf("%d records after the interval, want 3", len(got))
	}
	// 99 skipped rejections, one more before the boundary and the new one.
	check(got[2], "tcp", 101, 1)
	l.acquire(TransportUDP)
	got = capacityRecords(records())
	if len(got) != 4 {
		t.Fatalf("%d records for UDP after the interval, want 4", len(got))
	}
	check(got[3], "udp", 3, 2)
}
