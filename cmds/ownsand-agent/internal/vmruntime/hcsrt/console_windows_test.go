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
	t.Parallel()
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
func TestCopyConsoleEndsCloserWhenPipeEnds(t *testing.T) { //nolint:paralleltest // Not parallel: checks goroutine stacks across the process.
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

func TestBuildVMRequiresConfirmedExit(t *testing.T) { //nolint:paralleltest // Not parallel: replaces stopSystemTimeout.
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
	closeErr := b.Close()
	if !errors.Is(closeErr, errStopUnconfirmed) {
		t.Fatalf("Close = %v, want an unconfirmed stop", closeErr)
	}
	if again := b.Close(); again != closeErr {
		t.Fatalf("second Close = %v, want the first result %v", again, closeErr)
	}
	waitForSignal(t, b.sys.closed, "handle closed")
	waitForSignal(t, b.console, "build console stopped")
	requireOpenSignal(t, b.Exited(), "build VM exit")
	if err := b.WaitExit(t.Context(), time.Second); !errors.Is(err, errSystemHandleClosed) {
		t.Fatalf("WaitExit after Close = %v, want handle closed error", err)
	}
}

func TestBuildVMWaitExitAcceptsConfirmation(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
func TestBuildVMConsoleEndsCloserWhenPipeEnds(t *testing.T) { //nolint:paralleltest // Not parallel: checks goroutine stacks across the process.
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
func TestBuildVMConsoleStopClosesLiveConnection(t *testing.T) { //nolint:paralleltest // Not parallel: checks goroutine stacks across the process.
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
func TestBuildVMConsoleLogOpenFailureReturnsWithoutDial(t *testing.T) { //nolint:paralleltest // Not parallel: checks goroutine stacks across the process.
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
