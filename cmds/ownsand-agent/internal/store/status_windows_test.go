// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestStatusReadWaitsForPublication(t *testing.T) {
	// The publisher below holds the lock across a whole WriteFileAtomic
	// (temporary file, fsync and rename), which takes longer than the product
	// critical section and can exceed statusWait on a loaded Windows runner.
	// This test checks that the read waits for the publisher, not the
	// one-second bound (TestStatusReadTimesOutDuringStuckPublication checks
	// that), so the reader gets a wait that only a hung publisher exceeds.
	const readerWait = 30 * time.Second
	// fixtureWait bounds every wait of the fixture itself, so a reader that
	// never contends for the lock fails the fixture instead of hanging it.
	const fixtureWait = 20 * time.Second
	for _, code := range []windows.Errno{windows.ERROR_FILE_NOT_FOUND, windows.ERROR_SHARING_VIOLATION, windows.ERROR_ACCESS_DENIED} {
		t.Run(code.Error(), func(t *testing.T) {
			s := &Store{dir: t.TempDir()}
			path := s.Path(StatusFile)
			if err := s.SaveStatus("previous"); err != nil {
				t.Fatal(err)
			}
			publisher, err := openStatusLock(t.Context(), path, windows.GENERIC_WRITE, windows.OPEN_EXISTING)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if publisher != windows.InvalidHandle {
					_ = windows.CloseHandle(publisher)
				}
			}()
			if err := lockStatus(t.Context(), publisher, windows.LOCKFILE_EXCLUSIVE_LOCK); err != nil {
				t.Fatal(err)
			}
			// contended closes after the reader's shared-lock attempt fails
			// because the publisher holds the exclusive lock. released is set
			// after the publisher has published and immediately before it
			// unlocks, so no lock attempt can succeed earlier.
			contended := make(chan struct{})
			var contendedOnce sync.Once
			var released atomic.Bool
			finished := make(chan error, 1)
			go func() {
				first := true
				data, err := readWindowsStatusObserved(path, readerWait, func(path string) ([]byte, error) {
					if first {
						first = false
						return nil, &os.PathError{Op: "open", Path: path, Err: code}
					}
					// A retry that bypasses the shared lock reaches this
					// point while the publisher still holds the lock.
					select {
					case <-contended:
					default:
						return nil, errors.New("retried the read without contending for the shared lock")
					}
					if !released.Load() {
						return nil, errors.New("retried the read before the publisher released the lock")
					}
					return os.ReadFile(path)
				}, func(err error) {
					if !released.Load() {
						if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
							return
						}
						contendedOnce.Do(func() { close(contended) })
					}
				})
				var report string
				err = decodeJSON(path, data, err, &report)
				if err == nil && report != "next" {
					err = fmt.Errorf("read %q, want the report that the publisher wrote", report)
				}
				finished <- err
			}()
			select {
			case <-contended:
			case err := <-finished:
				t.Fatalf("read finished without contending for the shared lock: %v", err)
			case <-time.After(fixtureWait):
				t.Fatal("reader never attempted the shared lock while the publisher held it")
			}
			if err := WriteFileAtomic(path, []byte(`"next"`), 0o600); err != nil {
				t.Fatal(err)
			}
			// Mark the release before the unlock: once the lock is free the
			// reader's attempt can succeed at once and must find the mark.
			released.Store(true)
			unlockStatus(publisher)
			if err := windows.CloseHandle(publisher); err != nil {
				t.Fatal(err)
			}
			publisher = windows.InvalidHandle
			select {
			case err := <-finished:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(fixtureWait):
				t.Fatal("reader did not finish after the publisher released the lock")
			}
		})
	}
}

func TestStatusReadTimesOutDuringStuckPublication(t *testing.T) {
	path := filepath.Join(t.TempDir(), StatusFile)
	publisher, err := openStatusLock(t.Context(), path, windows.GENERIC_WRITE, windows.OPEN_ALWAYS)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(publisher)
	if err := lockStatus(t.Context(), publisher, windows.LOCKFILE_EXCLUSIVE_LOCK); err != nil {
		t.Fatal(err)
	}
	defer unlockStatus(publisher)
	reads := 0
	data, err := readWindowsStatus(path, statusWait, func(path string) ([]byte, error) {
		reads++
		return os.ReadFile(path)
	})
	var report string
	err = decodeJSON(path, data, err, &report)
	if !errors.Is(err, context.DeadlineExceeded) || reads != 1 {
		t.Fatalf("read during stuck publication: %v after %d read calls", err, reads)
	}
}

