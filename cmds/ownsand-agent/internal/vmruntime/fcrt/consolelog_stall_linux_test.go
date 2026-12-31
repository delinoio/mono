// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// openLogFIFO replaces the firecracker log of dir by a FIFO that nothing reads
// and returns a non-blocking descriptor of it. The descriptor keeps the FIFO
// open for reading and writing, which lets the agent open it for appending
// without blocking; the test never reads from it.
func openLogFIFO(t *testing.T, dir string) int {
	t.Helper()
	path := filepath.Join(dir, logFile)
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open the FIFO: %v", err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	return fd
}

// fillPipe writes to the non-blocking pipe fd until even a one-byte write
// would block, whatever its capacity. A later write by the agent then blocks
// like a write to stalled storage.
func fillPipe(fd int) error {
	for _, chunk := range [][]byte{make([]byte, 4096), make([]byte, 1)} {
		for {
			_, err := unix.Write(fd, chunk)
			if errors.Is(err, unix.EAGAIN) {
				break
			}
			if err != nil && !errors.Is(err, unix.EINTR) {
				return err
			}
		}
	}
	return nil
}

var (
	errFakeNotExited = errors.New("the fake firecracker did not exit")
	errLogNotStalled = errors.New("the console log FIFO accepts data, so a log write does not stall")
)

// stalledLogOptions selects the fake child and the pipes of a
// stalledLogFixture.
type stalledLogOptions struct {
	script string
	// pipeSize sets the capacity of the output pipe and of the log FIFO; zero
	// keeps the host default, which Linux does not guarantee.
	pipeSize int
	// fillLog fills the log FIFO before the start, so that the first write of
	// the agent blocks. The child then needs no particular amount of output.
	fillLog bool
}

// stalledLogFixture runs startProcess in the background with a fake child
// whose console log is a FIFO.
type stalledLogFixture struct {
	r    *Runtime
	v    *vm
	logs *captureHandler
	// logFIFO is the descriptor of openLogFIFO. outputEnd duplicates the
	// write end of the output pipe of the child, to read the pipe's depth.
	logFIFO, outputEnd int
	// childExited closes when the child exited, before it is reaped.
	childExited chan struct{}
	// startDone closes when startProcess returned startErr.
	startDone chan struct{}
	startErr  error
}

func newStalledLogFixture(t *testing.T, opts stalledLogOptions) *stalledLogFixture {
	t.Helper()
	f := &stalledLogFixture{
		logs:        &captureHandler{},
		outputEnd:   -1,
		childExited: make(chan struct{}),
		startDone:   make(chan struct{}),
	}
	f.r = bareRuntime(Options{Binary: writeFakeFirecracker(t, opts.script), VMsDir: t.TempDir()})
	f.r.logger = slog.New(f.logs)
	f.r.logDrainTimeout, f.r.logAbandonTimeout = 300*time.Millisecond, 300*time.Millisecond
	f.r.stopTimeout = 5 * time.Second
	dir := f.r.vmDir("sbx")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	f.logFIFO = openLogFIFO(t, dir)
	if opts.pipeSize > 0 {
		if _, err := unix.FcntlInt(uintptr(f.logFIFO), unix.F_SETPIPE_SZ, opts.pipeSize); err != nil {
			t.Fatalf("set the log FIFO capacity: %v", err)
		}
	}
	if opts.fillLog {
		if err := fillPipe(f.logFIFO); err != nil {
			t.Fatalf("fill the log FIFO: %v", err)
		}
	}
	f.v = &vm{id: "sbx", dir: dir}

	waitExit, launchProcess := f.r.waitExit, f.r.launchProcess
	f.r.waitExit = func(pid int) error {
		err := waitExit(pid)
		if err == nil {
			close(f.childExited)
		}
		return err
	}
	f.r.launchProcess = func(ctx context.Context, cmd *exec.Cmd) error {
		out, ok := cmd.Stdout.(*os.File)
		if !ok {
			return fmt.Errorf("child output is %T, not a pipe file", cmd.Stdout)
		}
		fd, err := unix.FcntlInt(out.Fd(), unix.F_DUPFD_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("duplicate the output pipe: %w", err)
		}
		f.outputEnd = fd
		if opts.pipeSize > 0 {
			if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETPIPE_SZ, opts.pipeSize); err != nil {
				return fmt.Errorf("set the output pipe capacity: %w", err)
			}
		}
		return launchProcess(ctx, cmd)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer close(f.startDone)
		f.startErr = f.r.startProcess(ctx, f.v)
	}()
	// Runs before the FIFO closes: end the API readiness wait and the child,
	// whatever assertion failed.
	t.Cleanup(func() {
		cancel()
		<-f.startDone
		if err := f.r.stop(f.v); err != nil {
			t.Errorf("stop the fake firecracker: %v", err)
		}
		if f.outputEnd >= 0 {
			_ = unix.Close(f.outputEnd)
		}
	})
	return f
}

