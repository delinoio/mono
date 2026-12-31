// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestSyncKeepsFilesBelowNewlySkippedDirectory(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ctx := context.Background()
	dir := newRepo(t, map[string]string{
		"sub/a.txt":       "a",
		"sub/deep/c.txt":  "c",
		"sub-other/b.txt": "b",
		"keep.txt":        "keep",
		"gone.txt":        "gone",
	}, nil, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(ctx, params); err != nil {
		t.Fatal(err)
	}

	// Turn sub into an untracked nested repository that keeps its files.
	git(t, dir, "rm", "-r", "-q", "--cached", "sub")
	git(t, dir, "init", "-q", "--template=", "--object-format=sha1", filepath.Join(dir, "sub"))

	// A sync that changes nothing else leaves the guest and manifest alone.
	res, err := c.Sync(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != 0 || res.Uploaded != 0 || !slices.Equal(res.Submodules, []string{"sub"}) {
		t.Fatalf("first sync after skipping = %+v", res)
	}
	if got := readGuest(t, ds, "sub/a.txt"); got != "a" {
		t.Fatalf("sub/a.txt = %q", got)
	}

	// An unrelated change forces manifest publication.
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "sub-other", "b.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = c.Sync(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	// The files outside the skipped subtree are deleted, including the one
	// in the sibling directory with the common name prefix.
	if res.Deleted != 2 || res.Uploaded != 1 {
		t.Fatalf("second sync = %+v", res)
	}
	for _, rel := range []string{"sub/a.txt", "sub/deep/c.txt"} {
		if _, err := os.Stat(filepath.Join(ds.GetWorkspacePath(), rel)); err != nil {
			t.Fatalf("guest lost %s: %v", rel, err)
		}
	}
	for _, rel := range []string{"gone.txt", "sub-other/b.txt"} {
		if _, err := os.Stat(filepath.Join(ds.GetWorkspacePath(), rel)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("guest kept %s: %v", rel, err)
		}
	}
	m := guestManifest(t, ds)
	for _, rel := range []string{"sub/a.txt", "sub/deep/c.txt", "keep.txt"} {
		if _, ok := m.Files[rel]; !ok {
			t.Fatalf("manifest lost %s: %v", rel, m.Files)
		}
	}
	for _, rel := range []string{"gone.txt", "sub-other/b.txt"} {
		if _, ok := m.Files[rel]; ok {
			t.Fatalf("manifest kept %s", rel)
		}
	}
}

// TestSyncSkipsNestedWorktreesTrackedByOuterIndex covers a nested repository
// and a linked worktree whose files the outer index still tracks. Git lists
// such files as ordinary cached paths without a directory marker.
func TestSyncSkipsNestedWorktreesTrackedByOuterIndex(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ctx := context.Background()
	dir := newRepo(t, map[string]string{
		"keep.txt":        "keep",
		"sub/a.txt":       "a",
		"sub/deep/c.txt":  "c",
		"sub-other/b.txt": "b",
		"wt/tracked.txt":  "tracked",
	}, nil, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)

	// Turn sub into a nested repository while the outer index keeps its files.
	git(t, dir, "init", "-q", "--template=", "--object-format=sha1", filepath.Join(dir, "sub"))

	// Replace wt with a linked worktree of another repository, which has a
	// ".git" file, while the outer index keeps wt/tracked.txt.
	other := newRepo(t, map[string]string{"tracked.txt": "linked"}, nil, "")
	if err := os.RemoveAll(filepath.Join(dir, "wt")); err != nil {
		t.Fatal(err)
	}
	git(t, other, "worktree", "add", "-q", "--detach", filepath.Join(dir, "wt"))
	if info, err := os.Lstat(filepath.Join(dir, "wt", ".git")); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("fixture setup: wt/.git is not a gitfile: %v", err)
	}

	res, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.Uploaded != 2 || res.Skipped != 2 || !slices.Equal(res.Submodules, []string{"sub", "wt"}) {
		t.Fatalf("sync = %+v", res)
	}
	if got := readGuest(t, ds, "keep.txt"); got != "keep" {
		t.Fatalf("keep.txt = %q", got)
	}
	if got := readGuest(t, ds, "sub-other/b.txt"); got != "b" {
		t.Fatalf("sub-other/b.txt = %q", got)
	}
	m := guestManifest(t, ds)
	for _, rel := range []string{"sub/a.txt", "sub/deep/c.txt", "wt/tracked.txt", "sub/.git", "wt/.git"} {
		if _, ok := m.Files[rel]; ok {
			t.Fatalf("manifest has nested worktree path %s: %v", rel, m.Files)
		}
		if _, err := os.Lstat(filepath.Join(ds.GetWorkspacePath(), filepath.FromSlash(rel))); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("guest has nested worktree path %s: %v", rel, err)
		}
	}
}

