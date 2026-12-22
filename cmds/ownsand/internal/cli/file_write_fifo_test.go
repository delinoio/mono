// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"runtime/pprof"
	"strings"
	"syscall"
	"testing"
	"time"
)

func openTestFIFOWriter(t *testing.T, fifo string) *os.File {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			return f
		}
		if !errors.Is(err, syscall.ENXIO) || time.Now().After(deadline) {
			t.Fatalf("open FIFO writer: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// releaseAbandonedFIFOOpen releases a read-end open(2) that a canceled
// command left blocked on a FIFO with no writer. It makes one nonblocking
// writer open: success means a reader was blocked in open, and closing the
// writer lets that open return. ENXIO means no reader exists, because the
// command already closed the read end, so there is nothing to release.
// Retrying ENXIO would only wait out a deadline for a reader that is gone.
func releaseAbandonedFIFOOpen(t *testing.T, fifo string) {
	t.Helper()
	f, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ENXIO) {
		return
	}
	if err != nil {
		t.Fatalf("release abandoned FIFO open: %v", err)
	}
	_ = f.Close()
}

func TestReleaseAbandonedFIFOOpen(t *testing.T) {
	t.Parallel()
	t.Run("reader already closed", func(t *testing.T) {
		t.Parallel()
		fifo := makeFIFO(t)
		start := time.Now()
		releaseAbandonedFIFOOpen(t, fifo)
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("release took %v with no reader to release", elapsed)
		}
	})
	t.Run("reader blocked in open", func(t *testing.T) {
		t.Parallel()
		fifo := makeFIFO(t)
		opened := make(chan error, 1)
		go func() {
			f, err := os.OpenFile(fifo, os.O_RDONLY, 0)
			if f != nil {
				_ = f.Close()
			}
			opened <- err
		}()
		// The goroutine may not have entered open(2) yet, in which case the
		// release sees no reader. Repeat until the open returns.
		deadline := time.After(5 * time.Second)
		for {
			releaseAbandonedFIFOOpen(t, fifo)
			select {
			case err := <-opened:
				if err != nil {
					t.Fatalf("blocked reader open: %v", err)
				}
				return
			case <-deadline:
				t.Fatal("the blocked reader open was not released")
			case <-time.After(10 * time.Millisecond):
			}
		}
	})
}

