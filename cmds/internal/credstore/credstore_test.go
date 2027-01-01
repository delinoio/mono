// SPDX-License-Identifier: Apache-2.0

package credstore

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/filelock"
)

func TestSaveLoadDelete(t *testing.T) {
	t.Parallel()
	s := Store{Dir: filepath.Join(t.TempDir(), "nested", "ownsand")}
	if _, err := loadNow(t, s); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if _, err := os.Stat(s.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("load left a configuration directory: %v", err)
	}
	want := []byte("content")
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}
	got, err := loadNow(t, s)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("load: %q %v", got, err)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(s.Path())
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v", info.Mode().Perm())
		}
	}
	entries, _ := os.ReadDir(s.Dir)
	// Only the credential file and the lock file remain.
	if len(entries) != 2 {
		t.Fatalf("temporary files left: %v", entries)
	}
	for _, e := range entries {
		if e.Name() != FileName && e.Name() != LockFileName {
			t.Fatalf("unexpected file %q", e.Name())
		}
	}
	if err := s.Delete(); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(); err != nil {
		t.Fatal("a second delete must succeed")
	}
}

func TestMissingFileIsNotFound(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	if _, err := loadNow(t, s); !errors.Is(err, ErrNotFound) {
		t.Fatalf("error %v", err)
	}
}

func loadNow(t *testing.T, s Store) ([]byte, error) {
	t.Helper()
	return s.Load(t.Context(), time.Now().Add(time.Second))
}

func TestDeleteWithoutDirectoryCreatesNothing(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "absent")
	if err := (Store{Dir: dir}).Delete(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("delete created the directory: %v", err)
	}
}

func TestLockExcludesOtherHolders(t *testing.T) { //nolint:paralleltest // Not parallel: replaces tryLockFileFn.
	s := Store{Dir: t.TempDir()}
	if err := s.Save([]byte("content")); err != nil {
		t.Fatal(err)
	}
	rawUnlock, err := s.lock()
	if err != nil {
		t.Fatal(err)
	}
	// Release the lock at most once, from the explicit release point below
	// or from cleanup, whichever runs first. Registering the cleanup right
	// after the acquisition releases the lock and its file handle when an
	// assertion fails early; an open handle would also block the temporary
	// directory removal on Windows.
	var unlockOnce sync.Once
	unlock := func() { unlockOnce.Do(rawUnlock) }
	t.Cleanup(unlock)
	// A second open file description of the lock file must not get it.
	f, err := os.OpenFile(filepath.Join(s.Dir, LockFileName), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Cleanups run last-in first-out, so this handle closes before the
	// lock is released.
	t.Cleanup(func() { _ = f.Close() })
	if ok, err := filelock.TryLock(f); err != nil || ok {
		t.Fatalf("a held lock was granted again: %v %v", ok, err)
	}
	// Observe the contender's lock attempts before it starts. The holder and
	// the direct attempt above took the lock without the wrapper.
	contention := observeLockContention(t)
	deleted := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		deleted <- s.Delete()
	}()
	// Release the lock before waiting for the Delete goroutine, so an early
	// failure cannot leave that goroutine blocked on the held lock. This
	// cleanup runs before the ones registered above, so the wrapper stays
	// installed until Delete returns.
	t.Cleanup(func() {
		unlock()
		<-finished
	})
	// Delete must have made a failed lock attempt on the held lock before the
	// release. Running Delete only after the release cannot reach this point.
	contention.waitContended(t, finished)
	select {
	case err := <-deleted:
		t.Fatalf("Delete ran while the lock was held: %v", err)
	default:
	}
	unlock()
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	if _, err := loadNow(t, s); !errors.Is(err, ErrNotFound) {
		t.Fatalf("file still present: %v", err)
	}
}

// WithLock creates the restricted directory, runs fn under the store lock
// and returns the error of fn. The lock is free again afterwards.
func TestWithLock(t *testing.T) {
	t.Parallel()
	s := Store{Dir: filepath.Join(t.TempDir(), "nested", "ownsand")}
	ran := false
	if err := s.WithLock(func() error { ran = true; return nil }); err != nil || !ran {
		t.Fatalf("WithLock = %v, ran %v", err, ran)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, LockFileName)); err != nil {
		t.Fatalf("lock file: %v", err)
	}
	want := errors.New("boom")
	if err := s.WithLock(func() error { return want }); !errors.Is(err, want) {
		t.Fatalf("WithLock error = %v, want %v", err, want)
	}
	// The lock was released, so a second call does not wait.
	done := make(chan error, 1)
	go func() { done <- s.WithLock(func() error { return nil }) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("WithLock did not release the store lock")
	}
}
