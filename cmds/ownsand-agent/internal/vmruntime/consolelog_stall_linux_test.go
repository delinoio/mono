// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Close must not wait for a file write that is stalled, and the stalled write
// must not log a failure when it ends because of the close. The stall is a
// write to a FIFO that nothing reads, once its pipe buffer is full.
func TestCappedLogCloseDoesNotWaitForStalledWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "console.log")
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	// Opening for reading and writing keeps the later append-open from
	// blocking; the test never reads.
	hold, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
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
	// Let the writer reach the stalled file write.
	time.Sleep(200 * time.Millisecond)
	select {
	case <-writeReturned:
		t.Fatal("the write did not stall; the fixture is not a stalled file")
	default:
	}

	closed := make(chan error, 1)
	go func() { closed <- log.Close() }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close waited for a stalled write")
	}
	// A write after Close still consumes its bytes at once.
	if n, err := log.Write([]byte("late")); n != 4 || err != nil {
		t.Fatalf("Write after Close = %d, %v", n, err)
	}
}
