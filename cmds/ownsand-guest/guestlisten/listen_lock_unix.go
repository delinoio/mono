// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guestlisten

import (
	"errors"
	"os"
	"syscall"
)

// tryLockFile takes an exclusive flock without blocking. It reports false
// when another open file description holds the lock, in this process or in
// another one.
func tryLockFile(f *os.File) (bool, error) {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.EWOULDBLOCK):
			return false, nil
		default:
			return false, err
		}
	}
}

// unlockFile releases the flock. Closing the file releases it too, and the
// operating system releases it when the process ends.
func unlockFile(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

// restoreOwnLockMode restores the mode of an inaccessible sidecar in place,
// on the same inode, and reports whether it did. It acts only on a regular
// file (not a symlink) that the helper's effective user owns, so a sidecar
// of another owner or of another type keeps its path-free failure. A holder
// of the lock always finished its chmod before it locked, so the repair never
// changes the mode under a valid lock.
func restoreOwnLockMode(path string, mode os.FileMode) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Geteuid() {
		return false
	}
	return os.Chmod(path, mode) == nil
}
