// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package guest

import (
	"os"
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
func createWriteSeed(path, _ string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, writeReservationFileMode)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(writeReservationFileMode); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
