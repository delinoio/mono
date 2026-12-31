// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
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

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-guest/guestlisten"
)

const testTimeout = 5 * time.Second

// fakeTap is a TAP device double: frames pushed with inject come out of
// Read, written frames are collected on written, and failRead makes the
// next Read fail.
type fakeTap struct {
	in      chan []byte
	failC   chan error
	written chan []byte
	closed  chan struct{}
	once    sync.Once
}

func newFakeTap() *fakeTap {
	return &fakeTap{in: make(chan []byte, 8), failC: make(chan error, 1), written: make(chan []byte, 8), closed: make(chan struct{})}
}

func (f *fakeTap) Read(p []byte) (int, error) {
	select {
	case b := <-f.in:
		return copy(p, b), nil
	case err := <-f.failC:
		return 0, err
	case <-f.closed:
		return 0, net.ErrClosed
	}
}

func (f *fakeTap) Write(p []byte) (int, error) {
	f.written <- append([]byte(nil), p...)
	return len(p), nil
}

func (f *fakeTap) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func (f *fakeTap) isClosed() bool {
	select {
	case <-f.closed:
		return true
	default:
		return false
	}
}

// fakeListener hands out the connections pushed with offer and fails
// Accept with the error pushed with failAccept or after Close.
type fakeListener struct {
	conns  chan net.Conn
	failC  chan error
	closed chan struct{}
	once   sync.Once
}

func newFakeListener() *fakeListener {
	return &fakeListener{conns: make(chan net.Conn, 4), failC: make(chan error, 1), closed: make(chan struct{})}
}

func (l *fakeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case err := <-l.failC:
		return nil, err
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *fakeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *fakeListener) Addr() net.Addr { return &net.TCPAddr{} }

func (l *fakeListener) isClosed() bool {
	select {
	case <-l.closed:
		return true
	default:
		return false
	}
}

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// connect makes the listener accept a new agent connection and returns the
// agent side of it.
func connect(t *testing.T, l *fakeListener) net.Conn {
	t.Helper()
	agent, guest := net.Pipe()
	t.Cleanup(func() {
		agent.Close()
		guest.Close()
	})
	l.conns <- guest
	return agent
}

// waitConnected waits until the tunnel has registered an agent connection;
// the tunnel drops TAP frames before that.
func waitConnected(t *testing.T, tun *tunnel) {
	t.Helper()
	waitFor(t, "agent connection", func() bool {
		tun.mu.Lock()
		defer tun.mu.Unlock()
		return tun.conn != nil
	})
}

func frame(payload []byte) []byte {
	b := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(b, uint32(len(payload)))
	copy(b[4:], payload)
	return b
}

func readFrame(t *testing.T, c net.Conn) []byte {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(testTimeout))
	var hdr [4]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		t.Fatalf("read frame header: %v", err)
	}
	payload := make([]byte, binary.BigEndian.Uint32(hdr[:]))
	if _, err := io.ReadFull(c, payload); err != nil {
		t.Fatalf("read frame: %v", err)
	}
	return payload
}

func expectTapFrame(t *testing.T, tap *fakeTap, want []byte) {
	t.Helper()
	select {
	case got := <-tap.written:
		if !bytes.Equal(got, want) {
			t.Fatalf("TAP frame = %q, want %q", got, want)
		}
	case <-time.After(testTimeout):
		t.Fatalf("timed out after %s waiting for TAP frame %q", testTimeout, want)
	}
}

// expectClosed fails the test unless the peer observes that c was closed.
func expectClosed(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(testTimeout))
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("connection was not closed: %v", err)
	}
}

func expectFatal(t *testing.T, tun *tunnel) error {
	t.Helper()
	select {
	case err := <-tun.fatal:
		return err
	case <-time.After(testTimeout):
		t.Fatal("no terminal tunnel error")
		return nil
	}
}

