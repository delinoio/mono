// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"context"
	"errors"
	"testing"
	"time"
)

// lateReadWriter reads its input only after release is closed, like a write
// that stays blocked on a full pipe, and then reports the bytes that it read.
type lateReadWriter struct {
	release chan struct{}
	read    chan string
}

func newLateReadWriter() *lateReadWriter {
	return &lateReadWriter{release: make(chan struct{}), read: make(chan string, 1)}
}

func (l *lateReadWriter) Write(p []byte) (int, error) {
	<-l.release
	l.read <- string(p)
	return len(p), nil
}

// abandonWrite writes buf through a cancelableWriter on sink with a canceled
// context and returns after the wrapper gave up on the write.
func abandonWrite(t *testing.T, sink *lateReadWriter, buf []byte) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := &cancelableWriter{ctx: ctx, w: sink}
	if n, err := w.Write(buf); n != 0 || !errors.Is(err, errOutputAbandoned) {
		t.Fatalf("blocked write = %d, %v, want 0 and %v", n, err, errOutputAbandoned)
	}
}

func lateRead(t *testing.T, sink *lateReadWriter) string {
	t.Helper()
	select {
	case got := <-sink.read:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("the abandoned write did not finish after its release")
		return ""
	}
}

// The io.Writer contract lets the caller reuse its buffer as soon as Write
// returns, also while an abandoned write is still running.
func TestCancelableWriterAbandonedWriteKeepsItsBytesWhenTheBufferIsReused(t *testing.T) {
	t.Parallel()
	sink := newLateReadWriter()
	buf := []byte("before")
	abandonWrite(t, sink, buf)
	copy(buf, "reused")
	close(sink.release)
	if got := lateRead(t, sink); got != "before" {
		t.Fatalf("abandoned write read %q, want %q", got, "before")
	}
}

// The reuse here is not ordered with the read of the sink, so the race detector
// reports it when both access the same memory.
func TestCancelableWriterAbandonedWriteDoesNotRaceWithBufferReuse(t *testing.T) {
	t.Parallel()
	sink := newLateReadWriter()
	buf := []byte("before")
	abandonWrite(t, sink, buf)
	close(sink.release)
	copy(buf, "reused")
	if got := lateRead(t, sink); got != "before" {
		t.Fatalf("abandoned write read %q, want %q", got, "before")
	}
}

// cancelThenShortWriter cancels the context during its write and then fails
// after it accepted a part of the input.
type cancelThenShortWriter struct {
	cancel context.CancelFunc
	n      int
	err    error
}

func (c *cancelThenShortWriter) Write([]byte) (int, error) {
	c.cancel()
	return c.n, c.err
}

func TestCancelableWriterKeepsTheCountOfAWriteThatEndsWithinTheGracePeriod(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	w := &cancelableWriter{ctx: ctx, w: &cancelThenShortWriter{cancel: cancel, n: 2, err: errDiskFull}}
	if n, err := w.Write([]byte("data")); n != 2 || !errors.Is(err, errDiskFull) {
		t.Fatalf("write = %d, %v, want 2 and %v", n, err, errDiskFull)
	}
}
