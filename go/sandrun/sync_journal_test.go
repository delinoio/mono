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

func TestReplacementPaths(t *testing.T) {
	t.Parallel()
	changed := []localFile{{rel: "Foo/x/y"}, {rel: "other"}, {rel: "same/new"}, {rel: "sameness"}}
	for _, tc := range []struct {
		name     string
		osys     sandrunv1.GuestOs
		replaced []string
		aliases  []string
		want     []string
	}{
		{name: "none", osys: sandrunv1.GuestOs_GUEST_OS_LINUX, want: nil},
		{
			name: "linux exact replacement", osys: sandrunv1.GuestOs_GUEST_OS_LINUX,
			replaced: []string{"same"}, want: []string{"same", "same/new"},
		},
		{
			// Linux compares the spellings exactly, so Foo/x/y does not sit below foo.
			name: "linux exact spelling", osys: sandrunv1.GuestOs_GUEST_OS_LINUX,
			replaced: []string{"foo"}, want: []string{"foo"},
		},
		{
			name: "windows case alias", osys: sandrunv1.GuestOs_GUEST_OS_WINDOWS,
			aliases: []string{"foo", "Foo"}, want: []string{"foo", "Foo/x/y"},
		},
		{
			name: "macos case alias with exact replacement", osys: sandrunv1.GuestOs_GUEST_OS_MACOS,
			replaced: []string{"same"}, aliases: []string{"foo", "Foo"}, want: []string{"same", "foo", "Foo/x/y", "same/new"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := replacementPaths(tc.replaced, tc.aliases, changed, tc.osys); !slices.Equal(got, tc.want) {
				t.Fatalf("replacementPaths = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReplacementPathsNormalizationAlias(t *testing.T) {
	t.Parallel()
	const former = "café"
	const incoming = "café"
	changed := []localFile{{rel: incoming + "/new"}}
	got := replacementPaths(nil, []string{former, incoming}, changed, sandrunv1.GuestOs_GUEST_OS_MACOS)
	if want := []string{former, incoming + "/new"}; !slices.Equal(got, want) {
		t.Fatalf("replacementPaths = %q, want %q", got, want)
	}
}

func TestStalePending(t *testing.T) {
	t.Parallel()
	file := manifestEntry{Mode: modeFile}
	local := &localList{
		files:   []localFile{{rel: "keep", entry: file}, {rel: "dir/child", entry: file}, {rel: "sub/inner", entry: file}},
		skipped: []string{"module"},
	}
	old := manifest{Files: map[string]manifestEntry{"tracked": file}}
	pending := map[string]struct{}{}
	for _, rel := range []string{
		"gone",         // absent locally and from the manifest: stale
		"gone/child",   // also stale
		"keep",         // selected locally
		"dir",          // a local directory
		"sub",          // a local directory
		"tracked",      // the manifest handles the deletion
		"module",       // a skipped directory
		"module/inner", // below a skipped directory
		"modulefile",   // a sibling that only shares a prefix with the skipped directory
	} {
		pending[rel] = struct{}{}
	}
	want := []string{"gone", "gone/child", "modulefile"}
	if got := stalePending(local, old, pending, sandrunv1.GuestOs_GUEST_OS_LINUX); !slices.Equal(got, want) {
		t.Fatalf("stalePending = %q, want %q", got, want)
	}
	if got := stalePending(local, old, nil, sandrunv1.GuestOs_GUEST_OS_LINUX); got != nil {
		t.Fatalf("stalePending without pending paths = %q", got)
	}
}

// TestStalePendingCaseAliases checks that a pending path spelled differently
// from a tracked, local or skipped path stays out of the stale list on guests
// whose file systems fold case, and still counts as stale on Linux.
func TestStalePendingCaseAliases(t *testing.T) {
	t.Parallel()
	file := manifestEntry{Mode: modeFile}
	local := &localList{
		files:   []localFile{{rel: "Local/Keep.txt", entry: file}},
		skipped: []string{"Module", "Parent/Nested"},
	}
	old := manifest{Files: map[string]manifestEntry{"Readme.txt": file}}
	pending := map[string]struct{}{}
	for _, rel := range []string{
		"readme.txt",        // tracked as Readme.txt
		"local",             // a local directory spelled Local
		"LOCAL/keep.txt",    // a selected local file spelled Local/Keep.txt
		"module",            // a skipped directory spelled Module
		"MODULE/inner",      // below the skipped directory
		"parent",            // a local directory containing only a skipped root
		"unrelated/Gone.md", // absent under every spelling
	} {
		pending[rel] = struct{}{}
	}
	for _, tc := range []struct {
		name string
		osys sandrunv1.GuestOs
		want []string
	}{
		{"macOS", sandrunv1.GuestOs_GUEST_OS_MACOS, []string{"unrelated/Gone.md"}},
		{"Windows", sandrunv1.GuestOs_GUEST_OS_WINDOWS, []string{"unrelated/Gone.md"}},
		{"Linux", sandrunv1.GuestOs_GUEST_OS_LINUX, []string{"LOCAL/keep.txt", "MODULE/inner", "local", "module", "parent", "readme.txt", "unrelated/Gone.md"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := stalePending(local, old, pending, tc.osys); !slices.Equal(got, tc.want) {
				t.Fatalf("stalePending = %q, want %q", got, tc.want)
			}
			plan, err := planSync(local, old, pending, tc.osys)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(plan.stale, tc.want) {
				t.Fatalf("plan.stale = %q, want %q", plan.stale, tc.want)
			}
		})
	}
}

// TestSyncPendingCaseAliasOfTrackedFile retries a sync whose pending update
// list names a tracked file under another spelling. A guest that folds case
// addresses the tracked file with that spelling, so the retry must not
// delete it. A Linux guest keeps the two spellings apart and removes the
// stale one.
func TestSyncPendingCaseAliasOfTrackedFile(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	const tracked = "Readme.txt"
	const alias = "readme.txt"
	for _, tc := range []struct {
		name       string
		osys       sandrunv1.GuestOs
		wantDelete bool
	}{
		{"macOS", sandrunv1.GuestOs_GUEST_OS_MACOS, false},
		{"Linux", sandrunv1.GuestOs_GUEST_OS_LINUX, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The fake guest is the host file system. A Linux guest keeps the two
			// spellings apart only when the host does too: on a case-insensitive
			// host (macOS, Windows) the retry's removal of the alias spelling
			// would remove the tracked file itself. TestStalePendingCaseAliases
			// covers the Linux planning decision on every host.
			if tc.wantDelete && !caseSensitiveDir(t, t.TempDir()) {
				t.Skip("the local file system ignores case; the fake Linux guest cannot keep the spellings apart")
			}
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, tc.osys)
			ws := ds.GetWorkspacePath()
			dir := newRepo(t, map[string]string{tracked: "tracked bytes"}, nil, "")
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			// An earlier sync failed before it published its manifest and left
			// the alias spelling in the pending update list.
			if err := os.WriteFile(ws+pendingUpdatesSuffix, pathList([]string{alias}, false), 0o644); err != nil {
				t.Fatal(err)
			}
			requests := len(srv.ExecRequests())
			res, err := c.Sync(t.Context(), params)
			if err != nil || res == nil {
				t.Fatalf("retry = %+v, %v", res, err)
			}
			deleted := false
			for _, req := range srv.ExecRequests()[requests:] {
				if req.GetEnv()[guestEnvDeletes] != "" {
					deleted = true
				}
			}
			if deleted != tc.wantDelete {
				t.Fatalf("retry deletes a pending path = %t, want %t", deleted, tc.wantDelete)
			}
			if got := readGuest(t, ds, tracked); got != "tracked bytes" {
				t.Fatalf("tracked file after retry = %q", got)
			}
			if got := guestManifest(t, ds).Files[tracked]; got.Mode != modeFile {
				t.Fatalf("manifest entry after retry = %+v", got)
			}
			checkPendingUpdates(t, ws)
		})
	}
}

func TestPlanSyncStalePendingPaths(t *testing.T) {
	t.Parallel()
	file := manifestEntry{Mode: modeFile, Size: 4}
	local := &localList{files: []localFile{{rel: "a", entry: file}}}
	old := manifest{Files: map[string]manifestEntry{"a": file}}
	plan, err := planSync(local, old, map[string]struct{}{"a": {}, "a/b": {}}, sandrunv1.GuestOs_GUEST_OS_LINUX)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.stale, []string{"a/b"}) || len(plan.deleted) != 0 || len(plan.changed) != 1 || !plan.hasFileChanges() || plan.empty() {
		t.Fatalf("plan = %+v", plan)
	}
	if got := plan.removals(); !slices.Equal(got, []string{"a/b"}) {
		t.Fatalf("removals = %q", got)
	}
	// Stale paths join the deleted manifest entries in sorted order.
	old.Files["z"] = file
	plan, err = planSync(local, old, map[string]struct{}{"a/b": {}}, sandrunv1.GuestOs_GUEST_OS_LINUX)
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.removals(); !slices.Equal(got, []string{"a/b", "z"}) || !slices.Equal(plan.deleted, []string{"z"}) {
		t.Fatalf("removals = %q, deleted = %q", got, plan.deleted)
	}
}

func TestSyncRestoresFileAfterFailedDirectoryReplacement(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, guestOS := range []sandrunv1.GuestOs{sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS} {
		t.Run(guestOS.String(), func(t *testing.T) {
			t.Run("restore file", func(t *testing.T) {
				testFailedDirectoryReplacement(t, guestOS, "")
			})
			t.Run("guest-only data under the directory", func(t *testing.T) {
				testFailedDirectoryReplacement(t, guestOS, "guest-only.log")
			})
			t.Run("keep directory", func(t *testing.T) {
				testFailedDirectoryReplacement(t, guestOS, "keep")
			})
		})
	}
}

// testFailedDirectoryReplacement syncs a regular file, replaces it with a
// directory and a child, fails the manifest write, and retries. scenario
// "" reverts the local tree to the file, "keep" leaves the directory in
// place, and another value reverts the tree after the guest created that file
// under the directory.
func testFailedDirectoryReplacement(t *testing.T, guestOS sandrunv1.GuestOs, scenario string) {
	t.Helper()
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, guestOS)
	ws := ds.GetWorkspacePath()
	const tracked = "tracked"
	const child = "tracked/child.txt"
	dir := newRepo(t, map[string]string{tracked: "original file"}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	before := guestManifest(t, ds)
	if err := os.WriteFile(filepath.Join(ws, "build.log"), []byte("guest output"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(dir, tracked)
	setLocalDirectory := func() {
		t.Helper()
		if err := os.Remove(local); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(local, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(child)), []byte("new child"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	setLocalDirectory()

	const message = "manifest write denied"
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		env := req.GetEnv()
		if env[guestEnvWorkspace] == ws && env[guestEnvLock] == "" {
			srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New(message)))
		}
	}
	if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), message) {
		t.Fatalf("sync with failed manifest write = %+v, %v", res, err)
	}
	srv.BeforeExec = nil
	if got := readGuest(t, ds, child); got != "new child" {
		t.Fatalf("guest child after failed manifest write = %q", got)
	}
	if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
		t.Fatalf("manifest after failed write = %+v, want %+v", got, before)
	}
	// The pending list records the replaced file and its new child.
	checkPendingUpdates(t, ws, tracked, child)

	fresh, err := New(Options{BaseURL: srv.URL, APIKey: srv.AccessToken})
	if err != nil {
		t.Fatal(err)
	}
	revert := func() {
		t.Helper()
		if err := os.RemoveAll(local); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(local, []byte("original file"), 0o644); err != nil {
			t.Fatal(err)
		}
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

	switch scenario {
	case "keep":
		res, err := fresh.Sync(t.Context(), params)
		if err != nil || res == nil || res.Uploaded != 1 || res.Deleted != 1 {
			t.Fatalf("forward retry = %+v, %v", res, err)
		}
		if got := readGuest(t, ds, child); got != "new child" {
			t.Fatalf("guest child after forward retry = %q", got)
		}
		m := guestManifest(t, ds)
		if _, ok := m.Files[tracked]; ok || m.Files[child].Mode != modeFile {
			t.Fatalf("manifest after forward retry = %+v", m.Files)
		}
		checkPendingUpdates(t, ws)
		checkClean()
	case "":
		revert()
		res, err := fresh.Sync(t.Context(), params)
		if err != nil || res == nil || res.Uploaded != 1 || res.Deleted != 0 || len(res.Warnings) != 0 {
			t.Fatalf("sync after reverting the local file = %+v, %v", res, err)
		}
		if fi, err := os.Lstat(filepath.Join(ws, tracked)); err != nil || !fi.Mode().IsRegular() || readGuest(t, ds, tracked) != "original file" {
			t.Fatalf("guest path after retry = %v, %v", fi, err)
		}
		if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
			t.Fatalf("manifest after retry = %+v, want %+v", got.Files, before.Files)
		}
		checkPendingUpdates(t, ws)
		checkClean()
		writes := srv.Calls(writeProc)
		res, err = fresh.Sync(t.Context(), params)
		if err != nil || res == nil || res.Uploaded != 0 || res.Deleted != 0 || res.BytesSent != 0 || srv.Calls(writeProc) != writes {
			t.Fatalf("unchanged sync after repair = %+v, %v", res, err)
		}
	default:
		if err := os.WriteFile(filepath.Join(ws, "tracked", scenario), []byte("guest data"), 0o644); err != nil {
			t.Fatal(err)
		}
		revert()
		res, err := fresh.Sync(t.Context(), params)
		if res != nil || connect.CodeOf(err) != connect.CodeFailedPrecondition ||
			!strings.Contains(err.Error(), "may hold data that the sync did not create") || !strings.Contains(err.Error(), tracked) {
			t.Fatalf("sync that keeps guest-only data = %+v, %v", res, err)
		}
		// The guest keeps its data, and the manifest and pending list still
		// describe the unpublished state.
		if got := readGuest(t, ds, "tracked/"+scenario); got != "guest data" {
			t.Fatalf("guest-only data after conflict = %q", got)
		}
		if _, err := os.Lstat(filepath.Join(ws, filepath.FromSlash(child))); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("the sync should remove the child that it created: %v", err)
		}
		if got := guestManifest(t, ds); !maps.Equal(got.Files, before.Files) {
			t.Fatalf("manifest after conflict = %+v, want %+v", got.Files, before.Files)
		}
		checkPendingUpdates(t, ws, tracked, child)
		checkClean()

		// Removing the guest-only data lets the retry restore the file.
		if err := os.Remove(filepath.Join(ws, "tracked", scenario)); err != nil {
			t.Fatal(err)
		}
		res, err = fresh.Sync(t.Context(), params)
		if err != nil || res == nil || res.Uploaded != 1 || res.Deleted != 0 {
			t.Fatalf("sync after removing guest-only data = %+v, %v", res, err)
		}
		if got := readGuest(t, ds, tracked); got != "original file" {
			t.Fatalf("guest file after resolving the conflict = %q", got)
		}
		checkPendingUpdates(t, ws)
		checkClean()
	}
}