func expectNoFatal(t *testing.T, tun *tunnel) {
	t.Helper()
	select {
	case err := <-tun.fatal:
		t.Fatalf("unexpected terminal tunnel error: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func startTunnelFixture(t *testing.T, tun *tunnel) {
	t.Helper()
	tun.start()
	t.Cleanup(func() {
		done := make(chan struct{})
		go func() {
			defer close(done)
			tun.fail(errors.New("test cleanup"))
			tun.workers.Wait()
		}()
		select {
		case <-done:
		case <-time.After(testTimeout):
			t.Error("timed out waiting for tunnel workers to stop")
		}
	})
}

func TestTunnelTapReadErrorIsFatalAndClosesEverything(t *testing.T) {
	t.Parallel()
	tap, l := newFakeTap(), newFakeListener()
	tun := newTunnel(tap, l, testLogger())
	startTunnelFixture(t, tun)
	agent := connect(t, l)
	waitConnected(t, tun)
	tap.in <- []byte("ping")
	if got := readFrame(t, agent); string(got) != "ping" {
		t.Fatalf("frame %q", got)
	}

	readErr := errors.New("tap gone")
	tap.failC <- readErr
	if err := expectFatal(t, tun); !errors.Is(err, readErr) {
		t.Fatalf("fatal error %v, want it to wrap %v", err, readErr)
	}
	expectClosed(t, agent)
	waitFor(t, "listener close", l.isClosed)
	waitFor(t, "TAP close", tap.isClosed)
}

// pausedTunnelAccept holds a connection after the listener has accepted it
// but before the tunnel can register it.
type pausedTunnelAccept struct {
	net.Listener
	accepted chan struct{}
	release  chan struct{}
}

func (l *pausedTunnelAccept) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		close(l.accepted)
		<-l.release
	}
	return c, err
}

type tunnelReadCounter struct {
	net.Conn
	reads atomic.Int32
}

func (c *tunnelReadCounter) Read(p []byte) (int, error) {
	c.reads.Add(1)
	return c.Conn.Read(p)
}

func TestTunnelShutdownClosesPendingAcceptBeforeNotify(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		tap, listener := newFakeTap(), newFakeListener()
		l := &pausedTunnelAccept{
			Listener: listener,
			accepted: make(chan struct{}),
			release:  make(chan struct{}),
		}
		release := sync.OnceFunc(func() { close(l.release) })

		agent, guest := net.Pipe()
		t.Cleanup(func() { agent.Close(); guest.Close() })
		pending := &tunnelReadCounter{Conn: guest}
		listener.conns <- pending

		tun := newTunnel(tap, l, testLogger())
		startTunnelFixture(t, tun)
		// Cleanups run in reverse order. Unblock Accept before joining the workers.
		t.Cleanup(release)
		select {
		case <-l.accepted:
		case <-time.After(testTimeout):
			t.Fatal("listener did not accept the pending connection")
		}

		readErr := errors.New("tap gone")
		tap.failC <- readErr
		// Keep Accept paused until every runnable shutdown goroutine has run.
		synctest.Wait()
		select {
		case err := <-tun.fatal:
			t.Fatalf("reported %v before closing the pending connection", err)
		default:
		}
		if !listener.isClosed() || !tap.isClosed() {
			t.Fatal("shutdown did not close the listener and TAP device")
		}

		release()
		if err := expectFatal(t, tun); !errors.Is(err, readErr) {
			t.Fatalf("fatal error %v, want it to wrap %v", err, readErr)
		}
		expectClosed(t, agent)
		if reads := pending.reads.Load(); reads != 0 {
			t.Fatalf("started reading from the pending connection: %d reads", reads)
		}
	})
}

// pausedTunnelTapRead holds an idle TAP read after Close interrupts it.
type pausedTunnelTapRead struct {
	*fakeTap
	reading chan struct{}
	release chan struct{}
}

func (tap *pausedTunnelTapRead) Read([]byte) (int, error) {
	close(tap.reading)
	<-tap.closed
	<-tap.release
	return 0, net.ErrClosed
}

