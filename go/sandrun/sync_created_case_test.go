// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// caseInsensitiveGuest makes the fake guest behave as a guest with a
// case-insensitive volume does. The fake guest uses the host filesystem, which
// is case-sensitive on Linux, so two spellings of one name would name two
// entries. The stand-in makes both commands that name a path resolve it
// case-insensitively:
//
//   - The inspect command reports the entry under the old spelling when asked
//     about the new one, and the other way round.
//   - The apply command removes an entry that a delete-list path names, and
//     replaces an entry that an incoming archive member names, whatever the
//     spelling. A real volume overwrites the existing entry in both cases, so
//     a file that the archive extracts at "A.txt" replaces the file "a.txt".
func caseInsensitiveGuest(t *testing.T) {
	t.Helper()
	const inspectAnchor = "    p=${t#?}\n"
	script := posixScripts[opInspect]
	if strings.Count(script, inspectAnchor) != 1 {
		t.Fatal("the inspect script changed; update the case-insensitive stand-in")
	}
	overrideScript(t, opInspect, strings.Replace(script, inspectAnchor, inspectAnchor+
		`    r=$(find . -ipath "./$p" 2>/dev/null | head -n 1)
    if [ -n "$r" ]; then p=${r#./}; fi
`, 1))

	const (
		deleteStart = `if [ -n "$SANDRUN_SYNC_DELETE_LIST" ]; then`
		deleteEnd   = `sandrun < "$SANDRUN_SYNC_DELETE_LIST"
fi`
		archiveAnchor = `if [ -n "$SANDRUN_SYNC_ARCHIVE" ]; then
  # GNU tar otherwise`
	)
	script = posixScripts[opApply]
	start, end := strings.Index(script, deleteStart), strings.Index(script, deleteEnd)
	if strings.Count(script, deleteStart) != 1 || end < start || strings.Count(script, archiveAnchor) != 1 {
		t.Fatal("the apply script changed; update the case-insensitive stand-in")
	}
	script = script[:start] + `if [ -n "$SANDRUN_SYNC_DELETE_LIST" ]; then
  xargs -0 sh -c 'for p do find . -ipath "./$p" \( -type f -o -type l \) -exec rm -f -- {} +; done' sandrun < "$SANDRUN_SYNC_DELETE_LIST"
fi` + script[end+len(deleteEnd):]
	script = strings.Replace(script, archiveAnchor, `if [ -n "$SANDRUN_SYNC_ARCHIVE" ]; then
  tar -t -f "$SANDRUN_SYNC_ARCHIVE" | while IFS= read -r m; do
    m=${m#./}
    case $m in */|"") continue ;; esac
    find . -ipath "./$m" \( -type f -o -type l \) -exec rm -f -- {} +
  done
  # GNU tar otherwise`, 1)
	overrideScript(t, opApply, script)
}

// guestNames lists the exact names of the entries of the workspace root.
func (f *createdFixture) guestNames(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(f.ws)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names
}

func (f *createdFixture) requireGuestHasName(t *testing.T, name string, want bool) {
	t.Helper()
	if got := slices.Contains(f.guestNames(t), name); got != want {
		t.Fatalf("guest has %q = %t, want %t (entries %v)", name, got, want, f.guestNames(t))
	}
}

// renameLocal moves a local file to another spelling with other contents.
func (f *createdFixture) renameLocal(t *testing.T, from, to, contents string) {
	t.Helper()
	f.removeLocal(t, from)
	f.setLocal(t, to, contents)
}

// TestSyncCreatedRecordSurvivesCaseOnlyRename covers a retry that renames a
// created file by case and changes its bytes, and then fails to publish again.
func TestSyncCreatedRecordSurvivesCaseOnlyRename(t *testing.T) { //nolint:paralleltest // Not parallel: replaces a guest script.
	for _, tc := range []struct{ name, first, second string }{
		{name: "changed contents", first: "first version", second: "second version"},
		{name: "equal contents", first: "same version", second: "same version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCreatedFixtureFor(t, sandrunv1.GuestOs_GUEST_OS_MACOS)
			caseInsensitiveGuest(t)
			f.setLocal(t, "a.txt", tc.first)
			f.failManifestWrite()
			f.requireFailedSync(t, f.c, connect.CodePermissionDenied)

			// The retry renames the file by case and changes its bytes.
			f.renameLocal(t, "a.txt", "A.txt", tc.second)
			f.failManifestWrite()
			f.requireFailedSync(t, f.freshClient(t), connect.CodePermissionDenied)
			f.requireGuestHasName(t, "A.txt", true)
			f.requireGuestHasName(t, "a.txt", false)
			got := f.record(t)
			if !got.owns("a.txt", digestOf(tc.first)) || !got.owns("A.txt", digestOf(tc.second)) {
				t.Fatalf("record after the second failure = %v, want evidence of both versions", got)
			}

			// The caller removes the file locally. The next sync recovers the
			// guest file once.
			f.removeLocal(t, "A.txt")
			res, err := f.freshClient(t).Sync(t.Context(), f.params)
			if err != nil || res.Deleted != 1 || res.Uploaded != 0 {
				t.Fatalf("recovery = %+v, %v, want one deletion", res, err)
			}
			f.requireGuestHasName(t, "A.txt", false)
			f.requireGuestHasName(t, "a.txt", false)
			f.requireGuestFile(t, createdLog, "guest output")
			f.requireNoRecoveryData(t)
		})
	}
}

