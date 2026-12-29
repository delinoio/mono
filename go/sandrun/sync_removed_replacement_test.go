// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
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
)

func TestSplitAbandonedReplacements(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		osys         sandrunv1.GuestOs
		strict       []string
		stale        []string
		skipped      []string
		pending      map[string]struct{}
		wantKept     []string
		wantReplaced []string
		wantDirs     []string
	}{
		{
			name: "no stale paths", osys: sandrunv1.GuestOs_GUEST_OS_LINUX,
			strict: []string{"a", "b"}, wantKept: []string{"a", "b"},
		},
		{
			name: "nested stale paths", osys: sandrunv1.GuestOs_GUEST_OS_LINUX,
			strict: []string{"a", "a/b/c", "a/d", "ab", "z"}, stale: []string{"a/b/c", "a/d"},
			wantKept: []string{"ab", "z"}, wantReplaced: []string{"a", "a/d", "a/b/c"},
			wantDirs: []string{"a/b", "a"},
		},
		{
			// Linux keeps the two spellings apart, so foo/x is not below Foo.
			name: "linux exact spelling", osys: sandrunv1.GuestOs_GUEST_OS_LINUX,
			strict: []string{"Foo", "foo/x"}, stale: []string{"foo/x"}, wantKept: []string{"Foo", "foo/x"},
		},
		{
			name: "macos case alias", osys: sandrunv1.GuestOs_GUEST_OS_MACOS,
			// The parent comes first although "Foo/x" sorts before "foo".
			strict: []string{"Foo/x", "foo"}, stale: []string{"Foo/x"},
			wantReplaced: []string{"foo", "Foo/x"}, wantDirs: []string{"Foo"},
		},
		{
			name: "windows skipped and stale descendants", osys: sandrunv1.GuestOs_GUEST_OS_WINDOWS,
			strict: []string{"Parent", "parent/stale/a.txt"}, stale: []string{"parent/stale/a.txt"},
			skipped: []string{"PARENT/Sub"}, pending: map[string]struct{}{"Parent": {}, "parent/sub/a.txt": {}, "parent/stale/a.txt": {}},
			wantReplaced: []string{"Parent", "parent/stale/a.txt"}, wantDirs: []string{"parent/stale"},
		},
		{
			name: "invalid UTF-8 skipped ancestor is distinct", osys: sandrunv1.GuestOs_GUEST_OS_MACOS,
			strict: []string{"parent-\uFFFD"}, skipped: []string{"parent-\xff/nested"}, pending: map[string]struct{}{"parent-\uFFFD": {}},
			wantKept: []string{"parent-\uFFFD"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kept, replaced, dirs := splitAbandonedReplacements(tc.strict, tc.stale, tc.skipped, tc.pending, tc.osys)
			if !slices.Equal(kept, tc.wantKept) || !slices.Equal(replaced, tc.wantReplaced) || !slices.Equal(deepestFirst(dirs), tc.wantDirs) {
				t.Fatalf("splitAbandonedReplacements = %q, %q, %q; want %q, %q, %q", kept, replaced, dirs, tc.wantKept, tc.wantReplaced, tc.wantDirs)
			}
		})
	}
}

func TestSyncRetriesDirectoryReplacementAboveSkippedRoot(t *testing.T) {
	t.Parallel()
	const child = createdTracked + "/sub/a.txt"
	const skipped = createdTracked + "/Sub"
	for _, tc := range []struct {
		name    string
		applied bool
	}{
		{name: "manifest write failed", applied: true},
		{name: "apply did not run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCreatedFixtureFor(t, sandrunv1.GuestOs_GUEST_OS_MACOS)
			f.removeLocal(t, createdTracked)
			if err := os.MkdirAll(filepath.Join(f.dir, createdTracked, "sub"), 0o755); err != nil {
				t.Fatal(err)
			}
			f.setLocal(t, child, "child from failed sync")
			if tc.applied {
				f.failManifestWrite()
				f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
				f.requireGuestFile(t, child, "child from failed sync")
			} else if err := os.WriteFile(f.ws+pendingUpdatesSuffix, pathList([]string{createdTracked, child}, false), 0o644); err != nil {
				t.Fatal(err)
			}
			checkPendingUpdates(t, f.ws, createdTracked, child)

			git(t, f.dir, "rm", "--cached", "--", createdTracked)
			git(t, f.dir, "add", "--", child)
			git(t, f.dir, "update-index", "--add", "--cacheinfo", "160000,0123456789012345678901234567890123456789,"+skipped)
			f.setLocal(t, child, "excluded local edit")
			f.setLocal(t, createdNew, "unrelated update")

			res, err := f.freshClient(t).Sync(t.Context(), f.params)
			if err != nil || res.Uploaded != 1 || res.Deleted != 1 || len(res.Warnings) != 0 || !slices.Equal(res.Submodules, []string{skipped}) {
				t.Fatalf("retry = %+v, %v", res, err)
			}
			f.requireGuestFile(t, createdNew, "unrelated update")
			if tc.applied {
				f.requireGuestFile(t, child, "child from failed sync")
			} else {
				f.requireGuestAbsent(t, createdTracked)
			}
			if got := slices.Sorted(maps.Keys(guestManifest(t, f.ds).Files)); !slices.Equal(got, []string{createdNew}) {
				t.Fatalf("manifest paths = %q, want %q", got, []string{createdNew})
			}
			f.requireNoRecoveryData(t)
		})
	}
}