// awaitStalledLogWrite returns nil once the child exited and a console log
// write is stalled: the agent took the output of the child from the output
// pipe, and the log FIFO accepts no data. An error names the precondition that
// the fixture did not reach.
func (f *stalledLogFixture) awaitStalledLogWrite(timeout time.Duration) error {
	deadline := time.After(timeout)
	select {
	case <-f.childExited:
	case <-f.startDone:
		// A start that fails before the launch never observes an exit.
		select {
		case <-f.childExited:
		default:
			return fmt.Errorf("%w: startProcess returned first: %w", errFakeNotExited, f.startErr)
		}
	case <-deadline:
		return fmt.Errorf("%w within %s", errFakeNotExited, timeout)
	}
	for {
		queued, err := unix.IoctlGetInt(f.outputEnd, unix.TIOCINQ)
		if err != nil {
			return fmt.Errorf("read the depth of the output pipe: %w", err)
		}
		if queued == 0 {
			break
		}
		select {
		case <-deadline:
			return fmt.Errorf("the agent left %d bytes in the output pipe for %s", queued, timeout)
		case <-time.After(5 * time.Millisecond):
		}
	}
	switch _, err := unix.Write(f.logFIFO, []byte{0}); {
	case errors.Is(err, unix.EAGAIN):
		return nil
	case err == nil:
		return errLogNotStalled
	default:
		return fmt.Errorf("probe the console log FIFO: %w", err)
	}
}

// A write to the console log that never returns must not keep the exit of a
// child unpublished: the child is reaped, the launch publishes its exit after
// a bounded wait for the output, and a later stop returns at once.
func TestStartProcessStalledLogWriteDoesNotHoldExit(t *testing.T) {
	t.Parallel()
	for name, pipeSize := range map[string]int{"default pipes": 0, "8 KiB pipes": 8 << 10} {
		t.Run(name, func(t *testing.T) {
			f := newStalledLogFixture(t, stalledLogOptions{script: "echo stalled; exit 0", pipeSize: pipeSize, fillLog: true})
			if err := f.awaitStalledLogWrite(10 * time.Second); err != nil {
				t.Fatalf("setup failure: %v", err)
			}
			select {
			case <-f.v.Exited():
			case <-time.After(10 * time.Second):
				t.Fatal("a stalled log write kept the exit of the reaped child unpublished")
			}
			// The stalled write, not another path, ended the wait for the output.
			const abandoned = "firecracker log write is stalled after the child exit; abandoning the output copy"
			// The runtime logs it on its own goroutine, so it can arrive after
			// the exit.
			for deadline := time.Now().Add(10 * time.Second); f.logs.count(slog.LevelError, abandoned) != 1; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the exit was published without abandoning the stalled log write")
				}
			}
			begin := time.Now()
			if err := f.r.stop(f.v); err != nil {
				t.Fatalf("stop after the exit: %v", err)
			}
			if elapsed := time.Since(begin); elapsed > time.Second {
				t.Fatalf("stop took %s after the exit was published", elapsed)
			}
		})
	}
}

// A fixture that cannot reach the stalled state reports the missing
// precondition and not a failure of the runtime.
func TestStalledLogFixtureReportsMissingPrecondition(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		opts    stalledLogOptions
		timeout time.Duration
		want    error
	}{
		"child keeps running": {
			opts:    stalledLogOptions{script: "exec sleep 30", fillLog: true},
			timeout: 200 * time.Millisecond,
			want:    errFakeNotExited,
		},
		"log does not stall": {
			opts:    stalledLogOptions{script: "echo stalled; exit 0"},
			timeout: 10 * time.Second,
			want:    errLogNotStalled,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStalledLogFixture(t, tc.opts)
			if err := f.awaitStalledLogWrite(tc.timeout); !errors.Is(err, tc.want) {
				t.Fatalf("awaitStalledLogWrite = %v, want %v", err, tc.want)
			}
		})
	}
}

