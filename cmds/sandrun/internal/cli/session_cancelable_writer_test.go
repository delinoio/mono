// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// gateWriter blocks every write until release is closed and records the data.
// entered closes when the first write has started, so a test can cancel only
// after the sink holds a pending write.
type gateWriter struct {
	entered     chan struct{}
	release     chan struct{}
	enterOnce   sync.Once
	releaseOnce sync.Once
	mu          sync.Mutex
	data        []byte
}

func newGateWriter(t *testing.T) *gateWriter {
	t.Helper()
	g := &gateWriter{entered: make(chan struct{}), release: make(chan struct{})}
	// Release the sink on every exit path so the abandoned write goroutine ends.
	t.Cleanup(g.open)
	return g
}

// open unblocks the sink. It is safe to call more than once.
func (g *gateWriter) open() {
	g.releaseOnce.Do(func() { close(g.release) })
}

// waitEntered fails the test unless a write reaches the sink in time.
func (g *gateWriter) waitEntered(t *testing.T) {
	t.Helper()
	select {
	case <-g.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the write did not reach the underlying writer")
	}
}

func (g *gateWriter) Write(p []byte) (int, error) {
	g.enterOnce.Do(func() { close(g.entered) })
	<-g.release
	g.mu.Lock()
	defer g.mu.Unlock()
	g.data = append(g.data, p...)
	return len(p), nil
}

func (g *gateWriter) written() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return string(g.data)
}

func TestCancelableWriterAbandonsBlockedWrite(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	gate := newGateWriter(t)
	w := &cancelableWriter{ctx: ctx, w: gate}
	result := make(chan error, 1)
	go func() {
		_, err := w.Write([]byte("first"))
		result <- err
	}()
	// Cancel only after the sink holds the write, so the test covers a
	// cancellation during a pending write and not one before it starts. The
	// sink stays blocked until the abandonment checks end.
	gate.waitEntered(t)
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, errOutputAbandoned) {
			t.Fatalf("blocked write returned %v, want %v", err, errOutputAbandoned)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the blocked write did not stop waiting after cancellation")
	}
	// Later writes must not interleave with the unfinished one.
	if n, err := w.Write([]byte("second")); n != 0 || !errors.Is(err, errOutputAbandoned) {
		t.Fatalf("write after abandon = %d, %v, want 0 and %v", n, err, errOutputAbandoned)
	}
	gate.open()
	deadline := time.Now().Add(5 * time.Second)
	for gate.written() != "first" {
		if time.Now().After(deadline) {
			t.Fatalf("underlying writer received %q, want only the abandoned write", gate.written())
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	if got := gate.written(); got != "first" {
		t.Fatalf("underlying writer received %q, want only the abandoned write", got)
	}
}

// TestCancelableWriterAbandonedWriteKeepsOriginalBytes overwrites the caller's
// buffer after the abandonment, while the sink still holds the pending write.
// The race detector also reports a shared buffer.
func TestCancelableWriterAbandonedWriteKeepsOriginalBytes(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	gate := newGateWriter(t)
	w := &cancelableWriter{ctx: ctx, w: gate}
	buf := []byte("original")
	result := make(chan error, 1)
	go func() {
		_, err := w.Write(buf)
		result <- err
	}()
	gate.waitEntered(t)
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, errOutputAbandoned) {
			t.Fatalf("blocked write returned %v, want %v", err, errOutputAbandoned)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the blocked write did not stop waiting after cancellation")
	}
	copy(buf, "REUSED!!")
	if n, err := w.Write([]byte("later")); n != 0 || !errors.Is(err, errOutputAbandoned) {
		t.Fatalf("write after abandon = %d, %v, want 0 and %v", n, err, errOutputAbandoned)
	}
	gate.open()
	deadline := time.Now().Add(5 * time.Second)
	for gate.written() == "" {
		if time.Now().After(deadline) {
			t.Fatal("the abandoned write never reached the underlying writer")
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	if got := gate.written(); got != "original" {
		t.Fatalf("underlying writer received %q, want the original bytes", got)
	}
}

func TestCancelableWriterDeliversWithoutCancellation(t *testing.T) {
	t.Parallel()
	gate := newGateWriter(t)
	gate.open()
	w := &cancelableWriter{ctx: t.Context(), w: gate}
	if n, err := w.Write([]byte("data")); n != 4 || err != nil || gate.written() != "data" {
		t.Fatalf("write = %d, %v, wrote %q, want 4, nil and data", n, err, gate.written())
	}
}
