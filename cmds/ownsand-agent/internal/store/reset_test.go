// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/fsutil"
)

// confirmedRemovalFixture writes an enrolled state directory whose removal the
// control plane confirmed, with a leftover sandbox entry and a log file.
func confirmedRemovalFixture(t *testing.T) (*Store, string) {
	t.Helper()
	// Open resolves the state directory, so seam the removal with the physical path
	// (macOS resolves /var to /private/var).
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveIdentity(&Identity{DeviceID: "fixture-device", OrganizationID: "fixture-org"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateAgent(func(a *AgentState) error {
		a.APIURL = "http://127.0.0.1:1"
		a.Removal = RemovalRecord{NoticeReceived: true, CleanupDone: true, Confirmed: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent.log"), []byte("log"), 0o600); err != nil {
		t.Fatal(err)
	}
	return st, dir
}

func requireOnlyEnrollmentLock(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != EnrollmentLockFile {
		t.Fatalf("state directory holds %v, want only %s", entries, EnrollmentLockFile)
	}
}

// A failed identity deletion keeps agent.json with the confirmed record and
// still deletes the other entries. The next call finishes the removal.
func TestFinishRemovalKeepsConfirmedRecordWhenIdentityDeletionFails(t *testing.T) {
	st, dir := confirmedRemovalFixture(t)
	identityPath := filepath.Join(dir, IdentityFile)
	restore := SetRemoveAllForTest(func(path string) error {
		if path == identityPath {
			return errors.New("identity is stuck")
		}
		return fsutil.RemoveAll(path)
	})
	t.Cleanup(restore)

	finished, err := st.FinishConfirmedRemoval(context.Background())
	if err == nil || finished {
		t.Fatalf("FinishConfirmedRemoval = %v, %v; want the identity deletion error", finished, err)
	}
	if _, err := st.LoadIdentity(); err != nil {
		t.Fatalf("identity after the failed cleanup: %v", err)
	}
	state, err := st.LoadAgent()
	if err != nil || !state.Removal.Confirmed {
		t.Fatalf("agent record after the failed cleanup: %+v, %v", state, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "agent.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the other entry survived the failed cleanup: %v", err)
	}

	restore()
	finished, err = st.FinishConfirmedRemoval(context.Background())
	if err != nil || !finished {
		t.Fatalf("retry = %v, %v; want a finished removal", finished, err)
	}
	requireOnlyEnrollmentLock(t, dir)
}

// A restart after the identity was deleted and before the record was cleared
// finishes locally.
func TestFinishConfirmedRemovalWithoutIdentity(t *testing.T) {
	st, dir := confirmedRemovalFixture(t)
	if err := st.DeleteIdentity(); err != nil {
		t.Fatal(err)
	}
	finished, err := st.FinishConfirmedRemoval(context.Background())
	if err != nil || !finished {
		t.Fatalf("FinishConfirmedRemoval = %v, %v", finished, err)
	}
	requireOnlyEnrollmentLock(t, dir)
	if finished, err := st.FinishConfirmedRemoval(context.Background()); err != nil || finished {
		t.Fatalf("second FinishConfirmedRemoval = %v, %v; want no work", finished, err)
	}
}

// Records without the confirmation, including the earlier agent versions'
// notice_received and cleanup_done record, keep the confirmation retry.
func TestFinishConfirmedRemovalIgnoresUnconfirmedRecords(t *testing.T) {
	st, dir := confirmedRemovalFixture(t)
	if _, err := st.UpdateAgent(func(a *AgentState) error {
		a.Removal = RemovalRecord{NoticeReceived: true, CleanupDone: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	finished, err := st.FinishConfirmedRemoval(context.Background())
	if err != nil || finished {
		t.Fatalf("FinishConfirmedRemoval = %v, %v; want no work", finished, err)
	}
	for _, name := range []string{IdentityFile, AgentFile, "agent.log"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s was deleted for an unconfirmed removal: %v", name, err)
		}
	}
}

// The final cleanup waits for the enrollment lock, so it cannot delete an
// identity that a concurrent enrollment writes while it holds the lock.
func TestFinishConfirmedRemovalWaitsForEnrollmentLock(t *testing.T) {
	st, dir := confirmedRemovalFixture(t)
	unlock, err := st.LockEnrollment(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if finished, err := st.FinishConfirmedRemoval(ctx); !errors.Is(err, ErrEnrollmentBusy) || finished {
		t.Fatalf("FinishConfirmedRemoval under a held lock = %v, %v", finished, err)
	}
	if _, err := os.Stat(filepath.Join(dir, IdentityFile)); err != nil {
		t.Fatalf("identity deleted without the lock: %v", err)
	}
	unlock()
}

// Standalone reset keeps its best-effort deletion of every entry, including
// agent.json, when one entry fails, and reports the failure.
func TestResetDeletesConfirmedRecordWhenAnotherEntryFails(t *testing.T) {
	st, dir := confirmedRemovalFixture(t)
	log := filepath.Join(dir, "agent.log")
	t.Cleanup(SetRemoveAllForTest(func(path string) error {
		if path == log {
			return errors.New("stuck entry")
		}
		return fsutil.RemoveAll(path)
	}))
	if err := st.Reset(); err == nil {
		t.Fatal("Reset did not report the entry that it could not delete")
	}
	for _, name := range []string{AgentFile, IdentityFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists after Reset: %v", name, err)
		}
	}
}

// The device removal writes the status file again after the local wipe, while
// the confirmation retries: the wipe deletes the file, a later save creates it
// (and, on Windows, status.lock), and the final deletion removes both again so
// that only the enrollment lock file stays.
func TestFinishRemovalDeletesStatusWrittenAfterWipe(t *testing.T) {
	st, dir := confirmedRemovalFixture(t)
	if err := st.SaveStatus("before the wipe"); err != nil {
		t.Fatal(err)
	}
	lock, err := st.LockCleanup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := lock.WipeLocalData(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st.Path(StatusFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("status.json after the wipe: %v, want absent", err)
	}
	// Renewals during the confirmation retries save the file again.
	for _, report := range []string{"after the wipe", "renewed"} {
		if err := st.SaveStatus(report); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := st.LoadStatus(&got); err != nil || got != report {
			t.Fatalf("status.json after the wipe: %q, %v, want %q", got, err, report)
		}
	}
	if err := lock.FinishRemoval(); err != nil {
		t.Fatal(err)
	}
	requireOnlyEnrollmentLock(t, dir)
}
