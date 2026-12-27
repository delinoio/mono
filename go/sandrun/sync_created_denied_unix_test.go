// SPDX-License-Identifier: Apache-2.0

//go:build unix

package sandrun

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"connectrpc.com/connect"
)

// TestInspectScriptReportsDeniedLookupAsUnverified runs the POSIX inspect
// command on paths below a directory that the guest user cannot search. Hash
// mode reports them as unverified, existence mode keeps reporting them as
// absent, and the other paths keep their states.
func TestInspectScriptReportsDeniedLookupAsUnverified(t *testing.T) {
	t.Parallel()
	needSearchPermissionChecks(t)
	ws := t.TempDir()
	for _, rel := range []string{"locked/f", "locked/sub/f", "plain/f"} {
		path := filepath.Join(ws, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("plain"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("plain/f", filepath.Join(ws, "link")); err != nil {
		t.Fatal(err)
	}
	denySearch(t, filepath.Join(ws, "locked"))

	got := runInspectScript(t, ws, []string{
		"hlocked/f", "hlocked/sub/f", "hlocked/missing", "elocked/f",
		"hplain/f", "hmissing/f", "hlink",
	}, inspectSha256sum)
	want := []string{
		"unverified", "unverified", "unverified", "absent",
		"file " + digestOf("plain"), "absent", "other",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("inspect results:\n got %q\nwant %q", got, want)
	}
}

// failCreatedSyncBelowDir leaves a created file below a guest directory with
// evidence in the record, removes it locally and returns its path.
func (f *createdFixture) failCreatedSyncBelowDir(t *testing.T, contents string) string {
	t.Helper()
	const rel = "dir/new.txt"
	if err := os.Mkdir(filepath.Join(f.dir, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.setLocal(t, rel, contents)
	f.failManifestWrite()
	f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
	f.requireGuestFile(t, rel, contents)
	f.removeLocal(t, rel)
	return rel
}

// TestSyncKeepsCreatedEvidenceBelowUnsearchableDirectory runs the real inspect
// command on a created file that the guest user cannot look up.
func TestSyncKeepsCreatedEvidenceBelowUnsearchableDirectory(t *testing.T) {
	t.Parallel()
	const (
		first  = "created by the failed sync"
		second = "different content for the same path"
	)

	t.Run("unselected path is kept until the guest can hash it", func(t *testing.T) {
		t.Parallel()
		needSearchPermissionChecks(t)
		f := newCreatedFixture(t)
		rel := f.failCreatedSyncBelowDir(t, first)

		restore := denySearch(t, filepath.Join(f.ws, "dir"))
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Deleted != 0 || res.Uploaded != 0 {
			t.Fatalf("sync = %+v, %v, want no change", res, err)
		}
		f.requireRecordOwns(t, rel, first)

		restore()
		f.requireGuestFile(t, rel, first)
		res, err = f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Deleted != 1 || res.Uploaded != 0 {
			t.Fatalf("retry = %+v, %v, want one deletion", res, err)
		}
		f.requireGuestAbsent(t, rel)
		f.requireNoRecoveryData(t)
	})

	t.Run("selected path with unrecorded content fails before apply", func(t *testing.T) {
		t.Parallel()
		needSearchPermissionChecks(t)
		f := newCreatedFixture(t)
		rel := f.failCreatedSyncBelowDir(t, first)
		f.setLocal(t, rel, second)

		restore := denySearch(t, filepath.Join(f.ws, "dir"))
		f.requireFailedSync(t, f.freshClient(t), connect.CodeFailedPrecondition)
		f.requireRecordOwns(t, rel, first)
		f.requireOnlyRecordRemains(t)

		restore()
		f.requireGuestFile(t, rel, first)
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Uploaded != 1 {
			t.Fatalf("retry = %+v, %v, want one upload", res, err)
		}
		f.requireGuestFile(t, rel, second)
		f.requireNoRecoveryData(t)
	})
}
