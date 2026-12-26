// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

// firstWriteGate blocks its first Write until release is closed, like a full
// pipe that the client later drains, and counts the writes it was given.
type firstWriteGate struct {
	release chan struct{}
	calls   atomic.Int32
}

func (g *firstWriteGate) Write(p []byte) (int, error) {
	if g.calls.Add(1) == 1 {
		<-g.release
	}
	return len(p), nil
}

func TestAbandonableWriterStartsNoChunkAfterAbandonment(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		abandon func(cancel context.CancelFunc, w *abandonableWriter)
	}{
		{"context", func(cancel context.CancelFunc, _ *abandonableWriter) { cancel() }},
		{"close", func(_ context.CancelFunc, w *abandonableWriter) { _ = w.Close() }},
		{"stall after input end", func(_ context.CancelFunc, w *abandonableWriter) { w.InputEnded() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				sink := &firstWriteGate{release: make(chan struct{})}
				w := newAbandonableWriter(ctx, sink)
				defer func() { _ = w.Close() }()
				done := make(chan error, 1)
				go func() { _, err := w.Write(make([]byte, 3*writeChunkSize)); done <- err }()
				synctest.Wait()
				if got := sink.calls.Load(); got != 1 {
					t.Fatalf("underlying writes before abandonment = %d, want 1", got)
				}
				tc.abandon(cancel, w)
				// The caller returns while the first chunk is still blocked.
				if err := <-done; !errors.Is(err, io.ErrClosedPipe) {
					t.Errorf("Write error = %v, want %v", err, io.ErrClosedPipe)
				}
				close(sink.release)
				synctest.Wait()
				if got := sink.calls.Load(); got != 1 {
					t.Errorf("underlying writes = %d, want only the one in flight at abandonment", got)
				}
			})
		})
	}
}
