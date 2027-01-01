// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guestlisten

import (
	"os"
	"syscall"
)

// unlockFile releases the flock. Closing the file releases it too, and the
// operating system releases it when the process ends.
func unlockFile(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
