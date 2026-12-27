// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"testing/synctest"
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

// trickleWriter accepts its input 1 KiB per step and returns from Write only
// after it accepted all of it, like a blocking pipe that a slow reader drains.
type trickleWriter struct {
	step time.Duration
	buf  bytes.Buffer
}

func (s *trickleWriter) Write(p []byte) (int, error) {
	for off := 0; off < len(p); off += 1 << 10 {
		time.Sleep(s.step)
		s.buf.Write(p[off:min(off+1<<10, len(p))])
	}
	return len(p), nil
}

// A client that accepts 16 KiB of a frame more slowly than the grace period
// still keeps reading, so the frame must arrive whole. It must also arrive
// whole while the input is open, where the grace period does not apply.
func TestAbandonableWriterKeepsSlowlyDrainedFrameWhole(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		inputEnded bool
		step       time.Duration
	}{
		// 16 KiB takes 800 ms, longer than the grace period of 500 ms.
		{"input ended", true, 50 * time.Millisecond},
		// Every single KiB takes longer than the grace period.
		{"input open", false, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				sink := &trickleWriter{step: tc.step}
				w := newAbandonableWriter(t.Context(), sink)
				// A failed Write leaves the sink writing: let it finish, so
				// that the test reports the failure instead of a deadlock.
				defer time.Sleep(time.Minute)
				defer func() { _ = w.Close() }()
				w.grace = 500 * time.Millisecond
				if tc.inputEnded {
					w.InputEnded()
				}
				frame := bytes.Repeat([]byte("0123456789abcdef"), 2<<10)
				n, err := w.Write(frame)
				if err != nil || n != len(frame) {
					t.Fatalf("Write = %d, %v, want the whole frame", n, err)
				}
				if !bytes.Equal(sink.buf.Bytes(), frame) {
					t.Fatalf("sink received %d bytes that differ from the %d byte frame", sink.buf.Len(), len(frame))
				}
			})
		})
	}
}

// stoppingWriter accepts its first write and then blocks until release is
// closed, like a client that stops reading.
type stoppingWriter struct {
	release         chan struct{}
	calls, accepted atomic.Int64
}

func (s *stoppingWriter) Write(p []byte) (int, error) {
	if s.calls.Add(1) > 1 {
		<-s.release
	}
	s.accepted.Add(int64(len(p)))
	return len(p), nil
}

func TestAbandonableWriterReportsAcceptedBytesOfAbandonedFrame(t *testing.T) {
	t.Parallel()
	const grace = 500 * time.Millisecond
	for _, tc := range []struct {
		name    string
		abandon func(cancel context.CancelFunc, w *abandonableWriter)
		// after is how long the abandonment takes.
		after time.Duration
	}{
		{"stall", func(context.CancelFunc, *abandonableWriter) {}, grace},
		{"context", func(cancel context.CancelFunc, _ *abandonableWriter) { cancel() }, 0},
		{"close", func(_ context.CancelFunc, w *abandonableWriter) { _ = w.Close() }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				sink := &stoppingWriter{release: make(chan struct{})}
				w := newAbandonableWriter(ctx, sink)
				defer func() { _ = w.Close() }()
				w.grace = grace
				w.InputEnded()
				start := time.Now()
				type result struct {
					n   int
					err error
				}
				done := make(chan result, 1)
				go func() {
					n, err := w.Write(make([]byte, 8*writeChunkSize))
					done <- result{n, err}
				}()
				synctest.Wait()
				tc.abandon(cancel, w)
				res := <-done
				if !errors.Is(res.err, io.ErrClosedPipe) {
					t.Errorf("Write error = %v, want %v", res.err, io.ErrClosedPipe)
				}
				if got := sink.accepted.Load(); int64(res.n) != got || got != writeChunkSize {
					t.Errorf("Write = %d with %d bytes accepted, want %d for both", res.n, got, writeChunkSize)
				}
				if got := time.Since(start); got != tc.after {
					t.Errorf("Write was released after %v, want %v", got, tc.after)
				}
				if n, err := w.Write([]byte("later")); n != 0 || !errors.Is(err, io.ErrClosedPipe) {
					t.Errorf("Write after abandonment = %d, %v, want 0, %v", n, err, io.ErrClosedPipe)
				}
				close(sink.release)
				synctest.Wait()
				if got := sink.calls.Load(); got != 2 {
					t.Errorf("underlying writes = %d, want only the one in flight after the accepted one", got)
				}
			})
		})
	}
}

// A real pipe makes room for a blocked write in its own units, so this checks
// the chunk size against the kernel with the default grace period.
func TestAbandonableWriterKeepsFrameWholeOnSlowlyDrainedPipe(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("depends on the buffer behavior of a Linux pipe")
	}
	r, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer pw.Close()

	// The reader takes 4 KiB per second until the write returns, then the
	// rest at once.
	written := make(chan struct{})
	received := make(chan int, 1)
	go func() {
		total, buf := 0, make([]byte, 1<<10)
		for {
			select {
			case <-written:
			case <-time.After(250 * time.Millisecond):
			}
			n, err := r.Read(buf)
			total += n
			if err != nil {
				received <- total
				return
			}
		}
	}()

	w := newAbandonableWriter(t.Context(), pw)
	defer func() { _ = w.Close() }()
	w.InputEnded()
	// More than the 64 KiB that the pipe buffers, by one byte past 80 KiB.
	frame := make([]byte, 80<<10+1)
	n, err := w.Write(frame)
	close(written)
	if err != nil || n != len(frame) {
		t.Fatalf("Write = %d, %v, want the whole frame", n, err)
	}
	if err := pw.Close(); err != nil {
		t.Fatal(err)
	}
	if got := <-received; got != len(frame) {
		t.Fatalf("reader received %d bytes, want %d", got, len(frame))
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
