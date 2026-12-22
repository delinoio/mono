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
	return makeStateRoot(resolved, true)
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
	if err := chmodStateDirectory(parent, name); err != nil {
		return fmt.Errorf("store: restrict state directory %s: %w", path, err)
	}
	return nil
}

// prepareResetDir validates the state root before reset locks or deletes it.
// resolveStateDir resolves symbolic links in the parent path but keeps the
// final component, and Open rejects a symbolic link there. Lstat does not
// follow the final link, so reset rejects the same root instead of wiping the
// link target. A missing root still reports os.ErrNotExist.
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
	return func() {}, nil
}
