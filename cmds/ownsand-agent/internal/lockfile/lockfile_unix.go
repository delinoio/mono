// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package lockfile

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// Noun names a lock in the errors of Open.
type Noun string

const (
	// ImageLock is a lock of an image destination.
	ImageLock Noun = "image lock"
	// EnrollmentLock is the enrollment lock of a state directory.
	EnrollmentLock Noun = "enrollment lock"
)

const (
	fileMode  = 0o600
	openFlags = unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
)

// Open opens or creates a persistent lock file with owner read and write
// access, whatever the process umask is.
//
// A restrictive umask (0200, 0400 or 0600) strips owner bits from the inode
// that O_CREATE creates. The creating descriptor still works, but the inode
// keeps the masked mode, so every later open fails with EACCES, even after the
// lock is released. The function creates the file with mode 0600, sets that
// mode on a freshly created inode and repairs a legacy file in place after
// EACCES. It keeps the inode, so processes that already hold or wait for the
// flock continue to contend on the same file.
func Open(path string, noun Noun) (*os.File, error) {
	fd, err := unix.Open(path, openFlags|unix.O_RDWR|unix.O_CREAT, fileMode)
	if errors.Is(err, unix.EACCES) {
		fd, err = reopen(path, noun)
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		_ = unix.Close(fd)
		return nil, &os.PathError{Op: "fstat", Path: path, Err: err}
	}
	if err := validate(&info, noun); err != nil {
		_ = unix.Close(fd)
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	if info.Mode&fileMode != fileMode {
		// O_CREATE applied the umask to a new inode.
		if err := unix.Fchmod(fd, fileMode); err != nil {
			_ = unix.Close(fd)
			return nil, &os.PathError{Op: "chmod", Path: path, Err: err}
		}
	}
	return os.NewFile(uintptr(fd), path), nil
}

// validate accepts only a regular file with one link, owned by the effective
// user and without group or other permission bits. Missing owner bits are
// acceptable here: the caller repairs them.
func validate(info *unix.Stat_t, noun Noun) error {
	if info.Mode&unix.S_IFMT != unix.S_IFREG || info.Nlink != 1 {
		return errors.New(string(noun) + " must be a regular file with one link")
	}
	if info.Uid != uint32(os.Geteuid()) || info.Mode&0o7777&^fileMode != 0 {
		return unix.EACCES
	}
	return nil
}

func reopen(path string, noun Noun) (int, error) {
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
	if err := validate(&before, noun); err != nil {
		return -1, err
	}
	// An older agent, or a concurrent creator that has yet to set the mode,
	// can leave the lock without owner read or write access. Repair the
	// existing file so callers that already opened it still share the lock.
	if before.Mode&fileMode != fileMode {
		if err := chmod(parent, name, &before, noun); err != nil {
			return -1, err
		}
	}
	fd, err := unix.Openat(parent, name, openFlags|unix.O_RDWR, 0)
	if err != nil {
		return -1, err
	}
	if err := verifyInode(fd, &before, noun); err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func verifyInode(fd int, before *unix.Stat_t, noun Noun) error {
	var current unix.Stat_t
	if err := unix.Fstat(fd, &current); err != nil {
		return err
	}
	if current.Dev != before.Dev || current.Ino != before.Ino {
		return errors.New(string(noun) + " changed during permission repair")
	}
	return validate(&current, noun)
}

// TryLock takes a flock without blocking. It reports false when another open
// file description holds a conflicting lock.
func TryLock(f *os.File, mode Mode) (bool, error) {
	flags := syscall.LOCK_EX | syscall.LOCK_NB
	if mode == Shared {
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

// Unlock releases the lock that TryLock took.
func Unlock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