func TestTunnelShutdownJoinsTapReaderBeforeNotify(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		tap := &pausedTunnelTapRead{
			fakeTap: newFakeTap(),
			reading: make(chan struct{}),
			release: make(chan struct{}),
		}
		release := sync.OnceFunc(func() { close(tap.release) })
		listener := newFakeListener()
		tun := newTunnel(tap, listener, testLogger())
		startTunnelFixture(t, tun)
		t.Cleanup(release)
		select {
		case <-tap.reading:
		case <-time.After(testTimeout):
			t.Fatal("TAP worker did not start reading")
		}

		acceptErr := errors.New("vsock listener failed")
		listener.failC <- acceptErr
		synctest.Wait()
		select {
		case err := <-tun.fatal:
			t.Fatalf("reported %v before the idle TAP reader returned", err)
		default:
		}
		if !tap.isClosed() {
			t.Fatal("listener failure did not close the TAP device")
		}

		release()
		if err := expectFatal(t, tun); !errors.Is(err, acceptErr) {
			t.Fatalf("fatal error %v, want it to wrap %v", err, acceptErr)
		}
	})
}

func TestTunnelAcceptErrorIsFatalAndClosesEverything(t *testing.T) {
	t.Parallel()
	tap, l := newFakeTap(), newFakeListener()
	tun := newTunnel(tap, l, testLogger())
	tun.start()
	t.Cleanup(func() { tun.fail(errors.New("test cleanup")) })
	agent := connect(t, l)
	agent.SetWriteDeadline(time.Now().Add(testTimeout))
	if _, err := agent.Write(frame([]byte("hello"))); err != nil {
		t.Fatal(err)
	}
	expectTapFrame(t, tap, []byte("hello"))

	acceptErr := errors.New("vsock listener failed")
	l.failC <- acceptErr
	if err := expectFatal(t, tun); !errors.Is(err, acceptErr) {
		t.Fatalf("fatal error %v, want it to wrap %v", err, acceptErr)
	}
	expectClosed(t, agent)
	waitFor(t, "TAP close", tap.isClosed)
	waitFor(t, "listener close", l.isClosed)
}

func TestTunnelPeerDropIsNotFatalAndReplacementWorks(t *testing.T) {
	t.Parallel()
	tap, l := newFakeTap(), newFakeListener()
	tun := newTunnel(tap, l, testLogger())
	tun.start()
	t.Cleanup(func() { tun.fail(errors.New("test cleanup")) })

	first := connect(t, l)
	waitConnected(t, tun)
	tun.mu.Lock()
	firstGuest := tun.conn
	tun.mu.Unlock()
	tap.in <- []byte("one")
	if got := readFrame(t, first); string(got) != "one" {
		t.Fatalf("first frame %q", got)
	}
	first.Close()
	expectNoFatal(t, tun)
	if tap.isClosed() || l.isClosed() {
		t.Fatal("dropping the peer closed the TAP device or the listener")
	}

	second := connect(t, l)
	// The dropped connection clears itself once its reader ends and the
	// replacement then becomes current; wait until the current one is the
	// replacement before sending, because frames for a closed connection
	// are discarded.
	waitFor(t, "replacement connection", func() bool {
		tun.mu.Lock()
		defer tun.mu.Unlock()
		return tun.conn != nil && tun.conn != firstGuest
	})
	tap.in <- []byte("two")
	if got := readFrame(t, second); string(got) != "two" {
		t.Fatalf("replacement frame %q", got)
	}
	second.SetWriteDeadline(time.Now().Add(testTimeout))
	if _, err := second.Write(frame([]byte("back"))); err != nil {
		t.Fatal(err)
	}
	expectTapFrame(t, tap, []byte("back"))
	expectNoFatal(t, tun)
}

