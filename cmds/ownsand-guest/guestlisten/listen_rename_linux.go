// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import "golang.org/x/sys/unix"

// renameNoReplace renames the entry from to the path to, and fails when to
// already holds an entry. It never follows a symlink.
func renameNoReplace(from, to string) error {
	return unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
}
