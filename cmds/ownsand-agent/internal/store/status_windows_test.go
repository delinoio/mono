// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// statusPublication is the publisher side of TestStatusReadWaitsForPublication.
// The write and close fields are seams for failure injection.
type statusPublication struct {
	write       func(path string, data []byte, perm os.FileMode) error
	closeHandle func(windows.Handle) error
}

// run holds the status lock while a reader that first sees code waits for the
// publication. Every exit releases the lock and joins the reader goroutine
// before it returns, so the caller's temporary directory cleanup never races
// the reader. publishErr is the first setup, write or close failure, kept
// unchanged. readerErr is the reader's result and is set only when the reader
// ran.
func (p statusPublication) run(dir string, code windows.Errno, readerWait time.Duration) (publishErr, readerErr error) {
	s := &Store{dir: dir}
	path := s.Path(StatusFile)
	if err := s.SaveStatus("previous"); err != nil {
		return err, nil
	}
	publisher, err := openStatusLock(context.Background(), path, windows.GENERIC_WRITE, windows.OPEN_EXISTING)
	if err != nil {
		return err, nil
	}
	finished := make(chan error, 1)
	readerStarted, readerJoined := false, false
	defer func() {
		if publisher != windows.InvalidHandle {
			unlockStatus(publisher)
			_ = windows.CloseHandle(publisher)
		}
		if readerStarted && !readerJoined {
			readerErr = <-finished
		}
	}()
	if err := lockStatus(context.Background(), publisher, windows.LOCKFILE_EXCLUSIVE_LOCK); err != nil {
		return err, nil
	}
	initialRead := make(chan struct{})
	readerStarted = true
	go func() {
		first := true
		data, err := readWindowsStatus(path, readerWait, func(path string) ([]byte, error) {
			if first {
				first = false
				close(initialRead)
				return nil, &os.PathError{Op: "open", Path: path, Err: code}
			}
			return os.ReadFile(path)
		})
		var report string
		err = decodeJSON(path, data, err, &report)
		if err == nil && report != "next" {
			err = errors.New("read completed before the publisher released the lock")
		}
		finished <- err
	}()
	select {
	case <-initialRead:
	case readerErr = <-finished:
		readerJoined = true
		return errors.New("reader finished before its first read"), readerErr
	}
	if err := p.write(path, []byte(`"next"`), 0o600); err != nil {
		return err, nil
	}
	unlockStatus(publisher)
	if err := p.closeHandle(publisher); err != nil {
		// The handle stays open for the deferred release above.
		return err, nil
	}
	publisher = windows.InvalidHandle
	readerErr = <-finished
	readerJoined = true
	return nil, readerErr
}

func TestStatusReadWaitsForPublication(t *testing.T) {
	// The publisher below holds the lock across a whole WriteFileAtomic
	// (temporary file, fsync and rename), which takes longer than the product
	// critical section and can exceed statusWait on a loaded Windows runner.
	// This test checks that the read waits for the publisher, not the
	// one-second bound (TestStatusReadTimesOutDuringStuckPublication checks
	// that), so the reader gets a wait that only a hung publisher exceeds.
	const readerWait = 30 * time.Second
	for _, code := range []windows.Errno{windows.ERROR_FILE_NOT_FOUND, windows.ERROR_SHARING_VIOLATION, windows.ERROR_ACCESS_DENIED} {
		t.Run(code.Error(), func(t *testing.T) {
			publication := statusPublication{write: WriteFileAtomic, closeHandle: windows.CloseHandle}
			publishErr, readerErr := publication.run(t.TempDir(), code, readerWait)
			if publishErr != nil {
				t.Fatal(publishErr)
			}
			if readerErr != nil {
				t.Fatal(readerErr)
			}
		})
	}
}

func TestStatusReadPublicationFixtureJoinsReaderOnFailure(t *testing.T) {
	// A publisher failure must release the lock and join the reader before
	// run returns, and must reach the caller unchanged, not as the reader's
	// follow-up error or a reader timeout.
	writeErr := errors.New("injected write failure")
	closeErr := errors.New("injected close failure")
	for _, tc := range []struct {
		name        string
		publication statusPublication
		want        error
	}{
		{
			name: "write",
			publication: statusPublication{
				write:       func(string, []byte, os.FileMode) error { return writeErr },
				closeHandle: windows.CloseHandle,
			},
			want: writeErr,
		},
		{
			name: "close",
			publication: statusPublication{
				write:       WriteFileAtomic,
				closeHandle: func(windows.Handle) error { return closeErr },
			},
			want: closeErr,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The wait is long, so a reader that returns early was released.
			const readerWait = 30 * time.Second
			begin := time.Now()
			dir := t.TempDir()
			publishErr, readerErr := tc.publication.run(dir, windows.ERROR_SHARING_VIOLATION, readerWait)
			if !errors.Is(publishErr, tc.want) {
				t.Fatalf("publish error = %v, want %v", publishErr, tc.want)
			}
			if errors.Is(readerErr, context.DeadlineExceeded) || time.Since(begin) >= readerWait {
				t.Fatalf("reader ran until its wait ended instead of being released: %v", readerErr)
			}
			// The lock is released and the reader is gone, so the status file
			// can be written and read like in a fresh directory.
			s := &Store{dir: dir}
			if err := s.SaveStatus("after"); err != nil {
				t.Fatalf("write after the failed publication: %v", err)
			}
			var report string
			if err := s.LoadStatus(&report); err != nil || report != "after" {
				t.Fatalf("read after the failed publication: %q, %v", report, err)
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

func TestStatusWriteCancellationKeepsPreviousReport(t *testing.T) {
	s := &Store{dir: t.TempDir()}
	if err := s.SaveStatus("previous"); err != nil {
		t.Fatal(err)
	}
	held := openHeld(t, s.Path(StatusFile), shareReadWrite)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err := s.SaveStatusContext(ctx, "next")
	if closeErr := windows.CloseHandle(held); closeErr != nil {
		t.Fatal(closeErr)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("write with a conflicting handle: %v", err)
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