// TestSyncCreatedRecordKeepsGuestReplacementOfCaseOnlyRename checks that the
// sync claims no content that the record does not own.
func TestSyncCreatedRecordKeepsGuestReplacementOfCaseOnlyRename(t *testing.T) { //nolint:paralleltest // Not parallel: replaces a guest script.
	f := newCreatedFixtureFor(t, sandrunv1.GuestOs_GUEST_OS_MACOS)
	caseInsensitiveGuest(t)
	f.setLocal(t, "a.txt", "first version")
	f.failManifestWrite()
	f.requireFailedSync(t, f.c, connect.CodePermissionDenied)

	// A guest process replaces the file. Its digest matches no record.
	if err := os.WriteFile(filepath.Join(f.ws, "a.txt"), []byte("guest edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.renameLocal(t, "a.txt", "A.txt", "second version")
	f.failManifestWrite()
	f.requireFailedSync(t, f.freshClient(t), connect.CodePermissionDenied)
	got := f.record(t)
	if got.owns("A.txt", digestOf("second version")) || got.owns("a.txt", digestOf("guest edit")) {
		t.Fatalf("record claims content that the failed sync did not create: %v", got)
	}
	if !got.owns("a.txt", digestOf("first version")) {
		t.Fatalf("record lost the earlier evidence: %v", got)
	}
	// The incoming file replaces the guest's entry, as a file that the sync
	// uploads over an unrecorded guest file always does. On a case-insensitive
	// volume "a.txt" and "A.txt" are one entry, so the guest holds the new
	// content under the new spelling and no entry under the old one.
	f.requireGuestHasName(t, "A.txt", true)
	f.requireGuestHasName(t, "a.txt", false)
	f.requireGuestFile(t, "A.txt", "second version")

	// The record owns neither the guest edit nor the replacement, so a sync
	// that no longer selects the file leaves the entry alone.
	f.removeLocal(t, "A.txt")
	res, err := f.freshClient(t).Sync(t.Context(), f.params)
	if err != nil || res.Deleted != 0 || res.Uploaded != 0 {
		t.Fatalf("recovery = %+v, %v, want no deletion", res, err)
	}
	f.requireGuestFile(t, "A.txt", "second version")
}

// TestSyncCreatedRecordKeepsDistinctCaseOnLinuxGuest checks that a
// case-sensitive guest keeps entries that differ by case distinct.
func TestSyncCreatedRecordKeepsDistinctCaseOnLinuxGuest(t *testing.T) {
	t.Parallel()
	f := newCreatedFixture(t)
	f.setLocal(t, "a.txt", "first version")
	f.failManifestWrite()
	f.requireFailedSync(t, f.c, connect.CodePermissionDenied)

	// A guest-only file spells the name differently. It is not ours.
	other := filepath.Join(f.ws, "A.txt")
	if sameFile(t, filepath.Join(f.ws, "a.txt"), other) {
		t.Skip("the host filesystem is case-insensitive")
	}
	if err := os.WriteFile(other, []byte("guest file"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.removeLocal(t, "a.txt")
	res, err := f.freshClient(t).Sync(t.Context(), f.params)
	if err != nil || res.Deleted != 1 {
		t.Fatalf("recovery = %+v, %v, want one deletion", res, err)
	}
	f.requireGuestHasName(t, "a.txt", false)
	f.requireGuestFile(t, "A.txt", "guest file")
}

// TestSyncRejectsUnrecordedOverwriteOfUnverifiedCreatedFileThroughAlias checks
// that the guard against an unrecorded overwrite of a file that the guest
// cannot hash also covers an incoming file that spells the path differently.
// On a case-insensitive guest volume the incoming file replaces that entry.
func TestSyncRejectsUnrecordedOverwriteOfUnverifiedCreatedFileThroughAlias(t *testing.T) { //nolint:paralleltest // Not parallel: replaces a guest script.
	const (
		first  = "first version"
		second = "second version"
	)

	t.Run("unowned digest fails before apply and recovers once the guest can hash", func(t *testing.T) {
		f := newCreatedFixtureFor(t, sandrunv1.GuestOs_GUEST_OS_MACOS)
		caseInsensitiveGuest(t)
		f.setLocal(t, "a.txt", first)
		f.failManifestWrite()
		f.requireFailedSync(t, f.c, connect.CodePermissionDenied)

		f.renameLocal(t, "a.txt", "A.txt", second)
		restore := hideInspectHashes(t)
		// requireFailedSync also checks that the manifest stays unchanged.
		f.requireFailedSync(t, f.freshClient(t), connect.CodeFailedPrecondition)
		if _, err := f.freshClient(t).Sync(t.Context(), f.params); err == nil ||
			!strings.Contains(err.Error(), `"a.txt"`) || !strings.Contains(err.Error(), `"A.txt"`) {
			t.Fatalf("error = %v, want both spellings", err)
		}
		f.requireGuestHasName(t, "a.txt", true)
		f.requireGuestHasName(t, "A.txt", false)
		f.requireGuestFile(t, "a.txt", first)
		f.requireRecordOwns(t, "a.txt", first)
		f.requireOnlyRecordRemains(t)

		// Once the guest hashes again, the sync records both digests, so a
		// second failed publication still leaves evidence for either version.
		restore()
		f.failManifestWrite()
		f.requireFailedSync(t, f.freshClient(t), connect.CodePermissionDenied)
		f.requireGuestFile(t, "A.txt", second)
		if got := f.record(t); !got.owns("a.txt", digestOf(first)) || !got.owns("A.txt", digestOf(second)) {
			t.Fatalf("record = %v, want evidence of both versions", got)
		}
	})

	t.Run("owned digest proceeds", func(t *testing.T) {
		f := newCreatedFixtureFor(t, sandrunv1.GuestOs_GUEST_OS_MACOS)
		caseInsensitiveGuest(t)
		f.setLocal(t, "a.txt", first)
		f.failManifestWrite()
		f.requireFailedSync(t, f.c, connect.CodePermissionDenied)

		f.renameLocal(t, "a.txt", "A.txt", first)
		hideInspectHashes(t)
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Uploaded != 1 {
			t.Fatalf("sync = %+v, %v, want the recorded content to upload", res, err)
		}
		f.requireGuestFile(t, "A.txt", first)
		f.requireGuestHasName(t, "a.txt", false)
	})

	t.Run("digest recorded under the other spelling proceeds", func(t *testing.T) {
		f := newCreatedFixtureFor(t, sandrunv1.GuestOs_GUEST_OS_MACOS)
		caseInsensitiveGuest(t)
		f.setLocal(t, "a.txt", first)
		f.failManifestWrite()
		f.requireFailedSync(t, f.c, connect.CodePermissionDenied)

		f.renameLocal(t, "a.txt", "A.txt", second)
		f.failManifestWrite()
		f.requireFailedSync(t, f.freshClient(t), connect.CodePermissionDenied)
		if got := f.record(t); !got.owns("a.txt", digestOf(first)) || !got.owns("A.txt", digestOf(second)) {
			t.Fatalf("record = %v, want evidence of both versions", got)
		}

		// The local tree selects the old spelling with the digest that the
		// record holds under the other spelling of the same guest entry.
		f.renameLocal(t, "A.txt", "a.txt", second)
		hideInspectHashes(t)
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Uploaded != 1 {
			t.Fatalf("sync = %+v, %v, want the recorded content to upload", res, err)
		}
		f.requireGuestFile(t, "a.txt", second)
		f.requireGuestHasName(t, "A.txt", false)
		f.requireNoRecoveryData(t)
	})

	t.Run("unrecorded digest still fails with both spellings recorded", func(t *testing.T) {
		f := newCreatedFixtureFor(t, sandrunv1.GuestOs_GUEST_OS_MACOS)
		caseInsensitiveGuest(t)
		f.setLocal(t, "a.txt", first)
		f.failManifestWrite()
		f.requireFailedSync(t, f.c, connect.CodePermissionDenied)

		f.renameLocal(t, "a.txt", "A.txt", second)
		f.failManifestWrite()
		f.requireFailedSync(t, f.freshClient(t), connect.CodePermissionDenied)

		f.renameLocal(t, "A.txt", "a.txt", "third version")
		hideInspectHashes(t)
		f.requireFailedSync(t, f.freshClient(t), connect.CodeFailedPrecondition)
		f.requireGuestHasName(t, "A.txt", true)
		f.requireGuestHasName(t, "a.txt", false)
		f.requireGuestFile(t, "A.txt", second)
		got := f.record(t)
		if !got.owns("a.txt", digestOf(first)) || !got.owns("A.txt", digestOf(second)) {
			t.Fatalf("record = %v, want evidence of both versions", got)
		}
		f.requireOnlyRecordRemains(t)
	})

	t.Run("case-sensitive guest does not borrow another spelling's digest", func(t *testing.T) {
		f := newCreatedFixture(t)
		f.setLocal(t, "a.txt", first)
		f.failManifestWrite()
		f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
		if _, err := os.Lstat(filepath.Join(f.ws, "A.txt")); err == nil {
			t.Skip("the host filesystem is case-insensitive")
		}

		f.setLocal(t, "A.txt", second)
		f.failManifestWrite()
		f.requireFailedSync(t, f.freshClient(t), connect.CodePermissionDenied)
		if got := f.record(t); !got.owns("a.txt", digestOf(first)) || !got.owns("A.txt", digestOf(second)) {
			t.Fatalf("record = %v, want evidence of both spellings", got)
		}

		// The local a.txt content matches the digest recorded only under A.txt.
		f.setLocal(t, "a.txt", second)
		hideInspectHashes(t)
		f.requireFailedSync(t, f.freshClient(t), connect.CodeFailedPrecondition)
		f.requireGuestFile(t, "a.txt", first)
		f.requireGuestFile(t, "A.txt", second)
		got := f.record(t)
		if !got.owns("a.txt", digestOf(first)) || !got.owns("A.txt", digestOf(second)) {
			t.Fatalf("record = %v, want evidence of both spellings", got)
		}
		f.requireOnlyRecordRemains(t)
	})

	t.Run("case-sensitive macOS volume keeps recovery ownership of the overwritten spelling", func(t *testing.T) {
		f := newCreatedFixtureFor(t, sandrunv1.GuestOs_GUEST_OS_MACOS)
		if err := os.WriteFile(filepath.Join(f.ws, "a.txt"), []byte(first), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(f.ws, "A.txt")); err == nil {
			t.Skip("the host filesystem is case-insensitive")
		}
		if err := os.WriteFile(filepath.Join(f.ws, "A.txt"), []byte(second), 0o644); err != nil {
			t.Fatal(err)
		}
		record := createdRecord{}
		record.add("a.txt", digestOf(first))
		record.add("A.txt", digestOf(second))
		if err := os.WriteFile(f.ws+createdFilesSuffix, record.encode(), 0o644); err != nil {
			t.Fatal(err)
		}

		// The local tree selects a.txt with the digest recorded only under
		// the distinct A.txt while the guest cannot hash either spelling.
		f.setLocal(t, "a.txt", second)
		restore := hideInspectHashes(t)
		f.failManifestWrite()
		f.requireFailedSync(t, f.freshClient(t), connect.CodePermissionDenied)
		f.requireGuestFile(t, "a.txt", second)
		f.requireGuestFile(t, "A.txt", second)
		got := f.record(t)
		if !got.owns("a.txt", digestOf(second)) {
			t.Fatalf("record = %v, want the overwritten a.txt to own %q", got, second)
		}

		// Once the guest hashes again, recovery removes the file that the
		// failed sync wrote.
		restore()
		f.removeLocal(t, "a.txt")
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Deleted != 1 {
			t.Fatalf("recovery = %+v, %v, want one deletion", res, err)
		}
		f.requireGuestHasName(t, "a.txt", false)
		f.requireGuestHasName(t, "A.txt", false)
	})

	t.Run("case-sensitive guest keeps the distinct entry", func(t *testing.T) {
		f := newCreatedFixture(t)
		f.setLocal(t, "a.txt", first)
		f.failManifestWrite()
		f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
		if _, err := os.Lstat(filepath.Join(f.ws, "A.txt")); err == nil {
			t.Skip("the host filesystem is case-insensitive")
		}

		f.renameLocal(t, "a.txt", "A.txt", second)
		hideInspectHashes(t)
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Uploaded != 1 {
			t.Fatalf("sync = %+v, %v, want the distinct file to upload", res, err)
		}
		f.requireGuestFile(t, "a.txt", first)
		f.requireGuestFile(t, "A.txt", second)
		f.requireRecordOwns(t, "a.txt", first)
	})
}
