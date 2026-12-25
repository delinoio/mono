// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import (
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

// lockModeProcFdDir is the directory of the process's open descriptors. It
// is a variable only so a test can make it unavailable.
var lockModeProcFdDir = "/proc/self/fd"

// afterLockModeVerify runs after restoreOwnLockMode verified the entry and
// before it changes the mode. It lets a test replace the path in that window.
// Production code never sets it.
var afterLockModeVerify func()

// restoreOwnLockMode restores the mode of an inaccessible sidecar in place,
// on the same inode, and reports whether it did. It acts only on a regular
// file (not a symlink) that the helper's effective user owns, so a sidecar
// of another owner or of another type keeps its path-free failure. A holder
// of the lock always finished its chmod before it locked, so the repair never
// changes the mode under a valid lock.
//
// The function resolves the path once. It opens the entry with O_PATH and
// O_NOFOLLOW, which needs no access to the file itself, verifies the type and
// the owner on that descriptor, and changes the mode through the descriptor,
// so the mode change cannot reach an entry that it did not verify. An
// O_PATH descriptor does not accept fchmod, so the change goes through the
// /proc/self/fd link of the descriptor, which names the same inode. When
// /proc is not available, the identity cannot be confirmed and the entry
// stays unchanged.
func restoreOwnLockMode(path string, mode os.FileMode) bool {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return false
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || int(stat.Uid) != os.Geteuid() {
		return false
	}
	if afterLockModeVerify != nil {
		afterLockModeVerify()
	}
	link := filepath.Join(lockModeProcFdDir, strconv.Itoa(fd))
	return unix.Chmod(link, uint32(mode.Perm())) == nil
}
