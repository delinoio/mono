// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/fsutil"
)

// confirmedRemovalFixture writes an enrolled state directory whose removal the
// control plane confirmed, with a leftover sandbox entry and a log file.
func confirmedRemovalFixture(t *testing.T) (*Store, string) {
	t.Helper()
	requireTrustedProcess(t)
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
func TestFinishRemovalKeepsConfirmedRecordWhenIdentityDeletionFails(t *testing.T) { //nolint:paralleltest // Not parallel: replaces store.removeAll.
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	st, dir := confirmedRemovalFixture(t)
	unlock, err := st.LockEnrollment(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Release the holder on a fatal assertion too: on Windows an open lock
	// handle blocks the removal of the temporary directory. unlock is
	// idempotent, so the explicit release below stays valid.
	defer unlock()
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

// The final cleanup checks the confirmed record again after the lock wait, so
// an enrollment that replaces the record while the cleanup waits keeps its
// identity and agent record.
func TestFinishConfirmedRemovalRechecksRecordAfterLockWait(t *testing.T) {
	t.Parallel()
	st, dir := confirmedRemovalFixture(t)
	unlock, err := st.LockEnrollment(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Release the holder on a fatal assertion too. unlock is idempotent, so the
	// explicit release below stays valid.
	defer unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	busy := make(chan struct{})
	ctx = WithEnrollmentLockBusyObserver(ctx, func() { close(busy) })
	type result struct {
		finished bool
		err      error
	}
	done := make(chan result, 1)
	go func() {
		finished, err := st.FinishConfirmedRemoval(ctx)
		done <- result{finished, err}
	}()

	// The observer runs after the finalizer read the confirmed record and found
	// the lock busy.
	select {
	case <-busy:
	case <-time.After(5 * time.Second):
		t.Fatal("the finalizer did not report the busy enrollment lock")
	}
	// An enrollment replaces the confirmed record while it holds the lock.
	if _, err := st.UpdateAgent(func(a *AgentState) error {
		a.Removal = RemovalRecord{}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	unlock()

	select {
	case got := <-done:
		if got.err != nil || got.finished {
			t.Fatalf("FinishConfirmedRemoval after the replacement = %v, %v; want no work", got.finished, got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the finalizer did not return after the lock release")
	}
	for _, name := range []string{IdentityFile, AgentFile, "agent.log"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s was deleted after the record was replaced: %v", name, err)
		}
	}
	state, err := st.LoadAgent()
	if err != nil || state.Removal.Confirmed {
		t.Fatalf("agent record after the finalizer: %+v, %v", state, err)
	}
}

// Standalone reset keeps its best-effort deletion of every entry, including
// agent.json, when one entry fails, and reports the failure.
func TestResetDeletesConfirmedRecordWhenAnotherEntryFails(t *testing.T) { //nolint:paralleltest // Not parallel: replaces store.removeAll.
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
	t.Parallel()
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

// recordCaseVariant stores agent.json under the name Agent.json and reports the
// variant path. On a case-insensitive volume it renames the entry, so that the
// directory lists Agent.json while agent.json still resolves to it. A
// case-sensitive volume cannot do that, so the helper emulates it with a hard
// link: both names then resolve to one file, as os.SameFile sees on the real
// volume, and the cleanup's listing hides the canonical name, as the real
// volume lists only the stored spelling. emulated reports the second case, in
// which a deletion of the canonical name leaves the variant name behind.
func recordCaseVariant(t *testing.T, dir string) (variant string, emulated bool) {
	t.Helper()
	canonical := filepath.Join(dir, AgentFile)
	variant = filepath.Join(dir, "Agent.json")
	if err := os.Link(canonical, variant); err == nil {
		orig := readStateDir
		t.Cleanup(func() { readStateDir = orig })
		readStateDir = func(name string) ([]os.DirEntry, error) {
			entries, err := orig(name)
			return slices.DeleteFunc(entries, func(e os.DirEntry) bool { return e.Name() == AgentFile }), err
		}
		return variant, true
	} else if !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	// The volume ignores case, so the link target already exists.
	tmp := filepath.Join(dir, "agent.json.tmp")
	if err := os.Rename(canonical, tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, variant); err != nil {
		t.Fatal(err)
	}
	return variant, false
}

// The record can be stored as Agent.json on a case-insensitive volume while
// the canonical lookup still resolves to it. A failed deletion of another
// entry must leave that record, and a retry deletes it last.
func TestFinishRemovalKeepsCaseVariantRecordWhenAnotherEntryFails(t *testing.T) { //nolint:paralleltest // Not parallel: replaces readStateDir.
	st, dir := confirmedRemovalFixture(t)
	variant, emulated := recordCaseVariant(t, dir)
	identityPath := filepath.Join(dir, IdentityFile)
	var removed []string
	remove := func(path string) error {
		if err := fsutil.RemoveAll(path); err != nil {
			return err
		}
		if emulated && path == filepath.Join(dir, AgentFile) {
			// A case-insensitive volume has one entry for both spellings.
			return fsutil.RemoveAll(variant)
		}
		return nil
	}
	restore := SetRemoveAllForTest(func(path string) error {
		removed = append(removed, filepath.Base(path))
		if path == identityPath {
			return errors.New("identity is stuck")
		}
		return remove(path)
	})
	t.Cleanup(restore)

	finished, err := st.FinishConfirmedRemoval(context.Background())
	if err == nil || finished {
		t.Fatalf("FinishConfirmedRemoval = %v, %v; want the identity deletion error", finished, err)
	}
	for _, name := range removed {
		if name == AgentFile || name == "Agent.json" {
			t.Fatalf("the record was deleted before the failed entry: %v", removed)
		}
	}
	if _, err := os.Lstat(variant); err != nil {
		t.Fatalf("the record entry after the failed cleanup: %v", err)
	}
	state, err := st.LoadAgent()
	if err != nil || !state.Removal.Confirmed {
		t.Fatalf("canonical lookup after the failed cleanup: %+v, %v", state, err)
	}
	if !st.ConfirmedRemoval() {
		t.Fatal("ConfirmedRemoval is false after the failed cleanup")
	}

	removed = nil
	restore()
	t.Cleanup(SetRemoveAllForTest(func(path string) error {
		removed = append(removed, filepath.Base(path))
		return remove(path)
	}))
	finished, err = st.FinishConfirmedRemoval(context.Background())
	if err != nil || !finished {
		t.Fatalf("retry = %v, %v; want a finished removal", finished, err)
	}
	if len(removed) == 0 || removed[len(removed)-1] != AgentFile {
		t.Fatalf("deletion order %v, want the record last", removed)
	}
	requireOnlyEnrollmentLock(t, dir)
}

// On a case-sensitive volume Agent.json is another file than agent.json, so the
// final deletion removes it like any other entry and keeps only agent.json
// until the last step.
func TestFinishRemovalDeletesDistinctCaseVariantOfRecord(t *testing.T) {
	t.Parallel()
	_, dir := confirmedRemovalFixture(t)
	variant := filepath.Join(dir, "Agent.json")
	if err := os.WriteFile(variant, []byte("{}"), 0o600); err != nil {
		if errors.Is(err, os.ErrExist) {
			t.Skip("the volume ignores case")
		}
		t.Fatal(err)
	}
	canonical, err := os.Lstat(filepath.Join(dir, AgentFile))
	if err != nil {
		t.Fatal(err)
	}
	other, err := os.Lstat(variant)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(canonical, other) {
		t.Skip("the volume ignores case")
	}

	if err := deleteContents(dir, AgentFile); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(variant); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the distinct case variant survived: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, AgentFile)); err != nil {
		t.Fatalf("the record after deleting the other entries: %v", err)
	}
}
