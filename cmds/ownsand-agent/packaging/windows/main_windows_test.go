// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestInstallerLock(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "launcher")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	lock, _, err := acquireSetupLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	if other, _, err := acquireSetupLock(dir); !errors.Is(err, errSetupRunning) {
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
	next, _, err := acquireSetupLock(dir)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	t.Cleanup(func() { _ = next.Close() })
	if err := removeLauncherDirectory(next); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("launcher directory after release and removal: %v", err)
	}
}

func TestRetryLauncherRemovalAfterContention(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "launcher")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	lock, created, err := acquireSetupLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	other, err := os.OpenFile(lock.Name(), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	if err := finishRemoval(lock, created, nil); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || !errors.Is(err, errSetupRunning) {
		t.Fatalf("removing while another handle is open: got %v, want setup contention", err)
	}
	retry, created, err := acquireSetupLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = retry.Close() })
	if created {
		t.Fatal("the original lock file is missing after contention")
	}
	if err := finishRemoval(retry, created, errNotInstalled); !errors.Is(err, errSetupRunning) {
		t.Fatalf("retry while the other handle is open: got %v, want setup contention", err)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	recovered, created, err := acquireSetupLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = recovered.Close() })
	if err := finishRemoval(recovered, created, errNotInstalled); err != nil {
		t.Fatalf("retry after release: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("launcher directory after retry: %v", err)
	}
}

func TestRemovalWithoutService(t *testing.T) {
	t.Parallel()
	t.Run("fresh lock", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "launcher")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		lock, created, err := acquireSetupLock(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lock.Close() })
		if err := finishRemoval(lock, created, errNotInstalled); !errors.Is(err, errNotInstalled) {
			t.Fatalf("fresh removal: got %v, want %v", err, errNotInstalled)
		}
		if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("launcher directory after removal: %v", err)
		}
	})
	t.Run("unrelated file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "unrelated.txt")
		if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		lock, _, err := acquireSetupLock(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := releaseSetupLock(lock); err != nil {
			t.Fatal(err)
		}
		retry, created, err := acquireSetupLock(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = retry.Close() })
		if err := finishRemoval(retry, created, errNotInstalled); !errors.Is(err, errNotInstalled) {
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
