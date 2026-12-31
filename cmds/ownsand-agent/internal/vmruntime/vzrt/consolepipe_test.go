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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// gateProbeLog is a gatedWriter that reports when a write was called and then
// waits for the test before it evaluates the gate. It models a drain goroutine
// that is paused at the boundary before the destination.
type gateProbeLog struct {
	inner       gatedWriter
	called      chan struct{}
	proceed     chan struct{}
	once        sync.Once
	proceedOnce sync.Once
}

func (l *gateProbeLog) release() { l.proceedOnce.Do(func() { close(l.proceed) }) }

func newGateProbeLog(inner gatedWriter) *gateProbeLog {
	return &gateProbeLog{inner: inner, called: make(chan struct{}), proceed: make(chan struct{})}
}

func (l *gateProbeLog) Write(p []byte) (int, error) { return l.WriteUnless(p, nil) }

func (l *gateProbeLog) WriteUnless(p []byte, canceled func() bool) (int, error) {
	l.once.Do(func() { close(l.called) })
	<-l.proceed
	return l.inner.WriteUnless(p, canceled)
}

// recordingGatedLog is the destination under a gateProbeLog.
type recordingGatedLog struct {
	mu     sync.Mutex
	chunks []string
}

func (l *recordingGatedLog) Write(p []byte) (int, error) { return l.WriteUnless(p, nil) }

func (l *recordingGatedLog) WriteUnless(p []byte, canceled func() bool) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if canceled != nil && canceled() {
		return len(p), nil
	}
	l.chunks = append(l.chunks, string(p))
	return len(p), nil
}

func (l *recordingGatedLog) written() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.chunks...)
}

// TestConsoleDrainDetachAtTheBoundaryBeforeTheLogWritesNothing detaches a drain
// whose write was called but has not entered the destination, then lets the
// write go on. The destination must receive nothing, because the gate is
// evaluated inside the destination and sees the detach.
func TestConsoleDrainDetachAtTheBoundaryBeforeTheLogWritesNothing(t *testing.T) {
	t.Parallel()
	skipIfPipeReadCannotBeInterrupted(t)
	dest := &recordingGatedLog{}
	probe := newGateProbeLog(dest)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	drain := startConsoleDrain(r, probe)
	t.Cleanup(func() {
		probe.release()
		cleanupConsolePipe(t, r, w, nil, drain.done)
	})
	if _, err := io.WriteString(w, "restore"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-probe.called:
	case <-time.After(5 * time.Second):
		t.Fatal("the drain never called the log Write")
	}
	drain.abort()
	if !drain.wasAbandoned() {
		t.Fatal("the drain was not marked abandoned while its write is paused")
	}
	probe.release()
	select {
	case <-drain.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the drain did not exit after the paused write continued")
	}
	if got := dest.written(); len(got) != 0 {
		t.Fatalf("log writes = %q, want none after detach", got)
	}
}

