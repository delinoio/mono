// SPDX-License-Identifier: Apache-2.0

//go:build windows

package atomicfile

import (
	"os"
	"path/filepath"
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

// A reader that never closes makes Replace fail after the budget, with a
// transient error, and keeps the old content.
func TestReplaceGivesUpOnStuckReader(t *testing.T) {
	src, dst := writeFixture(t, t.TempDir())
	h := openHeld(t, dst)
	defer windows.CloseHandle(h)
	const budget = 300 * time.Millisecond
	start := time.Now()
	err := Replace(src, dst, budget)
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
	src, dst := writeFixture(t, t.TempDir())
	h := openHeld(t, dst)
	defer windows.CloseHandle(h)
	start := time.Now()
	err := Replace(src, dst, 0)
	if err == nil || !IsTransientReplaceError(err) {
		t.Fatalf("replace error = %v, want a transient error", err)
	}
	if time.Since(start) > 150*time.Millisecond {
		t.Fatalf("a zero budget waited %v", time.Since(start))
	}
}

// WriteFile removes its temporary file when the replace fails.
func TestWriteFileStuckReaderLeavesNoTemporaryFile(t *testing.T) {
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
