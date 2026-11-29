// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func syncTestGuestOS(t *testing.T) sandrunv1.GuestOs {
	t.Helper()
	switch runtime.GOOS {
	case "linux":
		return sandrunv1.GuestOs_GUEST_OS_LINUX
	case "darwin":
		return sandrunv1.GuestOs_GUEST_OS_MACOS
	case "windows":
		return sandrunv1.GuestOs_GUEST_OS_WINDOWS
	default:
		t.Skip("requires a supported guest OS")
		return sandrunv1.GuestOs_GUEST_OS_UNSPECIFIED
	}
}

func TestSyncReconcilesNewFilesAfterManifestWriteFailure(t *testing.T) {
	for _, repeat := range []bool{false, true} {
		name := "retry"
		if repeat {
			name = "retry after a second publication failure"
		}
		t.Run(name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, syncTestGuestOS(t))
			ws := ds.GetWorkspacePath()
			dir := newRepo(t, map[string]string{"baseline.txt": "baseline"}, nil, "")
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			before := guestManifest(t, ds)
			const owned = "new/owned.txt"
			const replaced = "replaced.txt"
			const preexisting = "preexisting.txt"
			const selected = "selected.txt"
			writeSyncTestFile(t, ws, "build.log", "unrelated")
			writeSyncTestFile(t, ws, preexisting, "original guest file")
			for _, rel := range []string{owned, replaced, preexisting, selected} {
				writeSyncTestFile(t, dir, rel, "uploaded content")
			}

			srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
				env := req.GetEnv()
				if env[guestEnvWorkspace] == ws && env[guestEnvLock] == "" {
					srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("manifest write denied")))
				}
			}
			failPublication := func(client *Client) {
				t.Helper()
				res, err := client.Sync(t.Context(), params)
				if res != nil || connect.CodeOf(err) != connect.CodePermissionDenied {
					t.Fatalf("sync with failed publication = %+v, %v", res, err)
				}
				if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
					t.Fatalf("manifest after failed publication = %+v, want %+v", got, before)
				}
			}
			failPublication(c)
			checkPendingUpdates(t, ws, owned, preexisting, replaced, selected)
			for _, rel := range []string{owned, replaced, preexisting, selected} {
				if got := readGuest(t, ds, rel); got != "uploaded content" {
					t.Fatalf("guest file %q after apply = %q", rel, got)
				}
			}
			// Replace the file with identical bytes. A content comparison
			// cannot distinguish this replacement from the sync-owned file.
			if err := os.Remove(filepath.Join(ws, replaced)); err != nil {
				t.Fatal(err)
			}
			writeSyncTestFile(t, ws, replaced, "uploaded content")

			fresh, err := New(Options{BaseURL: srv.URL, APIKey: srv.AccessToken})
			if err != nil {
				t.Fatal(err)
			}
			if repeat {
				// The second apply must retain ownership of a selected file
				// so a later retry can remove it after the caller deselects it.
				writeSyncTestFile(t, dir, owned, "updated on second attempt")
				failPublication(fresh)
				checkPendingUpdates(t, ws, owned, preexisting, replaced, selected)
				if got := readGuest(t, ds, owned); got != "updated on second attempt" {
					t.Fatalf("guest file after second apply = %q", got)
				}
			}
			for _, rel := range []string{owned, replaced, preexisting} {
				if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
					t.Fatal(err)
				}
			}
			writeSyncTestFile(t, dir, selected, "latest selected content")
			srv.BeforeExec = nil
			res, err := fresh.Sync(t.Context(), params)
			if err != nil || res.Uploaded != 1 || res.Deleted != 1 {
				t.Fatalf("sync after failed publication = %+v, %v", res, err)
			}
			if _, err := os.Lstat(filepath.Join(ws, filepath.FromSlash(owned))); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("owned path after recovery: %v", err)
			}
			for rel, want := range map[string]string{
				"build.log": "unrelated", replaced: "uploaded content", preexisting: "uploaded content",
				selected: "latest selected content",
			} {
				if got := readGuest(t, ds, rel); got != want {
					t.Errorf("guest file %q after recovery = %q, want %q", rel, got, want)
				}
			}
			if got := guestManifest(t, ds); len(got.Files) != 2 || got.Files[selected].Size != int64(len("latest selected content")) {
				t.Fatalf("manifest after recovery = %+v", got)
			}
			checkPendingUpdates(t, ws)
			if _, err := os.Lstat(ws + createdFilesSuffix); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("evidence after confirmed publication: %v", err)
			}

			writes := srv.Calls(writeProc)
			res, err = fresh.Sync(t.Context(), params)
			if err != nil || res.Uploaded != 0 || res.Deleted != 0 || res.BytesSent != 0 || srv.Calls(writeProc) != writes {
				t.Fatalf("unchanged sync after recovery = %+v, %v", res, err)
			}
			if err := os.Remove(filepath.Join(dir, selected)); err != nil {
				t.Fatal(err)
			}
			res, err = fresh.Sync(t.Context(), params)
			if err != nil || res.Uploaded != 0 || res.Deleted != 1 {
				t.Fatalf("ordinary deletion after recovery = %+v, %v", res, err)
			}
			if _, err := os.Lstat(filepath.Join(ws, selected)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("selected path after ordinary deletion: %v", err)
			}
		})
	}
}

