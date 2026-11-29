// SPDX-License-Identifier: Apache-2.0

package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestReplaceRetriesWhileReaderHoldsFile(t *testing.T) {
	t.Parallel()
	src, dst, reader := heldDestination(t)
	released := make(chan error, 1)
	time.AfterFunc(200*time.Millisecond, func() {
		released <- windows.CloseHandle(reader)
	})
	err := Replace(src, dst, 2*time.Second)
	if closeErr := <-released; closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatalf("replace after the reader closed: %v", err)
	}
	checkContent(t, dst, "new")
	checkOnlyDestination(t, dst)
}

func TestReplaceGivesUpOnStuckReader(t *testing.T) {
	t.Parallel()
	src, dst, reader := heldDestination(t)
	defer windows.CloseHandle(reader)

	start := time.Now()
	err := Replace(src, dst, 0)
	if !IsTransientReplaceError(err) {
		t.Fatalf("replace with zero budget: %v, want an access or sharing error", err)
	}
	if elapsed := time.Since(start); elapsed >= 300*time.Millisecond {
		t.Fatalf("replace with zero budget took %s, want one attempt", elapsed)
	}

	const budget = 300 * time.Millisecond
	start = time.Now()
	err = Replace(src, dst, budget)
	if !IsTransientReplaceError(err) {
		t.Fatalf("replace with stuck reader: %v, want an access or sharing error", err)
	}
	if elapsed := time.Since(start); elapsed < budget {
		t.Fatalf("replace ran for %v, want at least %v", elapsed, budget)
	}
	checkContent(t, dst, "old")
	checkContent(t, src, "new")
}

func TestReplaceReturnsMissingSourceError(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "missing")
	err := Replace(src, src+".dst", time.Second)
	if !errors.Is(err, os.ErrNotExist) || IsTransientReplaceError(err) {
		t.Fatalf("replace of missing source: %v, want a non-retryable missing file error", err)
	}
}

func heldDestination(t *testing.T) (src, dst string, reader windows.Handle) {
	t.Helper()
	dir := t.TempDir()
	src, dst = filepath.Join(dir, "staged"), filepath.Join(dir, "destination")
	writeFixture(t, src, "new")
	writeFixture(t, dst, "old")
	name, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		t.Fatal(err)
	}
	reader, err = windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return src, dst, reader
}
