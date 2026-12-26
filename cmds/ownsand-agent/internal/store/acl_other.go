// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const stateDirMode = 0o700

// PrepareDir creates the state directory and limits access to its owner.
func PrepareDir(dir string) error {
	if dir == "" {
		return errors.New("store: state directory is required")
	}
	resolved, err := resolveStateDir(dir)
	if err != nil {
		return fmt.Errorf("store: resolve state directory %s: %w", dir, err)
	}
	if err := rejectFilesystemRoot(resolved); err != nil {
		return err
	}
	return makeStateRoot(resolved, true)
}

// rejectFilesystemRoot fails when dir is the root of the filesystem. State
// preparation changes the mode of the directory to owner-only, which on the
// root would lock every other user out of the host. It compares the file
// identity, so another name for the root, such as a bind mount, fails too. A
// path that cannot be inspected passes: the preparation reports its error.
func rejectFilesystemRoot(dir string) error {
	root, err := os.Stat("/")
	if err != nil {
		return fmt.Errorf("store: inspect the filesystem root: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil || !os.SameFile(root, info) {
		return nil
	}
	return &StatePathError{Path: dir, Reason: StatePathFilesystemRoot}
}

// Make each missing ancestor usable before trying to create its child.
// Existing ancestors can be shared and keep their original permissions.
func makeStateRoot(dir string, restrictExisting bool) error {
	err := os.Mkdir(dir, stateDirMode)
	if parent := filepath.Dir(dir); errors.Is(err, os.ErrNotExist) && parent != dir {
		if err := makeStateRoot(parent, false); err != nil {
			return err
		}
		err = os.Mkdir(dir, stateDirMode)
	}
	if err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("store: create %s: %w", dir, err)
	}
	if err != nil && !restrictExisting {
		return nil
	}
	return restrictStateDir(unix.AT_FDCWD, dir, dir)
}

func prepareStateLayout(root string) error {
	if err := rejectFilesystemRoot(root); err != nil {
		return err
	}
	if err := makeStateRoot(root, true); err != nil {
		return err
	}
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("store: open state directory %s: %w", root, err)
	}
	defer unix.Close(fd)

	for _, sub := range stateSubdirs {
		path := filepath.Join(root, sub)
		if err := unix.Mkdirat(fd, sub, stateDirMode); err != nil && !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("store: create %s: %w", path, err)
		}
		if err := restrictStateDir(fd, sub, path); err != nil {
			return err
		}
	}
	return nil
}

// recreateStateSubdir creates an emptied state subdirectory again and sets its
// mode to the owner-only layout mode. Creation alone is not enough: a
// restrictive process umask removes owner access bits from the new directory.
func recreateStateSubdir(path string) error {
	if err := os.MkdirAll(path, stateDirMode); err != nil {
		return err
	}
	return restrictStateDir(unix.AT_FDCWD, path, path)
}

func restrictStateDir(parent int, name, path string) error {
	if err := chmodStateDirectory(parent, name, path); err != nil {
		return fmt.Errorf("store: restrict state directory %s: %w", path, err)
	}
	return nil
}

// stateDirOwnerUID returns the owner of a state directory entry. Tests replace
// it to simulate another owner, because only root can create one.
var stateDirOwnerUID = func(info *unix.Stat_t, _ string) uint32 { return info.Uid }

// checkStateDirOwner rejects a state directory that another account owns. The
// owner can change the mode again and then rename, delete or create entries, so
// mode 0700 does not make such a directory private. Root can set the mode of any
// directory, so the check must not rely on chmod failing.
func checkStateDirOwner(info *unix.Stat_t, path string) error {
	owner := stateDirOwnerUID(info, path)
	agent := uint32(os.Geteuid())
	if owner == agent {
		return nil
	}
	return &StatePathError{Path: path, Reason: StatePathUntrustedOwner,
		ownerDescription: fmt.Sprintf("user ID %d and the agent runs as user ID %d", owner, agent)}
}

// prepareResetDir validates the state root before reset locks or deletes it.
// resolveStateDir resolves symbolic links in the parent path but keeps the
// final component, and Open rejects a symbolic link there. Lstat does not
// follow the final link, so reset rejects the same root instead of wiping the
// link target. A missing root still reports os.ErrNotExist.
//
// Reset deletes every entry of the root, so the filesystem root is never a
// state directory. The comparison is by file identity, which also covers
// another name of the root, such as a bind mount of it.
func prepareResetDir(dir string) (func(), error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("store: stat state directory: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("store: state directory %q is a symbolic link", dir)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("store: state directory %q is not a directory", dir)
	}
	rootInfo, err := os.Stat("/")
	if err != nil {
		return nil, fmt.Errorf("store: stat filesystem root: %w", err)
	}
	if os.SameFile(info, rootInfo) {
		return nil, &StatePathError{Path: dir, Reason: StatePathFilesystemRoot}
	}
	return func() {}, nil
}
