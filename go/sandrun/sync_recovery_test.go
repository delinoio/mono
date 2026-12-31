// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestSyncRestoresRevertedFileAfterManifestWriteFailure(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	const tracked = "tracked.txt"
	dir := newRepo(t, map[string]string{tracked: "alpha"}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	before := guestManifest(t, ds)
	if err := os.WriteFile(filepath.Join(ws, "build.log"), []byte("guest output"), 0o644); err != nil {
		t.Fatal(err)
	}
	setLocal := func(contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, tracked), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		env := req.GetEnv()
		if env[guestEnvWorkspace] == ws && env[guestEnvLock] == "" {
			srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("manifest write denied")))
		}
	}
	setLocal("bravo")
	if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("sync with failed manifest write = %+v, %v", res, err)
	}
	if got := readGuest(t, ds, tracked); got != "bravo" {
		t.Fatalf("guest file after failed manifest write = %q", got)
	}
	if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
		t.Fatalf("manifest after failed write = %+v, want %+v", got, before)
	}
	if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lock after failed manifest write: %v", err)
	}
	checkPendingUpdates(t, ws, tracked)

	setLocal("alpha")
	srv.BeforeExec = nil
	fresh, err := New(Options{BaseURL: srv.URL, APIKey: srv.AccessToken})
	if err != nil {
		t.Fatal(err)
	}
	res, err := fresh.Sync(t.Context(), params)
	if got := readGuest(t, ds, tracked); err != nil || res == nil || res.Uploaded != 1 || got != "alpha" {
		t.Fatalf("sync after reverting local bytes = %+v, %v, guest file = %q", res, err, got)
	}
	if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
		t.Fatalf("manifest after retry = %+v, want %+v", got, before)
	}
	if got := readGuest(t, ds, "build.log"); got != "guest output" {
		t.Fatalf("guest-only file after retry = %q", got)
	}
	checkPendingUpdates(t, ws)
	writes := srv.Calls(writeProc)
	res, err = fresh.Sync(t.Context(), params)
	if err != nil || res == nil || res.Uploaded != 0 || res.Skipped != 1 || res.BytesSent != 0 || srv.Calls(writeProc) != writes {
		t.Fatalf("unchanged sync after repair = %+v, %v", res, err)
	}
}

func TestSyncReplaysRevertedSymlinkUpdate(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	t.Run("linux/retarget link", func(t *testing.T) {
		testSyncReplaysRevertedSymlinkUpdate(t, sandrunv1.GuestOs_GUEST_OS_LINUX, false)
	})
	t.Run("linux/replace regular file", func(t *testing.T) {
		testSyncReplaysRevertedSymlinkUpdate(t, sandrunv1.GuestOs_GUEST_OS_LINUX, true)
	})
	t.Run("macos/retarget link", func(t *testing.T) {
		testSyncReplaysRevertedSymlinkUpdate(t, sandrunv1.GuestOs_GUEST_OS_MACOS, false)
	})
}

