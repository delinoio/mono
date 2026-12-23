// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import "golang.org/x/sys/unix"

// Open the parent for relative lookups and rename.
const writeParentAccess = unix.O_PATH

// renameNoReplaceAt renames an entry between two open directories and fails
// when the new name already holds an entry. It never follows a symlink.
func renameNoReplaceAt(fromDir int, from string, toDir int, to string) error {
	return unix.Renameat2(fromDir, from, toDir, to, unix.RENAME_NOREPLACE)
}
