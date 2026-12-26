// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

type blockingWriter struct{ entered, release chan struct{} }

func (b blockingWriter) Write(p []byte) (int, error) {
	b.entered <- struct{}{}
	<-b.release
	return len(p), nil
}

func TestAbandonableWriterKeepsFrameOrderAndErrors(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	w := newAbandonableWriter(t.Context(), &buf)
	for _, s := range []string{"a\n", "b\n", "c\n"} {
		if n, err := w.Write([]byte(s)); err != nil || n != len(s) {
			t.Fatalf("Write(%q) = %d, %v", s, n, err)
		}
	}
	if buf.String() != "a\nb\nc\n" {
		t.Fatalf("frames = %q, want them in write order", buf.String())
	}
	want := errors.New("closed reader")
	failing := newAbandonableWriter(t.Context(), errWriter{want})
	if _, err := failing.Write([]byte("x")); !errors.Is(err, want) {
		t.Fatalf("Write error = %v, want %v", err, want)
	}
}

// awaitWriterEntry waits until the fake writer is entered. A caller result
// before entry, or neither within the deadline, fails the test, so that its
// deferred cleanup runs instead of the test hanging.
func awaitWriterEntry(t *testing.T, entered <-chan struct{}, done <-chan error) {
	t.Helper()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("Write returned before it reached the writer: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("Write did not reach the writer")
	}
}

type errWriter struct{ err error }

func (e errWriter) Write([]byte) (int, error) { return 0, e.err }

func TestAbandonableWriterReleasesBlockedWrite(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		release func(cancel context.CancelFunc, w *abandonableWriter)
	}{
		{"context", func(cancel context.CancelFunc, _ *abandonableWriter) { cancel() }},
		{"close", func(_ context.CancelFunc, w *abandonableWriter) { _ = w.Close() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			bw := blockingWriter{entered: make(chan struct{}, 1), release: make(chan struct{})}
			// Let the abandoned goroutine finish after the test.
			defer close(bw.release)
			w := newAbandonableWriter(ctx, bw)
			done := make(chan error, 1)
			go func() { _, err := w.Write([]byte("frame")); done <- err }()
			awaitWriterEntry(t, bw.entered, done)
			tc.release(cancel, w)
			select {
			case err := <-done:
				if !errors.Is(err, io.ErrClosedPipe) {
					t.Fatalf("Write error = %v, want %v", err, io.ErrClosedPipe)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("a blocked Write was not released")
			}
			if _, err := w.Write([]byte("later")); !errors.Is(err, io.ErrClosedPipe) {
				t.Fatalf("Write after release = %v, want %v", err, io.ErrClosedPipe)
			}
		})
	}
}

func TestAbandonableWriterAbandonsStalledWriteAfterInputEnds(t *testing.T) {
	t.Parallel()
	bw := blockingWriter{entered: make(chan struct{}, 1), release: make(chan struct{})}
	// Let the abandoned goroutine finish after the test.
	defer close(bw.release)
	w := newAbandonableWriter(t.Context(), bw)
	w.grace = 50 * time.Millisecond
	done := make(chan error, 1)
	go func() { _, err := w.Write([]byte("frame")); done <- err }()
	awaitWriterEntry(t, bw.entered, done)
	// A write blocked while the input is still open stays blocked: the
	// client may still read it.
	select {
	case err := <-done:
		t.Fatalf("Write returned %v before the input ended", err)
	case <-time.After(200 * time.Millisecond):
	}
	w.InputEnded()
	select {
	case err := <-done:
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("Write error = %v, want %v", err, io.ErrClosedPipe)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a stalled Write was not abandoned after the input ended")
	}
	if _, err := w.Write([]byte("later")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("Write after abandonment = %v, want %v", err, io.ErrClosedPipe)
	}
}

// slowReaderWriter accepts one chunk per delay, like a client that reads its
// output slowly but steadily.
type slowReaderWriter struct {
	delay time.Duration
	buf   bytes.Buffer
}

func (s *slowReaderWriter) Write(p []byte) (int, error) {
	time.Sleep(s.delay)
	return s.buf.Write(p)
}

func TestAbandonableWriterKeepsProgressingWriteAfterInputEnds(t *testing.T) {
	t.Parallel()
	sink := &slowReaderWriter{delay: 20 * time.Millisecond}
	w := newAbandonableWriter(t.Context(), sink)
	w.grace = 500 * time.Millisecond
	w.InputEnded()
	// Thirty chunks take about 600 ms, longer than the grace period, but each
	// chunk completes within it.
	frame := bytes.Repeat([]byte("x"), 30*writeChunkSize)
	n, err := w.Write(frame)
	if err != nil || n != len(frame) {
		t.Fatalf("Write = %d, %v, want the whole frame", n, err)
	}
	if sink.buf.Len() != len(frame) {
		t.Fatalf("sink received %d bytes, want %d", sink.buf.Len(), len(frame))
	}
}

func TestAbandonableWriterRecordsProgressOnTheMonotonicClock(t *testing.T) {
	t.Parallel()
	w := newAbandonableWriter(t.Context(), io.Discard)
	defer w.Close()
	if _, err := w.Write([]byte("frame")); err != nil {
		t.Fatal(err)
	}
	// time.Since measures elapsed time, unaffected by a system clock change,
	// only when its argument has a monotonic clock reading. Round(0) removes
	// that reading, so the two values differ only when it is present. A test
	// cannot change the system clock, so it checks this property.
	last := w.lastProgress()
	if last == last.Round(0) {
		t.Fatalf("last progress %v has no monotonic clock reading", last)
	}
}

func TestInputEndReaderReportsEnd(t *testing.T) {
	t.Parallel()
	ended := 0
	r := &inputEndReader{ReadCloser: io.NopCloser(bytes.NewReader([]byte("ab"))), onEnd: func() { ended++ }}
	buf := make([]byte, 8)
	if n, err := r.Read(buf); n != 2 || err != nil || ended != 0 {
		t.Fatalf("Read = %d, %v with %d end reports, want 2, nil, 0", n, err, ended)
	}
	if _, err := r.Read(buf); err != io.EOF || ended != 1 {
		t.Fatalf("Read = %v with %d end reports, want EOF, 1", err, ended)
	}
}
