// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"golang.org/x/text/unicode/norm"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Not parallel: these tests replace entries of the package-level posixScripts
// map, which every guest command reads, like failApply does.

const (
	lockWarningText   = "the guest could not release the sync lock; the next sync may need force"
	recordWarningText = "the guest could not remove the sync created-file record; the next sync reconciles it again"
)

// overrideScript replaces a POSIX guest script until the test ends.
func overrideScript(t *testing.T, op guestOp, script string) (restore func()) {
	t.Helper()
	saved := posixScripts[op]
	posixScripts[op] = script
	restore = func() { posixScripts[op] = saved }
	t.Cleanup(restore)
	return restore
}

func TestInspectGuestRejectsManyUnexpectedResults(t *testing.T) { //nolint:paralleltest // Not parallel: replaces a package-level guest script.
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	s := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	syncID := "allocation"
	result := guestSibling(s, ".sandrun-sync-"+syncID+".inspected")
	if err := os.WriteFile(result, []byte(strings.Repeat("\n", 1<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	overrideScript(t, opInspect, "exit 0")
	_, _, err := c.inspectGuest(t.Context(), s, syncID, []string{"one.txt"}, nil, map[string]string{}, 2<<20)
	if connect.CodeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), "1048576 results for 1 paths") {
		t.Fatalf("inspectGuest error = %v, want internal result count mismatch", err)
	}
}

// hideInspectHashes makes the inspect command report every listed path as
// unverified, as a guest does when it cannot hash the file.
func hideInspectHashes(t *testing.T) (restore func()) {
	t.Helper()
	return overrideScript(t, opInspect, `set -e
: > "$SANDRUN_SYNC_INSPECT_RESULT"
n=$(tr -cd '\000' < "$SANDRUN_SYNC_INSPECT_LIST" | wc -c)
i=0
while [ "$i" -lt "$n" ]; do
  printf "unverified\n" >> "$SANDRUN_SYNC_INSPECT_RESULT"
  i=$((i + 1))
done`)
}

// withCleanupStatus runs the real cleanup command and then reports status.
func withCleanupStatus(t *testing.T, status int) {
	t.Helper()
	overrideScript(t, opCleanup, fmt.Sprintf("(%s)\nexit %d", posixScripts[opCleanup], status))
}

// failCreatedSync leaves new.txt in the guest with evidence in the record.
func (f *createdFixture) failCreatedSync(t *testing.T) {
	t.Helper()
	f.setLocal(t, createdNew, "created by the failed sync")
	f.failManifestWrite()
	f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
	f.requireGuestFile(t, createdNew, "created by the failed sync")
	f.removeLocal(t, createdNew)
}

func (f *createdFixture) requireRecordOwns(t *testing.T, rel, contents string) {
	t.Helper()
	if got := f.record(t); !got.owns(rel, digestOf(contents)) || len(got) != 1 {
		t.Fatalf("record = %v, want only the digest of %q at %s", got, contents, rel)
	}
}

func TestSyncKeepsUnresolvedEvidenceOnEmptyPlan(t *testing.T) { //nolint:paralleltest // Not parallel: replaces a guest script.
	t.Run("retry recovers after the guest can hash the file", func(t *testing.T) {
		f := newCreatedFixture(t)
		f.failCreatedSync(t)

		restore := hideInspectHashes(t)
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Deleted != 0 || res.Uploaded != 0 || len(res.Warnings) != 0 {
			t.Fatalf("unverified sync = %+v, %v", res, err)
		}
		f.requireGuestFile(t, createdNew, "created by the failed sync")
		f.requireRecordOwns(t, createdNew, "created by the failed sync")
		if _, err := os.Lstat(f.ws + lockSuffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("lock stat error = %v, want not exist", err)
		}

		restore()
		res, err = f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Deleted != 1 || res.Uploaded != 0 {
			t.Fatalf("retry = %+v, %v, want one deletion", res, err)
		}
		f.requireGuestAbsent(t, createdNew)
		f.requireGuestFile(t, createdLog, "guest output")
		f.requireNoRecoveryData(t)
	})

	t.Run("different content is preserved and the record clears", func(t *testing.T) {
		f := newCreatedFixture(t)
		f.failCreatedSync(t)

		restore := hideInspectHashes(t)
		if _, err := f.freshClient(t).Sync(t.Context(), f.params); err != nil {
			t.Fatal(err)
		}
		f.requireRecordOwns(t, createdNew, "created by the failed sync")

		if err := os.WriteFile(filepath.Join(f.ws, createdNew), []byte("guest replacement"), 0o644); err != nil {
			t.Fatal(err)
		}
		restore()
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Deleted != 0 || res.Uploaded != 0 {
			t.Fatalf("retry = %+v, %v", res, err)
		}
		f.requireGuestFile(t, createdNew, "guest replacement")
		f.requireNoRecoveryData(t)
	})

	t.Run("resolved entries leave the record", func(t *testing.T) {
		f := newCreatedFixture(t)
		f.setLocal(t, createdNew, "created by the failed sync")
		f.setLocal(t, createdLog+".new", "second file")
		f.failManifestWrite()
		f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
		f.removeLocal(t, createdNew)
		f.removeLocal(t, createdLog+".new")
		// The guest lost the second file, so its entry resolves.
		if err := os.Remove(filepath.Join(f.ws, createdLog+".new")); err != nil {
			t.Fatal(err)
		}
		// Only the first path stays unverified: the stub reports the sorted
		// inspect list, and the absent file is first.
		overrideScript(t, opInspect, `set -e
: > "$SANDRUN_SYNC_INSPECT_RESULT"
printf "absent\nunverified\n" >> "$SANDRUN_SYNC_INSPECT_RESULT"`)
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Deleted != 0 {
			t.Fatalf("sync = %+v, %v", res, err)
		}
		f.requireRecordOwns(t, createdNew, "created by the failed sync")
	})
}

func TestSyncKeepsUnresolvedEvidenceAfterManifestPublication(t *testing.T) { //nolint:paralleltest // Not parallel: replaces a guest script.
	f := newCreatedFixture(t)
	f.failCreatedSync(t)

	// An unrelated local update publishes a manifest without the created path.
	f.setLocal(t, createdTracked, "beta")
	restore := hideInspectHashes(t)
	res, err := f.freshClient(t).Sync(t.Context(), f.params)
	if err != nil || res.Uploaded != 1 || res.Deleted != 0 || len(res.Warnings) != 0 {
		t.Fatalf("publishing sync = %+v, %v", res, err)
	}
	f.requireGuestFile(t, createdTracked, "beta")
	f.requireGuestFile(t, createdNew, "created by the failed sync")
	f.requireRecordOwns(t, createdNew, "created by the failed sync")
	if _, err := os.Lstat(f.ws + lockSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock stat error = %v, want not exist", err)
	}

	restore()
	res, err = f.freshClient(t).Sync(t.Context(), f.params)
	if err != nil || res.Deleted != 1 || len(res.Warnings) != 0 {
		t.Fatalf("retry = %+v, %v, want one deletion", res, err)
	}
	f.requireGuestAbsent(t, createdNew)
	f.requireGuestFile(t, createdTracked, "beta")
	f.requireNoRecoveryData(t)
}

func TestSyncReportsCleanupStatusOfUnchangedSync(t *testing.T) { //nolint:paralleltest // Not parallel: replaces a guest script.
	for _, tc := range []struct {
		name   string
		status int
		want   []string
	}{
		{name: "released", status: 0},
		{name: "record removal failed", status: exitPendingCleanupFailed, want: []string{recordWarningText}},
		{name: "lock release failed", status: 1, want: []string{lockWarningText}},
		{name: "both failed", status: 1 | exitPendingCleanupFailed, want: []string{lockWarningText, recordWarningText}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCreatedFixture(t)
			f.failCreatedSync(t)
			// The guest lost the file, so the entry resolves and the sync
			// asks the cleanup command to remove the record.
			if err := os.Remove(filepath.Join(f.ws, createdNew)); err != nil {
				t.Fatal(err)
			}
			withCleanupStatus(t, tc.status)
			res, err := f.freshClient(t).Sync(t.Context(), f.params)
			if err != nil || res.Deleted != 0 || res.Uploaded != 0 {
				t.Fatalf("sync = %+v, %v", res, err)
			}
			if !slices.Equal(res.Warnings, tc.want) {
				t.Fatalf("warnings = %q, want %q", res.Warnings, tc.want)
			}
		})
	}

	t.Run("cleanup call failed", func(t *testing.T) {
		f := newCreatedFixture(t)
		f.failCreatedSync(t)
		if err := os.Remove(filepath.Join(f.ws, createdNew)); err != nil {
			t.Fatal(err)
		}
		// The inspect command is the last command before the cleanup command.
		f.srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
			if req.GetEnv()[guestEnvInspectWorkspace] == f.ws {
				f.srv.Fail(execProc, connect.NewError(connect.CodePermissionDenied, errors.New("cleanup denied")))
			}
		}
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		f.srv.BeforeExec = nil
		if err != nil {
			t.Fatalf("sync = %+v, %v", res, err)
		}
		if want := []string{lockWarningText, recordWarningText}; !slices.Equal(res.Warnings, want) {
			t.Fatalf("warnings = %q, want %q", res.Warnings, want)
		}
	})

	t.Run("no record to remove", func(t *testing.T) {
		f := newCreatedFixture(t)
		withCleanupStatus(t, exitPendingCleanupFailed)
		res, err := f.c.Sync(t.Context(), f.params)
		if err != nil || len(res.Warnings) != 0 {
			t.Fatalf("sync = %+v, %v, want no record warning", res, err)
		}
	})
}

