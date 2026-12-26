// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/delinoio/mono/go/sandrun"
)

// interruptingSink accepts the first allowed writes. The next write cancels the
// invocation context and then blocks until the test ends, like a write to a
// full pipe whose reader stalled: the CLI abandons it.
type interruptingSink struct {
	cancel  context.CancelFunc
	release chan struct{}

	mu      sync.Mutex
	allowed int
	data    bytes.Buffer
}

func (s *interruptingSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	if s.allowed > 0 {
		s.allowed--
		s.data.Write(p)
		s.mu.Unlock()
		return len(p), nil
	}
	s.mu.Unlock()
	s.cancel()
	<-s.release
	return 0, errors.New("sink closed")
}

func (s *interruptingSink) delivered() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.String()
}

// newInterruptedWriter returns a JSON exec writer whose standard output
// delivers allowed writes and abandons the next one on an interrupt.
func newInterruptedWriter(t *testing.T, allowed int) (context.Context, *app, *execWriter, *interruptingSink) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	sink := &interruptingSink{cancel: cancel, release: make(chan struct{}), allowed: allowed}
	t.Cleanup(func() { close(sink.release) })
	a := &app{fmt: FormatJSON, env: Env{Stdout: sink, Stderr: &bytes.Buffer{}}}
	return ctx, a, newExecWriter(ctx, a), sink
}

func stdoutEvent(offset int64, data ...byte) sandrun.ExecEvent {
	return sandrun.ExecEvent{Kind: sandrun.ExecEventStdout, ExecID: "exec", Offset: offset, Data: data}
}

func stderrEvent(offset int64, data ...byte) sandrun.ExecEvent {
	return sandrun.ExecEvent{Kind: sandrun.ExecEventStderr, ExecID: "exec", Offset: offset, Data: data}
}

// replacementRecord is the JSON line of a replacement character for the
// pending bytes of stdout that begin at offset 0.
const replacementRecord = "{\"data\":\"\ufffd\",\"event\":\"stdout\",\"exec_id\":\"exec\",\"offset\":0}"

// An incomplete three-byte sequence: two pending bytes at the end of a chunk.
var incompleteRune = []byte{0xE2, 0x82}

// hint returns the attach command that finishExec prints for an interrupt after
// the SDK accepted the given offsets.
func hint(t *testing.T, ctx context.Context, a *app, w *execWriter, stdoutOffset, stderrOffset int64) string {
	t.Helper()
	err := a.finishExec(ctx, "session", w, nil, &sandrun.ExecStreamError{
		ExecID: "exec", StdoutOffset: stdoutOffset, StderrOffset: stderrOffset, Started: true, Err: errOutputAbandoned,
	})
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != ExitInterrupted {
		t.Fatalf("finishExec = %#v, want exit code %d", err, ExitInterrupted)
	}
	return ee.msg
}

func TestExecWriterKeepsDeliveredReplacementWhenTruncationNoticeIsAbandoned(t *testing.T) {
	t.Parallel()
	// One write passes (the replacement record); the notice is abandoned.
	ctx, a, w, sink := newInterruptedWriter(t, 1)
	if err := w.event(stdoutEvent(0, incompleteRune...)); err != nil {
		t.Fatalf("event(stdout) = %v, want nil", err)
	}
	err := w.event(sandrun.ExecEvent{Kind: sandrun.ExecEventOutputTruncated, ExecID: "exec", MissingStdout: sandrun.ByteRange{From: 2, To: 3}})
	if !errors.Is(err, errOutputAbandoned) {
		t.Fatalf("event(output_truncated) = %v, want %v", err, errOutputAbandoned)
	}
	if got, want := sink.delivered(), replacementRecord+"\n"; got != want {
		t.Errorf("delivered output = %q, want only the replacement record %q", got, want)
	}
	// The SDK holds offset 2: the first byte that was not delivered.
	if got := w.stdout.resumeOffset(2); got != 2 {
		t.Errorf("stdout resume offset = %d, want 2", got)
	}
	if msg := hint(t, ctx, a, w, 2, 0); !strings.Contains(msg, "--stdout-offset 2 --stderr-offset 0") {
		t.Errorf("hint = %q, want it to start stdout at offset 2", msg)
	}
}

