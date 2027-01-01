// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/service"
)

func setupLockTestPermissions(t *testing.T) *windows.SECURITY_DESCRIPTOR {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	// Use the current user in the fixture so it can run without elevation.
	sid := user.User.Sid.String()
	permissions, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;FA;;;" + sid + ")")
	if err != nil {
		t.Fatal(err)
	}
	return permissions
}

func TestInstallerLock(t *testing.T) {
	t.Parallel()
	permissions := setupLockTestPermissions(t)
	dir := filepath.Join(t.TempDir(), "launcher")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireSetupLock(dir, permissions)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	if other, err := acquireSetupLock(dir, permissions); !errors.Is(err, errSetupRunning) {
		if other != nil {
			_ = other.Close()
		}
		t.Fatalf("second acquire: got %v, want %v", err, errSetupRunning)
	}
	if err := os.Remove(lock.Name()); err == nil {
		t.Fatal("deleted the lock file while setup held it")
	}
	if err := releaseSetupLock(lock); err != nil {
		t.Fatal(err)
	}
	next, err := acquireSetupLock(dir, permissions)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	t.Cleanup(func() { _ = next.Close() })
	if _, err := removeLauncherDirectory(next); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("launcher directory after release and removal: %v", err)
	}
}

func TestRetryLauncherRemovalAfterContention(t *testing.T) {
	t.Parallel()
	permissions := setupLockTestPermissions(t)
	dir := filepath.Join(t.TempDir(), "launcher")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireSetupLock(dir, permissions)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	other, err := os.OpenFile(lock.Name(), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	if _, err := finishRemoval(lock, nil); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || !errors.Is(err, errSetupRunning) {
		t.Fatalf("removing while another handle is open: got %v, want setup contention", err)
	}
	retry, err := acquireSetupLock(dir, permissions)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = retry.Close() })
	if _, err := finishRemoval(retry, errNotInstalled); !errors.Is(err, errSetupRunning) || errors.Is(err, errNotInstalled) {
		t.Fatalf("retry while the other handle is open: got %v, want setup contention", err)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	recovered, err := acquireSetupLock(dir, permissions)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = recovered.Close() })
	if leftovers, err := finishRemoval(recovered, errNotInstalled); err != nil {
		t.Fatalf("retry after release: %v", err)
	} else if len(leftovers) != 0 {
		t.Fatalf("leftovers after retry: %v", leftovers)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("launcher directory after retry: %v", err)
	}
}

func TestRemovalWithoutService(t *testing.T) {
	t.Parallel()
	permissions := setupLockTestPermissions(t)
	for _, tc := range []struct {
		name            string
		previousSetup   bool
		previousRemoval bool
	}{
		{name: "fresh lock"},
		{name: "first installation failed before service registration", previousSetup: true},
		{name: "reinstallation failed after an earlier removal", previousSetup: true, previousRemoval: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "launcher")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if tc.previousSetup {
				initial, err := acquireSetupLock(dir, permissions)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = initial.Close() })
				if tc.previousRemoval {
					if err := writeRemovalState(initial, removalComplete); err != nil {
						t.Fatal(err)
					}
				}
				// A new install clears any previous removal record before work starts.
				if err := writeRemovalState(initial, removalUnconfirmed); err != nil {
					t.Fatal(err)
				}
				if err := releaseSetupLock(initial); err != nil {
					t.Fatal(err)
				}
			}
			lock, err := acquireSetupLock(dir, permissions)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = lock.Close() })
			if _, err := finishRemoval(lock, errNotInstalled); !errors.Is(err, errNotInstalled) {
				t.Fatalf("removal: got %v, want %v", err, errNotInstalled)
			}
			if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("launcher directory after removal: %v", err)
			}
		})
	}
	t.Run("unrelated file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "unrelated.txt")
		if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		lock, err := acquireSetupLock(dir, permissions)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lock.Close() })
		if err := writeRemovalState(lock, removalComplete); err != nil {
			t.Fatal(err)
		}
		if err := releaseSetupLock(lock); err != nil {
			t.Fatal(err)
		}
		retry, err := acquireSetupLock(dir, permissions)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = retry.Close() })
		if _, err := finishRemoval(retry, errNotInstalled); !errors.Is(err, errNotInstalled) {
			t.Fatalf("removal with unrelated files: got %v, want %v", err, errNotInstalled)
		}
		if contents, err := os.ReadFile(path); err != nil || string(contents) != "keep" {
			t.Fatalf("unrelated file after removal: got %q, %v", contents, err)
		}
		if _, err := os.Stat(retry.Name()); err != nil {
			t.Fatalf("existing lock after removal: %v", err)
		}
	})
}