// TestSyncDeletesTrackedPathsBelowSymlinkToNestedWorktree covers a tracked
// directory that a symbolic link replaces. The paths below the link are missing
// locally, also when the link resolves to a nested repository or linked
// worktree: a symbolic link is not the root of a nested worktree.
func TestSyncDeletesTrackedPathsBelowSymlinkToNestedWorktree(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	initRepo := func(t *testing.T, dir, target string) {
		t.Helper()
		git(t, dir, "init", "-q", "--template=", "--object-format=sha1", filepath.Join(dir, filepath.FromSlash(target)))
	}
	for _, tc := range []struct {
		name string
		// tracked is the path below vendor that the outer index tracks.
		tracked string
		// worktree makes a directory below the sync root a Git working tree.
		worktree func(t *testing.T, dir, target string)
		// root is the directory that worktree converts, or "" for none.
		root     string
		uploaded int
	}{
		{name: "nested repository", tracked: "vendor/x.txt", root: "nested", worktree: initRepo, uploaded: 1},
		{name: "linked worktree", tracked: "vendor/x.txt", root: "nested", uploaded: 1, worktree: func(t *testing.T, dir, target string) {
			t.Helper()
			other := newRepo(t, map[string]string{"other.txt": "other"}, nil, "")
			git(t, other, "worktree", "add", "-q", "--force", "--detach", filepath.Join(dir, target))
		}},
		// nested itself is a plain directory here, so sync also uploads
		// nested/n.txt.
		{name: "nested repository below the link", tracked: "vendor/sub/x.txt", root: "nested/sub", worktree: initRepo, uploaded: 2},
		// The link and nested/n.txt.
		{name: "plain directory", tracked: "vendor/x.txt", uploaded: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			requireSymlinks(t)
			c, srv, org := newTestClient(t, "")
			ctx := context.Background()
			dir := newRepo(t, map[string]string{"a.txt": "a", tc.tracked: "x"}, nil, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(ctx, params); err != nil {
				t.Fatal(err)
			}

			if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
				t.Fatal(err)
			}
			var skipped []string
			if tc.root != "" {
				tc.worktree(t, dir, tc.root)
				skipped = []string{tc.root}
			}
			if err := os.MkdirAll(filepath.Join(dir, "nested"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "nested", "n.txt"), []byte("n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("nested", filepath.Join(dir, "vendor")); err != nil {
				t.Fatal(err)
			}

			// The second and third sync have no further local change.
			for i, want := range []struct{ uploaded, deleted int }{{tc.uploaded, 1}, {0, 0}, {0, 0}} {
				res, err := c.Sync(ctx, params)
				if err != nil {
					t.Fatalf("sync %d: %v", i+1, err)
				}
				if res.Uploaded != want.uploaded || res.Deleted != want.deleted || !slices.Equal(res.Submodules, skipped) {
					t.Fatalf("sync %d = %+v", i+1, res)
				}
				guestLink := filepath.Join(ds.GetWorkspacePath(), "vendor")
				if target, err := os.Readlink(guestLink); err != nil || target != "nested" {
					t.Fatalf("sync %d: guest vendor link = %q, %v", i+1, target, err)
				}
				m := guestManifest(t, ds)
				if _, ok := m.Files[tc.tracked]; ok {
					t.Fatalf("sync %d: manifest kept %s: %v", i+1, tc.tracked, m.Files)
				}
			}
			// Without the link, the guest resolves the tracked path to nothing,
			// so this also covers a file that moved into the link target.
			if _, err := os.Lstat(filepath.Join(ds.GetWorkspacePath(), filepath.FromSlash(tc.tracked))); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("guest kept %s: %v", tc.tracked, err)
			}
		})
	}
}

