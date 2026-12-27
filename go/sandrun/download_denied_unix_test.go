// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sandrun

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"connectrpc.com/connect"
)

// needSearchPermissionChecks skips a test that denies a lookup, on hosts where
// the directory search permission does not apply to the test process.
func needSearchPermissionChecks(t *testing.T) {
	t.Helper()
	needPOSIX(t)
	if os.Geteuid() == 0 {
		t.Skip("root bypasses the directory search permission")
	}
}

// denySearch removes the search permission of dir until the test ends. The
// returned function restores it earlier.
func denySearch(t *testing.T, dir string) (restore func()) {
	t.Helper()
	restore = func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	}
	// Registered after t.TempDir, so it runs before the directory removal.
	t.Cleanup(restore)
	if err := os.Chmod(dir, 0o600); err != nil {
		t.Fatal(err)
	}
	return restore
}

// TestDownloadDoesNotReportDeniedLookupAsMissing requires a download of a path
// that the guest user cannot look up to report the guest failure and not a
// missing path, while a missing path below a searchable directory keeps
// reporting not_found.
func TestDownloadDoesNotReportDeniedLookupAsMissing(t *testing.T) {
	t.Parallel()
	needSearchPermissionChecks(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	ws := ds.GetWorkspacePath()
	locked := filepath.Join(ws, "locked")
	for _, dir := range []string{filepath.Join(locked, "dir"), filepath.Join(ws, "open")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(locked, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(locked, "pipe"), 0o600); err != nil {
		t.Skipf("the file system cannot create a FIFO: %v", err)
	}
	if err := os.Symlink(filepath.Join("locked", "f"), filepath.Join(ws, "into-locked")); err != nil {
		t.Fatal(err)
	}
	denySearch(t, locked)

	download := func(t *testing.T, guestPath string) (string, error) {
		t.Helper()
		dest := filepath.Join(t.TempDir(), "result")
		res, err := c.Download(t.Context(), DownloadParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: guestPath, LocalPath: dest})
		if res != nil || err == nil {
			t.Fatalf("Download = %+v, %v, want an error", res, err)
		}
		if _, statErr := os.Lstat(dest); !os.IsNotExist(statErr) {
			t.Errorf("destination stat = %v, want it absent", statErr)
		}
		return dest, err
	}

	for _, tc := range []struct{ name, guestPath string }{
		{"regular file", "locked/f"},
		{"directory", "locked/dir"},
		{"fifo", "locked/pipe"},
		{"name without an entry", "locked/missing"},
		{"symbolic link into the directory", "into-locked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := download(t, tc.guestPath)
			if code := connect.CodeOf(err); code != connect.CodeInternal {
				t.Errorf("Download code = %v, want %v", code, connect.CodeInternal)
			}
			if msg := err.Error(); strings.Contains(msg, "does not exist") || !strings.Contains(msg, "Permission denied") {
				t.Errorf("Download error = %q, want the denied lookup", msg)
			}
		})
	}

	// The name of the missing path holds the ls reason, which must not count.
	for _, guestPath := range []string{"open/missing", "open/x: Permission denied/y"} {
		t.Run(guestPath, func(t *testing.T) {
			_, err := download(t, guestPath)
			if connect.CodeOf(err) != connect.CodeNotFound || !strings.Contains(err.Error(), "does not exist") {
				t.Errorf("Download error = %v, want not_found", err)
			}
		})
	}
}
