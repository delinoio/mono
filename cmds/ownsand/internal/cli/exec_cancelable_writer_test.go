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

func TestCancelableWriterDeliversWithoutCancellation(t *testing.T) {
	t.Parallel()
	gate := &gateWriter{release: make(chan struct{})}
	close(gate.release)
	w := &cancelableWriter{ctx: t.Context(), w: gate}
	if n, err := w.Write([]byte("data")); n != 4 || err != nil || gate.written() != "data" {
		t.Fatalf("write = %d, %v, wrote %q, want 4, nil and data", n, err, gate.written())
	}
}

// TestCancelableWriterKeepsAWriteErrorThatRacesTheCancellation checks that a
// write that fails together with the cancellation reports its own error, and
// that a write on an already cancelled context still completes when the
// underlying writer accepts it at once.
func TestCancelableWriterKeepsAWriteErrorThatRacesTheCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	w := &cancelableWriter{ctx: ctx, w: &cancelThenFailWriter{cancel: cancel, err: errDiskFull}}
	if _, err := w.Write([]byte("data")); !errors.Is(err, errDiskFull) {
		t.Fatalf("write returned %v, want %v", err, errDiskFull)
	}

	done, stop := context.WithCancel(t.Context())
	stop()
	gate := &gateWriter{release: make(chan struct{})}
	close(gate.release)
	w = &cancelableWriter{ctx: done, w: gate}
	if n, err := w.Write([]byte("late")); n != 4 || err != nil || gate.written() != "late" {
		t.Fatalf("write on a cancelled context = %d, %v, wrote %q, want 4, nil and late", n, err, gate.written())
	}
}
