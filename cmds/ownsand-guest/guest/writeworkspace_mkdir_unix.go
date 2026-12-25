// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// afterWriteWorkspaceMkdir lets tests change the destination directory between
// the creation of the workspace and the mode repair, as a concurrent account
// that can write the destination directory could.
var afterWriteWorkspaceMkdir = func(string) {}

// mkdirWriteReservation creates the private write workspace. Mkdir applies the
// process umask, and a mask such as 0200 or 0400 would leave the directory
// without the owner access that the helper needs to open it and to create
// entries in it, so the mode is set explicitly after the directory exists.
//
// The workspace lives in the destination directory, which other accounts may
// be able to change. A mode change by path could therefore land on an entry
// that replaced the workspace after Mkdir. The helper pins the destination
// directory, creates the workspace in it and pins the entry that it finds
// under the new name. It changes a mode only through that pinned entry, and
// only when the entry is a directory of this account that no other account can
// access. Any other entry is rejected with errWriteWorkspaceRejected and left
// exactly as it is, including its mode.
//
// The destination is pinned with writeParentAccess (O_PATH on Linux, O_SEARCH
// on macOS), not for reading: a destination directory that this account can
// write and search but not read must still accept the workspace.
func mkdirWriteReservation(path string) error {
	dir, name := splitTarget(path)
	if dir == "" {
		dir = "."
	}
	parent, err := unix.Open(dir, writeParentAccess|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	defer func() { _ = unix.Close(parent) }()
	if err := unix.Mkdirat(parent, name, uint32(writeReservationDirMode)); err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	afterWriteWorkspaceMkdir(path)
	if err := repairWriteWorkspaceMode(parent, name); err != nil {
		return &os.PathError{Op: "chmod", Path: path, Err: err}
	}
	return nil
}

// ownedPrivateWorkspaceEntry reports whether st can be the workspace that this
// helper just created: a directory of the effective user without any group or
// other access. Mkdir with mode 0700 can only remove bits, so the new
// directory never has such access.
func ownedPrivateWorkspaceEntry(st *unix.Stat_t) bool {
	return st.Mode&unix.S_IFMT == unix.S_IFDIR && st.Uid == uint32(os.Geteuid()) && st.Mode&0o077 == 0
}

// sameWriteWorkspaceInode reports whether two stat results name one inode.
func sameWriteWorkspaceInode(a, b *unix.Stat_t) bool {
	return a.Dev == b.Dev && a.Ino == b.Ino
}

// removePinnedWorkspace removes the workspace that this helper created and
// could not repair, so that the next acquisition does not meet a directory that
// it cannot use. It removes the entry only when the name still holds the
// pinned inode, and rmdir removes only an empty directory.
func removePinnedWorkspace(parent int, name string, pinned *unix.Stat_t) {
	var current unix.Stat_t
	if err := unix.Fstatat(parent, name, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return
	}
	if sameWriteWorkspaceInode(pinned, &current) {
		_ = unix.Unlinkat(parent, name, unix.AT_REMOVEDIR)
	}
}

// isWriteWorkspaceTypeError reports an open error that says the entry is not
// the directory that was created: a symlink or another file type.
func isWriteWorkspaceTypeError(err error) bool {
	return errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR)
}
