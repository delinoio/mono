// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func resolveStateDir(dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		cwd, err = filepath.EvalSymlinks(cwd)
		if err != nil {
			return "", err
		}
		dir = cwd + "/" + dir
	}
	dir = strings.TrimRight(dir, "/")
	for strings.HasSuffix(dir, "/.") {
		dir = strings.TrimRight(strings.TrimSuffix(dir, "/."), "/")
	}
	if dir == "" {
		return "/", nil
	}

	parent, name := filepath.Split(dir)
	if name == ".." {
		return resolveStateParent(dir)
	}
	// Keep the final entry for the layout checks, which reject a symlink
	// at the state root.
	resolved, err := resolveStateParent(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, name), nil
}

// Resolve the existing path before appending any missing directories. Ask the
// filesystem to check the raw path so a missing component before ".." fails.
func resolveStateParent(path string) (string, error) {
	_, statErr := os.Stat(path)
	if statErr == nil {
		return filepath.EvalSymlinks(path)
	}
	if !errors.Is(statErr, os.ErrNotExist) {
		return "", statErr
	}
	parent, name := filepath.Split(strings.TrimRight(path, "/"))
	if name == ".." {
		return "", statErr
	}
	resolved, err := resolveStateParent(parent)
	if err != nil {
		return "", err
	}
	if name == "." {
		return resolved, nil
	}
	candidate := filepath.Join(resolved, name)
	// Stat also reports a dangling symlink as missing. Lstat distinguishes
	// that error from a missing directory that the store can create.
	if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
		return candidate, nil
	} else if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(candidate + "/")
}
