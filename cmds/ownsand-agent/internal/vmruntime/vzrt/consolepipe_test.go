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
	"sync"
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

// blockingLog is a log destination whose Write blocks until release is
// called, like a capped log on a stalled file system. It records every chunk
// that its Write accepts.
type blockingLog struct {
	entered     chan struct{} // closed when the first Write starts
	released    chan struct{}
	enterOnce   sync.Once
	releaseOnce sync.Once

	mu     sync.Mutex
	chunks []string
}

func newBlockingLog() *blockingLog {
	return &blockingLog{entered: make(chan struct{}), released: make(chan struct{})}
}

func (l *blockingLog) Write(p []byte) (int, error) {
	l.enterOnce.Do(func() { close(l.entered) })
	<-l.released
	l.mu.Lock()
	l.chunks = append(l.chunks, string(p))
	l.mu.Unlock()
	return len(p), nil
}

func (l *blockingLog) release() { l.releaseOnce.Do(func() { close(l.released) }) }

func (l *blockingLog) written() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.chunks...)
}

// TestConsoleDrainFinishIsBoundedWhenTheLogWriteBlocks blocks the destination
// Write, so closing the reader cannot interrupt the drain. finish must still
// return, report the timeout and mark the drain abandoned. The fixture
// releases the Write at cleanup, and the abandoned goroutine then ends
// without writing the output that it never read.
func TestConsoleDrainFinishIsBoundedWhenTheLogWriteBlocks(t *testing.T) {
	log := newBlockingLog()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	drain := startConsoleDrain(r, log)
	t.Cleanup(func() {
		log.release()
		cleanupConsolePipe(t, r, w, nil, drain.done)
	})
	if _, err := io.WriteString(w, "first"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-log.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the drain never reached the log Write")
	}
	// Output that the blocked drain has not read yet.
	if _, err := io.WriteString(w, "second"); err != nil {
		t.Fatal(err)
	}

	finished := make(chan bool, 1)
	start := time.Now()
	go func() { finished <- drain.finish(20 * time.Millisecond) }()
	select {
	case timedOut := <-finished:
		if !timedOut {
			t.Fatal("finish reported EOF while the log Write was blocked")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("finish did not return while the log Write was blocked")
	}
	if elapsed := time.Since(start); elapsed > 20*time.Millisecond+abortJoinTimeout+2*time.Second {
		t.Fatalf("finish took %s, want a bounded wait", elapsed)
	}
	if !drain.wasAbandoned() {
		t.Fatal("the drain was not marked abandoned")
	}
	select {
	case <-drain.done:
		t.Fatal("the drain exited while its log Write was still blocked")
	default:
	}

	log.release()
	select {
	case <-drain.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the abandoned drain did not exit after the log Write returned")
	}
	if got := log.written(); len(got) != 1 || got[0] != "first" {
		t.Fatalf("log writes = %q, want only the chunk that was in flight", got)
	}
}

// TestConsoleDrainAbortIsBoundedWhenTheLogWriteBlocks covers the abort of an
// attach that the caller does not use after all.
func TestConsoleDrainAbortIsBoundedWhenTheLogWriteBlocks(t *testing.T) {
	log := newBlockingLog()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	drain := startConsoleDrain(r, log)
	t.Cleanup(func() {
		log.release()
		cleanupConsolePipe(t, r, w, nil, drain.done)
	})
	if _, err := io.WriteString(w, "x"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-log.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the drain never reached the log Write")
	}
	aborted := make(chan struct{})
	go func() {
		defer close(aborted)
		drain.abort()
	}()
	select {
	case <-aborted:
	case <-time.After(5 * time.Second):
		t.Fatal("abort did not return while the log Write was blocked")
	}
	if !drain.wasAbandoned() {
		t.Fatal("the drain was not marked abandoned")
	}
}

// TestAttemptWriterDiscardsWritesAfterDetach checks the gate that keeps an
// abandoned drain out of the log of a later attempt.
func TestAttemptWriterDiscardsWritesAfterDetach(t *testing.T) {
	var log bytes.Buffer
	w := &attemptWriter{log: &log}
	if n, err := w.Write([]byte("before")); n != 6 || err != nil {
		t.Fatalf("Write before detach = (%d, %v), want (6, nil)", n, err)
	}
	w.detach()
	if n, err := w.Write([]byte("after")); n != 5 || err != nil {
		t.Fatalf("Write after detach = (%d, %v), want (5, nil)", n, err)
	}
	if got := log.String(); got != "before" {
		t.Fatalf("log = %q, want %q", got, "before")
	}
}

// TestConsoleDrainDrainsToEOFThroughAnUnblockedSlowLog is the control for the
// blocked-writer tests: a log that stalls for a short time and then accepts
// writes still drains to EOF, with no timeout and no abandonment.
func TestConsoleDrainDrainsToEOFThroughAnUnblockedSlowLog(t *testing.T) {
	log := newBlockingLog()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	drain := startConsoleDrain(r, log)
	t.Cleanup(func() {
		log.release()
		cleanupConsolePipe(t, r, w, nil, drain.done)
	})
	if _, err := io.WriteString(w, "all output"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		log.release()
	}()
	if drain.finish(5 * time.Second) {
		t.Fatal("a log that accepts writes timed out before EOF")
	}
	if drain.wasAbandoned() {
		t.Fatal("a drained console was marked abandoned")
	}
	if got := log.written(); len(got) != 1 || got[0] != "all output" {
		t.Fatalf("log writes = %q, want the whole output", got)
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
