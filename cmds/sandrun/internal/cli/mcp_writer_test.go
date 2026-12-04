// SPDX-License-Identifier: Apache-2.0

package cli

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
			<-bw.entered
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