func testSyncReplaysRevertedSymlinkUpdate(t *testing.T, guestOS sandrunv1.GuestOs, regular bool) {
	t.Helper()
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, guestOS)
	ws := ds.GetWorkspacePath()
	const link = "link"
	targets := map[string]string{"a.txt": "target A", "b.txt": "target B"}
	a, b := "a.txt", "b.txt"
	windows := guestOS == sandrunv1.GuestOs_GUEST_OS_WINDOWS
	var dir string
	if windows {
		a, b = filepath.Join(ws, a), filepath.Join(ws, b)
		dir = newGitSymlinkPlaceholder(t, a)
	} else {
		dir = newRepo(t, map[string]string{link: "original file"}, nil, "")
	}
	for name, content := range targets {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	local := filepath.Join(dir, link)
	setLocalLink := func(target string) {
		t.Helper()
		if windows {
			if err := os.WriteFile(local, []byte(target), 0o644); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := os.Remove(local); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, local); err != nil {
			t.Fatal(err)
		}
	}
	if !regular && !windows {
		setLocalLink(a)
	}

	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	initial, err := c.Sync(t.Context(), params)
	if err != nil || initial == nil || initial.Uploaded != len(targets)+1 || len(initial.Warnings) != 0 {
		t.Fatalf("initial sync = %+v, %v", initial, err)
	}
	before := guestManifest(t, ds)
	sentinel := filepath.Join(ws, "guest-output")
	if err := os.WriteFile(sentinel, []byte("build output"), 0o644); err != nil {
		t.Fatal(err)
	}
	checkOriginal := func() {
		t.Helper()
		if regular {
			fi, err := os.Lstat(filepath.Join(ws, link))
			if err != nil || !fi.Mode().IsRegular() || readGuest(t, ds, link) != "original file" {
				t.Fatalf("guest path should be the original regular file: %v, %v", fi, err)
			}
		} else if got, err := os.Readlink(filepath.Join(ws, link)); err != nil || got != a {
			t.Fatalf("guest link = %q, %v, want %q", got, err, a)
		}
		if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
			t.Fatalf("manifest = %+v, want %+v", got, before)
		}
	}

	setLocalLink(b)
	pendingDenied := errors.New("pending write denied")
	// The archive or Windows link list fits in one chunk. Deny the next write.
	srv.Fail(writeProc, nil, connect.NewError(connect.CodePermissionDenied, pendingDenied))
	execs := srv.Calls(execProc)
	if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), pendingDenied.Error()) {
		t.Fatalf("sync with failed pending write = %+v, %v", res, err)
	}
	if got := srv.Calls(execProc) - execs; got != 2 {
		t.Fatalf("exec count = %d, want lock and cleanup only", got)
	}
	checkOriginal()
	checkPendingUpdates(t, ws)

	manifestDenied := errors.New("manifest write denied")
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		env := req.GetEnv()
		if env[guestEnvWorkspace] == ws && env[guestEnvLock] == "" {
			srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, manifestDenied))
		}
	}
	if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), manifestDenied.Error()) {
		t.Fatalf("sync with failed manifest write = %+v, %v", res, err)
	}
	srv.BeforeExec = nil
	if got, err := os.Readlink(filepath.Join(ws, link)); err != nil || got != b {
		t.Fatalf("guest link after failed publication = %q, %v, want %q", got, err, b)
	}
	if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
		t.Fatalf("manifest after failed publication = %+v, want %+v", got, before)
	}
	if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lock after failed publication: %v", err)
	}
	checkPendingUpdates(t, ws, link)

	if regular {
		if err := os.Remove(local); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(local, []byte("original file"), 0o644); err != nil {
			t.Fatal(err)
		}
	} else {
		setLocalLink(a)
	}
	fresh, err := New(Options{BaseURL: srv.URL, APIKey: srv.AccessToken})
	if err != nil {
		t.Fatal(err)
	}
	res, err := fresh.Sync(t.Context(), params)
	if err != nil || res == nil || res.Uploaded != 1 || len(res.Warnings) != 0 {
		t.Fatalf("sync after reverting local path = %+v, %v", res, err)
	}
	checkOriginal()
	checkPendingUpdates(t, ws)
	for name, content := range targets {
		if got := readGuest(t, ds, name); got != content {
			t.Errorf("guest target %q = %q, want %q", name, got, content)
		}
	}
	if got := readGuest(t, ds, "guest-output"); got != "build output" {
		t.Errorf("guest-only output = %q", got)
	}
	writes := srv.Calls(writeProc)
	res, err = fresh.Sync(t.Context(), params)
	if err != nil || res == nil || res.Uploaded != 0 || res.Skipped != len(targets)+1 || res.BytesSent != 0 || srv.Calls(writeProc) != writes {
		t.Fatalf("unchanged sync after repair = %+v, %v", res, err)
	}
}

