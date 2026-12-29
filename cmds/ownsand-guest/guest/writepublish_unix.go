// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// renamePublication renames the private publication link onto the target.
// Tests replace it to report an error for a rename that took effect.
var renamePublication = unix.Renameat

// statWriteLink lets tests simulate lookup failures after a publication rename.
var statWriteLink = unix.Fstatat

func publishWriteFile(e *writeEntry, identity fileIdentity) error {
	if e.reservation == nil {
		return errUnverifiedStaging
	}

	dir, target := splitTarget(e.target)
	_, staging := splitTarget(e.tmp)
	parent, err := unix.Open(dir, writeParentAccess|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return stagingLookupError(err)
	}
	defer unix.Close(parent)

	private, err := e.openPrivateReservation(parent)
	if err != nil {
		return err
	}
	defer unix.Close(private)

	if err := verifyWriteLink(private, writeSeedName, identity); err != nil {
		return err
	}
	// Keep the seed until cleanup. It pins the identity even if the helper
	// stops after the rename and leaves the public staging name behind.
	if err := unix.Linkat(private, writeSeedName, private, writePublishName, 0); err != nil && !errors.Is(err, unix.EEXIST) {
		return stagingLookupError(err)
	}
	if err := verifyWriteLink(private, writePublishName, identity); err != nil {
		return err
	}
	if err := verifyWriteLink(parent, staging, identity); err != nil {
		return err
	}
	if err := renamePublication(private, writePublishName, parent, target); err != nil {
		return classifyRenameError(err, private, parent, target, identity)
	}
	// POSIX can leave both names intact when the destination already names
	// this inode. In that case the staging name could alias the destination.
	// A lookup failure other than absence leaves the outcome unknown: keep
	// the cleanup record and decide at the next cleanup attempt.
	e.settlePublishName()
	return nil
}

// openPrivateReservation opens the reservation of e and verifies that only the
// helper's account can use it. parent is the open destination directory, which
// can be writable by other users.
func (e *writeEntry) openPrivateReservation(parent int) (int, error) {
	const access = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	var private int
	var err error
	_, reservation := splitTarget(e.reservation.Dir)
	switch {
	case e.reservation.Workspace == nil:
		private, err = unix.Openat(parent, reservation, access, 0)
	case e.stageDir != nil && e.pinnedReservationPath != "" && parent == int(e.stageDir.Fd()):
		// The workspace moves with the pinned directory.
		private, err = unix.Openat(parent, e.pinnedReservationPath, access, 0)
	default:
		private, err = unix.Open(e.reservation.Dir, access, 0)
	}
	if err != nil {
		return -1, stagingLookupError(err)
	}
	var info unix.Stat_t
	err = unix.Fstat(private, &info)
	if err == nil && (!matchesWriteIdentity(&info, e.reservation.Identity) ||
		info.Uid != uint32(os.Geteuid()) || info.Mode&0o077 != 0) {
		err = errUnverifiedStaging
	}
	if err == nil {
		err = verifyWriteReservationACL(private)
	}
	if err != nil {
		unix.Close(private)
		return -1, err
	}
	return private, nil
}

// classifyRenameError keeps a failed rename retryable only when it did not
// publish. A file system such as NFS can apply a rename and still report an
// error, and a later publication could then replace a newer destination.
func classifyRenameError(err error, private, parent int, target string, identity fileIdentity) error {
	// EIO and ETIMEDOUT can mean that no reply arrived. A client can then
	// answer the lookups below from its cache, so they prove nothing.
	lost := errors.Is(err, unix.EIO) || errors.Is(err, unix.ETIMEDOUT)
	// Retry only when the publication link still names the staged file and the
	// destination lookup confirms its absence or a different file.
	if !lost && verifyWriteLink(private, writePublishName, identity) == nil &&
		errors.Is(verifyWriteLink(parent, target, identity), errUnverifiedStaging) {
		return err
	}
	return fmt.Errorf("%w: %w", errPublicationUncertain, err)
}

func verifyWriteLink(dir int, name string, identity fileIdentity) error {
	var info unix.Stat_t
	if err := statWriteLink(dir, name, &info, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return stagingLookupError(err)
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG || !matchesWriteIdentity(&info, identity) {
		return errUnverifiedStaging
	}
	return nil
}

func matchesWriteIdentity(info *unix.Stat_t, identity fileIdentity) bool {
	return uint64(info.Dev) == identity.Device && uint64(info.Ino) == identity.Index //nolint:unconvert // field types differ between Unix systems
}

func stagingLookupError(err error) error {
	if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
		return errUnverifiedStaging
	}
	return err
}
