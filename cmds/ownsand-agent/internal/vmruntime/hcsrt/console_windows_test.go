// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// The console log of a VM never exceeds the cap, whatever the guest writes
// and however often the runtime re-dials the pipe; the copy keeps draining
// the pipe after the cap, so the guest never blocks.
func TestCopyConsoleCapsLogAcrossRedials(t *testing.T) {
	f := startConsoleFixture(t, "console-cap-test")

	// 3 MiB in the first connection, then a second connection after the
	// runtime re-dials. Both must be drained completely: a guest write that
	// the copy does not drain hits its deadline and fails the test.
	first := bytes.Repeat([]byte("a"), 3<<20)
	second := bytes.Repeat([]byte("b"), 1<<20)
	for _, data := range [][]byte{first, second} {
		conn := f.accept()
		f.write(conn, data)
		conn.Close()
	}

	if err := f.stopAndWait(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(f.dir, consoleFile))
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(got)) != vmruntime.ConsoleLogLimit {
		t.Fatalf("console.log = %d bytes, want the cap %d", len(got), vmruntime.ConsoleLogLimit)
	}
	if !bytes.Equal(got, first[:vmruntime.ConsoleLogLimit]) {
		t.Fatal("console.log does not keep the first bytes of the guest output")
	}
}

// A pipe that ends while the VM still runs leaves no closer goroutine behind,
// on the real named pipe that the Hyper-V worker process serves: the runtime
// re-dials after each end, and once the pipe is gone no closer from an earlier
// connection is alive. Stopping the VM then ends copyConsole.
func TestCopyConsoleEndsCloserWhenPipeEnds(t *testing.T) {
	f := startConsoleFixture(t, "console-closer-test")

	// Three connections end from the guest side while the VM runs.
	var want []byte
	for _, msg := range []string{"one;", "two;", "three;"} {
		conn := f.accept()
		f.write(conn, []byte(msg))
		conn.Close()
		want = append(want, msg...)
	}
	// The buffered pipe can accept the writes before the copy reads them, and
	// a closer count of 0 also holds before the last connection starts. Wait
	// until the log holds every message, so the copy has read the last
	// connection, before the closer count proves that its closer returned.
	f.waitConsoleLog(string(want))
	// Remove the pipe, so the runtime cannot dial again; its live connection,
	// if any, ends with the listener. The VM has not stopped.
	f.listener.Close()
	waitConsoleClosers(t, 0)
	select {
	case <-f.v.consoleDone:
		t.Fatal("copyConsole returned while the VM still runs")
	default:
	}

	if err := f.stopAndWait(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(f.dir, consoleFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("console.log = %q, want every connection appended: %q", got, want)
	}
}

// waitConsoleLog polls until console.log holds exactly want and the copy still
// runs, so the VM stop that follows cannot interrupt a pending read. A log that
// never reaches want, or a copy that ends first, fails the test with the last
// contents.
func (f *consoleFixture) waitConsoleLog(want string) {
	f.t.Helper()
	path := filepath.Join(f.dir, consoleFile)
	deadline := time.NewTimer(consoleFixtureBound)
	defer deadline.Stop()
	poll := time.NewTicker(5 * time.Millisecond)
	defer poll.Stop()
	for {
		got, err := os.ReadFile(path)
		if err == nil && string(got) == want {
			requireOpenSignal(f.t, f.v.consoleDone, "console completion before shutdown")
			return
		}
		select {
		case <-f.v.consoleDone:
			f.t.Fatalf("copyConsole returned before shutdown while waiting for %q in console.log", want)
		case <-deadline.C:
			if err != nil {
				f.t.Fatalf("waiting for %q in console.log timed out after %s, last read error: %v", want, consoleFixtureBound, err)
			}
			f.t.Fatalf("waiting for %q in console.log timed out after %s, last contents: %q", want, consoleFixtureBound, got)
		case <-poll.C:
		}
	}
}

const buildVMConsoleProbeBound = 300 * time.Millisecond

type buildVMConsoleFixture struct {
	listener net.Listener
	build    *BuildVM
	stop     func()
	exit     func()
}

func listenBuildVMConsole(t *testing.T, name string) (string, net.Listener) {
	t.Helper()
	pipe := fmt.Sprintf(`\\.\pipe\ownsand-buildvm-%s-%d-com1`, name, os.Getpid())
	listener, err := winio.ListenPipe(pipe, &winio.PipeConfig{OutputBufferSize: 4 << 10})
	if err != nil {
		t.Fatalf("listen on %s: %v", pipe, err)
	}
	return pipe, listener
}

func startBuildVMConsoleFixture(t *testing.T, name, path string) *buildVMConsoleFixture {
	t.Helper()
	pipe, listener := listenBuildVMConsole(t, name)
	b := newTestBuildVM()
	f := &buildVMConsoleFixture{
		listener: listener,
		build:    b,
		stop:     sync.OnceFunc(func() { close(b.stop) }),
		exit:     sync.OnceFunc(func() { close(b.sys.exited) }),
	}
	t.Cleanup(func() {
		listener.Close()
		f.stop()
		waitBuildVMConsole(t, b)
	})
	go b.copyConsole(pipe, path)
	return f
}

// startBuildVMConsoleDialerFixture runs BuildVM.copyConsoleWith with dial and
// no named pipe. Cleanup stops the VM and waits for the copy worker.
func startBuildVMConsoleDialerFixture(t *testing.T, path string, dial consoleDialer) *buildVMConsoleFixture {
	t.Helper()
	b := newTestBuildVM()
	f := &buildVMConsoleFixture{
		build: b,
		stop:  sync.OnceFunc(func() { close(b.stop) }),
		exit:  sync.OnceFunc(func() { close(b.sys.exited) }),
	}
	t.Cleanup(func() {
		f.stop()
		waitBuildVMConsole(t, b)
	})
	go b.copyConsoleWith(dial, path)
	return f
}

// newTestBuildVM creates a BuildVM with a fake HCS handle.
func newTestBuildVM() *BuildVM {
	return &BuildVM{
		sys:     newSystem("fake-build", 0),
		logger:  slog.New(slog.NewJSONHandler(io.Discard, nil)),
		stop:    make(chan struct{}),
		console: make(chan struct{}),
	}
}

func acceptBuildVMConsole(t *testing.T, listener net.Listener, attempt int) net.Conn {
	t.Helper()
	conn, err := acceptWithin(listener, attempt, consoleFixtureBound)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestBuildVMRequiresConfirmedExit(t *testing.T) {
	shortStopTimeout(t)
	b := newTestBuildVM()
	registerFakeCallback(t, b.sys)
	b.sys.terminateFn = func() error { return nil }
	b.sys.verifyExitFn = func(string, time.Time) (bool, error) { return false, errors.New("status unavailable") }
	notifySystem(b.sys, hcsEventServiceDisconnect)
	if err := b.WaitExit(t.Context(), 50*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitExit = %v, want unconfirmed shutdown", err)
	}
	requireOpenSignal(t, b.Exited(), "build VM exit")
	go func() {
		<-b.stop
		close(b.console)
	}()
	b.Close()
	b.Close()
	waitForSignal(t, b.sys.closed, "handle closed")
	waitForSignal(t, b.console, "build console stopped")
	requireOpenSignal(t, b.Exited(), "build VM exit")
	if err := b.WaitExit(t.Context(), time.Second); !errors.Is(err, errSystemHandleClosed) {
		t.Fatalf("WaitExit after Close = %v, want handle closed error", err)
	}
}

func TestBuildVMWaitExitAcceptsConfirmation(t *testing.T) {
	for _, statusCheck := range []bool{false, true} {
		b := newTestBuildVM()
		registerFakeCallback(t, b.sys)
		if statusCheck {
			b.sys.verifyExitFn = func(string, time.Time) (bool, error) { return true, nil }
			notifySystem(b.sys, hcsEventServiceDisconnect)
		} else {
			notifySystem(b.sys, hcsEventSystemExited)
		}
		if err := b.WaitExit(t.Context(), time.Second); err != nil {
			t.Fatal(err)
		}
		waitForSignal(t, b.Exited(), "build VM exit")
	}
}

func waitBuildVMConsole(t *testing.T, b *BuildVM) {
	t.Helper()
	select {
	case <-b.console:
	case <-time.After(consoleFixtureBound):
		t.Fatal("BuildVM.copyConsole did not return")
	}
}

func waitForBuildVMConsoleMarker(t *testing.T, b *BuildVM, path, marker string) {
	t.Helper()
	deadline := time.NewTimer(consoleFixtureBound)
	defer deadline.Stop()
	poll := time.NewTicker(5 * time.Millisecond)
	defer poll.Stop()
	for {
		got, err := os.ReadFile(path)
		if err == nil && string(got) == marker {
			requireOpenSignal(t, b.console, "build console completion before shutdown")
			return
		}
		select {
		case <-b.console:
			t.Fatalf("BuildVM.copyConsole returned before shutdown while waiting for %q in console.log", marker)
		case <-deadline.C:
			if err != nil {
				t.Fatalf("waiting for %q in console.log timed out after %s, last read error: %v", marker, consoleFixtureBound, err)
			}
			t.Fatalf("waiting for %q in console.log timed out after %s, last contents: %q", marker, consoleFixtureBound, got)
		case <-poll.C:
		}
	}
}

func TestBuildVMConsoleCapsLogAcrossRedials(t *testing.T) {
	first := bytes.Repeat([]byte("a"), 768<<10)
	second := bytes.Repeat([]byte("b"), 768<<10)
	for _, tc := range []struct {
		name   string
		prefix []byte
	}{
		{name: "fresh"},
		{name: "existing", prefix: bytes.Repeat([]byte("p"), 64<<10)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), consoleFile)
			if len(tc.prefix) > 0 {
				if err := os.WriteFile(path, tc.prefix, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			f := startBuildVMConsoleFixture(t, "cap-"+tc.name, path)
			for i, data := range [][]byte{first, second} {
				attempt := i + 1
				conn := acceptBuildVMConsole(t, f.listener, attempt)
				if err := writeWithin(conn, attempt, data, consoleFixtureBound); err != nil {
					t.Fatal(err)
				}
				conn.Close()
			}
			// Wait for the second copy to reach EOF before stopping it.
			acceptBuildVMConsole(t, f.listener, 3)
			f.stop()
			waitBuildVMConsole(t, f.build)

			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			limit := int(vmruntime.ConsoleLogLimit)
			if len(got) != limit {
				t.Fatalf("console.log = %d bytes, want %d", len(got), limit)
			}
			secondBytes := limit - len(tc.prefix) - len(first)
			if want := bytes.Join([][]byte{tc.prefix, first, second[:secondBytes]}, nil); !bytes.Equal(got, want) {
				t.Fatal("console.log does not contain the expected prefix across both connections")
			}
		})
	}
}

// A pipe that ends while the build VM still runs leaves no closer goroutine
// behind, on a real named pipe: BuildVM.copyConsole re-dials after each end,
// and once the pipe is gone no closer from an earlier connection is alive.
// Closing stop then ends copyConsole and closes b.console.
func TestBuildVMConsoleEndsCloserWhenPipeEnds(t *testing.T) {
	path := filepath.Join(t.TempDir(), consoleFile)
	f := startBuildVMConsoleFixture(t, "closer", path)

	var want []byte
	for i, msg := range []string{"one;", "two;", "three;"} {
		attempt := i + 1
		conn := acceptBuildVMConsole(t, f.listener, attempt)
		if err := writeWithin(conn, attempt, []byte(msg), consoleFixtureBound); err != nil {
			t.Fatal(err)
		}
		conn.Close()
		want = append(want, msg...)
	}
	// A closer count of 0 also holds before the last connection starts, so
	// wait until the log holds every message before the count proves that the
	// closer of the last connection returned.
	waitForBuildVMConsoleMarker(t, f.build, path, string(want))
	f.listener.Close()
	waitConsoleClosers(t, 0)
	select {
	case <-f.build.console:
		t.Fatal("copyConsole returned while the build VM still runs")
	default:
	}

	f.stop()
	waitBuildVMConsole(t, f.build)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("console.log = %q, want every connection appended: %q", got, want)
	}
}

