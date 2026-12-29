// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

const (
	invalidUTF8SkippedRoot = "dir-\xff"
	replacementRuneFile    = "dir-\uFFFD/a.txt"
)

func addInvalidUTF8SkippedRoot(t *testing.T, dir string) {
	t.Helper()
	// Insert the raw path into the index without creating it on disk.
	indexEntry := "160000 0123456789012345678901234567890123456789\t" + invalidUTF8SkippedRoot + "\x00"
	gitWithInput(t, dir, strings.NewReader(indexEntry), "update-index", "-z", "--index-info")
}

func TestSkippedMatcherPreservesInvalidPathComponents(t *testing.T) {
	t.Parallel()
	for _, guest := range []struct {
		osys     sandrunv1.GuestOs
		foldCase bool
	}{
		{osys: sandrunv1.GuestOs_GUEST_OS_LINUX},
		{osys: sandrunv1.GuestOs_GUEST_OS_MACOS, foldCase: true},
		{osys: sandrunv1.GuestOs_GUEST_OS_WINDOWS, foldCase: true},
	} {
		t.Run(guest.osys.String(), func(t *testing.T) {
			t.Parallel()
			isSkipped := skippedMatcher([]string{"Sub", "parent/dir-\xff"}, syncPathKey(guest.osys))
			for _, tc := range []struct {
				path string
				want bool
			}{
				{path: "sub/child-\xff", want: guest.foldCase},
				{path: "parent/dir-\xff/child", want: true},
				{path: "Parent/dir-\xff/child", want: guest.foldCase},
				{path: "parent/dir-\xfe/child", want: false},
				{path: "parent/dir-\uFFFD/child", want: false},
			} {
				if got := isSkipped(tc.path); got != tc.want {
					t.Errorf("isSkipped(%q) = %t, want %t", tc.path, got, tc.want)
				}
			}
		})
	}
}

func TestSyncTracksValidPathBesideInvalidUTF8SkippedRoot(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	dir := newRepo(t, map[string]string{replacementRuneFile: "valid file", "keep.txt": "keep"}, nil, "")
	addInvalidUTF8SkippedRoot(t, dir)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_MACOS)
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	res, err := c.Sync(t.Context(), params)
	if err != nil || res.Uploaded != 2 || !slices.Equal(res.Submodules, []string{invalidUTF8SkippedRoot}) {
		t.Fatalf("sync = %+v, %v, want both files and the invalid skipped root", res, err)
	}
	if got := readGuest(t, ds, replacementRuneFile); got != "valid file" {
		t.Fatalf("guest contents = %q, want valid file", got)
	}
	if got := slices.Sorted(maps.Keys(guestManifest(t, ds).Files)); !slices.Equal(got, []string{replacementRuneFile, "keep.txt"}) {
		t.Fatalf("manifest paths = %q", got)
	}

	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(replacementRuneFile))); err != nil {
		t.Fatal(err)
	}
	res, err = c.Sync(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	if res.Uploaded != 0 || res.Deleted != 1 {
		t.Errorf("sync after local removal = %+v, want one deletion", res)
	}
	if _, err := os.Lstat(filepath.Join(ds.GetWorkspacePath(), filepath.FromSlash(replacementRuneFile))); !os.IsNotExist(err) {
		t.Errorf("removed guest file lookup = %v, want absent", err)
	}
	if got := slices.Sorted(maps.Keys(guestManifest(t, ds).Files)); !slices.Equal(got, []string{"keep.txt"}) {
		t.Fatalf("manifest paths after deletion = %q, want only keep.txt", got)
	}
}

func TestSyncRecoversCreatedFileBesideInvalidUTF8SkippedRoot(t *testing.T) {
	t.Parallel()
	f := newCreatedFixtureFor(t, sandrunv1.GuestOs_GUEST_OS_MACOS)
	addInvalidUTF8SkippedRoot(t, f.dir)
	if err := os.MkdirAll(filepath.Dir(filepath.Join(f.dir, filepath.FromSlash(replacementRuneFile))), 0o755); err != nil {
		t.Fatal(err)
	}
	const contents = "file created before manifest write failed"
	f.setLocal(t, replacementRuneFile, contents)
	f.failManifestWrite()
	f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
	f.requireGuestFile(t, replacementRuneFile, contents)
	if got := f.record(t); !got.owns(replacementRuneFile, digestOf(contents)) {
		t.Fatalf("record = %v, want digest for %q", got, replacementRuneFile)
	}

	f.removeLocal(t, replacementRuneFile)
	res, err := f.freshClient(t).Sync(t.Context(), f.params)
	if err != nil {
		t.Fatal(err)
	}
	if res.Uploaded != 0 || res.Deleted != 1 {
		t.Errorf("retry = %+v, want one recovery deletion", res)
	}
	f.requireNoRecoveryData(t)
	f.requireGuestAbsent(t, replacementRuneFile)
	if got := guestManifest(t, f.ds); !maps.Equal(got.Files, f.before.Files) {
		t.Fatalf("manifest after retry = %+v, want %+v", got.Files, f.before.Files)
	}
}

func TestStalePendingDistinguishesInvalidUTF8SkippedRoots(t *testing.T) {
	t.Parallel()
	local := &localList{skipped: []string{invalidUTF8SkippedRoot, "parent-\xff/nested"}}
	pending := map[string]struct{}{replacementRuneFile: {}, "dir-\uFFFD": {}, "parent-\uFFFD": {}}
	want := []string{"dir-\uFFFD", replacementRuneFile, "parent-\uFFFD"}
	if got := stalePending(local, manifest{}, pending, sandrunv1.GuestOs_GUEST_OS_MACOS); !slices.Equal(got, want) {
		t.Fatalf("stale pending paths = %q, want %q", got, want)
	}
}