func TestSyncPreservesGuestFileAfterFailedCreation(t *testing.T) {
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, syncTestGuestOS(t))
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, nil, map[string]string{"new.txt": "same bytes"}, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		if env := req.GetEnv(); env[guestEnvWorkspace] == ws && env[guestEnvNewArchive] != "" {
			if err := os.WriteFile(env[guestEnvNewArchive], []byte("invalid tar"), 0o644); err != nil {
				t.Error(err)
			}
		}
	}
	if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("sync with corrupt archive = %+v, %v", res, err)
	}
	checkPendingUpdates(t, ws, "new.txt")
	if _, err := os.Lstat(filepath.Join(ws, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file after failed creation: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "new.txt")); err != nil {
		t.Fatal(err)
	}
	writeSyncTestFile(t, ws, "new.txt", "same bytes")
	srv.BeforeExec = nil
	res, err := c.Sync(t.Context(), params)
	if err != nil || res.Uploaded != 0 || res.Deleted != 0 || readGuest(t, ds, "new.txt") != "same bytes" {
		t.Fatalf("retry after failed creation = %+v, %v", res, err)
	}
	checkPendingUpdates(t, ws)
}

func TestSyncStopsBeforeNewFileApplyOnPendingWriteError(t *testing.T) {
	upstream, srv, org := newTestClient(t, "")
	ds := newSession(t, upstream, srv, org, syncTestGuestOS(t))
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, nil, map[string]string{"new.txt": "new content"}, "")
	denied := connect.NewError(connect.CodePermissionDenied, errors.New("pending journal denied"))
	c := transferTestClient(t, srv.URL, transferHandlers{
		write: func(ctx context.Context, req *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
			if req.Msg.GetPath() == ws+pendingUpdatesSuffix {
				return nil, denied
			}
			return upstream.DevSessions().WriteDevSessionFile(ctx, connect.NewRequest(req.Msg))
		},
	})
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		if env := req.GetEnv(); env[guestEnvWorkspace] == ws && env[guestEnvNewArchive] != "" {
			t.Error("apply ran without a confirmed pending journal")
		}
	}
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("sync with failed journal write = %+v, %v", res, err)
	}
	for _, name := range []string{filepath.Join(ws, "new.txt"), ws + manifestSuffix, ws + createdFilesSuffix, ws + lockSuffix} {
		if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unexpected path after failed journal write %q: %v", name, err)
		}
	}
}

func TestSyncPreservesUnownedEvidenceDirectory(t *testing.T) {
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, syncTestGuestOS(t))
	ws := ds.GetWorkspacePath()
	unowned := ws + createdFilesSuffix
	writeSyncTestFile(t, unowned, "unrelated.txt", "guest data")
	dir := newRepo(t, nil, map[string]string{"new.txt": "new content"}, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}

	if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("sync with an unowned evidence directory = %+v, %v", res, err)
	}
	if _, err := os.Lstat(filepath.Join(ws, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file installed without valid evidence: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "new.txt")); err != nil {
		t.Fatal(err)
	}
	res, err := c.Sync(t.Context(), params)
	if err != nil || res.Deleted != 0 {
		t.Fatalf("recovery from an unowned evidence directory = %+v, %v", res, err)
	}
	if got, err := os.ReadFile(filepath.Join(unowned, "unrelated.txt")); err != nil || string(got) != "guest data" {
		t.Fatalf("unrelated file in sibling directory = %q, %v", got, err)
	}
	checkPendingUpdates(t, ws)
}

func writeSyncTestFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	name := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