// Closing stop, or the exit of the compute system, closes a live console
// connection that blocks, ends copyConsole and then closes b.console.
func TestBuildVMConsoleStopClosesLiveConnection(t *testing.T) {
	const marker = "boot;"
	for _, tc := range []struct {
		name string
		stop func(f *buildVMConsoleFixture)
	}{
		{"stop", func(f *buildVMConsoleFixture) { f.stop() }},
		{"exited", func(f *buildVMConsoleFixture) { f.exit() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), consoleFile)
			f := startBuildVMConsoleFixture(t, "live-"+tc.name, path)

			// The guest side stays open and writes once, so the copy
			// blocks in Read on a live connection.
			conn := acceptBuildVMConsole(t, f.listener, 1)
			if err := writeWithin(conn, 1, []byte(marker), consoleFixtureBound); err != nil {
				t.Fatal(err)
			}
			// The buffered pipe can accept the write before the copy reads it.
			waitForBuildVMConsoleMarker(t, f.build, path, marker)
			waitConsoleClosers(t, 1)
			requireOpenSignal(t, f.build.console, "build console completion before shutdown")

			tc.stop(f)
			waitBuildVMConsole(t, f.build)
			waitConsoleClosers(t, 0)
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != marker {
				t.Fatalf("console.log = %q, want %q", got, marker)
			}
		})
	}
}

