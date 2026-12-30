// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package inbox

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestReadDoesNotWaitForAFIFO covers a listed entry that became a FIFO
// without a writer: Read must reject it and not wait for a writer.
func TestReadDoesNotWaitForAFIFO(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "entry.json")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := Read(Item{InputID: "entry", Path: path}, nil)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrNotRegular) {
			t.Fatalf("Read() = %v, want ErrNotRegular", err)
		}
	case <-time.After(5 * time.Second):
		// A writer lets the blocked open return, so the goroutine ends.
		if w, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			w.Close()
		}
		t.Fatal("Read waits for a writer of the FIFO")
	}
}
