// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestStateDirRejectsFilesystemRoot checks that no preparation accepts a path
// that resolves to the filesystem root, and that the root stays unchanged.
func TestStateDirRejectsFilesystemRoot(t *testing.T) {
	// A process with the privilege to change the mode of "/" would damage the
	// host if the rejection regressed, so only an unprivileged one runs this.
	if os.Geteuid() == 0 {
		t.Skip("running as root: a regression would change the mode of /")
	}
	before, err := os.Stat("/")
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "root")
	if err := os.Symlink("/", link); err != nil {
		t.Fatal(err)
	}
	// Run from the root so that a relative path can name it.
	t.Chdir("/")

	prepare := map[string]func(string) error{
		"Open":       func(dir string) error { _, err := Open(dir); return err },
		"PrepareDir": PrepareDir,
	}
	// "link/.." is the parent of the link target, which for "/" is "/".
	for _, dir := range []string{"/", "//", "/.", "/..", ".", link + "/.."} {
		for name, prepare := range prepare {
			err := prepare(dir)
			var rejection *StatePathError
			if !errors.As(err, &rejection) || rejection.Reason != StatePathFilesystemRoot {
				t.Errorf("%s(%q) = %v, want a filesystem root rejection", name, dir, err)
			}
		}
	}

	after, err := os.Stat("/")
	if err != nil {
		t.Fatal(err)
	}
	if after.Mode() != before.Mode() {
		t.Errorf("mode of / = %v, want the unchanged %v", after.Mode(), before.Mode())
	}
}

// TestOpenAcceptsDedicatedStateDir checks that a new and an existing directory
// below the root still get the owner-only layout.
func TestOpenAcceptsDedicatedStateDir(t *testing.T) {
	t.Parallel()
	existing := t.TempDir()
	if err := os.Chmod(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{existing, filepath.Join(t.TempDir(), "new")} {
		if _, err := Open(dir); err != nil {
			t.Fatalf("Open(%q): %v", dir, err)
		}
		for _, path := range []string{dir, filepath.Join(dir, VMsDir)} {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != stateDirMode {
				t.Errorf("mode of %s = %o, want %o", path, got, stateDirMode)
			}
		}
	}
}
