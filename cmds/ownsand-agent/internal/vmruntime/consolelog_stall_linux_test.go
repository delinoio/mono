// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Close must not wait for a file write that is stalled, and the stalled write
// must not log a failure when it ends because of the close. The stall is a
// write to a FIFO that is not drained, once its pipe buffer is full.
func TestCappedLogCloseDoesNotWaitForStalledWrite(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "console.log")
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	// Opening for reading and writing keeps the later append-open from
	// blocking. The test reads only one byte, to see that the write started.
	hold, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	var events bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&events, nil))
	log, err := OpenCappedLog(path, ConsoleLogLimit, logger, "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}

	writeReturned := make(chan struct{})
	go func() {
		defer close(writeReturned)
		// More than the FIFO buffer holds: the write blocks.
		n, err := log.Write(make([]byte, 200_000))
		if n != 200_000 || err != nil {
			t.Errorf("Write = %d, %v, want all bytes consumed and no error", n, err)
		}
	}()
	// One byte at the reader shows that the writer entered the file write, so
	// Close cannot run before the stall, however late the goroutine starts.
	if err := hold.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(hold, make([]byte, 1)); err != nil {
		t.Fatalf("the write did not reach the file: %v", err)
	}
	select {
	case <-writeReturned:
		t.Fatal("the write did not stall; the fixture is not a stalled file")
	case <-time.After(100 * time.Millisecond):
	}

	closed := make(chan error, 1)
	go func() { closed <- log.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close waited for a stalled write")
	}
	// The closed handle ends the stalled write. Its error is not a failure of
	// the file.
	select {
	case <-writeReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("the stalled write did not return after Close")
	}
	if got := events.String(); strings.Contains(got, "write failed") {
		t.Errorf("events = %s, want no write failure for a write that Close ended", got)
	}
	// A write after Close still consumes its bytes at once.
	if n, err := log.Write([]byte("late")); n != 4 || err != nil {
		t.Fatalf("Write after Close = %d, %v", n, err)
	}
}

// gatedWriter is a file writer whose writes block until release is closed and
// then append through a second handle of the file, like a write that a stalled
// file system completes after the log closed its own handle. A write to a
// regular file cannot stall in a test any other way, and a FIFO write stops
// at the close instead of completing after it.
type gatedWriter struct {
	inner   fileWriter
	target  *os.File
	entered chan struct{}
	release chan struct{}
}

func (g *gatedWriter) write(_ *os.File, p []byte) (int, error) {
	close(g.entered)
	<-g.release
	return g.target.Write(p)
}

func (g *gatedWriter) stop(wait time.Duration) (bool, bool) { return g.inner.stop(wait) }

