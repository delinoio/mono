// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package guestlisten

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/filelock"
)

func TestUnixLockPermissions(t *testing.T) {
	t.Parallel()
	const childEnv = "OWNSAND_TEST_UNIX_LOCK_PERMISSIONS"
	if !isLockPermissionsChild(childEnv) {
		// Isolate the process-wide umask changes from other tests. The
		// marker value is the child's private directory, so a test process
		// that inherits the marker from its caller still starts the child
		// instead of changing its own umask and working directory.
		binary, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		ctx, cancel := context.WithTimeout(t.Context(), lockPermissionsChildTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "-test.run=^TestUnixLockPermissions$", "-test.v")
		cmd.Env = append(os.Environ(), childEnv+"="+dir)
		cmd.Dir = dir
		cmd.WaitDelay = time.Second
		output, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("lock permissions subprocess exceeded %v: %v\n%s", lockPermissionsChildTimeout, err, output)
		}
		if err != nil {
			t.Fatalf("lock permissions subprocess: %v\n%s", err, output)
		}
		t.Logf("%s", output)
		return
	}

	t.Run("create and reopen", func(t *testing.T) {
		const socket = "reopen.sock"
		var first os.FileInfo
		for _, mask := range []int{0o200, 0o200, 0o077} {
			syscall.Umask(mask)
			listener, err := Listen("unix://" + socket)
			if err != nil {
				t.Fatalf("Listen with umask %03o: %v", mask, err)
			}
			if err := listener.Close(); err != nil {
				t.Fatal(err)
			}
			info := requireLockMode(t, socket, 0o600)
			if first == nil {
				first = info
			} else if !os.SameFile(first, info) {
				t.Fatal("listener replaced its sidecar")
			}
		}
	})

	t.Run("creator restores permissions", func(t *testing.T) {
		const socket = "race.sock"
		createRestrictedLock(t, socket)
		restoreLockSeams(t)
		first := requireLockMode(t, socket, 0o400)
		unixLockBudget = 2 * unixLockPollInterval
		now := time.Now()
		unixLockNow = func() time.Time { return now }
		repairs := 0
		unixLockSleep = func(d time.Duration) {
			repairs++
			if repairs > 2 {
				t.Fatal("lock wait retried past its budget")
			}
			now = now.Add(d)
			if err := os.Chmod(socket+unixLockSuffix, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		release, err := lockUnixAddress(socket)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if repairs != 1 {
			t.Fatalf("permission repairs = %d, want 1", repairs)
		}
		if info := requireLockMode(t, socket, 0o600); !os.SameFile(first, info) {
			t.Fatal("listener replaced the creator's sidecar")
		}
	})

	t.Run("persistent acquisition failure ends at the deadline", func(t *testing.T) {
		const socket = "persistent.sock"
		createRestrictedLock(t, socket)
		restoreLockSeams(t)
		unixLockBudget = 2 * unixLockPollInterval
		now := time.Now()
		unixLockNow = func() time.Time { return now }
		unixLockTry = func(*os.File) (bool, error) { return false, nil }
		pauses := 0
		unixLockSleep = func(d time.Duration) {
			pauses++
			if pauses > 4 {
				t.Fatal("lock wait retried past its deadline")
			}
			now = now.Add(d)
			if err := os.Chmod(socket+unixLockSuffix, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		release, err := lockUnixAddress(socket)
		if err == nil {
			release()
		}
		if !errors.Is(err, ErrLockTimeout) {
			t.Fatalf("lockUnixAddress = %v, want ErrLockTimeout", err)
		}
		if pauses < 2 {
			t.Fatalf("pauses = %d, want the wait to last until the deadline", pauses)
		}
	})

	t.Run("legacy recovery", func(t *testing.T) {
		const socket = "legacy.sock"
		createRestrictedLock(t, socket)
		restoreLockSeams(t)
		first := requireLockMode(t, socket, 0o400)
		unixLockBudget = unixLockPollInterval
		now := time.Now()
		unixLockNow = func() time.Time { return now }
		unixLockSleep = func(d time.Duration) { now = now.Add(d) }
		listener, err := Listen("unix://" + socket)
		if err != nil {
			t.Fatalf("Listen after the retry budget = %v, want in-place recovery", err)
		}
		defer listener.Close()
		if info := requireLockMode(t, socket, 0o600); !os.SameFile(first, info) {
			t.Fatal("recovery replaced the sidecar")
		}
	})

	t.Run("incomplete creation under a restrictive umask", func(t *testing.T) {
		const socket = "incomplete.sock"
		syscall.Umask(0o777)
		// The interrupted creator made the sidecar and died before chmod.
		if err := os.WriteFile(socket+unixLockSuffix, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if os.Geteuid() == 0 {
			t.Skip("root can open an unreadable sidecar")
		}
		first := requireLockMode(t, socket, 0o000)
		restoreLockSeams(t)
		now := time.Now()
		unixLockNow = func() time.Time { return now }
		unixLockSleep = func(d time.Duration) { now = now.Add(d) }
		listener, err := Listen("unix://" + socket)
		if err != nil {
			t.Fatalf("Listen = %v, want a restart that restores the sidecar", err)
		}
		defer listener.Close()
		if info := requireLockMode(t, socket, 0o600); !os.SameFile(first, info) {
			t.Fatal("restart replaced the sidecar")
		}
	})

	t.Run("recovery keeps a symlink sidecar failing", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can open a mode-0400 sidecar for writing")
		}
		const socket = "symlink.sock"
		syscall.Umask(0o077)
		if err := os.WriteFile("symlink-target", nil, 0o400); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("symlink-target", socket+unixLockSuffix); err != nil {
			t.Fatal(err)
		}
		restoreLockSeams(t)
		now := time.Now()
		unixLockNow = func() time.Time { return now }
		unixLockSleep = func(d time.Duration) { now = now.Add(d) }
		listener, err := Listen("unix://" + socket)
		if err == nil {
			listener.Close()
			t.Fatal("listener opened a symlink sidecar to an inaccessible file")
		}
		if !errors.Is(err, ErrLockFailed) || !errors.Is(err, syscall.EACCES) || strings.Contains(err.Error(), socket) {
			t.Fatalf("Listen = %v, want path-free lock permission error", err)
		}
		info, err := os.Stat("symlink-target")
		if err != nil || info.Mode().Perm() != 0o400 {
			t.Fatalf("symlink target changed: %v, %v", info, err)
		}
	})

	t.Run("permission and flock retries share the deadline", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can open a mode-0400 sidecar for writing")
		}
		const socket = "shared-budget.sock"
		makeStaleSocket(t, socket)
		before, err := os.Lstat(socket)
		if err != nil {
			t.Fatal(err)
		}
		holder, err := os.OpenFile(socket+unixLockSuffix, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer holder.Close()
		if locked, err := filelock.TryLock(holder); !locked || err != nil {
			t.Fatalf("take fixture lock: locked = %t, error = %v", locked, err)
		}
		if err := holder.Chmod(0o400); err != nil {
			t.Fatal(err)
		}

		restoreLockSeams(t)
		now := time.Now()
		unixLockNow = func() time.Time { return now }
		const remaining = time.Millisecond
		polls := 0
		unixLockSleep = func(d time.Duration) {
			polls++
			switch polls {
			case 1:
				if d != unixLockPollInterval {
					t.Fatalf("permission pause = %v, want %v", d, unixLockPollInterval)
				}
				now = now.Add(unixLockWaitBudget - remaining)
				if err := holder.Chmod(0o600); err != nil {
					t.Fatal(err)
				}
			case 2:
				if d != remaining {
					t.Fatalf("flock pause = %v, want remaining %v", d, remaining)
				}
				now = now.Add(d)
				unlockFile(holder)
			default:
				t.Fatal("wait retried at the deadline")
			}
		}
		l, err := Listen("unix://" + socket)
		if l != nil {
			defer l.Close()
		}
		if polls != 2 || l != nil || !errors.Is(err, ErrLockTimeout) {
			t.Fatalf("Listen after %d pauses = (%v, %v), want timeout after two pauses", polls, l, err)
		}
		if after, err := os.Lstat(socket); err != nil || !os.SameFile(before, after) {
			t.Fatalf("socket file changed: %v", err)
		}
	})

	t.Run("preserve accessible mode", func(t *testing.T) {
		const socket = "existing.sock"
		syscall.Umask(0o022)
		if err := os.WriteFile(socket+unixLockSuffix, nil, 0o640); err != nil {
			t.Fatal(err)
		}
		first := requireLockMode(t, socket, 0o640)
		release, err := lockUnixAddress(socket)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if info := requireLockMode(t, socket, 0o640); !os.SameFile(first, info) {
			t.Fatal("listener replaced the accessible sidecar")
		}
	})
}

// lockPermissionsChildTimeout bounds the parent's wait on the subprocess so a
// regression in the lock wait fails the test instead of hanging until the
// package timeout.
const lockPermissionsChildTimeout = 30 * time.Second

// isLockPermissionsChild reports whether this process is the isolated child.
// Only the parent fixture sets the marker to the child's private working
// directory, so a marker inherited from the caller does not qualify.
func isLockPermissionsChild(childEnv string) bool {
	dir := os.Getenv(childEnv)
	if dir == "" {
		return false
	}
	wd, err := os.Getwd()
	if err != nil {
		return false
	}
	want, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	got, err := filepath.EvalSymlinks(wd)
	return err == nil && got == want
}

func createRestrictedLock(t *testing.T, socket string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can open a mode-0400 sidecar for writing")
	}
	syscall.Umask(0o077)
	if err := os.WriteFile(socket+unixLockSuffix, nil, 0o400); err != nil {
		t.Fatal(err)
	}
}

func requireLockMode(t *testing.T, socket string, mode os.FileMode) os.FileInfo {
	t.Helper()
	info, err := os.Stat(socket + unixLockSuffix)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode() != mode {
		t.Fatalf("sidecar mode = %04o, want %04o", info.Mode(), mode)
	}
	return info
}