func TestInstallerLockRejectsInheritedPermissions(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, service.InstallerLockName)
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireSetupLock(dir, setupLockTestPermissions(t))
	if lock != nil {
		_ = lock.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "the installer lock must be owned by Administrators") {
		t.Fatalf("open inherited lock: got %v, want an ACL error", err)
	}
	if contents, err := os.ReadFile(path); err != nil || string(contents) != "keep" {
		t.Fatalf("existing lock after rejection: got %q, %v", contents, err)
	}
}

func TestLauncherCommand(t *testing.T) {
	t.Parallel()
	dir := `C:\Program Files\OwnSand Agent`
	launcher := filepath.Join(dir, "ownsand-service.exe")
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{launcher, "service", "launch", "run"}, true},
		{[]string{launcher, "run"}, false},
		{[]string{`D:\ownsand-agent.exe`, "run"}, false},
		{[]string{`D:\ownsand-service.exe`, "service", "launch", "run"}, false},
		{[]string{launcher, "service", "launch", "run", "--no-color"}, false},
		{nil, false},
	} {
		if got := isLauncherCommand(tc.args, dir); got != tc.want {
			t.Errorf("isLauncherCommand(%q) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestRemovalRemovesStaleScratchDirectories(t *testing.T) {
	t.Parallel()
	permissions := setupLockTestPermissions(t)
	dir := filepath.Join(t.TempDir(), "launcher")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(dir, "setup-123")
	if err := os.Mkdir(scratch, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scratch, "ownsand-agent.exe"), []byte("helper"), 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireSetupLock(dir, permissions)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	leftovers, err := finishRemoval(lock, nil)
	if err != nil {
		t.Fatalf("removal with stale scratch directory: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %v, want none", leftovers)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("launcher directory after removal: %v", err)
	}
}

func TestRemovalKeepsUnknownLauncherEntryFailure(t *testing.T) {
	t.Parallel()
	permissions := setupLockTestPermissions(t)
	dir := filepath.Join(t.TempDir(), "launcher")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	unknown := filepath.Join(dir, "unrelated.txt")
	if err := os.WriteFile(unknown, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireSetupLock(dir, permissions)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	if _, err := finishRemoval(lock, nil); err == nil {
		t.Fatal("removal with an unrelated file succeeded")
	}
	if contents, err := os.ReadFile(unknown); err != nil || string(contents) != "keep" {
		t.Fatalf("unrelated file after removal: got %q, %v", contents, err)
	}
}

func TestRemovalCleansScratchWhileHoldingSetupLock(t *testing.T) {
	t.Parallel()
	permissions := setupLockTestPermissions(t)
	dir := filepath.Join(t.TempDir(), "launcher")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(dir, "setup-42")
	if err := os.Mkdir(scratch, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireSetupLock(dir, permissions)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	cleaned := false
	leftovers, err := removeLauncherDirectoryWithCleanup(lock, func(got string) []string {
		cleaned = true
		if got != dir {
			t.Errorf("cleanup dir = %q, want %q", got, dir)
		}
		other, err := acquireSetupLock(dir, permissions)
		if err == nil {
			_ = releaseSetupLock(other)
			t.Error("another setup acquired the lock during scratch cleanup")
		} else if !errors.Is(err, errSetupRunning) {
			t.Errorf("acquire setup lock during cleanup: got %v, want %v", err, errSetupRunning)
		}
		return removeSetupScratchDirectories(got, 0, nil)
	})
	if !cleaned {
		t.Fatal("removal did not run scratch cleanup")
	}
	if err != nil {
		t.Fatalf("removal while holding the lock: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %v, want none", leftovers)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("launcher directory after removal: %v", err)
	}
}

func TestRemovalKeepsLeftoverScratchDirectoryAfterSharingViolation(t *testing.T) {
	t.Parallel()
	permissions := setupLockTestPermissions(t)
	dir := filepath.Join(t.TempDir(), "launcher")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(dir, "setup-77")
	if err := os.Mkdir(scratch, 0700); err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(scratch, "ownsand-agent.exe")
	if err := os.WriteFile(helper, []byte("helper"), 0600); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(helper)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	lock, err := acquireSetupLock(dir, permissions)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	leftovers, err := removeLauncherDirectoryWithRetry(lock, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("removal with leftover scratch directory: %v", err)
	}
	if !slices.Equal(leftovers, []string{scratch}) {
		t.Fatalf("leftovers = %v, want [%s]", leftovers, scratch)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("launcher directory after leftover removal: %v", err)
	}
	if text := leftoverScratchMessage(leftovers); !strings.Contains(text, scratch) {
		t.Fatalf("message %q does not name the leftover directory %s", text, scratch)
	}
}