// openGatedLog opens a log whose next write stalls until the returned release
// function runs.
func openGatedLog(t *testing.T, path string, limit int64) (log *CappedLog, entered <-chan struct{}, release func()) {
	t.Helper()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	log, err := OpenCappedLog(path, limit, logger, "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	target, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = target.Close() })
	g := &gatedWriter{inner: log.file, target: target, entered: make(chan struct{}), release: make(chan struct{})}
	log.file = g
	var once sync.Once
	return log, g.entered, func() { once.Do(func() { close(g.release) }) }
}

// A write of an earlier opening that is still in flight when the next opening
// starts counts against the cap of the file: it completes after the later
// opening used its share, and the file still ends at the cap.
func TestCappedLogStalledWriteOfEarlierOpeningCountsAgainstCap(t *testing.T) {
	t.Parallel()
	const limit = 150_000
	path := filepath.Join(t.TempDir(), "firecracker.log")
	first, entered, release := openGatedLog(t, path, limit)
	defer release()
	writeReturned := make(chan struct{})
	go func() {
		defer close(writeReturned)
		if n, err := first.Write(bytes.Repeat([]byte("a"), 100_000)); n != 100_000 || err != nil {
			t.Errorf("first Write = %d, %v", n, err)
		}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first write did not reach the file")
	}
	// The bounded stop closes the log while its write is stalled.
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	// The fallback opening starts and uses the rest of the cap.
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	second, err := OpenCappedLog(path, limit, logger, "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := second.Write(bytes.Repeat([]byte("b"), 200_000)); n != 200_000 || err != nil {
		t.Fatalf("second Write = %d, %v: output after the cap must be consumed without an error", n, err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}

	// The stalled write completes after both openings wrote.
	release()
	select {
	case <-writeReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("the first write did not return after its release")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(got)) != limit {
		t.Fatalf("file size = %d, want exactly the cap %d", len(got), limit)
	}
	want := append(bytes.Repeat([]byte("b"), 50_000), bytes.Repeat([]byte("a"), 100_000)...)
	if !bytes.Equal(got, want) {
		t.Fatal("the file does not hold the 50000 bytes of the fallback and then the 100000 bytes of the stalled write")
	}
}

// Control: when the write of the earlier opening completes before the next
// opening, the file keeps its prefix and the next opening adds only the rest.
func TestCappedLogCompletedWriteOfEarlierOpeningKeepsSequentialCap(t *testing.T) {
	t.Parallel()
	const limit = 150_000
	path := filepath.Join(t.TempDir(), "firecracker.log")
	first, entered, release := openGatedLog(t, path, limit)
	writeReturned := make(chan struct{})
	go func() {
		defer close(writeReturned)
		first.Write(bytes.Repeat([]byte("a"), 100_000))
	}()
	<-entered
	release()
	<-writeReturned
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	second, err := OpenCappedLog(path, limit, logger, "sbx", ConsoleLogKindFirecracker)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := second.Write(bytes.Repeat([]byte("b"), 200_000)); n != 200_000 || err != nil {
		t.Fatalf("second Write = %d, %v", n, err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := append(bytes.Repeat([]byte("a"), 100_000), bytes.Repeat([]byte("b"), 50_000)...)
	if !bytes.Equal(got, want) {
		t.Fatalf("file = %d bytes, want the 100000 bytes of the first opening then 50000 of the second", len(got))
	}
}

// A write of an earlier opening that returns while the next opening opens the
// file must not be lost from the budget. The test holds the registry lock so
// that the opening waits there; the stalled write then completes. The opening
// must sample the size of the file after that write, not before it, or the
// stale size would erase the reservation of the finished write and the next
// opening would spend the same headroom again.
func TestCappedLogOpeningSamplesTheSizeAfterAnEarlierWriteSettles(t *testing.T) {
	t.Parallel()
	const limit = 150_000
	path := filepath.Join(t.TempDir(), "firecracker.log")
	first, entered, release := openGatedLog(t, path, limit)
	defer release()
	writeReturned := make(chan struct{})
	go func() {
		defer close(writeReturned)
		first.Write(bytes.Repeat([]byte("a"), 100_000))
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first write did not reach the file")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	logBudgets.Lock()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	opened := make(chan *CappedLog, 1)
	openErr := make(chan error, 1)
	go func() {
		second, err := OpenCappedLog(path, limit, logger, "sbx", ConsoleLogKindFirecracker)
		opened <- second
		openErr <- err
	}()
	// Let the opening run up to the registry lock.
	time.Sleep(200 * time.Millisecond)
	release()
	select {
	case <-writeReturned:
	case <-time.After(5 * time.Second):
		logBudgets.Unlock()
		t.Fatal("the first write did not return after its release")
	}
	logBudgets.Unlock()

	second := <-opened
	if err := <-openErr; err != nil {
		t.Fatal(err)
	}
	if n, err := second.Write(bytes.Repeat([]byte("b"), 200_000)); n != 200_000 || err != nil {
		t.Fatalf("second Write = %d, %v", n, err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := append(bytes.Repeat([]byte("a"), 100_000), bytes.Repeat([]byte("b"), 50_000)...)
	if !bytes.Equal(got, want) {
		t.Fatalf("file = %d bytes, want the cap %d: the 100000 bytes of the first opening then 50000 of the second", len(got), limit)
	}
}