// reportInspectedDigest makes the inspect command report every listed path as
// a regular file with digest, as a case-insensitive guest volume does for a
// spelling that resolves to a tracked file.
func reportInspectedDigest(t *testing.T, digest string) {
	t.Helper()
	overrideScript(t, opInspect, fmt.Sprintf(`set -e
: > "$SANDRUN_SYNC_INSPECT_RESULT"
n=$(tr -cd '\000' < "$SANDRUN_SYNC_INSPECT_LIST" | wc -c)
i=0
while [ "$i" -lt "$n" ]; do
  printf "file %s\n" >> "$SANDRUN_SYNC_INSPECT_RESULT"
  i=$((i + 1))
done`, digest))
}

func TestSyncDropsCreatedEvidenceOfTrackedAlias(t *testing.T) { //nolint:paralleltest // Not parallel: replaces a guest script.
	const contents = "alpha"
	for _, tc := range []struct {
		name     string
		os       sandrunv1.GuestOs
		recorded string
		// normalizationAlias makes the test record the opposite Unicode
		// normalization form of the staged spelling, whichever form Git stores.
		normalizationAlias bool
		inspected          string // digest the stubbed inspect reports; empty keeps the real command
		wantDelete         int
		wantFile           bool // the tracked file stays in the guest
	}{
		{name: "macos alias", os: sandrunv1.GuestOs_GUEST_OS_MACOS, recorded: "A.txt", inspected: digestOf(contents), wantFile: true},
		{name: "macos normalization alias", os: sandrunv1.GuestOs_GUEST_OS_MACOS, recorded: composedPath + ".txt", normalizationAlias: true, inspected: digestOf(contents), wantFile: true},
		{name: "exact spelling", os: sandrunv1.GuestOs_GUEST_OS_MACOS, recorded: "a.txt", inspected: digestOf(contents), wantFile: true},
		{name: "digest mismatch", os: sandrunv1.GuestOs_GUEST_OS_MACOS, recorded: "A.txt", inspected: digestOf("other"), wantFile: true},
		{name: "linux distinct file", os: sandrunv1.GuestOs_GUEST_OS_LINUX, recorded: "A.txt", wantDelete: 1, wantFile: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			needPOSIX(t)
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, tc.os)
			tracked := "a.txt"
			if tc.normalizationAlias {
				tracked = decomposedPath + ".txt"
			}
			dir := newRepo(t, map[string]string{tracked: contents}, nil, "")
			if tc.normalizationAlias {
				// Git on macOS can precompose the name before it stores it in
				// the index, so read the staged spelling and record the other
				// normalization form. Otherwise the record would match the
				// tracked name exactly and the case would not test normalization.
				tracked = strings.TrimSuffix(git(t, dir, "ls-files", "-z", "--cached"), "\x00")
				if norm.NFC.IsNormalString(tracked) {
					tc.recorded = norm.NFD.String(tracked)
				} else {
					tc.recorded = norm.NFC.String(tracked)
				}
				if tracked == tc.recorded || norm.NFC.String(tracked) != norm.NFC.String(tc.recorded) {
					t.Fatalf("tracked %+q and recorded %+q must differ bytewise and share one NFC form", tracked, tc.recorded)
				}
			}
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			ws := ds.GetWorkspacePath()
			if tc.os == sandrunv1.GuestOs_GUEST_OS_LINUX {
				// A case-sensitive guest holds a distinct file with the recorded
				// digest. The fake guest is the host filesystem, so on a
				// case-insensitive host (macOS, Windows) a case-only spelling
				// would be the tracked file itself; use a different name there.
				if sameFile(t, filepath.Join(ws, "a.txt"), filepath.Join(ws, "A.txt")) {
					tc.recorded = "b.txt"
				}
				if err := os.WriteFile(filepath.Join(ws, tc.recorded), []byte(contents), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			record := createdRecord{}
			record.add(tc.recorded, digestOf(contents))
			if err := os.WriteFile(ws+createdFilesSuffix, record.encode(), 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.inspected != "" {
				reportInspectedDigest(t, tc.inspected)
			}
			res, err := c.Sync(t.Context(), params)
			if err != nil || res.Deleted != tc.wantDelete || res.Uploaded != 0 || len(res.Warnings) != 0 {
				t.Fatalf("sync = %+v, %v, want %d deletions", res, err, tc.wantDelete)
			}
			if got := readGuest(t, ds, tracked); got != contents {
				t.Fatalf("tracked file = %q, want %q", got, contents)
			}
			if _, err := os.Lstat(ws + createdFilesSuffix); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("created-file record stat error = %v, want not exist", err)
			}
			if tc.wantDelete == 1 {
				if _, err := os.Lstat(filepath.Join(ws, tc.recorded)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("distinct file stat error = %v, want not exist", err)
				}
			}
		})
	}
}

