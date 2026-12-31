// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// publishTwoSnapshots creates two ready snapshots and returns the ID of the
// one that a test damages, the ID of the one that stays intact, and the
// snapshot directory of the first.
func publishTwoSnapshots(t *testing.T, e *env) (victim, other, victimDir string) {
	t.Helper()
	sandboxID := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	victim, _ = uuidv7.NewString()
	other, _ = uuidv7.NewString()
	for _, id := range []string{victim, other} {
		if _, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: id, SandboxId: sandboxID}); err != nil {
			t.Fatal(err)
		}
	}
	victimDir, err := e.st.SnapshotDir(victim)
	if err != nil {
		t.Fatal(err)
	}
	return victim, other, victimDir
}

func requireUsable(t *testing.T, m *Manager, id string) {
	t.Helper()
	_, release, ok := m.AcquireSnapshot(id)
	if !ok {
		t.Fatalf("snapshot %s is not usable", id)
	}
	release()
	if _, _, ok := m.SnapshotContent(id); !ok {
		t.Fatalf("snapshot %s has no content for an export", id)
	}
}

func requireUnavailable(t *testing.T, m *Manager, id string) {
	t.Helper()
	if _, release, ok := m.AcquireSnapshot(id); ok {
		release()
		t.Fatalf("snapshot %s is acquirable", id)
	}
	if _, _, ok := m.SnapshotContent(id); ok {
		t.Fatalf("snapshot %s is exportable", id)
	}
}

func reportsSnapshot(m *Manager, id string) bool {
	for _, entry := range m.StateReport(1, nil).GetSnapshots() {
		if entry.GetSnapshotId() == id {
			return true
		}
	}
	return false
}

// Intact copies load and stay usable after a restart.
func TestRestartLoadsSnapshotsWithContent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	victim, other, _ := publishTwoSnapshots(t, e)

	e.restart()

	requireUsable(t, e.m, victim)
	requireUsable(t, e.m, other)
}

// A ready record whose content directory is gone must not become usable at
// restart. The copy stays unavailable, stays in the state report so that the
// control plane sends the delete again, survives further restarts, and a
// repeated delete finishes its removal, also after a failed first retry.
func TestReadyRecordWithMissingContentStaysUnavailableAfterRestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	victim, other, victimDir := publishTwoSnapshots(t, e)
	victimContent, _, _ := e.m.SnapshotContent(victim)
	if err := os.RemoveAll(victimContent); err != nil {
		t.Fatal(err)
	}

	for restart := 1; restart <= 2; restart++ {
		e.restart()
		requireUnavailable(t, e.m, victim)
		if !e.m.HasSnapshot(victim) {
			t.Fatalf("restart %d: the unavailable copy is not tracked, so no delete can clean it up", restart)
		}
		if !reportsSnapshot(e.m, victim) {
			t.Fatalf("restart %d: the unavailable copy is missing from the state report", restart)
		}
		requireUsable(t, e.m, other)
		// Loading deletes nothing.
		if _, err := os.Stat(filepath.Join(victimDir, "record.json")); err != nil {
			t.Fatalf("restart %d: record after the load: %v", restart, err)
		}
	}

	// A create that reads the copy and an import are refused or finish the
	// removal; the copy is never handed out.
	fails := true
	e.m.SetSnapshotRemovalHookForTest(func(string) error {
		if fails {
			return errors.New("injected removal failure")
		}
		return nil
	})
	var commandErr *CommandError
	err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: victim})
	if !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("delete with a failing removal = %v, want INTERNAL", err)
	}
	requireUnavailable(t, e.m, victim)
	if !e.m.HasSnapshot(victim) {
		t.Fatal("the copy left the state after a failed removal")
	}

	fails = false
	if err := e.m.DeleteSnapshot(&ownsandv1.DeleteSnapshotCommand{SnapshotId: victim}); err != nil {
		t.Fatalf("retry delete: %v", err)
	}
	if e.m.HasSnapshot(victim) {
		t.Fatal("the copy is still present after the retry")
	}
	if _, err := os.Stat(victimDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("snapshot directory after the retry: %v, want absent", err)
	}
	requireUsable(t, e.m, other)
}

// An import of an ID whose copy lost its content finishes the removal first,
// so the import never writes into a directory that holds a stale record.
func TestImportReplacesReadyRecordWithMissingContent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	victim, _, victimDir := publishTwoSnapshots(t, e)
	victimContent, _, _ := e.m.SnapshotContent(victim)
	if err := os.RemoveAll(victimContent); err != nil {
		t.Fatal(err)
	}
	e.restart()

	if err := e.m.PrepareSnapshotImport(victim); err != nil {
		t.Fatalf("prepare import: %v", err)
	}
	if e.m.HasSnapshot(victim) {
		t.Fatal("the stale copy is still present after the import preparation")
	}
	if _, err := os.Stat(victimDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("snapshot directory after the preparation: %v, want absent", err)
	}
}

// A content directory that cannot be checked for a reason other than absence
// is reported, keeps the copy unavailable, and deletes nothing: the copy may
// be intact and the error transient.
func TestSnapshotContentAccessErrorIsReportedAndDeletesNothing(t *testing.T) { //nolint:paralleltest // Not parallel: replaces statSnapshotContent.
	logs := &bytes.Buffer{}
	e := newEnvWithLogger(t, slog.New(slog.NewTextHandler(logs, nil)))
	victim, other, victimDir := publishTwoSnapshots(t, e)
	victimContent, _, _ := e.m.SnapshotContent(victim)

	orig := statSnapshotContent
	t.Cleanup(func() { statSnapshotContent = orig })
	statSnapshotContent = func(path string) (os.FileInfo, error) {
		if path == victimContent {
			return nil, &fs.PathError{Op: "stat", Path: path, Err: fs.ErrPermission}
		}
		return orig(path)
	}
	e.restart()

	requireUnavailable(t, e.m, victim)
	requireUsable(t, e.m, other)
	if !e.m.HasSnapshot(victim) {
		t.Fatal("the unreadable copy is not tracked")
	}
	for _, name := range []string{"record.json", contentDir} {
		if _, err := os.Stat(filepath.Join(victimDir, name)); err != nil {
			t.Fatalf("%s after the load with an access error: %v", name, err)
		}
	}
	if got := logs.String(); !strings.Contains(got, "cannot be checked") || !strings.Contains(got, victim) || !strings.Contains(got, "permission denied") {
		t.Fatalf("log does not report the access error for the copy:\n%s", got)
	}

	// Once the directory can be read again, the next start loads the copy.
	statSnapshotContent = orig
	e.restart()
	requireUsable(t, e.m, victim)
}