func TestSyncOmitsLocalFilesBelowCaseAliasedSkippedRoot(t *testing.T) { //nolint:paralleltest // Not parallel: configures a fake PowerShell command on POSIX.
	for _, tc := range []struct {
		name       string
		osys       sandrunv1.GuestOs
		brokenLink bool
		wantFile   bool
	}{
		{name: "Linux", osys: sandrunv1.GuestOs_GUEST_OS_LINUX, wantFile: true},
		{name: "macOS", osys: sandrunv1.GuestOs_GUEST_OS_MACOS},
		{name: "Windows", osys: sandrunv1.GuestOs_GUEST_OS_WINDOWS},
		{name: "macOS skips empty link placeholder", osys: sandrunv1.GuestOs_GUEST_OS_MACOS, brokenLink: true},
		{name: "Windows skips empty link placeholder", osys: sandrunv1.GuestOs_GUEST_OS_WINDOWS, brokenLink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.osys != sandrunv1.GuestOs_GUEST_OS_WINDOWS {
				needPOSIX(t)
			} else if runtime.GOOS != "windows" {
				// The fake guest starts local processes. On POSIX, stand in
				// for the Windows commands on an empty workspace.
				bin := t.TempDir()
				script := `#!/bin/sh
set -eu
if [ -n "${SANDRUN_SYNC_FORCE-}" ]; then
    mkdir "$SANDRUN_SYNC_LOCK"
elif [ -n "${SANDRUN_SYNC_INSPECT_LIST-}" ] && [ -n "${SANDRUN_SYNC_INSPECT_WORKSPACE-}" ]; then
    awk '{print "absent"}' "$SANDRUN_SYNC_INSPECT_LIST" > "$SANDRUN_SYNC_INSPECT_RESULT"
elif [ -n "${SANDRUN_SYNC_WORKSPACE-}" ]; then
    tar -xf "$SANDRUN_SYNC_ARCHIVE" -C "$SANDRUN_SYNC_WORKSPACE"
else
    rm -f "$SANDRUN_SYNC_ARCHIVE" "$SANDRUN_SYNC_CREATED_RECORD" "$SANDRUN_SYNC_INSPECT_LIST" "$SANDRUN_SYNC_INSPECT_RESULT"
    rmdir "$SANDRUN_SYNC_LOCK"
fi
`
				if err := os.WriteFile(filepath.Join(bin, "powershell.exe"), []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			}

			const sibling = "sub-other/b.txt"
			aliased := "sub/a.txt"
			if tc.brokenLink {
				// Git lists this spelling before the skipped gitlink.
				aliased = "SUB/a.txt"
			}
			dir := newRepo(t, map[string]string{aliased: "local", sibling: "sibling"}, nil, "")
			git(t, dir, "update-index", "--add", "--cacheinfo", "160000,0123456789012345678901234567890123456789,Sub")
			if tc.brokenLink {
				oid := strings.TrimSpace(git(t, dir, "rev-parse", ":"+aliased))
				git(t, dir, "update-index", "--cacheinfo", "120000,"+oid+","+aliased)
				git(t, dir, "config", "core.symlinks", "false")
				if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(aliased)), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, tc.osys)

			res, err := c.Sync(t.Context(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
			if err != nil {
				t.Fatal(err)
			}
			wantPaths := []string{sibling}
			if tc.wantFile {
				wantPaths = append(wantPaths, aliased)
			}
			if res.Uploaded != len(wantPaths) || res.Deleted != 0 || res.Skipped != 1 || len(res.Warnings) != 0 || !slices.Equal(res.Submodules, []string{"Sub"}) {
				t.Errorf("sync = %+v, want %d uploads and skipped Sub", res, len(wantPaths))
			}
			if got := slices.Sorted(maps.Keys(guestManifest(t, ds).Files)); !slices.Equal(got, wantPaths) {
				t.Errorf("manifest paths = %q, want %q", got, wantPaths)
			}
			if got := readGuest(t, ds, sibling); got != "sibling" {
				t.Errorf("%s = %q, want sibling", sibling, got)
			}
			if tc.wantFile {
				if got := readGuest(t, ds, aliased); got != "local" {
					t.Errorf("%s = %q, want local", aliased, got)
				}
			} else if _, err := os.Lstat(filepath.Join(ds.GetWorkspacePath(), filepath.FromSlash(aliased))); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("guest lookup of %s = %v, want absent", aliased, err)
			}
		})
	}
}