func TestTunnelFirstTerminalErrorWins(t *testing.T) {
	t.Parallel()
	tap, l := newFakeTap(), newFakeListener()
	tun := newTunnel(tap, l, testLogger())
	tun.start()
	first, second := errors.New("first"), errors.New("second")
	tun.fail(first)
	tun.fail(second) // must neither block nor replace the first error
	if err := expectFatal(t, tun); !errors.Is(err, first) {
		t.Fatalf("fatal error %v, want %v", err, first)
	}
	expectNoFatal(t, tun)
}

func TestParseTunnelSpec(t *testing.T) {
	t.Parallel()
	const cmdline = "console=ttyS0 root=/dev/sda rw ownsand.tunnel=1025,172.30.0.6/30,172.30.0.5 panic=1"
	spec, ok, err := parseTunnelSpec(cmdline)
	if !ok || err != nil {
		t.Fatalf("parse: %v %v", ok, err)
	}
	if spec.port != 1025 || spec.guest != netip.MustParsePrefix("172.30.0.6/30") || spec.gateway != netip.MustParseAddr("172.30.0.5") {
		t.Fatalf("spec %+v", spec)
	}
	if _, ok, err := parseTunnelSpec("console=hvc0 root=/dev/vda"); ok || err != nil {
		t.Fatalf("no parameter: %v %v", ok, err)
	}
	for _, bad := range []string{
		"ownsand.tunnel=1025",
		"ownsand.tunnel=0,172.30.0.6/30,172.30.0.5",
		strings.Replace(cmdline, "ownsand.tunnel=1025,", "ownsand.tunnel=4294967295,", 1),
		"ownsand.tunnel=1025,fd00::2/64,172.30.0.5",
		"ownsand.tunnel=1025,172.30.0.6/30,nope",
	} {
		if _, ok, err := parseTunnelSpec(bad); !ok || err == nil {
			t.Errorf("%q: ok %v err %v", bad, ok, err)
		}
	}
}

func fakeInitTunnelDeps(tap *os.File) tunnelDeps {
	return tunnelDeps{
		openTap:            func(string) (*os.File, error) { return tap, nil },
		configureInterface: func(string, netip.Prefix, netip.Addr) error { return nil },
		writeResolver:      func(string, []byte) error { return nil },
		listen:             guestlisten.ListenVsockFile,
		checkTap:           func(*os.File) error { return nil },
	}
}

func testTunnelSpec() tunnelSpec {
	return tunnelSpec{port: 1025, guest: netip.MustParsePrefix("172.30.0.6/30"), gateway: netip.MustParseAddr("172.30.0.5")}
}

func TestInitTunnelSetupFailures(t *testing.T) {
	t.Parallel()
	for _, steps := range []string{"bind", "bind,open", "bind,open,configure", "bind,open,configure,resolver", "bind,open,configure,resolver,listen"} {
		last := steps[strings.LastIndex(steps, ",")+1:]
		t.Run(last, func(t *testing.T) {
			tap, err := os.Open(os.DevNull)
			if err != nil {
				t.Fatal(err)
			}
			defer tap.Close()

			injected := errors.New("setup failure")
			var visited []string
			do := func(step string) error {
				visited = append(visited, step)
				if step == last {
					return injected
				}
				return nil
			}
			deps := fakeInitTunnelDeps(tap)
			deps.openTap = func(string) (*os.File, error) {
				if err := do("open"); err != nil {
					return nil, err
				}
				return tap, nil
			}
			deps.configureInterface = func(string, netip.Prefix, netip.Addr) error { return do("configure") }
			deps.writeResolver = func(string, []byte) error { return do("resolver") }
			deps.listen = func(_ uint32, prepare func() error) (*os.File, error) {
				if err := do("bind"); err != nil {
					return nil, err
				}
				if err := prepare(); err != nil {
					return nil, err
				}
				return nil, do("listen")
			}

			got, err := openInitTunnel(testTunnelSpec(), deps)
			if !errors.Is(err, injected) || got != (initTunnel{}) {
				t.Fatalf("tunnel = %+v, err = %v, want failed setup", got, err)
			}
			if strings.Join(visited, ",") != steps {
				t.Errorf("setup steps = %v, want %s", visited, steps)
			}
			if last != "bind" && last != "open" {
				if _, err := tap.Stat(); !errors.Is(err, os.ErrClosed) {
					t.Errorf("TAP remains open after setup failure: %v", err)
				}
			}
		})
	}
}

