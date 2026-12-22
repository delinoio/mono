// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestCheckWorkspaceSiblingNames(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", workspaceFinalSegmentLimit)
	for _, tc := range []struct {
		name string
		os   sandrunv1.GuestOs
		path string
		ok   bool
	}{
		{"linux short", sandrunv1.GuestOs_GUEST_OS_LINUX, "/home/dev/work", true},
		{"linux boundary", sandrunv1.GuestOs_GUEST_OS_LINUX, "/home/" + long, true},
		{"linux over", sandrunv1.GuestOs_GUEST_OS_LINUX, "/home/" + long + "a", false},
		{"linux long parent", sandrunv1.GuestOs_GUEST_OS_LINUX, "/" + long + long + "/work", true},
		{"linux trailing separator", sandrunv1.GuestOs_GUEST_OS_LINUX, "/home/" + long + "a/", false},
		{"macos over", sandrunv1.GuestOs_GUEST_OS_MACOS, "/Users/" + long + "a", false},
		{"windows boundary", sandrunv1.GuestOs_GUEST_OS_WINDOWS, `C:\src\` + long, true},
		{"windows over", sandrunv1.GuestOs_GUEST_OS_WINDOWS, `C:\src\` + long + "a", false},
		{"windows root child over", sandrunv1.GuestOs_GUEST_OS_WINDOWS, `C:\` + long + "a", false},
		{"windows trailing separator", sandrunv1.GuestOs_GUEST_OS_WINDOWS, `C:\src\` + long + `a\`, false},
		{"multibyte counts bytes", sandrunv1.GuestOs_GUEST_OS_LINUX, "/" + strings.Repeat("é", workspaceFinalSegmentLimit/2+1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := checkWorkspaceSiblingNames(&sandrunv1.DevSession{GuestOs: tc.os, WorkspacePath: tc.path})
			if tc.ok {
				if err != nil {
					t.Fatalf("rejected: %v", err)
				}
				return
			}
			if connect.CodeOf(err) != connect.CodeFailedPrecondition {
				t.Fatalf("error = %v", err)
			}
			if !strings.Contains(err.Error(), "limit of 191 bytes") {
				t.Fatalf("the error does not name the limit: %v", err)
			}
		})
	}
}

// shortWorkspaceName is the control fixture name that every filesystem
// creates.
const shortWorkspaceName = "work"

// unsupportedNameLength reports whether a fixture directory of size bytes
// failed only because the filesystem rejects a name that long. The short
// control never qualifies: its failure comes from the environment.
func unsupportedNameLength(size int, err error) bool {
	return size > len(shortWorkspaceName) && errors.Is(err, syscall.ENAMETOOLONG)
}

func TestUnsupportedNameLength(t *testing.T) {
	t.Parallel()
	mkdirErr := func(err error) error { return &fs.PathError{Op: "mkdir", Path: "ws", Err: err} }
	for _, tc := range []struct {
		name string
		size int
		err  error
		want bool
	}{
		{"boundary name too long", workspaceFinalSegmentLimit, mkdirErr(syscall.ENAMETOOLONG), true},
		{"short name too long", len(shortWorkspaceName), mkdirErr(syscall.ENAMETOOLONG), false},
		{"permission denied", workspaceFinalSegmentLimit, mkdirErr(syscall.EACCES), false},
		{"no space", workspaceFinalSegmentLimit, mkdirErr(syscall.ENOSPC), false},
		{"missing parent", workspaceFinalSegmentLimit, mkdirErr(syscall.ENOENT), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := unsupportedNameLength(tc.size, tc.err); got != tc.want {
				t.Fatalf("unsupportedNameLength(%d, %v) = %t, want %t", tc.size, tc.err, got, tc.want)
			}
		})
	}
}

// TestSyncAndDownloadWorkspaceNameLimit runs the fake guest on the real local
// filesystem, which enforces its own file name limit of 255 bytes. A final
// segment at the limit leaves room for every sibling name; a longer one
// fails before any guest command, with an error that names the limit.
func TestSyncAndDownloadWorkspaceNameLimit(t *testing.T) {
	needPOSIX(t)
	for _, tc := range []struct {
		name string
		size int
		ok   bool
	}{
		{"short name", len(shortWorkspaceName), true},
		{"boundary name", workspaceFinalSegmentLimit, true},
		{"previously accepted name", 250, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			parent := t.TempDir()
			ws := filepath.Join(parent, strings.Repeat("w", tc.size))
			if err := os.Mkdir(ws, 0o755); err != nil {
				if unsupportedNameLength(tc.size, err) {
					t.Skipf("the filesystem does not create a %d-byte name: %v", tc.size, err)
				}
				t.Fatalf("create the %d-byte workspace fixture: %v", tc.size, err)
			}
			prof := srv.AddDevSessionProfile(org, "p-name-limit", posixGuestOS(), ws)
			res, err := c.DevSessions().CreateDevSession(t.Context(), connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: org, RunnerProfileId: prof.GetRunnerProfileId()}))
			if err != nil {
				t.Fatal(err)
			}
			ds := res.Msg.GetDevSession()
			if err := os.WriteFile(filepath.Join(ws, "out.txt"), []byte("out"), 0o644); err != nil {
				t.Fatal(err)
			}
			dir := newRepo(t, map[string]string{"a.txt": "a"}, nil, "")

			sync, syncErr := c.Sync(t.Context(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
			localPath := filepath.Join(t.TempDir(), "out.txt")
			_, downloadErr := c.Download(t.Context(), DownloadParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: "out.txt", LocalPath: localPath,
			})
			if tc.ok {
				if syncErr != nil || sync.Uploaded != 1 {
					t.Fatalf("sync = %+v, %v", sync, syncErr)
				}
				if downloadErr != nil {
					t.Fatalf("download = %v", downloadErr)
				}
				if got, err := os.ReadFile(localPath); err != nil || string(got) != "out" {
					t.Fatalf("the downloaded file = %q, %v; want %q", got, err, "out")
				}
				if _, err := os.Stat(ws + manifestSuffix); err != nil {
					t.Fatalf("the manifest was not written: %v", err)
				}
				entries, err := os.ReadDir(parent)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range entries {
					if len(e.Name()) > guestFileNameLimit {
						t.Fatalf("sibling %q has %d bytes", e.Name(), len(e.Name()))
					}
				}
				return
			}
			for name, err := range map[string]error{"sync": syncErr, "download": downloadErr} {
				if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "limit of 191 bytes") {
					t.Fatalf("%s = %v", name, err)
				}
			}
			if n := srv.Calls(execProc); n != 0 {
				t.Fatalf("%d guest commands ran for an unusable workspace path", n)
			}
		})
	}
}