// A normal child whose log write completes keeps its output, and the exit is
// published only after the output drained.
func TestStartProcessPublishesExitAfterOutputDrained(t *testing.T) {
	t.Parallel()
	bin := writeFakeFirecracker(t, `echo drained; exit 0`)
	r := bareRuntime(Options{Binary: bin, VMsDir: t.TempDir()})
	dir := r.vmDir("sbx")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	v := &vm{id: "sbx", dir: dir}
	runFake(t, r, v)
	got, err := os.ReadFile(filepath.Join(dir, logFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "drained\n" {
		t.Fatalf("log = %q, want the output of the child", got)
	}
}

// A descendant that keeps the output pipe open after the child exited ends
// the wait at the drain timeout: the exit is published, and the output that
// reached the log before is kept.
func TestStartProcessStrayDescendantDoesNotHoldExit(t *testing.T) {
	t.Parallel()
	bin := writeFakeFirecracker(t, `echo before; sleep 3 & exit 0`)
	r := bareRuntime(Options{Binary: bin, VMsDir: t.TempDir()})
	r.logDrainTimeout, r.logAbandonTimeout = 200*time.Millisecond, 200*time.Millisecond
	dir := r.vmDir("sbx")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	v := &vm{id: "sbx", dir: dir}
	start := time.Now()
	runFake(t, r, v)
	if elapsed := time.Since(start); elapsed > 2500*time.Millisecond {
		t.Fatalf("exit published after %s, want the drain timeout to end the wait", elapsed)
	}
	got, err := os.ReadFile(filepath.Join(dir, logFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "before\n" {
		t.Fatalf("log = %q, want the output written before the exit", got)
	}
}

// stallingSink is a log sink that stalls on the first record that contains
// match and releases it when the test ends. The slog handler holds its mutex
// across the write, so every later record waits behind it, as on a stalled
// stderr of the agent.
type stallingSink struct {
	match   []byte
	stalled chan struct{}
	release chan struct{}
	once    sync.Once

	mu  sync.Mutex
	buf bytes.Buffer
}

func newStallingSink(t *testing.T, match string) *stallingSink {
	t.Helper()
	s := &stallingSink{match: []byte(match), stalled: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(s.unstall)
	return s
}

func (s *stallingSink) unstall() {
	select {
	case <-s.release:
	default:
		close(s.release)
	}
}

func (s *stallingSink) Write(p []byte) (int, error) {
	if bytes.Contains(p, s.match) {
		s.once.Do(func() { close(s.stalled) })
		<-s.release
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *stallingSink) contains(sub string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Contains(s.buf.String(), sub)
}

// A console teardown diagnostic that the log sink never takes must not keep the
// exit of a reaped child unpublished, and a later stop must not time out: the
// cap warning holds the output copy and then the close of the log, and the
// diagnostics of the output cleanup run after the copy budget expired. The
// diagnostics appear once the sink takes records again.
func TestStartProcessStalledDiagnosticDoesNotHoldExit(t *testing.T) {
	t.Parallel()
	// Slightly more than the cap, so that the rest of the output fits in the
	// pipe and the child exits although the copy stalls in the cap warning.
	overCap := fmt.Sprintf(`head -c %d /dev/zero | tr '\0' a; exit 0`, vmruntime.ConsoleLogLimit+1000)
	for name, tc := range map[string]struct {
		body    string
		stallOn string
		want    []string
		// wantSize is the expected size of the console log.
		wantSize int64
		wedged   bool
	}{
		"cap warning": {
			body: overCap, stallOn: "reached the cap", wantSize: vmruntime.ConsoleLogLimit,
			want: []string{"reached the cap", "firecracker log write is stalled after the child exit"},
		},
		"open pipe diagnostic": {
			body: `echo before; sleep 3 & exit 0`, stallOn: "did not reach EOF", wantSize: int64(len("before\n")),
			want: []string{"did not reach EOF"},
		},
		"stalled write diagnostic": {
			body: `echo stalled; exit 0`, stallOn: "stalled after the child exit", wedged: true,
			want: []string{"firecracker log write is stalled after the child exit"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := bareRuntime(Options{Binary: writeFakeFirecracker(t, tc.body), VMsDir: t.TempDir()})
			sink := newStallingSink(t, tc.stallOn)
			r.logger = slog.New(slog.NewJSONHandler(sink, nil))
			r.logDrainTimeout, r.logAbandonTimeout = 300*time.Millisecond, 300*time.Millisecond
			r.stopTimeout = 5 * time.Second
			dir := r.vmDir("sbx")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, logFile)
			t.Cleanup(func() { vmruntime.ForgetCappedLog(path) })
			if tc.wedged {
				// A full FIFO stalls the first write of the agent at any
				// pipe capacity.
				if err := fillPipe(openLogFIFO(t, dir)); err != nil {
					t.Fatalf("fill the log FIFO: %v", err)
				}
			}
			v := &vm{id: "sbx", dir: dir}

			// The fake never opens the API socket, so startProcess fails; the
			// exit channel is what is under test.
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = r.startProcess(context.Background(), v)
			}()
			select {
			case <-done:
			case <-time.After(15 * time.Second):
				t.Fatal("startProcess did not return after the child exit")
			}
			select {
			case <-v.exited:
			case <-time.After(10 * time.Second):
				t.Fatal("a stalled diagnostic kept the exit of the reaped child unpublished")
			}
			if err := r.stop(v); err != nil {
				t.Fatalf("stop after the exit: %v", err)
			}
			select {
			case <-sink.stalled:
			case <-time.After(10 * time.Second):
				t.Fatalf("no diagnostic with %q reached the sink", tc.stallOn)
			}
			if !tc.wedged {
				st, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if st.Size() != tc.wantSize {
					t.Fatalf("log size = %d, want %d", st.Size(), tc.wantSize)
				}
			}
			sink.unstall()
			for _, want := range tc.want {
				for deadline := time.Now().Add(10 * time.Second); !sink.contains(want); time.Sleep(10 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("diagnostic %q did not reach the sink", want)
					}
				}
			}
		})
	}
}
