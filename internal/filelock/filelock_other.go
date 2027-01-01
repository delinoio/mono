// SPDX-License-Identifier: Apache-2.0

//go:build !android && !darwin && !dragonfly && !freebsd && !illumos && !ios && !linux && !netbsd && !openbsd && !windows

package filelock

import "os"

// TryLock is not implemented on this platform, including aix and solaris where
// syscall.Flock is unavailable: it always reports the lock as taken, so
// concurrent holders are not detected. Implement it with the first supported
// image for this platform.
func TryLock(*os.File) (bool, error) { return true, nil }
