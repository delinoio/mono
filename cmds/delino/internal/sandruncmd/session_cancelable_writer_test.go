// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// gateWriter blocks every write until release is closed and records the data.
type gateWriter struct {
	release chan struct{}
	mu      sync.Mutex
	data    []byte
}

func (g *gateWriter) Write(p []byte) (int, error) {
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
	gate := &gateWriter{release: make(chan struct{})}
	w := &cancelableWriter{ctx: ctx, w: gate}
	result := make(chan error, 1)
	go func() {
		_, err := w.Write([]byte("first"))
		result <- err
	}()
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
	close(gate.release)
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

// gatedReadWriter reports Write entry, blocks until release is closed, then
// reads its input and sends the bytes it saw. It reads the input only after the
// gate, like a write that waits on a full pipe.
type gatedReadWriter struct {
	entered chan struct{}
	release chan struct{}
	read    chan string
}

func (g *gatedReadWriter) Write(p []byte) (int, error) {
	g.entered <- struct{}{}
	<-g.release
	g.read <- string(p)
	return len(p), nil
}

// The io.Writer contract lets the caller reuse its buffer as soon as Write
// returns, also while an abandoned write is still running.
func TestCancelableWriterAbandonedWriteKeepsItsBytesWhenBufferIsReused(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	sink := &gatedReadWriter{
		entered: make(chan struct{}),
		release: make(chan struct{}),
		read:    make(chan string, 1),
	}
	w := &cancelableWriter{ctx: ctx, w: sink}
	buf := []byte("first")
	result := make(chan error, 1)
	go func() {
		_, err := w.Write(buf)
		result <- err
	}()
	select {
	case <-sink.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the write did not reach the underlying writer")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, errOutputAbandoned) {
			t.Fatalf("blocked write returned %v, want %v", err, errOutputAbandoned)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the blocked write did not stop waiting after cancellation")
	}
	// The caller may now reuse the buffer. Later writes still cannot reach the
	// abandoned sink.
	copy(buf, "other")
	if n, err := w.Write([]byte("third")); n != 0 || !errors.Is(err, errOutputAbandoned) {
		t.Fatalf("write after abandon = %d, %v, want 0 and %v", n, err, errOutputAbandoned)
	}
	close(sink.release)
	select {
	case got := <-sink.read:
		if got != "first" {
			t.Fatalf("abandoned write read %q, want %q", got, "first")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the abandoned write did not finish after its release")
	}
}

func TestCancelableWriterDeliversWithoutCancellation(t *testing.T) {
	t.Parallel()
	gate := &gateWriter{release: make(chan struct{})}
	close(gate.release)
	w := &cancelableWriter{ctx: t.Context(), w: gate}
	if n, err := w.Write([]byte("data")); n != 4 || err != nil || gate.written() != "data" {
		t.Fatalf("write = %d, %v, wrote %q, want 4, nil and data", n, err, gate.written())
	}
}
