// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestInstallerLock(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "launcher")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireSetupLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	if other, err := acquireSetupLock(dir); !errors.Is(err, errSetupRunning) {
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
	next, err := acquireSetupLock(dir)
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
