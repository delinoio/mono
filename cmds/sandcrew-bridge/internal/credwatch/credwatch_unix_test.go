// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package credwatch

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestReadRejectsANamedPipeWithoutBlocking covers a credential path that is
// a named pipe with no writer. os.Open of such a pipe blocks without a
// context, so read must reject it from the file mode before it opens it.
func TestReadRejectsANamedPipeWithoutBlocking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("create named pipe: %v", err)
	}
	type result struct {
		w   *Watcher
		err error
	}
	done := make(chan result, 1)
	go func() {
		w, err := New(path, time.Millisecond)
		done <- result{w, err}
	}()
	select {
	case r := <-done:
		if r.err == nil {
			t.Fatal("New accepted a named pipe")
		}
	case <-time.After(5 * time.Second):
		// Unblock the stuck open so the goroutine ends with the test.
		if f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			f.Close()
		}
		t.Fatal("New blocked on a named pipe")
	}
}

func TestReadAcceptsASymlinkToARegularFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	if err := os.WriteFile(target, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "auth.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := New(link, time.Millisecond); err != nil {
		t.Fatalf("New on a symlink to a regular file: %v", err)
	}
}
