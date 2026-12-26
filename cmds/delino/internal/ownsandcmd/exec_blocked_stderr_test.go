// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// stallingWriter accepts writes until one contains marker. That write and
// every later one block until release closes, like a write to a full pipe
// whose reader stays open.
type stallingWriter struct {
	marker  string
	blocked chan struct{}
	release chan struct{}

	mu       sync.Mutex
	stalled  bool
	attempts []string
}

func newStallingWriter(t *testing.T, marker string) *stallingWriter {
	t.Helper()
	w := &stallingWriter{marker: marker, blocked: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(w.release) })
	return w
}

func (w *stallingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.attempts = append(w.attempts, string(p))
	if !w.stalled && strings.Contains(string(p), w.marker) {
		w.stalled = true
		close(w.blocked)
	}
	stalled := w.stalled
	w.mu.Unlock()
	if stalled {
		<-w.release
	}
	return len(p), nil
}

// attemptsFromStall returns the writes from the first blocked one.
func (w *stallingWriter) attemptsFromStall() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i, p := range w.attempts {
		if strings.Contains(p, w.marker) {
			return append([]string(nil), w.attempts[i:]...)
		}
	}
	return nil
}

// TestExecInterruptWhileStandardErrorIsBlocked cancels the command while one
// write to standard error is blocked. The command must end, and no other write
// may follow the abandoned one.
func TestExecInterruptWhileStandardErrorIsBlocked(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		command string
		flags   []string
		marker  string
		code    int
	}{
		// The result of the exec follows the warning in the stream.
		{name: "truncation warning", command: "trunc", marker: "output was lost", code: ExitInterrupted},
		{name: "guest stderr data", command: "echo", marker: "err\xff", code: ExitInterrupted},
		{name: "verbose record", command: "echo", flags: []string{"--verbose"}, marker: "DEBUG", code: ExitInterrupted},
		// The exec already ended, so its status stays.
		{name: "diagnostic of a finished exec", command: "timeout", marker: "the exec timeout", code: ExitExecTimedOut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRunner(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stderr := newStallingWriter(t, tc.marker)
			args := append(append([]string{"--no-color"}, tc.flags...), "sandbox", "exec", r.f.sb, "--", tc.command)
			done := runInBackground(ctx, r, io.Discard, stderr, args)
			awaitStall(t, stderr, done)
			cancel()
			if code := awaitExit(t, done); code != tc.code {
				t.Fatalf("exit %d, want %d", code, tc.code)
			}
			if got := stderr.attemptsFromStall(); len(got) != 1 {
				t.Fatalf("writes to standard error from the blocked one = %q, want only the blocked write", got)
			}
		})
	}
}

// TestExecInterruptDiagnosticOnBlockedStandardError blocks the interrupt
// diagnostic itself, as when a consumer of standard error is already full.
func TestExecInterruptDiagnosticOnBlockedStandardError(t *testing.T) {
	t.Parallel()
	r := newRunner(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stdout := newExecSignalWriter("ab", nil)
	stderr := newStallingWriter(t, "interrupted")
	done := runInBackground(ctx, r, stdout, stderr, []string{"--no-color", "sandbox", "exec", r.f.sb, "--", "stall-complete"})
	select {
	case <-stdout.signal:
	case <-time.After(20 * time.Second):
		t.Fatal("the command did not write the output")
	}
	cancel()
	if code := awaitExit(t, done); code != ExitInterrupted {
		t.Fatalf("exit %d, want %d", code, ExitInterrupted)
	}
	if got := stderr.attemptsFromStall(); len(got) != 1 || "error: interrupted; the command keeps running in the sandbox\n" != got[0] {
		t.Fatalf("writes to standard error = %q, want the interrupt diagnostic once", got)
	}
}

// TestExecFailedTruncationWarningKeepsTheResult checks that a warning that
// fails with its own error does not change the status of the exec.
func TestExecFailedTruncationWarningKeepsTheResult(t *testing.T) {
	t.Parallel()
	r := newRunner(t)
	code := r.runWriters(io.Discard, outputError{errDiskFull}, "--no-color", "sandbox", "exec", r.f.sb, "--", "trunc")
	if code != ExitDataPath {
		t.Fatalf("exit %d, want %d", code, ExitDataPath)
	}
}

// outputError fails every write with err.
type outputError struct{ err error }

func (w outputError) Write([]byte) (int, error) { return 0, w.err }

func runInBackground(ctx context.Context, r *runner, stdout, stderr io.Writer, args []string) <-chan int {
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, Env{
			Args:   args,
			Stdin:  strings.NewReader(""),
			Stdout: stdout,
			Stderr: stderr,
			LookupEnv: func(k string) (string, bool) {
				v, ok := r.env[k]
				return v, ok
			},
		})
	}()
	return done
}

func awaitStall(t *testing.T, w *stallingWriter, done <-chan int) {
	t.Helper()
	select {
	case <-w.blocked:
	case code := <-done:
		t.Fatalf("the command ended with %d before the write of %q", code, w.marker)
	case <-time.After(20 * time.Second):
		t.Fatalf("the command did not write %q", w.marker)
	}
}

func awaitExit(t *testing.T, done <-chan int) int {
	t.Helper()
	select {
	case code := <-done:
		return code
	case <-time.After(5 * time.Second):
		t.Fatal("the command did not end after one interrupt while standard error was blocked")
		return 0
	}
}
