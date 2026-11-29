// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const stateLockOpenFlags = unix.O_NOFOLLOW | unix.O_NONBLOCK

func openStateLockFile(dir string) (*os.File, error) {
	path := filepath.Join(dir, stateLockName)
	f, err := os.OpenFile(path, stateLockOpenFlags|os.O_RDWR|os.O_CREATE|os.O_EXCL, stateLockMode)
	if err == nil {
		// Set the mode on the creating descriptor before taking the lock.
		// A restrictive umask can otherwise prevent the next start.
		if err := f.Chmod(stateLockMode); err != nil {
			_ = f.Close()
			return nil, err
		}
		return f, nil
	}
	if !errors.Is(err, unix.EEXIST) {
		return nil, err
	}

	f, err = os.OpenFile(path, stateLockOpenFlags|os.O_RDWR, 0)
	if !errors.Is(err, unix.EACCES) {
		return f, err
	}
	return reopenStateLockFile(path)
}

func reopenStateLockFile(path string) (*os.File, error) {
	parent, err := unix.Open(filepath.Dir(path), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(parent) }()

	var dirInfo unix.Stat_t
	if err := unix.Fstat(parent, &dirInfo); err != nil {
		return nil, err
	}
	uid := uint32(os.Geteuid())
	if dirInfo.Uid != uid || dirInfo.Mode&0o7777 != 0o700 {
		return nil, unix.EACCES
	}

	var before unix.Stat_t
	if err := unix.Fstatat(parent, stateLockName, &before, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return nil, err
	}
	if !ownedStateLock(&before) {
		return nil, unix.EACCES
	}
	// A legacy helper or a concurrent creator can leave owner access
	// missing. Repair the file in place so every opener locks the same inode.
	if before.Mode&stateLockMode != stateLockMode {
		if err := chmodStateLock(parent, &before); err != nil {
			return nil, err
		}
	}
	fd, err := unix.Openat(parent, stateLockName, stateLockOpenFlags|unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err := verifyStateLockInode(fd, &before); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

func ownedStateLock(info *unix.Stat_t) bool {
	return info.Mode&unix.S_IFMT == unix.S_IFREG && info.Nlink == 1 && info.Uid == uint32(os.Geteuid())
}

func verifyStateLockInode(fd int, before *unix.Stat_t) error {
	var current unix.Stat_t
	if err := unix.Fstat(fd, &current); err != nil {
		return err
	}
	if current.Dev != before.Dev || current.Ino != before.Ino || !ownedStateLock(&current) {
		return errors.New("state directory lock changed during permission repair")
	}
	return nil
}

// tryLockFile takes an exclusive flock without blocking. It reports false
// when another open file description holds the lock.
func tryLockFile(f *os.File) (bool, error) {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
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

func closeStateLockFile(f *os.File) {
	// A child between fork and exec can still hold the open file
	// description. Unlock it explicitly before closing our descriptor.
	fd := int(f.Fd())
	for errors.Is(syscall.Flock(fd, syscall.LOCK_UN), syscall.EINTR) {
	}
	_ = f.Close()
}