// TestConsoleDrainDelayedRestoreWriteCannotUseTheFallbackLog drives the real
// capped log: a write of the restore drain waits behind a stalled write, the
// drain is detached, the stall ends and a fallback drain writes. The log must
// hold the stalled bytes and the fallback output only. The late restore bytes
// must not reach the file or use up its cap.
func TestConsoleDrainDelayedRestoreWriteCannotUseTheFallbackLog(t *testing.T) {
	t.Parallel()
	skipIfPipeReadCannotBeInterrupted(t)
	const stallSize = 200_000 // above the buffer of a pipe, so the file write stalls
	destRead, destWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = destRead.Close() })
	capped, err := vmruntime.NewCappedLog(destWrite, int64(stallSize+len("boot output")), slog.New(slog.NewTextHandler(io.Discard, nil)), "sbx", vmruntime.ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = capped.Close() })

	stalledDone := make(chan struct{})
	holdsLog := make(chan struct{})
	go func() {
		defer close(stalledDone)
		// The gate runs once this write holds the log; the file write then stalls.
		_, _ = capped.WriteUnless(make([]byte, stallSize), func() bool { close(holdsLog); return false })
	}()
	select {
	case <-holdsLog:
	case <-time.After(5 * time.Second):
		t.Fatal("the stalled write never took the log")
	}
	// The restore drain's write is called while the stalled write holds the log.
	spy := &enteredLog{inner: capped, entered: make(chan struct{})}
	restoreRead, restoreWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	restore := startConsoleDrain(restoreRead, spy)
	t.Cleanup(func() { cleanupConsolePipe(t, restoreRead, restoreWrite, nil, restore.done) })
	if _, err := io.WriteString(restoreWrite, "late restore"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-spy.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the restore drain never called the log")
	}
	restore.abort()
	if !restore.wasAbandoned() {
		t.Fatal("the restore drain was not abandoned while its write waits")
	}

	// Release the stall. The restore goroutine now gets its turn on the log.
	var got bytes.Buffer
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		_, _ = io.Copy(&got, destRead)
	}()
	for _, c := range []chan struct{}{stalledDone, restore.done} {
		select {
		case <-c:
		case <-time.After(10 * time.Second):
			t.Fatal("a write did not return after the stall ended")
		}
	}
	// The fallback attempt writes to the same log.
	bootRead, bootWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	boot := startConsoleDrain(bootRead, capped)
	t.Cleanup(func() { cleanupConsolePipe(t, bootRead, bootWrite, nil, boot.done) })
	if _, err := io.WriteString(bootWrite, "boot output"); err != nil {
		t.Fatal(err)
	}
	if err := bootWrite.Close(); err != nil {
		t.Fatal(err)
	}
	if boot.finish(5 * time.Second) {
		t.Fatal("the fallback drain did not reach EOF")
	}
	if err := capped.Close(); err != nil {
		t.Fatal(err)
	}
	<-readDone
	want := append(make([]byte, stallSize), "boot output"...)
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("log = %d bytes ending %q, want %d bytes ending %q", got.Len(), got.Bytes()[max(0, got.Len()-16):], len(want), "boot output")
	}
}

// enteredLog reports when its first write was called, then forwards to the
// capped log through the gate.
type enteredLog struct {
	inner   gatedWriter
	entered chan struct{}
	once    sync.Once
}

func (l *enteredLog) Write(p []byte) (int, error) { return l.WriteUnless(p, nil) }

func (l *enteredLog) WriteUnless(p []byte, canceled func() bool) (int, error) {
	l.once.Do(func() { close(l.entered) })
	return l.inner.WriteUnless(p, canceled)
}

// TestDiscardWhilePendingKeepsTheGateInTheLog checks that the wrapper of a
// drain that started during a pending write passes the gate on.
func TestDiscardWhilePendingKeepsTheGateInTheLog(t *testing.T) {
	t.Parallel()
	dest := &recordingGatedLog{}
	pending := make(chan struct{})
	w := &discardWhilePending{log: dest, pending: pending}
	if n, err := w.WriteUnless([]byte("during"), func() bool { return false }); n != 6 || err != nil {
		t.Fatalf("WriteUnless while pending = (%d, %v), want (6, nil)", n, err)
	}
	close(pending)
	if n, err := w.WriteUnless([]byte("canceled"), func() bool { return true }); n != 8 || err != nil {
		t.Fatalf("canceled WriteUnless = (%d, %v), want (8, nil)", n, err)
	}
	if n, err := w.WriteUnless([]byte("after"), func() bool { return false }); n != 5 || err != nil {
		t.Fatalf("WriteUnless after pending = (%d, %v), want (5, nil)", n, err)
	}
	if got := dest.written(); len(got) != 1 || got[0] != "after" {
		t.Fatalf("log writes = %q, want only %q", got, "after")
	}
}

// TestConsoleDrainDrainsToEOFThroughAnUnblockedSlowLog is the control for the
// blocked-writer tests: a log that stalls for a short time and then accepts
// writes still drains to EOF, with no timeout and no abandonment.
func TestConsoleDrainDrainsToEOFThroughAnUnblockedSlowLog(t *testing.T) {
	t.Parallel()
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
