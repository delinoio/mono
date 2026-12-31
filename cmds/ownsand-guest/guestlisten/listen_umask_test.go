// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package guestlisten

import (
	"context"
	"net"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// TestListenUnixOwnerCanConnectUnderUmask checks that the owner can connect to
// a unix listener that binds under a umask which removes owner access from the
// socket file, and that no other permission bit is added.
func TestListenUnixOwnerCanConnectUnderUmask(t *testing.T) {
	t.Parallel()
	const childEnv = "OWNSAND_TEST_UNIX_SOCKET_UMASK"
	if !isLockPermissionsChild(childEnv) {
		// Isolate the process-wide umask changes from other tests (see
		// TestUnixLockPermissions). The relative socket paths also keep the
		// address below the length limit of unix socket paths.
		binary, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		ctx, cancel := context.WithTimeout(t.Context(), lockPermissionsChildTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "-test.run=^TestListenUnixOwnerCanConnectUnderUmask$", "-test.v")
		cmd.Env = append(os.Environ(), childEnv+"="+dir)
		cmd.Dir = dir
		cmd.WaitDelay = time.Second
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("socket umask subprocess: %v\n%s", err, output)
		}
		t.Logf("%s", output)
		return
	}

	// On macOS a leading "@" names a socket file, not an abstract address.
	names := []string{"plain.sock"}
	if runtime.GOOS == "darwin" {
		names = append(names, "@literal.sock")
	}
	for _, name := range names {
		for _, mask := range []int{0o022, 0o077, 0o200, 0o277, 0o477, 0o777} {
			syscall.Umask(mask)
			listener, err := Listen("unix://" + name)
			if err != nil {
				t.Fatalf("Listen on %s with umask %03o: %v", name, mask, err)
			}
			info, err := os.Lstat(name)
			if err != nil {
				t.Fatal(err)
			}
			// The bind creates the socket with 0777 (Linux, macOS) minus
			// the umask; the listener adds only the owner bits 0600.
			if want := os.FileMode(0o777&^mask | 0o600); info.Mode().Perm() != want {
				t.Errorf("%s with umask %03o has mode %o, want %o", name, mask, info.Mode().Perm(), want)
			}
			conn, err := net.DialTimeout("unix", name, unixProbeTimeout)
			if err != nil {
				t.Fatalf("connect to %s with umask %03o: %v", name, mask, err)
			}
			_ = conn.Close()
			if err := listener.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(name); !os.IsNotExist(err) {
				t.Fatalf("socket file %s remains after Close: %v", name, err)
			}
		}
	}
}
