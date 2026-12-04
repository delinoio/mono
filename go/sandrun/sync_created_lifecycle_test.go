// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Not parallel: these tests replace entries of the package-level posixScripts
// map, which every guest command reads, like failApply does. The package is
// outside the paralleltest scope of the repository lint configuration.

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