func TestPlanSyncBoundaryOfSkippedDirectory(t *testing.T) {
	t.Parallel()
	entry := manifestEntry{Mode: modeFile, Size: 1}
	old := manifest{Files: map[string]manifestEntry{
		"sub":             entry,
		"sub/a.txt":       entry,
		"sub-other/b.txt": entry,
		"other.txt":       entry,
	}}
	plan, err := planSync(&localList{skipped: []string{"sub"}}, old, nil, sandrunv1.GuestOs_GUEST_OS_LINUX)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"other.txt", "sub-other/b.txt"}; !slices.Equal(plan.deleted, want) {
		t.Fatalf("deleted = %v, want %v", plan.deleted, want)
	}
	if len(plan.kept) != 2 || plan.kept["sub/a.txt"] != entry || plan.kept["sub"] != entry {
		t.Fatalf("kept = %v", plan.kept)
	}
	// The candidate manifest carries the entries and counts them in the size check.
	next, body, err := candidateManifest(&localList{skipped: []string{"sub"}}, plan.kept, 1<<20)
	if err != nil || len(next.Files) != 2 {
		t.Fatalf("candidate = %v, %v", next.Files, err)
	}
	if _, _, err := candidateManifest(&localList{}, plan.kept, int64(len(body))-1); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("size check: %v", err)
	}
}

// TestPlanSyncMatchesSkippedRootsByGuestPathKey checks that a
// case-insensitive guest keeps the manifest entries below a differently spelled
// skipped root, while a Linux guest compares exact spellings.
func TestPlanSyncMatchesSkippedRootsByGuestPathKey(t *testing.T) {
	t.Parallel()
	const linux, macos, windows = sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS, sandrunv1.GuestOs_GUEST_OS_WINDOWS
	paths := []string{"Sub/same.txt", "sub", "sub/a.txt", "SUB/deep/b.txt", "sub-other/c.txt", "caf\u00e9/d.txt"}
	skipped := []string{"Sub", "cafe\u0301"}
	for _, tc := range []struct {
		name string
		osys sandrunv1.GuestOs
		kept []string
	}{
		{name: "Linux", osys: linux, kept: []string{"Sub/same.txt"}},
		{name: "macOS", osys: macos, kept: []string{"SUB/deep/b.txt", "Sub/same.txt", "caf\u00e9/d.txt", "sub", "sub/a.txt"}},
		{name: "Windows", osys: windows, kept: []string{"SUB/deep/b.txt", "Sub/same.txt", "sub", "sub/a.txt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			old := manifest{PathsValidated: true, Files: map[string]manifestEntry{}}
			for _, rel := range paths {
				old.Files[rel] = manifestEntry{Mode: modeFile, Size: 1}
			}
			plan, err := planSync(&localList{skipped: skipped}, old, nil, tc.osys)
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Sorted(maps.Keys(plan.kept)); !slices.Equal(got, tc.kept) {
				t.Fatalf("kept = %q, want %q", got, tc.kept)
			}
			var deleted []string
			for _, rel := range slices.Sorted(maps.Keys(old.Files)) {
				if !slices.Contains(tc.kept, rel) {
					deleted = append(deleted, rel)
				}
			}
			if !slices.Equal(plan.deleted, deleted) {
				t.Fatalf("deleted = %q, want %q", plan.deleted, deleted)
			}
		})
	}
}

// TestSyncKeepsFilesBelowCaseAliasedSkippedRoot checks that a macOS guest
// keeps the published files below a skipped root that the local tree spells
// differently, and carries their entries into the next manifest.
func TestSyncKeepsFilesBelowCaseAliasedSkippedRoot(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	dir := newRepo(t, map[string]string{"sub/file.txt": "sub", "sub-other/file.txt": "other", "keep.txt": "keep"}, nil, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_MACOS)
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	published := guestManifest(t, ds).Files["sub/file.txt"]

	git(t, dir, "rm", "-r", "-q", "--cached", "sub", "sub-other")
	if err := os.RemoveAll(filepath.Join(dir, "sub-other")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "sub"), filepath.Join(dir, "Sub")); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q", "--template=", "--object-format=sha1", filepath.Join(dir, "Sub"))

	res, err := c.Sync(t.Context(), params)
	if err != nil || res.Deleted != 1 || res.Uploaded != 0 || !slices.Equal(res.Submodules, []string{"Sub"}) {
		t.Fatalf("sync = %+v, %v", res, err)
	}
	if got := readGuest(t, ds, "sub/file.txt"); got != "sub" {
		t.Fatalf("sub/file.txt = %q", got)
	}
	m := guestManifest(t, ds)
	if got := slices.Sorted(maps.Keys(m.Files)); !slices.Equal(got, []string{"keep.txt", "sub/file.txt"}) || m.Files["sub/file.txt"] != published {
		t.Fatalf("manifest = %+v", m.Files)
	}
}

