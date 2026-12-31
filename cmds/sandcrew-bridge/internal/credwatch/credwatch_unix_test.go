// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package credwatch

import (
	"context"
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
	t.Parallel()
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
	t.Parallel()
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

// swapForPipe returns an open hook that replaces the file with a named pipe
// with no writer on its first call, after the type check accepted the regular
// file, and then opens the path with next.
func swapForPipe(t *testing.T, next func(string) (*os.File, error)) func(string) (*os.File, error) {
	swapped := false
	return func(path string) (*os.File, error) {
		if !swapped {
			swapped = true
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Error(err)
			}
		}
		return next(path)
	}
}

// within runs call and fails when it does not return in two seconds.
func within(t *testing.T, path, name string, call func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		call()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		// Unblock a stuck open so the goroutine ends with the test.
		if f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			f.Close()
		}
		<-done
		t.Fatalf("%s blocked on a named pipe", name)
	}
}

func regularAuthFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte(`{"tokens":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCheckDoesNotBlockOnAPipeSwappedInBeforeTheOpen(t *testing.T) {
	t.Parallel()
	path := regularAuthFile(t)
	w, err := New(path, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	w.open = swapForPipe(t, w.open)

	// The first check meets the swap, and the second one meets the pipe at
	// the type check.
	for _, name := range []string{"Check", "the second Check"} {
		within(t, path, name, func() {
			changed, revision, err := w.Check()
			if err == nil || changed || revision != 0 {
				t.Errorf("%s = %t, %d, %v; want a read error and no change", name, changed, revision, err)
			}
		})
	}

	// The test replaces the pipe with a regular file: the watcher recovers.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"tokens":{"a":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if changed, revision, err := w.Check(); err != nil || !changed || revision != 1 {
		t.Fatalf("Check after recovery = %t, %d, %v; want revision 1", changed, revision, err)
	}
}

func TestRunStopsAfterAPipeSwappedInBeforeTheOpen(t *testing.T) {
	t.Parallel()
	path := regularAuthFile(t)
	w, err := New(path, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	w.open = swapForPipe(t, w.open)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel)
	within(t, path, "Run", func() {
		w.Run(ctx, Handlers{
			Change: func(revision uint64) { t.Errorf("reported revision %d for a named pipe", revision) },
			Error:  func(error) {},
		})
	})
}

func TestNewDoesNotBlockOnAPipeSwappedInBeforeTheOpen(t *testing.T) {
	t.Parallel()
	path := regularAuthFile(t)
	within(t, path, "New", func() {
		if _, err := newWatcher(path, time.Millisecond, swapForPipe(t, openFile)); err == nil {
			t.Error("New accepted a named pipe")
		}
	})
}
