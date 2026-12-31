// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package images

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/lockfile"
)

// The tests of the lock file open, its permission repair and its rejections
// are in package lockfile. These tests cover the image lock paths.

// legacyLock creates the lock file at the path of dir in a private parent
// directory, as an earlier agent left it behind with the given mode.
func legacyLock(t *testing.T, lockPath func(dir string) string, mode os.FileMode) (path string) {
	t.Helper()
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	path = lockPath(filepath.Join(parent, WindowsDir))
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	return path
}

func TestImageLockPathsRepairLegacyMode(t *testing.T) {
	t.Parallel()
	for name, lockPath := range map[string]func(dir string) string{
		"build":            LockPath,
		"publication-gate": publicationGateLockPath,
		"publication":      publicationLockPath,
	} {
		for _, mode := range []os.FileMode{0o000, 0o200, 0o400} {
			t.Run(fmt.Sprintf("%04o/%s", mode, name), func(t *testing.T) {
				path := legacyLock(t, lockPath, mode)
				lock, err := tryLock(path, lockfile.Exclusive)
				if err != nil {
					t.Fatalf("lock of legacy file = %v", err)
				}
				defer lock.Release()
				info, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}
				if got := info.Mode().Perm(); got != 0o600 {
					t.Errorf("mode of %s = %04o, want 0600", path, got)
				}
				if _, err := tryLock(path, lockfile.Shared); !errors.Is(err, ErrLocked) {
					t.Errorf("shared lock beside the repaired holder = %v, want ErrLocked", err)
				} else if strings.Contains(err.Error(), "another process") {
					t.Errorf("ErrLocked text names another process: %v", err)
				}
			})
		}
	}
}

func TestImageLockRejectionNamesImageLock(t *testing.T) {
	t.Parallel()
	path := legacyLock(t, LockPath, 0o600)
	if err := os.Link(path, path+".other"); err != nil {
		t.Fatal(err)
	}
	_, err := tryLock(path, lockfile.Exclusive)
	if err == nil || !strings.Contains(err.Error(), "image lock must be a regular file with one link") {
		t.Fatalf("lock of a hard linked file = %v, want a rejection", err)
	}
}

func TestWaitLockCancelsWhileLegacyFileIsHeld(t *testing.T) {
	t.Parallel()
	path := legacyLock(t, publicationLockPath, 0o600)
	holder, err := tryLock(path, lockfile.Exclusive)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := waitLock(ctx, path, lockfile.Shared); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waitLock = %v, want context.DeadlineExceeded", err)
	}
}
