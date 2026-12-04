// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package images

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	lockFileMode      = 0o600
	lockFileOpenFlags = unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
)

// openLockFile opens or creates a persistent image lock file with owner read
// and write access, whatever the process umask is.
//
// A restrictive umask (0200, 0400 or 0600) strips owner bits from the inode
// that O_CREATE creates. The creating descriptor still works, but the inode
// keeps the masked mode, so every later open fails with EACCES, even after the
// lock is released. The function creates the file with mode 0600, sets that
// mode on a freshly created inode and repairs a legacy file in place after
// EACCES. It keeps the inode, so processes that already hold or wait for the
// flock continue to contend on the same file.
//
// This ports the enrollment lock repair of package store
// (internal/store/enrollment_lock_*.go). Package store imports package images
// on Windows, so images cannot import store without a cycle. Keep the two
// implementations in step until a neutral shared package can own both.
func openLockFile(path string) (*os.File, error) {
	fd, err := unix.Open(path, lockFileOpenFlags|unix.O_RDWR|unix.O_CREAT, lockFileMode)
	if errors.Is(err, unix.EACCES) {
		fd, err = reopenLockFile(path)
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		_ = unix.Close(fd)
		return nil, &os.PathError{Op: "fstat", Path: path, Err: err}
	}
	if err := validateLockFile(&info); err != nil {
		_ = unix.Close(fd)
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	if info.Mode&lockFileMode != lockFileMode {
		// O_CREATE applied the umask to a new inode.
		if err := unix.Fchmod(fd, lockFileMode); err != nil {
			_ = unix.Close(fd)
			return nil, &os.PathError{Op: "chmod", Path: path, Err: err}
		}
	}
	return os.NewFile(uintptr(fd), path), nil
}

// validateLockFile accepts only a regular file with one link, owned by the
// effective user and without group or other permission bits. Missing owner
// bits are acceptable here: the caller repairs them.
func validateLockFile(info *unix.Stat_t) error {
	if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Nlink != 1 {
		return errors.New("image lock must be a regular file with one link")
	}
	if info.Uid != uint32(os.Geteuid()) || info.Mode&0o7777&^lockFileMode != 0 {
		return unix.EACCES
	}
	return nil
}

func reopenLockFile(path string) (int, error) {
	dirPath, name := filepath.Split(path)
	if dirPath == "" {
		dirPath = "."
	}
	parent, err := unix.Open(dirPath, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	defer unix.Close(parent)

	var dir, before unix.Stat_t
	if err := unix.Fstat(parent, &dir); err != nil {
		return -1, err
	}
	if dir.Uid != uint32(os.Geteuid()) || dir.Mode&0o777 != 0o700 {
		return -1, unix.EACCES
	}
	if err := unix.Fstatat(parent, name, &before, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return -1, err
	}
	if err := validateLockFile(&before); err != nil {
		return -1, err
	}
	// An older agent, or a concurrent creator that has yet to set the mode,
	// can leave the lock without owner read or write access. Repair the
	// existing file so callers that already opened it still share the lock.
	if before.Mode&lockFileMode != lockFileMode {
		if err := chmodLockFile(parent, name, &before); err != nil {
			return -1, err
		}
	}
	fd, err := unix.Openat(parent, name, lockFileOpenFlags|unix.O_RDWR, 0)
	if err != nil {
		return -1, err
	}
	if err := verifyLockFileInode(fd, &before); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func verifyLockFileInode(fd int, before *unix.Stat_t) error {
	var current unix.Stat_t
	if err := unix.Fstat(fd, &current); err != nil {
		return err
	}
	if current.Dev != before.Dev || current.Ino != before.Ino {
		return errors.New("image lock changed during permission repair")
	}
	return validateLockFile(&current)
}

// tryLockFile reports false if a conflicting flock is already held.
func tryLockFile(f *os.File, mode lockMode) (bool, error) {
	flags := syscall.LOCK_EX | syscall.LOCK_NB
	if mode == sharedLock {
		flags = syscall.LOCK_SH | syscall.LOCK_NB
	}
	for {
		err := syscall.Flock(int(f.Fd()), flags)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.EWOULDBLOCK):
			return false, nil
		default:
			return false, err
		}
	}
}

func unlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
