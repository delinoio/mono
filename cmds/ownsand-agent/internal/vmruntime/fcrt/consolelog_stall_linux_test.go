// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// makeWedgedLog replaces the firecracker log of dir by a FIFO that nothing
// reads. A write to it blocks once the pipe buffer is full, like a write to
// stalled storage. The returned file keeps the FIFO open for reading and
// writing, which lets the agent open it for appending without blocking; the
// test never reads from it.
func makeWedgedLog(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, logFile)
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	hold, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open the FIFO: %v", err)
	}
	t.Cleanup(func() { _ = hold.Close() })
}

// A write to the console log that never returns must not keep the exit of a
// child unpublished: the child is reaped, the launch publishes its exit after
// a bounded wait for the output, and a later stop returns at once.
func TestStartProcessStalledLogWriteDoesNotHoldExit(t *testing.T) {
	// The fake prints more than the FIFO holds (64 KiB on Linux), so the copy
	// of its output blocks in a write to the FIFO, but less than the FIFO, the
	// copy buffer and the output pipe hold together (about 160 KiB), so the
	// child itself never blocks and exits while the write is still stalled.
	bin := writeFakeFirecracker(t, `head -c 120000 /dev/zero | tr '\0' a; exit 0`)
	r := bareRuntime(Options{Binary: bin, VMsDir: t.TempDir()})
	r.logDrainTimeout, r.logAbandonTimeout = 300*time.Millisecond, 300*time.Millisecond
	r.stopTimeout = 5 * time.Second
	dir := r.vmDir("sbx")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	makeWedgedLog(t, dir)
	v := &vm{id: "sbx", dir: dir}

	start := time.Now()
	// The fake never opens the API socket and exits, so startProcess fails;
	// the exit channel is what is under test.
	_ = r.startProcess(context.Background(), v)
	select {
	case <-v.exited:
	case <-time.After(15 * time.Second):
		t.Fatal("a stalled log write kept the exit of the reaped child unpublished")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("exit published after %s, want a bounded wait", elapsed)
	}
	begin := time.Now()
	if err := r.stop(v); err != nil {
		t.Fatalf("stop after the exit: %v", err)
	}
	if elapsed := time.Since(begin); elapsed > time.Second {
		t.Fatalf("stop took %s after the exit was published", elapsed)
	}
}

// A normal child whose log write completes keeps its output, and the exit is
// published only after the output drained.
func TestStartProcessPublishesExitAfterOutputDrained(t *testing.T) {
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
			body: `head -c 120000 /dev/zero | tr '\0' a; exit 0`, stallOn: "stalled after the child exit", wedged: true,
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
				makeWedgedLog(t, dir)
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
