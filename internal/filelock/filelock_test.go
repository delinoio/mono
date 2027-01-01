// SPDX-License-Identifier: Apache-2.0

//go:build android || darwin || dragonfly || freebsd || illumos || ios || linux || netbsd || openbsd || windows

package filelock

import (
	"os"
	"path/filepath"
	"testing"
)

// TestTryLockExcludesSecondHandle checks that a held lock is exclusive and
// non-blocking: a second open file description cannot take it.
func TestTryLockExcludesSecondHandle(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "lock")
	first, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	second, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })

	ok, err := TryLock(first)
	if err != nil || !ok {
		t.Fatalf("TryLock(first) = (%v, %v), want (true, nil)", ok, err)
	}
	ok, err = TryLock(second)
	if err != nil || ok {
		t.Fatalf("TryLock(second) while held = (%v, %v), want (false, nil)", ok, err)
	}
}
