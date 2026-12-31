// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

// A stalled synchronous write ends when the writer is stopped, with the file
// still open, and no further write starts. Go closes a pipe handle differently
// from a disk file handle (it cancels the pending I/O itself), so this test
// does not close the file before it checks the writer.
func TestLogFileWriterStopCancelsStalledWrite(t *testing.T) {
	t.Parallel()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// The reader closes first, which ends a write that stop did not cancel.
	defer writer.Close()
	defer reader.Close()

	var w logFileWriter
	written := make(chan error, 1)
	go func() {
		_, err := w.write(writer, make([]byte, 200_000))
		written <- err
	}()
	// One byte at the reader shows that the writer entered the file write.
	if _, err := io.ReadFull(reader, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	if canceled, ended := w.stop(5 * time.Second); !canceled || !ended {
		t.Fatalf("stop = canceled %t, ended %t, want both", canceled, ended)
	}
	select {
	case err := <-written:
		if err == nil {
			t.Error("the canceled write reported no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stalled write did not return after stop")
	}
	if n, err := w.write(writer, []byte("late")); n != 0 || err == nil {
		t.Errorf("write after stop = %d, %v, want no write", n, err)
	}
}

// Close cancels a file write that is stalled, so the writer returns and the
// file handle is released. The stall is a synchronous write to an anonymous
// pipe that nothing reads, once its buffer is full.
func TestCappedLogCloseCancelsStalledWrite(t *testing.T) {
	t.Parallel()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// Closing the reader ends a write that Close did not cancel, so a failing
	// test leaves nothing blocked.
	defer reader.Close()
	var events bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&events, nil))
	log, err := NewCappedLog(writer, ConsoleLogLimit, logger, "sbx", ConsoleLogKindConsole)
	if err != nil {
		t.Fatal(err)
	}

	writeReturned := make(chan struct{})
	go func() {
		defer close(writeReturned)
		// More than the pipe buffer holds: the write blocks.
		n, err := log.Write(make([]byte, 200_000))
		if n != 200_000 || err != nil {
			t.Errorf("Write = %d, %v, want all bytes consumed and no error", n, err)
		}
	}()
	// One byte at the reader shows that the writer entered the file write.
	if _, err := io.ReadFull(reader, make([]byte, 1)); err != nil {
		t.Fatal(err)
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
	select {
	case <-writeReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("the stalled write did not return after Close")
	}
	// The reader reaches the end only when the write handle is closed.
	drained := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, reader)
		drained <- err
	}()
	select {
	case err := <-drained:
		if err != nil {
			t.Fatalf("drain = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the log file handle is still open after Close")
	}
	// The canceled write is reported as such and not as a failure of the file.
	if got := events.String(); !strings.Contains(got, "console log write canceled to close the log") ||
		strings.Contains(got, "write failed") {
		t.Errorf("events = %s", got)
	}
	// A write after Close still consumes its bytes at once.
	if n, err := log.Write([]byte("late")); n != 4 || err != nil {
		t.Fatalf("Write after Close = %d, %v", n, err)
	}
}
