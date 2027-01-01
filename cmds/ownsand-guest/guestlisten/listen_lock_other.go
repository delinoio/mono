// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !unix && !windows

package guestlisten

import "os"

// unlockFile does nothing, because TryLock takes no lock.
func unlockFile(*os.File) {}

// restoreOwnLockMode is never called on this platform, because the sidecar
// is opened without the Unix create-and-chmod sequence.
func restoreOwnLockMode(string, os.FileMode) bool { return false }
