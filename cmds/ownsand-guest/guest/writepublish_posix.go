// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix && !linux && !darwin

package guest

import "golang.org/x/sys/unix"

// Open the parent for relative lookups and rename.
const writeParentAccess = unix.O_RDONLY

// renameNoReplaceAt is not implemented on this platform, so restoring a moved
// entry falls back to a hard link.
func renameNoReplaceAt(int, string, int, string) error { return unix.ENOTSUP }
