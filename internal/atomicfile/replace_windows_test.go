// SPDX-License-Identifier: Apache-2.0

//go:build windows

package atomicfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// openHeld opens path with a share mode that blocks a rename and keeps it
// open, as a concurrent reader, a backup tool or an antivirus scanner does.
func openHeld(t *testing.T, path string) windows.Handle {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	return h
}

func writeFixture(t *testing.T, dir string) (src, dst string) {
	t.Helper()
	src, dst = filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	return src, dst
}

// A reader that holds the destination open blocks the rename. Replace succeeds
// when the reader closes within the retry budget. The test releases the reader
// right after it observes the first failed rename, so it needs a retry to
// succeed: a Replace that makes one attempt fails it.
func TestReplaceRetriesWhileReaderHoldsFile(t *testing.T) {
	t.Parallel()
	src, dst := writeFixture(t, t.TempDir())
	h := openHeld(t, dst)
	released := false
	release := func() {
		if !released {
			released = true
			windows.CloseHandle(h)
		}
	}
	defer release()
	var seen []error
	err := ReplaceObserved(t.Context(), src, dst, 2*time.Second, func(attempt int, err error) {
		seen = append(seen, err)
		if err != nil {
			release()
		}
	})
	if err != nil {
		t.Fatalf("replace after the reader closed: %v", err)
	}
	if len(seen) < 2 {
		t.Fatalf("rename attempts = %v, want a failed attempt and a later successful one", seen)
	}
	if !IsTransientReplaceError(seen[0]) {
		t.Fatalf("first attempt error = %v, want a transient error", seen[0])
	}
	if last := seen[len(seen)-1]; last != nil {
		t.Fatalf("last attempt error = %v, want success", last)
	}
	if got := readString(t, dst); got != "new" {
		t.Fatalf("content = %q, want new", got)
	}
}

// A reader that never closes makes ReplaceContext fail after the budget, with a
// transient error, and keeps the old content.
func TestReplaceGivesUpOnStuckReader(t *testing.T) {
	t.Parallel()
	src, dst := writeFixture(t, t.TempDir())
	h := openHeld(t, dst)
	defer windows.CloseHandle(h)
	const budget = 300 * time.Millisecond
	start := time.Now()
	err := ReplaceContext(t.Context(), src, dst, budget)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("replace succeeded while a handle was open")
	}
	if !IsTransientReplaceError(err) {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed < budget {
		t.Fatalf("gave up after %v, before the %v budget", elapsed, budget)
	}
	if got := readString(t, dst); got != "old" {
		t.Fatalf("content = %q, want old", got)
	}
}

// A budget of zero makes one attempt.
func TestReplaceZeroBudgetFailsAtOnce(t *testing.T) {
	t.Parallel()
	src, dst := writeFixture(t, t.TempDir())
	h := openHeld(t, dst)
	defer windows.CloseHandle(h)
	start := time.Now()
	err := ReplaceContext(t.Context(), src, dst, 0)
	if err == nil || !IsTransientReplaceError(err) {
		t.Fatalf("replace error = %v, want a transient error", err)
	}
	if time.Since(start) > 150*time.Millisecond {
		t.Fatalf("a zero budget waited %v", time.Since(start))
	}
}

// WriteFile removes its temporary file when the replace fails.
func TestWriteFileStuckReaderLeavesNoTemporaryFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := openHeld(t, path)
	defer windows.CloseHandle(h)
	if err := WriteFile(path, []byte("new"), Options{Perm: 0o600, ReplaceRetryTimeout: 100 * time.Millisecond}); err == nil {
		t.Fatal("WriteFile succeeded while a handle was open")
	}
	if names := dirNames(t, dir); len(names) != 1 {
		t.Fatalf("directory entries = %v, want only the destination", names)
	}
}

// A reader that holds the temporary file open without FILE_SHARE_DELETE makes
// the removal after a failed replace fail. WriteFile reports that failure
// together with the first error, without the path of the temporary file, and
// the file becomes removable once the reader closes. The reader opens the
// temporary file from the Replace hook, so it is the source of the rename and
// not the destination, and it stays open until WriteFile has returned.
func TestWriteFileReportsTemporaryFileHeldWithoutDeleteSharing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var src string
	var held windows.Handle
	err := WriteFile(path, []byte("new"), Options{Perm: 0o600, Replace: func(s, _ string) error {
		src = s
		held = openHeld(t, s)
		return errFake
	}})
	// Release the reader only after WriteFile returned, so the cleanup ran
	// while the handle was open and left the temporary file behind.
	if held == 0 {
		t.Fatal("the Replace hook did not run")
	}
	if _, statErr := os.Stat(src); statErr != nil {
		t.Fatalf("the temporary file did not stay behind: %v", statErr)
	}
	if closeErr := windows.CloseHandle(held); closeErr != nil {
		t.Fatal(closeErr)
	}
	if rmErr := os.Remove(src); rmErr != nil {
		t.Errorf("the temporary file is still not removable after the reader closed: %v", rmErr)
	}
	if !errors.Is(err, errFake) {
		t.Fatalf("error = %v, want it to wrap errFake", err)
	}
	if !IsTransientReplaceError(err) {
		t.Fatalf("error = %v, want the sharing violation or access denied of the failed removal", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "temporary file was not removed") {
		t.Fatalf("message = %q, want the failed removal", msg)
	}
	if strings.Contains(msg, dir) || strings.Contains(msg, filepath.Base(src)) {
		t.Fatalf("message = %q exposes the temporary path", msg)
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		t.Fatalf("error wraps *fs.PathError %v, which carries the local path", pathErr)
	}
	if got := readString(t, path); got != "old" {
		t.Fatalf("destination = %q, want old", got)
	}
}

// The default rename and the removal both fail while another handle holds the
// temporary file without FILE_SHARE_DELETE. The *os.LinkError of the rename
// names the temporary file, and the returned message must not.
func TestWriteFileOmitsTemporaryPathWhenRenameAndRemovalFail(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var src string
	var held windows.Handle
	err := WriteFile(path, []byte("new"), Options{Perm: 0o600, BeforeWrite: func(f *os.File) error {
		src = f.Name()
		held = openHeld(t, src)
		return nil
	}})
	if held == 0 {
		t.Fatal("the BeforeWrite hook did not run")
	}
	if closeErr := windows.CloseHandle(held); closeErr != nil {
		t.Fatal(closeErr)
	}
	var linkErr *os.LinkError
	if !errors.As(err, &linkErr) || linkErr.Old != src {
		t.Fatalf("error = %v, want the *os.LinkError of the rename of %s", err, src)
	}
	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("error = %v, want a sharing violation", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "temporary file was not removed") {
		t.Fatalf("message = %q, want the failed removal", msg)
	}
	if strings.Contains(msg, filepath.Base(src)) {
		t.Fatalf("message = %q exposes the temporary path", msg)
	}
	if got := readString(t, path); got != "old" {
		t.Fatalf("destination = %q, want old", got)
	}
}