func TestSyncIgnoresUnvalidatedEntriesBelowSkippedDirectory(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ctx := context.Background()
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	const replacement = "sub/entry-\ufffd.txt"
	dir := newRepo(t, map[string]string{"ok.txt": "ok", "sub/a.txt": "a"}, nil, "")
	if err := os.MkdirAll(filepath.Join(ws, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	entries := map[string]manifestEntry{}
	for name, contents := range map[string]string{"ok.txt": "ok", "sub/a.txt": "a", replacement: "guest created"} {
		if err := os.WriteFile(filepath.Join(ws, name), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(contents))
		entries[name] = manifestEntry{Size: int64(len(contents)), SHA256: hex.EncodeToString(sum[:]), Mode: modeFile}
	}
	// A manifest from an older client has no validation marker.
	body, err := json.Marshal(manifest{Version: manifestVersion, Files: entries})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ws+manifestSuffix, body, 0o644); err != nil {
		t.Fatal(err)
	}
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}

	// Skip sub and force a publication with an unrelated change.
	git(t, dir, "rm", "-r", "-q", "--cached", "sub")
	git(t, dir, "init", "-q", "--template=", "--object-format=sha1", filepath.Join(dir, "sub"))
	if err := os.WriteFile(filepath.Join(dir, "ok.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := c.Sync(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	if res.Uploaded != 1 || res.Deleted != 0 || len(res.Warnings) != 0 {
		t.Fatalf("sync while sub is skipped = %+v", res)
	}
	m := guestManifest(t, ds)
	if !m.PathsValidated || len(m.Files) != 1 || m.Files["ok.txt"].Mode != modeFile {
		t.Fatalf("only the selected file should be tracked: %+v", m)
	}

	// Select sub again without the guest-only path.
	if err := os.RemoveAll(filepath.Join(dir, "sub", ".git")); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "sub")
	res, err = c.Sync(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != 0 || res.Uploaded != 1 || len(res.Warnings) != 0 {
		t.Fatalf("the returning directory must only upload local files: %+v", res)
	}
	if got := readGuest(t, ds, replacement); got != "guest created" {
		t.Fatalf("guest file = %q", got)
	}
	m = guestManifest(t, ds)
	if _, ok := m.Files[replacement]; ok || !m.PathsValidated {
		t.Fatalf("the manifest must exclude the guest-only path: %+v", m)
	}
}

// errCountingContext reports a caller error from Err once it has been called
// more than liveCalls times. It makes the caller's cancellation or deadline
// land after a chosen number of context checks, without timing.
type errCountingContext struct {
	context.Context
	liveCalls int
	err       error
	calls     int
}

func (c *errCountingContext) Err() error {
	c.calls++
	if c.calls > c.liveCalls {
		return c.err
	}
	return nil
}

func TestListLocalFilesCallerContextWinsOverFileError(t *testing.T) {
	t.Parallel()
	dir := newRepo(t, map[string]string{"tracked.txt": "tracked"}, nil, "")

	// A closed root makes every lookup fail with a local filesystem error.
	closedRoot := func(t *testing.T) *os.Root {
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := root.Close(); err != nil {
			t.Fatal(err)
		}
		return root
	}

	// Count the context checks up to the file's lookup. A tracked file that
	// is missing on disk is skipped without reading it, so a scan of it makes
	// exactly those checks, the last at the top of the file's iteration.
	if err := os.Remove(filepath.Join(dir, "tracked.txt")); err != nil {
		t.Fatal(err)
	}
	counting := &errCountingContext{Context: t.Context(), liveCalls: 1 << 30}
	if list, err := listLocalFiles(counting, openTestSyncRoot(t, dir), sandrunv1.GuestOs_GUEST_OS_LINUX); err != nil || len(list.files) != 0 {
		t.Fatalf("scan with a missing file = (%+v, %v), want no files", list, err)
	}
	liveCalls := counting.calls

	t.Run("live context keeps the file error", func(t *testing.T) {
		_, err := listLocalFiles(t.Context(), closedRoot(t), sandrunv1.GuestOs_GUEST_OS_LINUX)
		if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("listLocalFiles error = %v, want the filesystem error", err)
		}
	})

	for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(want.Error(), func(t *testing.T) {
			ctx := &errCountingContext{Context: t.Context(), liveCalls: liveCalls, err: want}
			list, err := listLocalFiles(ctx, closedRoot(t), sandrunv1.GuestOs_GUEST_OS_LINUX)
			if list != nil || err != want {
				t.Fatalf("listLocalFiles = (%+v, %v), want (nil, %v)", list, err, want)
			}
		})
	}
}
