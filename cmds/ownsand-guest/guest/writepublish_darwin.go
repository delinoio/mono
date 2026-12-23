// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Open the parent for relative lookups and rename.
const writeParentAccess = unix.O_SEARCH

// An inherited macOS ACL can grant access beyond the reservation's mode bits.
// Check the open directory because its path can be renamed or replaced.
func verifyWriteReservationACL(dir int) error {
	attrs := unix.Attrlist{
		Bitmapcount: unix.ATTR_BIT_MAP_COUNT,
		Commonattr:  unix.ATTR_CMN_EXTENDED_SECURITY,
	}
	// The result starts with its size and a reference to the variable-size
	// security attribute. A nonzero attribute length means an ACL exists.
	var result struct {
		Size   uint32
		Offset int32
		Length uint32
	}
	// x/sys has no fgetattrlist wrapper. Use the descriptor form so the
	// check works in the guest helper's cgo-free macOS binary.
	_, _, err := syscall.Syscall6(unix.SYS_FGETATTRLIST, uintptr(dir),
		uintptr(unsafe.Pointer(&attrs)), uintptr(unsafe.Pointer(&result)),
		unsafe.Sizeof(result), 0, 0)
	if err != 0 {
		return err
	}
	if result.Size != uint32(unsafe.Sizeof(result)) || result.Length != 0 {
		return errUnverifiedStaging
	}
	return nil
}

// renameNoReplaceAt renames an entry between two open directories and fails
// when the new name already holds an entry. It never follows a symlink.
func renameNoReplaceAt(fromDir int, from string, toDir int, to string) error {
	return unix.RenameatxNp(fromDir, from, toDir, to, unix.RENAME_EXCL)
}
