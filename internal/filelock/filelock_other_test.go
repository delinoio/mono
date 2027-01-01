// SPDX-License-Identifier: Apache-2.0

//go:build !android && !darwin && !dragonfly && !freebsd && !illumos && !ios && !linux && !netbsd && !openbsd && !windows

package filelock

import (
	"os"
	"testing"
)

// TestTryLockReportsTaken checks the stub contract on a platform without a
// file lock: TryLock always reports the lock as taken.
func TestTryLockReportsTaken(t *testing.T) {
	t.Parallel()
	if ok, err := TryLock(new(os.File)); err != nil || !ok {
		t.Fatalf("TryLock = (%v, %v), want (true, nil)", ok, err)
	}
}