// TestSyncRemovedPathAfterFailedDirectoryReplacement syncs a regular file,
// replaces it with a directory, fails the manifest write, removes the local
// path and retries.
func TestSyncRemovedPathAfterFailedDirectoryReplacement(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, guestOS := range []sandrunv1.GuestOs{sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS} {
		t.Run(guestOS.String(), func(t *testing.T) {
			for _, tc := range []struct {
				name string
				// child is the file in the directory that replaces the tracked file.
				child string
				// guestOnly is a guest file under that directory, or empty.
				guestOnly string
				// changed adds an unrelated local change to the retry.
				changed bool
			}{
				{name: "path removed", child: "tracked/child.txt"},
				{name: "nested child and another change", child: "tracked/sub/child.txt", changed: true},
				{name: "guest-only data under the directory", child: "tracked/child.txt", guestOnly: "tracked/guest-only.log"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					testRemovedDirectoryReplacement(t, guestOS, tc.child, tc.guestOnly, tc.changed)
				})
			}
		})
	}
}

func testRemovedDirectoryReplacement(t *testing.T, guestOS sandrunv1.GuestOs, child, guestOnly string, changed bool) {
	t.Helper()
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, guestOS)
	ws := ds.GetWorkspacePath()
	const tracked = "tracked"
	dir := newRepo(t, map[string]string{tracked: "original file", "other": "other file"}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	before := guestManifest(t, ds)
	if err := os.WriteFile(filepath.Join(ws, "build.log"), []byte("guest output"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(dir, tracked)
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	localChild := filepath.Join(dir, filepath.FromSlash(child))
	if err := os.MkdirAll(filepath.Dir(localChild), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localChild, []byte("new child"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		env := req.GetEnv()
		if env[guestEnvWorkspace] == ws && env[guestEnvLock] == "" {
			srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("manifest write denied")))
		}
	}
	if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("sync with failed manifest write = %+v, %v", res, err)
	}
	srv.BeforeExec = nil
	checkPendingUpdates(t, ws, tracked, child)

	if err := os.RemoveAll(local); err != nil {
		t.Fatal(err)
	}
	wantUploaded := 0
	if changed {
		wantUploaded = 1
		if err := os.WriteFile(filepath.Join(dir, "other"), []byte("other file, edited"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if guestOnly != "" {
		if err := os.WriteFile(filepath.Join(ws, filepath.FromSlash(guestOnly)), []byte("guest data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fresh, err := New(Options{BaseURL: srv.URL, APIKey: srv.AccessToken})
	if err != nil {
		t.Fatal(err)
	}
	checkClean := func() {
		t.Helper()
		if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("lock after retry: %v", err)
		}
		if got := readGuest(t, ds, "build.log"); got != "guest output" {
			t.Fatalf("guest-only file after retry = %q", got)
		}
	}

	res, err := fresh.Sync(t.Context(), params)
	if guestOnly != "" {
		if res != nil || connect.CodeOf(err) != connect.CodeFailedPrecondition ||
			!strings.Contains(err.Error(), "may hold data that the sync did not create") || !strings.Contains(err.Error(), tracked) {
			t.Fatalf("sync that keeps guest-only data = %+v, %v", res, err)
		}
		if got := readGuest(t, ds, guestOnly); got != "guest data" {
			t.Fatalf("guest-only data after conflict = %q", got)
		}
		if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
			t.Fatalf("manifest after conflict = %+v, want %+v", got.Files, before.Files)
		}
		checkPendingUpdates(t, ws, tracked, child)
		checkClean()

		// Removing the guest-only data lets the retry publish.
		if err := os.Remove(filepath.Join(ws, filepath.FromSlash(guestOnly))); err != nil {
			t.Fatal(err)
		}
		res, err = fresh.Sync(t.Context(), params)
	}
	// The stale child does not count as a deleted file.
	if err != nil || res == nil || res.Uploaded != wantUploaded || res.Deleted != 1 || len(res.Warnings) != 0 {
		t.Fatalf("sync after removing the path = %+v, %v", res, err)
	}
	if _, err := os.Lstat(filepath.Join(ws, tracked)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("removed path in the guest: %v", err)
	}
	if m := guestManifest(t, ds); len(m.Files) != 1 || m.Files["other"].Mode != modeFile {
		t.Fatalf("manifest after retry = %+v", m.Files)
	}
	checkPendingUpdates(t, ws)
	if matches := artifactsBeside(t, ws, ".sandrun-sync-"); len(matches) != 0 {
		t.Fatalf("sync files after retry: %v", matches)
	}
	checkClean()

	writes := srv.Calls(writeProc)
	res, err = fresh.Sync(t.Context(), params)
	if err != nil || res == nil || res.Uploaded != 0 || res.Deleted != 0 || res.BytesSent != 0 || srv.Calls(writeProc) != writes {
		t.Fatalf("unchanged sync after repair = %+v, %v", res, err)
	}
}

// TestSyncRemovedPathWithUnappliedReplacement retries when a failed sync saved
// the pending list but did not apply, so the guest still holds the file.
func TestSyncRemovedPathWithUnappliedReplacement(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, guestOS := range []sandrunv1.GuestOs{sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS} {
		t.Run(guestOS.String(), func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, guestOS)
			ws := ds.GetWorkspacePath()
			dir := newRepo(t, map[string]string{"tracked": "original file"}, nil, "")
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(ws+pendingUpdatesSuffix, pathList([]string{"tracked", "tracked/child.txt"}, false), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(dir, "tracked")); err != nil {
				t.Fatal(err)
			}
			res, err := c.Sync(t.Context(), params)
			if err != nil || res == nil || res.Deleted != 1 || len(res.Warnings) != 0 {
				t.Fatalf("retry = %+v, %v", res, err)
			}
			if _, err := os.Lstat(filepath.Join(ws, "tracked")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("removed file in the guest: %v", err)
			}
			checkPendingUpdates(t, ws)
		})
	}
}
