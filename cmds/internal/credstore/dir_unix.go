// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package credstore

import (
	"errors"
	"os"
	"strings"
	"syscall"
)

func makeStoreDir(dir string) error {
	info, err := os.Stat(dir)
	if err == nil && info.IsDir() {
		return nil
	}
	if errors.Is(err, os.ErrNotExist) && dir != "" {
		if err := makeStoreParents(storeParent(dir)); err != nil {
			return err
		}
	}
	// Every save restricts the leaf before accessing its contents, even if
	// another process created it. Only ancestors need exclusive publication.
	return os.MkdirAll(dir, storeDirMode)
}

func makeStoreParents(dir string) error {
	info, err := os.Stat(dir)
	if err == nil {
		if info.IsDir() {
			return nil
		}
		return &os.PathError{Op: "mkdir", Path: dir, Err: syscall.ENOTDIR}
	}
	if !errors.Is(err, os.ErrNotExist) || dir == "" {
		return os.MkdirAll(dir, storeDirMode)
	}

	parent := storeParent(dir)
	if err := makeStoreParents(parent); err != nil {
		return err
	}

	dir = strings.TrimRight(dir, "/")
	err = createStoreDir(parent, dir)
	if err != nil {
		// Another save can create the directory after the initial stat.
		if info, statErr := os.Lstat(dir); statErr == nil && info.IsDir() {
			return nil
		}
	}
	return err
}

func storeParent(dir string) string {
	// Keep the original path components, as MkdirAll does. Cleaning a path
	// with a symlink followed by ".." can select a different parent.
	if slash := strings.LastIndexByte(strings.TrimRight(dir, "/"), '/'); slash >= 0 {
		return dir[:slash+1]
	}
	return "."
}

func createStoreDir(parent, dir string) error {
	staged, err := os.MkdirTemp(parent, ".credstore-*")
	if err != nil {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			return &os.PathError{Op: "mkdir", Path: dir, Err: pathErr.Err}
		}
		return err
	}
	defer func() { _ = os.Remove(staged) }()

	info, err := os.Lstat(staged)
	if err != nil {
		return err
	}
	if info.Mode().Perm() == storeDirMode {
		// With a mask that grants full owner access, mkdir can publish the
		// directory directly, including on filesystems without exclusive rename.
		return os.Mkdir(dir, storeDirMode)
	}

	// Make the directory usable before concurrent saves can reach it.
	// The exclusive rename leaves any directory they created in place.
	if err := chmodStagedDir(staged); err != nil {
		return &os.PathError{Op: "chmod", Path: staged, Err: err}
	}
	if err := publishStoreDir(staged, dir); err != nil {
		return &os.LinkError{Op: "rename", Old: staged, New: dir, Err: err}
	}
	return nil
}