func TestStatusReadPreservesGenuineAbsence(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenForRead(dir)
	if err != nil {
		t.Fatal(err)
	}
	checkAbsent := func() {
		t.Helper()
		var report string
		if err := s.LoadStatus(&report); !errors.Is(err, ErrNotFound) {
			t.Fatalf("absent report: %v", err)
		}
	}
	checkAbsent()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("status must leave a fresh directory empty: %v, %v", entries, err)
	}
	// A previous publisher may have exited before its first successful move.
	lock, err := openStatusLock(t.Context(), s.Path(StatusFile), windows.GENERIC_WRITE, windows.OPEN_ALWAYS)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.CloseHandle(lock); err != nil {
		t.Fatal(err)
	}
	checkAbsent()
}

// The writer holds the status lock from before its first rename attempt until
// the replacement returns, and a held handle without delete sharing makes every
// rename attempt fail. A second handle that finds the lock taken therefore
// observes that the writer is in the replacement retry phase, and the caller
// then ends the write by cancellation, not by the internal statusWait limit.
// The error identity tells the two ends apart without a timing assertion: the
// retry limit would make the error context.DeadlineExceeded.
func TestStatusWriteCancellationKeepsPreviousReport(t *testing.T) {
	s := &Store{dir: t.TempDir()}
	if err := s.SaveStatus("previous"); err != nil {
		t.Fatal(err)
	}
	held := openHeld(t, s.Path(StatusFile), shareReadWrite)
	defer func() {
		if held != windows.InvalidHandle {
			_ = windows.CloseHandle(held)
		}
	}()
	// OPEN_ALWAYS matches the writer, which creates the lock file the same way.
	observer, err := openStatusLock(t.Context(), s.Path(StatusFile), windows.GENERIC_WRITE, windows.OPEN_ALWAYS)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(observer)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- s.SaveStatusContext(ctx, "next") }()

	// Wait for the writer to take the lock. The bound only stops a hung fixture;
	// it does not decide the outcome.
	giveUp := time.NewTimer(30 * time.Second)
	defer giveUp.Stop()
	for inReplacement := false; !inReplacement; {
		select {
		case err := <-finished:
			t.Fatalf("write ended before it reached the replacement phase: %v", err)
		case <-giveUp.C:
			cancel()
			<-finished
			t.Fatal("the writer never took the publication lock")
		case <-time.After(time.Millisecond):
		}
		err := windows.LockFileEx(observer, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped))
		switch {
		case err == nil:
			// The writer has not locked yet.
			unlockStatus(observer)
		case errors.Is(err, windows.ERROR_LOCK_VIOLATION):
			inReplacement = true
		default:
			cancel()
			<-finished
			t.Fatalf("probe the publication lock: %v", err)
		}
	}

	cancel()
	err = <-finished
	if closeErr := windows.CloseHandle(held); closeErr != nil {
		t.Fatal(closeErr)
	}
	held = windows.InvalidHandle
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("write canceled in the replacement phase: %v, want context.Canceled", err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the internal %v retry limit ended the write before the caller canceled it: %v", statusWait, err)
	}
	var report string
	if err := s.LoadStatus(&report); err != nil || report != "previous" {
		t.Fatalf("report after cancellation: %q, %v", report, err)
	}
	entries, err := filepath.Glob(s.Path(".status.json.tmp-*"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary files after cancellation: %v, %v", entries, err)
	}
}

func TestStatusPublicationWithLongPaths(t *testing.T) {
	component := strings.Repeat("a", 100)
	dir := filepath.Join(t.TempDir(), component, component, component)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := &Store{dir: dir}
	for _, want := range []string{"first", "second"} {
		if err := s.SaveStatus(want); err != nil {
			t.Fatal(err)
		}
		var report string
		if err := s.LoadStatus(&report); err != nil || report != want {
			t.Fatalf("read report from long path: %q, %v", report, err)
		}
	}
}

func TestResetRemovesStatusLockWhileReaderHasItOpen(t *testing.T) {
	requireTrustedProcess(t)
	s := &Store{dir: t.TempDir()}
	path := s.Path(StatusFile)
	if err := s.SaveStatus("report"); err != nil {
		t.Fatal(err)
	}
	reader, err := openStatusLock(t.Context(), path, windows.GENERIC_READ, windows.OPEN_EXISTING)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Reset()
	if closeErr := windows.CloseHandle(reader); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{StatusFile, statusLockFile} {
		if _, err := os.Stat(s.Path(name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s after reset: %v", name, err)
		}
	}
}
