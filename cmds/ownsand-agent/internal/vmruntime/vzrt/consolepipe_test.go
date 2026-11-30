// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// TestDrainConsoleKeepsTheCapAndNeverBlocksTheProducer writes 1 MiB to the
// pipe in 4 KiB chunks: every write completes (the pipe never fills), the
// drain returns after the write end closes, and the shared writer keeps the
// first 64 bytes only.
func TestDrainConsoleKeepsTheCapAndNeverBlocksTheProducer(t *testing.T) {
	const limit = 64
	path := filepath.Join(t.TempDir(), "console.log")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	w, err := vmruntime.OpenCappedLog(path, limit, logger, "sbx", vmruntime.ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	r, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	drain := startConsoleDrain(r, w)
	producerDone := make(chan struct{})
	t.Cleanup(func() { cleanupConsolePipe(t, r, pw, producerDone, drain.done) })

	want := make([]byte, 0, 1<<20)
	written := make(chan error, 1)
	go func() {
		defer close(producerDone)
		defer pw.Close()
		chunk := make([]byte, 4096)
		for i := 0; i < (1<<20)/len(chunk); i++ {
			for j := range chunk {
				chunk[j] = byte('a' + (i+j)%26)
			}
			want = append(want, chunk...)
			if _, err := pw.Write(chunk); err != nil {
				written <- err
				return
			}
		}
		written <- nil
	}()
	select {
	case err := <-written:
		if err != nil {
			t.Fatalf("producer write failed: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the producer blocked: the pipe was not drained")
	}
	select {
	case <-drain.done:
	case <-time.After(10 * time.Second):
		t.Fatal("console drain did not return after the write end closed")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want[:limit]) {
		t.Fatalf("console.log = %d bytes, want the first %d bytes of the output", len(got), limit)
	}
	// The drain closed the read end.
	if _, err := r.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("read after drain = %v, want os.ErrClosed", err)
	}
}

func cleanupConsolePipe(t *testing.T, r, w *os.File, producerDone, drained <-chan struct{}) {
	t.Helper()
	// Close both ends before waiting so a blocked read or write can return.
	for _, end := range []*os.File{r, w} {
		if err := end.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Errorf("close console pipe %s: %v", end.Name(), err)
		}
	}

	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for producerDone != nil || drained != nil {
		select {
		case <-producerDone:
			producerDone = nil
		case <-drained:
			drained = nil
		case <-timer.C:
			t.Errorf("console pipe cleanup timed out (producer pending: %t, drain pending: %t)", producerDone != nil, drained != nil)
			return
		}
	}
}

func TestConsoleDrainPreservesRestorePrefixBeforeFallback(t *testing.T) {
	const restoreOutput = "restore:"
	const fallbackOutput = "boot output"
	const limit = len(restoreOutput) + len("boot")
	path := filepath.Join(t.TempDir(), "console.log")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	log, err := vmruntime.OpenCappedLog(path, int64(limit), logger, "sbx", vmruntime.ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })

	restoreRead, restoreWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	restore := startConsoleDrain(restoreRead, log)
	written := make(chan error, 1)
	producerDone := make(chan struct{})
	t.Cleanup(func() { cleanupConsolePipe(t, restoreRead, restoreWrite, producerDone, restore.done) })
	go func() {
		defer close(producerDone)
		defer restoreWrite.Close()
		time.Sleep(20 * time.Millisecond)
		_, err := io.WriteString(restoreWrite, restoreOutput)
		written <- err
	}()
	if restore.finish(5 * time.Second) {
		t.Fatal("restore drain timed out before EOF")
	}
	if err := <-written; err != nil {
		t.Fatalf("write restore output: %v", err)
	}

	bootRead, bootWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	boot := startConsoleDrain(bootRead, log)
	t.Cleanup(func() { cleanupConsolePipe(t, bootRead, bootWrite, nil, boot.done) })
	if _, err := io.WriteString(bootWrite, fallbackOutput); err != nil {
		t.Fatalf("write fallback output: %v", err)
	}
	if err := bootWrite.Close(); err != nil {
		t.Fatal(err)
	}
	if boot.finish(5 * time.Second) {
		t.Fatal("fallback drain timed out before EOF")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := (restoreOutput + fallbackOutput)[:limit]; string(got) != want {
		t.Fatalf("console log = %q, want %q", got, want)
	}
}

func TestConsoleDrainAbortsWhenWriterRemainsOpen(t *testing.T) {
	skipIfPipeReadCannotBeInterrupted(t)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	drain := startConsoleDrain(r, io.Discard)
	t.Cleanup(func() { cleanupConsolePipe(t, r, w, nil, drain.done) })
	finished := make(chan bool, 1)
	go func() { finished <- drain.finish(20 * time.Millisecond) }()
	select {
	case timedOut := <-finished:
		if !timedOut {
			t.Fatal("drain finished before its open writer timed out")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("closing the reader did not unblock the drain")
	}
	select {
	case <-drain.done:
	default:
		t.Fatal("finish returned before the drain exited")
	}
}

func TestConsoleDrainEndsWhenReaderClosesEarly(t *testing.T) {
	skipIfPipeReadCannotBeInterrupted(t)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	drain := startConsoleDrain(r, io.Discard)
	t.Cleanup(func() { cleanupConsolePipe(t, r, w, nil, drain.done) })
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if drain.finish(5 * time.Second) {
		t.Fatal("drain timed out after its reader closed")
	}
}

func skipIfPipeReadCannotBeInterrupted(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		// Closing the read end of a Windows os.Pipe can wait for a synchronous
		// ReadFile to finish (https://github.com/golang/go/issues/28477).
		// The production console drain runs only on macOS. Remove this skip
		// when Go cancels synchronous pipe reads on Close.
		t.Skip("closing a Windows pipe does not reliably interrupt a pending read")
	}
}
