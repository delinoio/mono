// SPDX-License-Identifier: Apache-2.0

//go:build android || darwin || dragonfly || freebsd || illumos || ios || linux || netbsd || openbsd

package filelock

import (
	"os"
	"path/filepath"
	"testing"
)

// TestTryLockReleasedOnClose checks that closing the holder releases the lock
// so a later handle can take it.
func TestTryLockReleasedOnClose(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "lock")
	holder, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	contender, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		_ = holder.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = contender.Close() })

	ok, err := TryLock(holder)
	if err != nil || !ok {
		_ = holder.Close()
		t.Fatalf("TryLock(holder) = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := TryLock(contender); err != nil || ok {
		_ = holder.Close()
		t.Fatalf("TryLock(contender) while held = (%v, %v), want (false, nil)", ok, err)
	}
	if err := holder.Close(); err != nil {
		t.Fatal(err)
	}
	if ok, err := TryLock(contender); err != nil || !ok {
		t.Fatalf("TryLock(contender) after release = (%v, %v), want (true, nil)", ok, err)
	}
}
