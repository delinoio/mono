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

// caseInsensitiveInspect makes the inspect command resolve each path
// case-insensitively, as the command does on a case-insensitive guest volume.
// The fake guest uses the host filesystem, which is case-sensitive on Linux.
// The apply command needs no stand-in: it deletes the old spelling before it
// creates the new one, so the result is the same on both kinds of volume.
func caseInsensitiveInspect(t *testing.T) {
	t.Helper()
	const anchor = "    p=${t#?}\n"
	script := posixScripts[opInspect]
	if strings.Count(script, anchor) != 1 {
		t.Fatal("the inspect script changed; update the case-insensitive stand-in")
	}
	overrideScript(t, opInspect, strings.Replace(script, anchor, anchor+
		`    r=$(find . -ipath "./$p" 2>/dev/null | head -n 1)
    if [ -n "$r" ]; then p=${r#./}; fi
`, 1))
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
			caseInsensitiveInspect(t)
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
	caseInsensitiveInspect(t)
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
	f.requireGuestFile(t, "a.txt", "guest edit")
}

// TestSyncCreatedRecordKeepsDistinctCaseOnLinuxGuest checks that a
// case-sensitive guest keeps entries that differ by case distinct.
func TestSyncCreatedRecordKeepsDistinctCaseOnLinuxGuest(t *testing.T) {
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
