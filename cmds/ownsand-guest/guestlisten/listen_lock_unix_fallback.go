// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix && !linux

package guestlisten

import (
	"os"
	"syscall"
)

// restoreOwnLockMode restores the mode of an inaccessible sidecar in place,
// on the same inode, and reports whether it did. It acts only on a regular
// file (not a symlink) that the helper's effective user owns, so a sidecar
// of another owner or of another type keeps its path-free failure. A holder
// of the lock always finished its chmod before it locked, so the repair never
// changes the mode under a valid lock.
//
// Workaround: this variant checks the entry with Lstat and then changes the
// mode by pathname, so a path that changes between the two calls can receive
// the mode change. The Linux variant closes this window with an O_PATH
// descriptor. Other Unix systems have no descriptor that opens a file without
// read or write access, and the behavior of the macOS alternatives (O_SYMLINK,
// O_EVTONLY) on a mode-000 file is not verified. Remove this variant when a
// documented, tested descriptor-based method exists for each of these systems.
// The scope is the repair of a leftover sidecar of a filesystem listener,
// which only the agent's process test runtime and tests use.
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