func TestSyncRetriesDeletionAfterManifestWriteFailure(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, tc := range []struct {
		name    string
		mode    fs.FileMode
		restore bool
		link    bool
	}{
		{name: "restore regular file", mode: 0o644, restore: true},
		{name: "restore executable file", mode: 0o755, restore: true},
		{name: "file still absent", mode: 0o644},
		{name: "restore symbolic link", restore: true, link: true},
		{name: "symbolic link still absent", link: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			ws := ds.GetWorkspacePath()
			const tracked = "tracked.txt"
			const target = "target.txt"
			dir := newRepo(t, map[string]string{tracked: "alpha", target: "link target"}, nil, "")
			localPath := filepath.Join(dir, tracked)
			guestPath := filepath.Join(ws, tracked)
			if tc.link {
				if err := os.Remove(localPath); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, localPath); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Chmod(localPath, tc.mode); err != nil {
				t.Fatal(err)
			}
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			manifestPath := ws + manifestSuffix
			before, err := os.ReadFile(manifestPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(ws, "build.log"), []byte("guest output"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(localPath); err != nil {
				t.Fatal(err)
			}
			const message = "manifest write denied"
			srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
				env := req.GetEnv()
				if env[guestEnvWorkspace] == ws && env[guestEnvDeletes] != "" && env[guestEnvLock] == "" {
					srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New(message)))
				}
			}
			if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), message) {
				t.Fatalf("sync with failed manifest write = %+v, %v", res, err)
			}
			if _, err := os.Lstat(guestPath); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("guest file after failed manifest write: %v", err)
			}
			if got, err := os.ReadFile(manifestPath); err != nil || !bytes.Equal(got, before) {
				t.Fatalf("manifest after failed write = %q, %v, want %q", got, err, before)
			}
			if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("lock after failed manifest write: %v", err)
			}
			checkPendingUpdates(t, ws, tracked)

			if tc.restore && tc.link {
				if err := os.Symlink(target, localPath); err != nil {
					t.Fatal(err)
				}
			} else if tc.restore {
				if err := os.WriteFile(localPath, []byte("alpha"), tc.mode); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(localPath, tc.mode); err != nil {
					t.Fatal(err)
				}
			}
			srv.BeforeExec = nil
			fresh, err := New(Options{BaseURL: srv.URL, APIKey: srv.AccessToken})
			if err != nil {
				t.Fatal(err)
			}
			res, err := fresh.Sync(t.Context(), params)
			if err != nil {
				t.Fatal(err)
			}
			if tc.restore && tc.link {
				if got, err := os.Readlink(guestPath); err != nil || got != target || res.Uploaded != 1 || res.Deleted != 0 {
					t.Fatalf("sync after restoring local link = %+v, guest link %q, %v, want %q", res, got, err, target)
				}
				if got := readGuest(t, ds, tracked); got != "link target" {
					t.Fatalf("guest link target contents = %q", got)
				}
			} else if tc.restore {
				if res.Uploaded != 1 || res.Deleted != 0 || readGuest(t, ds, tracked) != "alpha" {
					t.Fatalf("sync after restoring local file = %+v", res)
				}
				if info, err := os.Stat(guestPath); err != nil || info.Mode().Perm() != tc.mode {
					t.Fatalf("guest file info after retry = %v, %v, want mode %04o", info, err, tc.mode)
				}
			} else {
				if res.Uploaded != 0 || res.Deleted != 1 {
					t.Fatalf("sync with local file still absent = %+v", res)
				}
				if _, err := os.Lstat(guestPath); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("guest file after confirming deletion: %v", err)
				}
			}
			if tc.link {
				if got := readGuest(t, ds, target); got != "link target" {
					t.Fatalf("guest link target after retry = %q", got)
				}
			}
			if _, present := guestManifest(t, ds).Files[tracked]; present != tc.restore {
				t.Fatalf("manifest entry present = %t, want %t", present, tc.restore)
			}
			if got := readGuest(t, ds, "build.log"); got != "guest output" {
				t.Fatalf("guest-only file after retry = %q", got)
			}
			checkPendingUpdates(t, ws)
			writes := srv.Calls(writeProc)
			res, err = fresh.Sync(t.Context(), params)
			if err != nil || res.Uploaded != 0 || res.Deleted != 0 || res.BytesSent != 0 || srv.Calls(writeProc) != writes {
				t.Fatalf("unchanged sync after retry = %+v, %v", res, err)
			}
		})
	}
}

func TestSyncRetainsPendingUpdatesAcrossManifestWriteFailures(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, map[string]string{"a.txt": "alpha", "b.txt": "alpha", "delete.txt": "old"}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	before := guestManifest(t, ds)
	setLocal := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		env := req.GetEnv()
		if env[guestEnvWorkspace] == ws && env[guestEnvLock] == "" {
			srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("manifest write denied")))
		}
	}
	setLocal("a.txt", "bravo")
	if _, err := c.Sync(t.Context(), params); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("first manifest write error = %v", err)
	}
	checkPendingUpdates(t, ws, "a.txt")

	setLocal("a.txt", "alpha")
	setLocal("b.txt", "bravo")
	git(t, dir, "rm", "-q", "delete.txt")
	if _, err := c.Sync(t.Context(), params); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("second manifest write error = %v", err)
	}
	checkPendingUpdates(t, ws, "a.txt", "b.txt", "delete.txt")
	if readGuest(t, ds, "a.txt") != "alpha" || readGuest(t, ds, "b.txt") != "bravo" {
		t.Fatal("second apply did not send the reverted file and the new change")
	}
	if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
		t.Fatalf("manifest after second failure = %+v, want %+v", got, before)
	}

	srv.BeforeExec = nil
	setLocal("b.txt", "alpha")
	res, err := c.Sync(t.Context(), params)
	if err != nil || res.Uploaded != 2 || res.Deleted != 1 || readGuest(t, ds, "b.txt") != "alpha" {
		t.Fatalf("sync after two publication failures = %+v, %v", res, err)
	}
	delete(before.Files, "delete.txt")
	if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
		t.Fatalf("manifest after recovery = %+v, want %+v", got, before)
	}
	checkPendingUpdates(t, ws)
}