// A console log that cannot open ends copyConsole at once, without a dial,
// and still closes b.console. A counting dialer proves the zero dials: a
// listener timeout cannot, because go-winio retries a dial that ends at once.
// The dialer fails at once, so a dial attempt fails the test on its count and
// not on a timeout.
func TestBuildVMConsoleLogOpenFailureReturnsWithoutDial(t *testing.T) {
	// The parent directory does not exist, so OpenFile fails.
	path := filepath.Join(t.TempDir(), "missing", consoleFile)
	var dials atomic.Int32
	f := startBuildVMConsoleDialerFixture(t, path, func() (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("unexpected console dial after a failed log open")
	})
	waitBuildVMConsole(t, f.build)
	if got := dials.Load(); got != 0 {
		t.Fatalf("console dialer called %d times after a failed log open, want 0", got)
	}
	waitConsoleClosers(t, 0)
}

func TestBuildVMConsoleMissingRedialTimesOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), consoleFile)
	f := startBuildVMConsoleFixture(t, "missing-redial", path)
	conn := acceptBuildVMConsole(t, f.listener, 1)
	// Stop the copy while the first connection is live to suppress the redial.
	f.stop()
	waitBuildVMConsole(t, f.build)
	conn.Close()

	expectBuildVMConsoleAcceptTimeout(t, f.listener, 2)
	waitConsoleClosers(t, 0)
}

