// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package guestlisten

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const swapPath = "g.sock"

// setupStaleSwap leaves a stale socket at swapPath and runs swap between the
// probe of it and its removal.
func setupStaleSwap(t *testing.T, swap func(t *testing.T)) {
	t.Helper()
	restoreLockSeams(t)
	t.Chdir(t.TempDir())
	makeStaleSocket(t, swapPath)
	beforeUnixRemove = func() { swap(t) }
}

// moveStaleAside renames the probed socket away. It keeps the file alive, so
// a replacement cannot receive its inode number.
func moveStaleAside(t *testing.T) {
	t.Helper()
	if err := os.Rename(swapPath, "probed.sock"); err != nil {
		t.Error(err)
	}
}

// requirePreserved requires that Listen fails with the in-use error, that it
// left no private directory behind and that the error names no path.
func requirePreserved(t *testing.T, want ...string) {
	t.Helper()
	l, err := Listen("unix://" + swapPath)
	if err == nil {
		l.Close()
		t.Fatal("Listen reported a removal of an entry that the probe did not find")
	}
	if !errors.Is(err, ErrAddressInUse) {
		t.Fatalf("err = %v, want ErrAddressInUse", err)
	}
	if strings.Contains(err.Error(), swapPath) {
		t.Fatalf("error contains the path: %v", err)
	}
	requireEntries(t, want...)
}

func requireEntries(t *testing.T, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("directory holds %q, want %q", names, want)
	}
}

func TestListenUnixStaleSwapKeepsLiveListener(t *testing.T) { //nolint:paralleltest // Not parallel: setupStaleSwap changes the working directory.
	var live net.Listener
	setupStaleSwap(t, func(t *testing.T) {
		moveStaleAside(t)
		l, err := net.Listen("unix", swapPath)
		if err != nil {
			t.Error(err)
			return
		}
		live = l
		go serveOnce(l)
	})
	t.Cleanup(func() {
		if live != nil {
			live.Close()
		}
	})
	requirePreserved(t, swapPath, swapPath+unixLockSuffix, "probed.sock")
	requireAnswers(t, swapPath)
}

func TestListenUnixStaleSwapKeepsRegularFile(t *testing.T) { //nolint:paralleltest // Not parallel: setupStaleSwap changes the working directory.
	setupStaleSwap(t, func(t *testing.T) {
		moveStaleAside(t)
		if err := os.WriteFile(swapPath, []byte("data"), 0o600); err != nil {
			t.Error(err)
		}
	})
	requirePreserved(t, swapPath, swapPath+unixLockSuffix, "probed.sock")
	if data, err := os.ReadFile(swapPath); err != nil || string(data) != "data" {
		t.Fatalf("replacement file: %q, %v", data, err)
	}
}

func TestListenUnixStaleSwapKeepsSymlinkAndTarget(t *testing.T) { //nolint:paralleltest // Not parallel: setupStaleSwap changes the working directory.
	setupStaleSwap(t, func(t *testing.T) {
		moveStaleAside(t)
		if err := os.Symlink("probed.sock", swapPath); err != nil {
			t.Error(err)
		}
	})
	requirePreserved(t, swapPath, swapPath+unixLockSuffix, "probed.sock")
	if target, err := os.Readlink(swapPath); err != nil || target != "probed.sock" {
		t.Fatalf("replacement link: %q, %v", target, err)
	}
	requireSocketEntry(t, "probed.sock")
}

func TestListenUnixStaleSwapKeepsDirectory(t *testing.T) { //nolint:paralleltest // Not parallel: setupStaleSwap changes the working directory.
	setupStaleSwap(t, func(t *testing.T) {
		moveStaleAside(t)
		if err := os.Mkdir(swapPath, 0o700); err != nil {
			t.Error(err)
		}
	})
	requirePreserved(t, swapPath, swapPath+unixLockSuffix, "probed.sock")
	if info, err := os.Lstat(swapPath); err != nil || !info.IsDir() {
		t.Fatalf("replacement directory: %v", err)
	}
}

// A new socket can receive the inode number of a removed one. The test models
// that with the same file and another modification time.
func TestListenUnixStaleSwapKeepsSocketWithReusedIdentity(t *testing.T) { //nolint:paralleltest // Not parallel: setupStaleSwap changes the working directory.
	setupStaleSwap(t, func(t *testing.T) {
		later := time.Now().Add(time.Hour)
		if err := os.Chtimes(swapPath, later, later); err != nil {
			t.Error(err)
		}
	})
	requirePreserved(t, swapPath, swapPath+unixLockSuffix)
	requireSocketEntry(t, swapPath)
}

// The entry that vanished before the removal leaves the path free.
func TestListenUnixStaleSwapRemovedEntry(t *testing.T) { //nolint:paralleltest // Not parallel: setupStaleSwap changes the working directory.
	setupStaleSwap(t, func(t *testing.T) {
		if err := os.Remove(swapPath); err != nil {
			t.Error(err)
		}
	})
	l, err := Listen("unix://" + swapPath)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go serveOnce(l)
	requireAnswers(t, swapPath)
	requireEntries(t, swapPath, swapPath+unixLockSuffix)
}

// Ordinary recovery leaves nothing beside the socket and its sidecar, also
// under a umask that removes owner access from a new directory.
func TestListenUnixStaleRemovalLeavesNoDirectory(t *testing.T) {
	t.Parallel()
	const childEnv = "OWNSAND_TEST_UNIX_STALE_UMASK"
	if !isLockPermissionsChild(childEnv) {
		// Isolate the process-wide umask change from other tests (see
		// TestUnixLockPermissions).
		binary, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		ctx, cancel := context.WithTimeout(t.Context(), lockPermissionsChildTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "-test.run=^TestListenUnixStaleRemovalLeavesNoDirectory$", "-test.v")
		cmd.Env = append(os.Environ(), childEnv+"="+dir)
		cmd.Dir = dir
		cmd.WaitDelay = time.Second
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("stale removal subprocess: %v\n%s", err, output)
		}
		return
	}
	makeStaleSocket(t, swapPath)
	syscall.Umask(0o777)
	l, err := Listen("unix://" + swapPath)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go serveOnce(l)
	requireAnswers(t, swapPath)
	requireEntries(t, swapPath, swapPath+unixLockSuffix)
}

func TestRenameNoReplaceKeepsExistingEntry(t *testing.T) {
	t.Chdir(t.TempDir())
	for name, data := range map[string]string{"from": "new", "to": "old"} {
		if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := renameNoReplace("from", "to"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("err = %v, want an exists error", err)
	}
	for name, want := range map[string]string{"from": "new", "to": "old"} {
		if data, err := os.ReadFile(name); err != nil || string(data) != want {
			t.Fatalf("%s holds %q, %v, want %q", name, data, err, want)
		}
	}
}