func TestInitTunnelListensAfterResolverSetup(t *testing.T) { //nolint:paralleltest // Not parallel: a concurrent fork can hold the vsock descriptor open during the immediate rebind.
	reserved := reserveInitFixtureVsock(t)
	port := initFixtureVsockPort(t, reserved)
	// Check that this host has the loopback transport for the native dial.
	if err := dialInitTunnelLoopback(t, port); errors.Is(err, unix.ENODEV) || errors.Is(err, unix.ENETUNREACH) {
		t.Skipf("native vsock loopback unavailable: %v", err)
	} else if err != nil {
		t.Fatalf("dial native vsock probe: %v", err)
	}
	reserved.Close()

	spec := testTunnelSpec()
	spec.port = port
	writeErr := errors.New("read-only resolver")
	for _, fail := range []bool{true, false} {
		tap, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { tap.Close() })
		deps := fakeInitTunnelDeps(tap)
		deps.writeResolver = func(path string, data []byte) error {
			if path != resolverPath || string(data) != "nameserver 172.30.0.5\n" {
				t.Errorf("resolver %q has contents %q", path, data)
			}
			requireVsockBindError(t, port, unix.EADDRINUSE)
			requireInitTunnelDialRefused(t, port)
			if fail {
				return writeErr
			}
			return nil
		}

		tunnel, err := openInitTunnel(spec, deps)
		defer tunnel.close()
		if fail {
			if !errors.Is(err, writeErr) {
				t.Fatalf("setup returned %v, want the resolver error", err)
			}
			requireInitTunnelDialRefused(t, port)
			requireVsockBindError(t, port, nil)
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := dialInitTunnelLoopback(t, port); err != nil {
			t.Fatalf("dial after resolver setup: %v", err)
		}
	}
}

func requireInitTunnelDialRefused(t *testing.T, port uint32) {
	t.Helper()
	err := dialInitTunnelLoopback(t, port)
	if !errors.Is(err, unix.ECONNREFUSED) && !errors.Is(err, unix.ECONNRESET) {
		t.Fatalf("dial before tunnel setup returned %v, want a connection refusal", err)
	}
}

func dialInitTunnelLoopback(t *testing.T, port uint32) error {
	t.Helper()
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	timeout := unix.NsecToTimeval((2 * time.Second).Nanoseconds())
	if err := unix.SetsockoptTimeval(fd, unix.AF_VSOCK, unix.SO_VM_SOCKETS_CONNECT_TIMEOUT, &timeout); err != nil {
		t.Fatal(err)
	}
	return unix.Connect(fd, &unix.SockaddrVM{CID: unix.VMADDR_CID_LOCAL, Port: port})
}

func TestReadTunnelSpec(t *testing.T) {
	t.Parallel()
	readErr := errors.New("permission denied")
	if spec, err := readTunnelSpec(func(string) ([]byte, error) { return nil, readErr }); spec.port != 0 ||
		!errors.Is(err, readErr) || !strings.Contains(err.Error(), "/proc/cmdline") {
		t.Fatalf("readTunnelSpec returned %+v, %v, want the named read error", spec, err)
	}
	var readPath string
	spec, err := readTunnelSpec(func(path string) ([]byte, error) {
		readPath = path
		return []byte("console=ttyS0 root=/dev/sda rw\n"), nil
	})
	if err != nil || spec.port != 0 || readPath != "/proc/cmdline" {
		t.Fatalf("readTunnelSpec returned %+v, %v from %q, want no configured tunnel", spec, err, readPath)
	}
}