func TestSyncStopsBeforeApplyOnPendingUpdateError(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, tc := range []struct {
		name string
		code connect.Code
		data []byte
	}{
		{name: "read denied", code: connect.CodePermissionDenied},
		{name: "write denied", code: connect.CodePermissionDenied},
		{name: "deletion write denied", code: connect.CodePermissionDenied},
		{name: "malformed list", code: connect.CodeFailedPrecondition, data: []byte("a.txt")},
		{name: "oversized list", code: connect.CodeFailedPrecondition, data: pathList([]string{strings.Repeat("x", 512)}, false)},
		{name: "oversized union", code: connect.CodeFailedPrecondition, data: pathList([]string{strings.Repeat("x", 511)}, false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			ws := ds.GetWorkspacePath()
			dir := newRepo(t, map[string]string{"a.txt": "alpha"}, nil, "")
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			before := guestManifest(t, ds)
			deleting := tc.name == "deletion write denied"
			localPath := filepath.Join(dir, "a.txt")
			if deleting {
				if err := os.Remove(localPath); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(localPath, []byte("bravo"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if tc.data != nil {
				if err := os.WriteFile(ws+pendingUpdatesSuffix, tc.data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			denied := connect.NewError(connect.CodePermissionDenied, errors.New("pending updates denied"))
			if deleting {
				// Let the deletion list write succeed, then reject the pending list write.
				srv.Fail(writeProc, nil, denied)
			}
			uploading := false
			params.Progress = func(p TransferProgress) {
				if p.Phase != TransferUploading {
					return
				}
				uploading = true
				if tc.name == "write denied" {
					// The archive fits in one chunk. The pending update list is the next write.
					srv.Fail(writeProc, denied)
				}
			}
			srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
				env := req.GetEnv()
				if env[guestEnvWorkspace] == ws && env[guestEnvLock] == "" {
					t.Error("sync ran apply with unconfirmed pending updates")
				}
				if tc.name == "read denied" && env[guestEnvForce] != "" {
					// The pending update read follows the manifest read under the lock.
					srv.Fail(sandrunv1connect.DevSessionServiceReadDevSessionFileProcedure, nil, denied)
				}
			}
			res, err := c.sync(t.Context(), params, 512)
			if res != nil || connect.CodeOf(err) != tc.code || !strings.Contains(err.Error(), "pending update") {
				t.Fatalf("sync with pending update error = %+v, %v", res, err)
			}
			if tc.name == "oversized union" {
				// The exact-size list (511 bytes plus the terminator) fits the 512-byte
				// limit, so the read accepts it and sync reaches the archive upload.
				// Only the union with the changed path is rejected, at write time.
				if !uploading {
					t.Error("sync rejected the exact-size pending list before the upload")
				}
				if !strings.Contains(err.Error(), "sync pending updates exceed the size limit of 512 bytes") {
					t.Errorf("oversized union returned: %v", err)
				}
			}
			if tc.name == "oversized list" && !strings.Contains(err.Error(), "sync pending updates exceed the size limit of 512 bytes") {
				t.Errorf("oversized guest pending list returned: %v", err)
			}
			if got := readGuest(t, ds, "a.txt"); got != "alpha" {
				t.Fatalf("guest file changed after pending update error: %q", got)
			}
			if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
				t.Fatalf("manifest changed after pending update error: %+v", got)
			}
			if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("lock after pending update error: %v", err)
			}
			if tc.data != nil {
				got, err := os.ReadFile(ws + pendingUpdatesSuffix)
				if err != nil || !bytes.Equal(got, tc.data) {
					t.Fatalf("invalid pending file changed: %q, %v", got, err)
				}
				if err := os.Remove(ws + pendingUpdatesSuffix); err != nil {
					t.Fatal(err)
				}
			}
			srv.BeforeExec = nil
			params.Progress = nil
			res, err = c.Sync(t.Context(), params)
			if err != nil {
				t.Fatal(err)
			}
			if deleting {
				if res.Uploaded != 0 || res.Deleted != 1 {
					t.Fatalf("deletion after pending update error = %+v", res)
				}
				if _, err := os.Lstat(filepath.Join(ws, "a.txt")); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("guest file after deletion: %v", err)
				}
			} else if res.Uploaded != 1 || readGuest(t, ds, "a.txt") != "bravo" {
				t.Fatalf("sync after pending update error = %+v, %v", res, err)
			}
			checkPendingUpdates(t, ws)
			writes := srv.Calls(writeProc)
			res, err = c.Sync(t.Context(), params)
			if err != nil || res.Uploaded != 0 || srv.Calls(writeProc) != writes {
				t.Fatalf("unchanged sync after repair = %+v, %v", res, err)
			}
		})
	}
}

// pendingWriteRecorder counts the attempts to write the pending update list,
// which a later removal of the list would hide from a check of the final state.
type pendingWriteRecorder struct {
	sandrunv1connect.DevSessionServiceClient
	attempts int
}

func (r *pendingWriteRecorder) WriteDevSessionFile(ctx context.Context, req *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
	if strings.HasSuffix(req.Msg.GetPath(), pendingUpdatesSuffix) {
		r.attempts++
	}
	return r.DevSessionServiceClient.WriteDevSessionFile(ctx, req)
}

func TestSyncAcceptsExactSizePendingListWithoutGrowth(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, map[string]string{"a.txt": "alpha"}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("bravo"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The list holds exactly 512 bytes and already names the changed path, so
	// the union does not grow and sync must not rewrite or reject it.
	// Split the second path into segments below the 255-byte file name limit.
	other := strings.Join([]string{strings.Repeat("x", 100), strings.Repeat("y", 100), strings.Repeat("z", 100), strings.Repeat("w", 100), strings.Repeat("v", 101)}, "/")
	list := pathList([]string{"a.txt", other}, false)
	if len(list) != 512 {
		t.Fatalf("pending list size = %d, want 512", len(list))
	}
	if err := os.WriteFile(ws+pendingUpdatesSuffix, list, 0o644); err != nil {
		t.Fatal(err)
	}
	recorder := &pendingWriteRecorder{DevSessionServiceClient: c.devSessions}
	c.devSessions = recorder
	res, err := c.sync(t.Context(), params, 512)
	if err != nil || res.Uploaded != 1 || readGuest(t, ds, "a.txt") != "bravo" {
		t.Fatalf("sync with exact-size pending list = %+v, %v", res, err)
	}
	if recorder.attempts != 0 {
		t.Fatalf("pending list write attempts = %d, want 0", recorder.attempts)
	}
	checkPendingUpdates(t, ws)
}

func TestSyncWarnsWhenPendingUpdatesCannotBeRemoved(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, map[string]string{"a.txt": "alpha"}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("bravo"), 0o644); err != nil {
		t.Fatal(err)
	}
	pending := ws + pendingUpdatesSuffix
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		if req.GetEnv()[guestEnvPendingUpdates] == pending {
			if err := os.Rename(pending, pending+".saved"); err != nil {
				t.Error(err)
				return
			}
			// rm -f fails on a directory even when the test runs as root.
			if err := os.Mkdir(pending, 0o755); err != nil {
				t.Error(err)
			}
		}
	}
	res, err := c.Sync(t.Context(), params)
	const warning = "the guest could not remove the pending sync updates; the next sync may upload those files again"
	if err != nil || res.Uploaded != 1 || !slices.Equal(res.Warnings, []string{warning}) || readGuest(t, ds, "a.txt") != "bravo" {
		t.Fatalf("sync with pending update cleanup failure = %+v, %v", res, err)
	}
	if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lock after pending update cleanup failure: %v", err)
	}
	sum := sha256.Sum256([]byte("bravo"))
	if got := guestManifest(t, ds).Files["a.txt"].SHA256; got != hex.EncodeToString(sum[:]) {
		t.Fatalf("manifest after pending update cleanup failure contains digest %q", got)
	}
	if err := os.Remove(pending); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(pending+".saved", pending); err != nil {
		t.Fatal(err)
	}
	srv.BeforeExec = nil
	res, err = c.Sync(t.Context(), params)
	if err != nil || res.Uploaded != 1 || len(res.Warnings) != 0 {
		t.Fatalf("sync after pending update cleanup failure = %+v, %v", res, err)
	}
	checkPendingUpdates(t, ws)
}
