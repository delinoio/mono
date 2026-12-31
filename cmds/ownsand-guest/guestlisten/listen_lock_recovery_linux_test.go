// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import (
	"os"
	"path/filepath"
	"testing"
)

func setLockModeSeams(t *testing.T) {
	t.Helper()
	procDir := lockModeProcFdDir
	t.Cleanup(func() {
		lockModeProcFdDir = procDir
		afterLockModeVerify = nil
	})
}

func requireEntryMode(t *testing.T, path string, want os.FileMode) os.FileInfo {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode() != want {
		t.Fatalf("mode of %s = %v, want %v", filepath.Base(path), info.Mode(), want)
	}
	return info
}

func TestRestoreOwnLockModeKeepsIdentity(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lockModeProcFdDir.
	setLockModeSeams(t)
	path := filepath.Join(t.TempDir(), "a.sock.lock")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	before := requireEntryMode(t, path, 0o000)
	if !restoreOwnLockMode(path, 0o600) {
		t.Fatal("restoreOwnLockMode = false, want true for an own regular file")
	}
	if after := requireEntryMode(t, path, 0o600); !os.SameFile(before, after) {
		t.Fatal("recovery replaced the sidecar")
	}
}

func TestRestoreOwnLockModeLeavesRejectedEntriesUnchanged(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lockModeProcFdDir.
	setLockModeSeams(t)
	dir := t.TempDir()

	t.Run("symlink", func(t *testing.T) {
		target := filepath.Join(dir, "target")
		if err := os.WriteFile(target, nil, 0o400); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if restoreOwnLockMode(link, 0o600) {
			t.Fatal("restoreOwnLockMode = true for a symlink")
		}
		requireEntryMode(t, target, 0o400)
	})

	t.Run("directory", func(t *testing.T) {
		sub := filepath.Join(dir, "sub")
		if err := os.Mkdir(sub, 0o500); err != nil {
			t.Fatal(err)
		}
		if restoreOwnLockMode(sub, 0o600) {
			t.Fatal("restoreOwnLockMode = true for a directory")
		}
		requireEntryMode(t, sub, os.ModeDir|0o500)
	})

	t.Run("missing", func(t *testing.T) {
		if restoreOwnLockMode(filepath.Join(dir, "missing"), 0o600) {
			t.Fatal("restoreOwnLockMode = true for a missing entry")
		}
	})

	t.Run("foreign owner", func(t *testing.T) {
		if os.Geteuid() != 0 {
			t.Skip("changing the owner of a fixture needs root")
		}
		foreign := filepath.Join(dir, "foreign")
		if err := os.WriteFile(foreign, nil, 0o400); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(foreign, 12345, 12345); err != nil {
			t.Skipf("cannot change the owner of the fixture: %v", err)
		}
		if restoreOwnLockMode(foreign, 0o600) {
			t.Fatal("restoreOwnLockMode = true for a foreign-owned file")
		}
		requireEntryMode(t, foreign, 0o400)
	})

	t.Run("identity cannot be confirmed", func(t *testing.T) {
		own := filepath.Join(dir, "own")
		if err := os.WriteFile(own, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(own, 0o000); err != nil {
			t.Fatal(err)
		}
		lockModeProcFdDir = filepath.Join(dir, "no-proc")
		if restoreOwnLockMode(own, 0o600) {
			t.Fatal("restoreOwnLockMode = true without the descriptor link")
		}
		requireEntryMode(t, own, 0o000)
	})
}

// TestRestoreOwnLockModeSwappedPath replaces the path after the entry passed
// the checks. The mode change must reach the verified file, not the entry that
// took its place.
func TestRestoreOwnLockModeSwappedPath(t *testing.T) { //nolint:paralleltest // Not parallel: replaces afterLockModeVerify.
	setLockModeSeams(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "swap.lock")
	moved := filepath.Join(dir, "moved")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	verified := requireEntryMode(t, path, 0o000)
	secret := filepath.Join(dir, "other")
	if err := os.WriteFile(secret, nil, 0o400); err != nil {
		t.Fatal(err)
	}
	swapped := false
	afterLockModeVerify = func() {
		swapped = true
		if err := os.Rename(path, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secret, path); err != nil {
			t.Fatal(err)
		}
	}
	if !restoreOwnLockMode(path, 0o600) {
		t.Fatal("restoreOwnLockMode = false, want the verified file repaired")
	}
	if !swapped {
		t.Fatal("test hook did not run")
	}
	if got := requireEntryMode(t, moved, 0o600); !os.SameFile(verified, got) {
		t.Fatal("the mode change did not reach the verified file")
	}
	requireEntryMode(t, secret, 0o400)
}