// sameFile reports whether two spellings resolve to one existing file, which
// is how a case-insensitive host filesystem treats a case-only difference.
func sameFile(t *testing.T, a, b string) bool {
	t.Helper()
	ia, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	ib, err := os.Stat(b)
	return err == nil && os.SameFile(ia, ib)
}

// requireOnlyRecordRemains checks that a failed sync released the lock, left
// no temporary input and kept only the created-file record.
func (f *createdFixture) requireOnlyRecordRemains(t *testing.T) {
	t.Helper()
	want := []string{filepath.Base(f.ws) + createdFilesSuffix}
	var got []string
	for _, m := range artifactsBeside(t, f.ws, ".sandrun-sync-") {
		got = append(got, filepath.Base(m))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("artifacts = %v, want %v", got, want)
	}
	if _, err := os.Lstat(f.ws + lockSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock stat error = %v, want not exist", err)
	}
}

func TestSyncRejectsUnrecordedOverwriteOfUnverifiedCreatedFile(t *testing.T) { //nolint:paralleltest // Not parallel: replaces a guest script.
	const (
		first  = "created by the failed sync"
		second = "different content for the same path"
	)

	t.Run("fails before apply and recovers once the guest can hash", func(t *testing.T) {
		f := newCreatedFixture(t)
		f.failCreatedSync(t)
		f.setLocal(t, createdNew, second)

		restore := hideInspectHashes(t)
		execs := f.srv.Calls(execProc)
		f.requireFailedSync(t, f.freshClient(t), connect.CodeFailedPrecondition)
		// The lock and the inspect command ran, and the guest file stayed.
		if got := f.srv.Calls(execProc) - execs; got != 3 {
			t.Fatalf("failed sync ran %d guest commands, want lock, inspect and cleanup", got)
		}
		f.requireGuestFile(t, createdNew, first)
		f.requireRecordOwns(t, createdNew, first)
		f.requireOnlyRecordRemains(t)

		// Once the guest hashes again, the sync records both digests, so a
		// second failed publication still leaves evidence for either version.
		restore()
		f.failManifestWrite()
		f.requireFailedSync(t, f.freshClient(t), connect.CodePermissionDenied)
		f.requireGuestFile(t, createdNew, second)
		if got := f.record(t); !got.owns(createdNew, digestOf(first)) || !got.owns(createdNew, digestOf(second)) || len(got) != 1 {
			t.Fatalf("record = %v, want both digests at %s", got, createdNew)
		}

		f.removeLocal(t, createdNew)
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Deleted != 1 || res.Uploaded != 0 {
			t.Fatalf("retry = %+v, %v, want one deletion", res, err)
		}
		f.requireGuestAbsent(t, createdNew)
		f.requireGuestFile(t, createdLog, "guest output")
		f.requireNoRecoveryData(t)
	})

	t.Run("already recorded digest proceeds", func(t *testing.T) {
		f := newCreatedFixture(t)
		f.failCreatedSync(t)
		f.setLocal(t, createdNew, first)

		restore := hideInspectHashes(t)
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Uploaded != 1 {
			t.Fatalf("sync = %+v, %v, want the recorded content to upload", res, err)
		}
		f.requireGuestFile(t, createdNew, first)
		restore()
		if got := guestManifest(t, f.ds); got.Files[createdNew].SHA256 != digestOf(first) {
			t.Fatalf("manifest entry = %+v, want the uploaded content", got.Files[createdNew])
		}
		f.requireNoRecoveryData(t)
	})

	t.Run("unrelated update proceeds", func(t *testing.T) {
		f := newCreatedFixture(t)
		f.failCreatedSync(t)
		// The local tree does not select the unverified path, so apply never
		// overwrites it.
		f.setLocal(t, createdTracked, "beta")

		hideInspectHashes(t)
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Uploaded != 1 {
			t.Fatalf("sync = %+v, %v", res, err)
		}
		f.requireGuestFile(t, createdTracked, "beta")
		f.requireGuestFile(t, createdNew, first)
		f.requireRecordOwns(t, createdNew, first)
	})

	t.Run("pending update of a tracked path proceeds", func(t *testing.T) {
		f := newCreatedFixture(t)
		// A failed update of a tracked file leaves a pending-update entry;
		// the unverified path belongs to another earlier failed sync.
		f.setLocal(t, createdNew, first)
		f.setLocal(t, createdTracked, "beta")
		f.failManifestWrite()
		f.requireFailedSync(t, f.c, connect.CodePermissionDenied)
		f.removeLocal(t, createdNew)

		hideInspectHashes(t)
		res, err := f.freshClient(t).Sync(t.Context(), f.params)
		if err != nil || res.Deleted != 0 {
			t.Fatalf("sync = %+v, %v", res, err)
		}
		f.requireGuestFile(t, createdTracked, "beta")
		f.requireGuestFile(t, createdNew, first)
		f.requireRecordOwns(t, createdNew, first)
	})
}