type buildVMConsoleAcceptProbe struct {
	net.Listener
	done chan struct{}
}

func (p buildVMConsoleAcceptProbe) Accept() (net.Conn, error) {
	defer close(p.done)
	return p.Listener.Accept()
}

func expectBuildVMConsoleAcceptTimeout(t *testing.T, listener net.Listener, attempt int) {
	t.Helper()
	probe := buildVMConsoleAcceptProbe{Listener: listener, done: make(chan struct{})}
	conn, err := acceptWithin(probe, attempt, buildVMConsoleProbeBound)
	if conn != nil {
		conn.Close()
		t.Fatalf("accept attempt %d unexpectedly connected", attempt)
	}
	want := fmt.Sprintf("accept attempt %d timed out", attempt)
	if !errors.Is(err, errConsoleFixtureTimeout) || !strings.Contains(err.Error(), want) {
		t.Fatalf("accept error = %v, want %q", err, want)
	}
	// acceptWithin closes the listener without waiting for the blocked Accept to
	// return, so the probe exits shortly after this point. A single non-blocking
	// check races with that exit (it failed on slow Windows runners), so wait for
	// the exit within the fixture bound. A real hang still fails the test.
	select {
	case <-probe.done:
	case <-time.After(consoleFixtureBound):
		t.Fatalf("accept attempt %d did not exit after closing the listener", attempt)
	}
	checkBuildVMConsoleListenerClosed(t, listener)
}

