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

// TestDownloadDistinguishesUnsupportedTypeFromMissingPath requires a download
// of an existing path that is neither a directory nor a regular file (a FIFO)
// to report the unsupported type, and a download of a missing path or a
// dangling symbolic link to keep reporting not_found. Neither download starts
// a read, and each removes the guest archive once.
func TestDownloadDistinguishesUnsupportedTypeFromMissingPath(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, posixGuestOS())
	ws := ds.GetWorkspacePath()
	if err := syscall.Mkfifo(filepath.Join(ws, "pipe"), 0o600); err != nil {
		t.Skipf("the file system cannot create a FIFO: %v", err)
	}
	if err := os.Symlink("missing-target", filepath.Join(ws, "dangling")); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		guestPath string
		code      connect.Code
		message   string
		exit      int64
	}{
		{name: "fifo", guestPath: "pipe", code: connect.CodeFailedPrecondition, message: "unsupported file type", exit: exitUnsupportedType},
		{name: "missing path", guestPath: "missing", code: connect.CodeNotFound, message: "does not exist", exit: exitNotFound},
		{name: "dangling symbolic link", guestPath: "dangling", code: connect.CodeNotFound, message: "does not exist", exit: exitNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe, err := c.runGuest(t.Context(), ds, opProbe, map[string]string{
				guestEnvPath: filepath.Join(ws, tc.guestPath), guestEnvDLArchive: filepath.Join(t.TempDir(), "probe.tar"),
			}, guestScanPaths{})
			if err != nil {
				t.Fatal(err)
			}
			if int64(probe.exitCode) != tc.exit || len(probe.stdout) != 0 {
				t.Fatalf("probe exit = %d, stdout = %q, want exit %d and no output", probe.exitCode, probe.stdout, tc.exit)
			}

			readsBefore, execsBefore := len(srv.ReadRequests()), len(srv.ExecRequests())
			dest := filepath.Join(t.TempDir(), "result")
			res, err := c.Download(t.Context(), DownloadParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: tc.guestPath, LocalPath: dest})
			if res != nil || connect.CodeOf(err) != tc.code || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("Download = %+v, %v, want code %v with %q", res, err, tc.code, tc.message)
			}
			if tc.code == connect.CodeFailedPrecondition && strings.Contains(err.Error(), "does not exist") {
				t.Errorf("Download error = %v, must not say that the path does not exist", err)
			}
			if got := len(srv.ReadRequests()) - readsBefore; got != 0 {
				t.Errorf("ReadDevSessionFile calls = %d, want 0", got)
			}
			// One probe and one removal of the guest archive.
			if got := len(srv.ExecRequests()) - execsBefore; got != 2 {
				t.Errorf("exec requests = %d, want 2", got)
			}
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Errorf("destination stat = %v, want it absent", err)
			}
			if matches := artifactsBeside(t, ws, ".sandrun-download-"); len(matches) != 0 {
				t.Errorf("remaining guest archives = %v", matches)
			}
		})
	}
}
