// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package guestlisten

import (
	"os"

	"golang.org/x/sys/windows"
)

// unlockFile releases the lock at once. Windows releases the lock of a closed
// handle only after an unspecified delay, so the release does not rely on the
// close.
func unlockFile(f *os.File) {
	ol := new(windows.Overlapped)
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
}

// restoreOwnLockMode is never called on this platform, because the sidecar
// is opened without the Unix create-and-chmod sequence.
func restoreOwnLockMode(string, os.FileMode) bool { return false }