func checkBuildVMConsoleListenerClosed(t *testing.T, listener net.Listener) {
	t.Helper()
	conn, err := acceptWithin(listener, 1, buildVMConsoleProbeBound)
	if conn != nil {
		conn.Close()
	}
	if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("accept after listener cleanup = %v, want %v", err, net.ErrClosed)
	}
}

func TestBuildVMConsoleStalledWriteTimesOut(t *testing.T) {
	pipe, listener := listenBuildVMConsole(t, "stalled-write")
	t.Cleanup(func() { listener.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), consoleFixtureBound)
	defer cancel()
	var client net.Conn
	var dialErr error
	dialed := make(chan struct{})
	t.Cleanup(func() {
		<-dialed
		if client != nil {
			client.Close()
		}
	})
	go func() {
		defer close(dialed)
		client, dialErr = winio.DialPipeContext(ctx, pipe)
	}()
	conn := acceptBuildVMConsole(t, listener, 1)
	<-dialed
	if dialErr != nil {
		t.Fatal(dialErr)
	}

	// The client never reads, so this write cannot fit in the pipe buffer.
	err := writeWithin(conn, 1, bytes.Repeat([]byte("a"), 1<<20), buildVMConsoleProbeBound)
	if !errors.Is(err, errConsoleFixtureTimeout) || !strings.Contains(err.Error(), "guest write attempt 1 timed out") {
		t.Fatalf("guest write error = %v, want timeout on attempt 1", err)
	}
	checkBuildVMConsoleConnClosed(t, conn)
}

// The fixture cleanup, which runs when the early-return subtest ends, stops
// the build VM and waits for copyConsole while the guest connection is still
// open. The parent test, and not the subtest, closes the guest endpoint, and
// only after it observes the worker exit, so the test cannot pass because the
// accept helper closed the connection first.
func TestBuildVMConsoleCleanupClosesLiveConnection(t *testing.T) {
	var f *buildVMConsoleFixture
	var conn net.Conn
	// Registered before the subtest, so it runs after the subtest's fixture
	// cleanup and still closes the guest endpoint when an assertion fails.
	t.Cleanup(func() {
		if conn != nil {
			conn.Close()
		}
	})
	if !t.Run("early-return", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), consoleFile)
		f = startBuildVMConsoleFixture(t, "cleanup", path)
		// Do not register a close of the guest endpoint here: the cleanup of
		// this subtest runs the fixture cleanup, and the guest connection
		// must stay live until it has ended the worker.
		accepted, err := acceptWithin(f.listener, 1, consoleFixtureBound)
		if err != nil {
			t.Fatal(err)
		}
		conn = accepted
		waitConsoleClosers(t, 1)
		requireOpenSignal(t, f.build.console, "build console completion before fixture cleanup")
	}) {
		return
	}

	checkBuildVMConsoleListenerClosed(t, f.listener)
	select {
	case <-f.build.console:
	default:
		t.Fatal("fixture cleanup returned before copyConsole ended")
	}
	waitConsoleClosers(t, 0)
	// The worker has exited and the parent has not closed the guest endpoint
	// yet, so a write fails because the worker end is gone, not because the
	// guest endpoint is closed.
	checkBuildVMConsolePeerGone(t, conn)
	conn.Close()
	checkBuildVMConsoleConnClosed(t, conn)
}

// checkBuildVMConsolePeerGone requires that a write on the guest endpoint
// fails because the worker end is gone and the guest endpoint is still open.
func checkBuildVMConsolePeerGone(t *testing.T, conn net.Conn) {
	t.Helper()
	err := writeWithin(conn, 1, []byte("x"), buildVMConsoleProbeBound)
	if err == nil {
		t.Fatal("guest write succeeded after the worker exited, want the worker end gone")
	}
	if errors.Is(err, os.ErrClosed) || errors.Is(err, errConsoleFixtureTimeout) {
		t.Fatalf("guest write after worker exit = %v, want a worker-end-gone error on a still open guest endpoint", err)
	}
}

func checkBuildVMConsoleConnClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	err := writeWithin(conn, 1, []byte("x"), buildVMConsoleProbeBound)
	if !errors.Is(err, os.ErrClosed) {
		t.Fatalf("guest write after connection cleanup = %v, want %v", err, os.ErrClosed)
	}
}
