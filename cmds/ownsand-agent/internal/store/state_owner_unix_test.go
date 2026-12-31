// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package store

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

// stubStateDirOwner reports another account as the owner of foreign. Only root
// can create a directory that another account owns.
func stubStateDirOwner(t *testing.T, foreign string) {
	t.Helper()
	previous := stateDirOwnerUID
	t.Cleanup(func() { stateDirOwnerUID = previous })
	stateDirOwnerUID = func(info *unix.Stat_t, path string) uint32 {
		if path == foreign {
			return info.Uid + 1
		}
		return info.Uid
	}
}

func requireMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("mode of %s = %#o, want %#o", path, got, want)
	}
}

func requireUntrustedOwner(t *testing.T, err error, path string) {
	t.Helper()
	var rejection *StatePathError
	if !errors.As(err, &rejection) || rejection.Reason != StatePathUntrustedOwner || rejection.Path != path || !errors.Is(err, ErrUntrustedStateDir) {
		t.Fatalf("error = %v, want an untrusted owner of %s", err, path)
	}
}

func entryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// A state root that another account owns is rejected before the agent changes
// its mode or writes into it. This holds for startup and enrollment (Open) and
// for the image build admission, which reads agent.json before Open.
func TestStateRootOfAnotherOwnerIsRejected(t *testing.T) { //nolint:paralleltest // Not parallel: replaces stateDirOwnerUID.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	stubStateDirOwner(t, root)

	s, err := Open(root)
	requireUntrustedOwner(t, err, root)
	if s != nil {
		t.Fatal("Open returned a store for an untrusted root")
	}
	requireUntrustedOwner(t, PrepareDir(root), root)
	read, err := OpenForRead(root)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := read.LockImageBuild(t.Context())
	if unlock != nil {
		unlock()
	}
	requireUntrustedOwner(t, err, root)
	requireMode(t, root, 0o755)
	if names := entryNames(t, root); len(names) != 0 {
		t.Fatalf("entries in the untrusted root = %v, want none", names)
	}
}

// A required subdirectory that another account owns gives that account control
// over its records, so Open rejects it and leaves its mode.
func TestStateSubdirOfAnotherOwnerIsRejected(t *testing.T) { //nolint:paralleltest // Not parallel: replaces stateDirOwnerUID.
	for _, sub := range stateSubdirs {
		t.Run(sub, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, sub)
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o755); err != nil {
				t.Fatal(err)
			}
			stubStateDirOwner(t, path)

			s, err := Open(root)
			requireUntrustedOwner(t, err, path)
			if s != nil {
				t.Fatal("Open returned a store for an untrusted layout")
			}
			requireMode(t, path, 0o755)
		})
	}
}

// Directories that the agent account owns keep the documented permission setup,
// also when an earlier umask removed owner access.
func TestOwnedStateLayoutWithRestrictiveModesOpens(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	paths := []string{root}
	for _, sub := range stateSubdirs {
		path := filepath.Join(root, sub)
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	// Change the root last, so that the subdirectories stay reachable.
	for _, path := range slices.Backward(paths) {
		if err := os.Chmod(path, 0o100); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Open(root); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		requireMode(t, path, stateDirMode)
	}
}
