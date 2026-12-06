// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package guest

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
)

const writeVolumeMismatch = syscall.EXDEV

const (
	writeReservationDirMode  os.FileMode = 0o700
	writeReservationFileMode os.FileMode = 0o600
)

// mkdirWriteReservation creates the private write workspace. Mkdir applies the
// process umask, and a mask such as 0200 or 0400 would leave the directory
// without the owner access that the helper needs to open it and to create
// entries in it, so the mode is set explicitly after the directory exists.
func mkdirWriteReservation(path string) error {
	if err := os.Mkdir(path, writeReservationDirMode); err != nil {
		return err
	}
	if err := os.Chmod(path, writeReservationDirMode); err != nil {
		// Do not leave a directory that the helper cannot use. A removal
		// failure leaves it for the next acquisition to reject.
		os.Remove(path)
		return err
	}
	return nil
}

// repairWriteReservationDir restores owner access to a reservation directory
// that this helper just created in the workspace. It changes only the entry
// named in the pinned workspace, so a replaced path cannot redirect it.
func repairWriteReservationDir(workspace *os.Root, name string) error {
	return workspace.Chmod(name, writeReservationDirMode)
}

// createWriteSeed creates the seed file in the private reservation directory.
// The umask can remove owner read or write access from the new file, which
// would make the later reopen of the staging name fail, so the mode is set on
// the open descriptor. The final file mode is applied separately at finish.
//
// The seed is created in the private workspace, so it takes the workspace
// group, which can differ from the group that an ordinary new file in the
// destination directory gets. The staging link and the publication rename keep
// the seed inode, so the seed receives the destination group before the link
// exists.
func createWriteSeed(path, parent string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, writeReservationFileMode)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(writeReservationFileMode); err != nil {
		f.Close()
		return nil, err
	}
	if err := inheritDestinationGroup(f, parent); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// inheritDestinationGroup gives the seed the group that an ordinary new file
// gets in the destination directory. Group changes on the open descriptor, so a
// replaced path cannot redirect them. An account that may not use the group
// (EPERM) keeps the workspace group: that is the behavior before this
// inheritance existed, and failing the upload would be worse than a different
// group. Any other failure fails the write initialization.
func inheritDestinationGroup(seed *os.File, parent string) error {
	want, err := writeDestinationGroup(parent)
	if err != nil {
		return err
	}
	info, err := seed.Stat()
	if err != nil {
		return err
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && int(stat.Gid) == want {
		return nil
	}
	if err := writeSeedChown(seed, want); err != nil && !errors.Is(err, syscall.EPERM) {
		return err
	}
	return nil
}

// writeSeedChown changes only the group of the open seed.
var writeSeedChown = func(seed *os.File, gid int) error { return seed.Chown(-1, gid) }

// writeDestinationGroup lets tests model a destination with another group.
var writeDestinationGroup = ordinaryCreationGroup

// ordinaryCreationGroup returns the group that a new file gets in dir. BSD
// derived systems, including macOS, always inherit the directory group. Linux
// inherits it only when the directory has the setgid bit and otherwise uses the
// effective group of the process.
func ordinaryCreationGroup(dir string) (int, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return 0, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("directory %q has no group information", dir)
	}
	if inheritsDirectoryGroup(info.Mode()) {
		return int(stat.Gid), nil
	}
	return os.Getegid(), nil
}

// inheritsDirectoryGroup reports whether new entries take the group of their
// directory for this platform and directory mode.
func inheritsDirectoryGroup(mode os.FileMode) bool {
	switch runtime.GOOS {
	case "darwin", "freebsd", "netbsd", "openbsd", "dragonfly", "ios":
		return true
	}
	return mode&os.ModeSetgid != 0
}