func TestFileWriteInvalidGuestPathBeforeOpeningFIFO(t *testing.T) {
	r := newRunner(t)
	fifo := makeFIFO(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	res := r.runCtx(ctx, "--no-color", "file", "write", r.f.sb, "relative.txt", "--from", fifo)
	if ctx.Err() != nil && res.code == ExitError {
		// Release the blocked open if the regression returns.
		releaseAbandonedFIFOOpen(t, fifo)
	}
	if ctx.Err() != nil || res != (result{code: ExitUsage, stderr: invalidGuestPathStderr}) {
		t.Errorf("want usage error before the deadline, got %+v (context error: %v)", res, ctx.Err())
	}
	if calls := r.f.callNames(); len(calls) != 0 {
		t.Errorf("API received calls for an invalid guest path: %v", calls)
	}
}

func TestFileWriteFIFOWithoutWriterEndsOnCancel(t *testing.T) {
	r := newRunner(t)
	fifo := makeFIFO(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	label := fmt.Sprintf("write-open-%d", fifoWaitCounter.Add(1))
	done := make(chan result, 1)
	go pprof.Do(ctx, pprof.Labels(fifoWaitLabel, label), func(ctx context.Context) {
		done <- r.runCtx(ctx, "file", "write", r.f.sb, "/tmp/x", "--from", fifo)
	})
	// Without a writer the command stays blocked in open(2). Release it if
	// the readiness check fails, so that no goroutine outlives the test.
	ready := false
	defer func() {
		if !ready {
			releaseAbandonedFIFOOpen(t, fifo)
		}
	}()
	waitForFIFOWait(t, done, label, fifoOpenWaitFrames)
	ready = true
	cancel()
	select {
	case res := <-done:
		if res.code != ExitError || !strings.Contains(res.stderr, context.Canceled.Error()) {
			t.Errorf("want exit %d and a cancellation error, got %+v", ExitError, res)
		}
	case <-time.After(5 * time.Second):
		// Release the blocked open even if cancellation failed.
		releaseAbandonedFIFOOpen(t, fifo)
		t.Fatal("the command did not end after cancellation")
	}

	// A late writer releases a reader that is still blocked in open. A
	// reader that already closed needs no release. Once the abandoned reader
	// closes, a nonblocking writer open must fail with ENXIO.
	releaseAbandonedFIFOOpen(t, fifo)
	deadline := time.Now().Add(5 * time.Second)
	for {
		probe, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if errors.Is(err, syscall.ENXIO) {
			break
		}
		if err != nil {
			t.Fatalf("probe FIFO for readers: %v", err)
		}
		_ = probe.Close()
		if time.Now().After(deadline) {
			t.Fatal("the abandoned open kept the FIFO read end open")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if calls := r.f.callNames(); len(calls) != 0 {
		t.Fatalf("API received calls during a canceled FIFO open: %v", calls)
	}
}

func TestFileWriteFIFOWithStalledWriterEndsOnCancel(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
	}{
		{name: "idle"},
		{name: "partial chunk", data: "partial first chunk"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRunner(t)
			fifo := makeFIFO(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			label := fmt.Sprintf("write-stalled-%d", fifoWaitCounter.Add(1))
			done := make(chan result, 1)
			go pprof.Do(ctx, pprof.Labels(fifoWaitLabel, label), func(ctx context.Context) {
				done <- r.runCtx(ctx, "--no-color", "file", "write", r.f.sb, "/tmp/x", "--from", fifo)
			})
			// The nonblocking open succeeds only after the command has
			// opened the read end. The deferred Close and cancel release
			// the command if the readiness check below fails.
			writer := openTestFIFOWriter(t, fifo)
			defer writer.Close()
			if tc.data != "" {
				if _, err := writer.WriteString(tc.data); err != nil {
					t.Fatal(err)
				}
			}
			// The command left the open wait. Cancel only once it waits to
			// read from the stalled writer.
			waitForFIFOWait(t, done, label, fifoReadWaitFrames)
			cancel()
			select {
			case res := <-done:
				if res.code != ExitInterrupted || res.stderr != "error: interrupted; the write was not finished\n" {
					t.Fatalf("want exit %d and the interruption message, got %+v", ExitInterrupted, res)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("the command did not end while the FIFO writer stayed open")
			}
			if calls := r.f.callNames(); len(calls) != 0 {
				t.Fatalf("API received calls before the first chunk: %v", calls)
			}
			probe, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
			if probe != nil {
				_ = probe.Close()
			}
			if !errors.Is(err, syscall.ENXIO) {
				t.Fatalf("want the FIFO reader closed after cancellation, got %v", err)
			}
		})
	}
}

func TestFileWriteFIFOWithWriterSendsBytes(t *testing.T) {
	r := newRunner(t)
	fifo := makeFIFO(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan result, 1)
	go func() {
		done <- r.runCtx(ctx, "file", "write", r.f.sb, "/tmp/x", "--from", fifo)
	}()
	writer := openTestFIFOWriter(t, fifo)
	want := []byte("FIFO contents\x00\xff")
	_, writeErr := writer.Write(want)
	closeErr := writer.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done:
		if res.code != ExitOK || res.stderr != fmt.Sprintf("Wrote %d bytes.\n", len(want)) {
			t.Fatalf("write from FIFO: %+v", res)
		}
	case <-ctx.Done():
		t.Fatal("the command did not finish the FIFO upload")
	}
	r.f.mu.Lock()
	got := r.f.files["/tmp/x"]
	r.f.mu.Unlock()
	if !bytes.Equal(got, want) {
		t.Fatalf("uploaded bytes = %q, want %q", got, want)
	}
}