func TestExecWriterKeepsPendingBytesWhenReplacementIsAbandoned(t *testing.T) {
	t.Parallel()
	ctx, a, w, sink := newInterruptedWriter(t, 0)
	if err := w.event(stdoutEvent(0, incompleteRune...)); err != nil {
		t.Fatalf("event(stdout) = %v, want nil", err)
	}
	err := w.event(sandrun.ExecEvent{Kind: sandrun.ExecEventOutputTruncated, ExecID: "exec", MissingStdout: sandrun.ByteRange{From: 2, To: 3}})
	if !errors.Is(err, errOutputAbandoned) {
		t.Fatalf("event(output_truncated) = %v, want %v", err, errOutputAbandoned)
	}
	if got := sink.delivered(); got != "" {
		t.Errorf("delivered output = %q, want none", got)
	}
	if got := w.stdout.resumeOffset(2); got != 0 {
		t.Errorf("stdout resume offset = %d, want 0", got)
	}
	if msg := hint(t, ctx, a, w, 2, 0); !strings.Contains(msg, "--stdout-offset 0 --stderr-offset 0") {
		t.Errorf("hint = %q, want it to start stdout at offset 0", msg)
	}
}

func TestExecWriterKeepsDeliveredReplacementWhenDataAfterGapIsAbandoned(t *testing.T) {
	t.Parallel()
	ctx, a, w, sink := newInterruptedWriter(t, 1)
	if err := w.event(stdoutEvent(0, incompleteRune...)); err != nil {
		t.Fatalf("event(stdout) = %v, want nil", err)
	}
	// Offsets 2 to 4 are missing, so the pending bytes become a replacement
	// record before the data that follows the gap.
	err := w.event(stdoutEvent(5, 'a', 'b'))
	if !errors.Is(err, errOutputAbandoned) {
		t.Fatalf("event(stdout after gap) = %v, want %v", err, errOutputAbandoned)
	}
	if got, want := sink.delivered(), replacementRecord+"\n"; got != want {
		t.Errorf("delivered output = %q, want only the replacement record %q", got, want)
	}
	if got := w.stdout.resumeOffset(2); got != 2 {
		t.Errorf("stdout resume offset = %d, want 2", got)
	}
	if msg := hint(t, ctx, a, w, 2, 0); !strings.Contains(msg, "--stdout-offset 2 --stderr-offset 0") {
		t.Errorf("hint = %q, want it to start stdout at offset 2", msg)
	}
}

func TestExecWriterResumeOffsetsReflectEachStreamReplacement(t *testing.T) {
	t.Parallel()
	// Both streams hold pending bytes. The stdout replacement record is
	// delivered; the stderr one is abandoned.
	ctx, a, w, sink := newInterruptedWriter(t, 1)
	if err := w.event(stdoutEvent(0, incompleteRune...)); err != nil {
		t.Fatalf("event(stdout) = %v, want nil", err)
	}
	if err := w.event(stderrEvent(10, incompleteRune...)); err != nil {
		t.Fatalf("event(stderr) = %v, want nil", err)
	}
	err := w.event(sandrun.ExecEvent{
		Kind: sandrun.ExecEventOutputTruncated, ExecID: "exec",
		MissingStdout: sandrun.ByteRange{From: 2, To: 3}, MissingStderr: sandrun.ByteRange{From: 12, To: 13},
	})
	if !errors.Is(err, errOutputAbandoned) {
		t.Fatalf("event(output_truncated) = %v, want %v", err, errOutputAbandoned)
	}
	if got, want := sink.delivered(), replacementRecord+"\n"; got != want {
		t.Errorf("delivered output = %q, want only the stdout replacement record %q", got, want)
	}
	if msg := hint(t, ctx, a, w, 2, 12); !strings.Contains(msg, "--stdout-offset 2 --stderr-offset 10") {
		t.Errorf("hint = %q, want stdout at offset 2 and stderr at offset 10", msg)
	}
}

func TestExecWriterOrdersReplacementBeforeTruncationNotice(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	a := &app{fmt: FormatJSON, env: Env{Stdout: &out, Stderr: &bytes.Buffer{}}}
	w := newExecWriter(t.Context(), a)
	if err := w.event(stdoutEvent(0, incompleteRune...)); err != nil {
		t.Fatalf("event(stdout) = %v, want nil", err)
	}
	if err := w.event(sandrun.ExecEvent{Kind: sandrun.ExecEventOutputTruncated, ExecID: "exec", MissingStdout: sandrun.ByteRange{From: 2, To: 3}}); err != nil {
		t.Fatalf("event(output_truncated) = %v, want nil", err)
	}
	want := replacementRecord + "\n" +
		`{"event":"output_truncated","exec_id":"exec","missing_stderr":{"from":0,"to":0},"missing_stdout":{"from":2,"to":3}}` + "\n"
	if got := out.String(); got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
	if len(w.stdout.pending) != 0 {
		t.Errorf("pending bytes after truncation = %v, want none", w.stdout.pending)
	}
}
