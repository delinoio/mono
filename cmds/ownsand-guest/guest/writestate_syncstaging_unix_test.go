// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// stagingSyncModel replaces the destination directory flush and the record
// removal of a test server. It orders the operations and replays a power loss
// in which the state volume commits the record deletion at once and the
// destination volume commits the unlink only at its flush.
type stagingSyncModel struct {
	t      *testing.T
	dest   string
	seed   string
	stage  string
	events []string
	// fail is the error that the next flushes of the destination return.
	fail error
	// stagePresent reports whether the staging name existed at the last flush.
	stagePresent bool
	// durable reports that the destination volume holds the staging unlink.
	durable bool
}

func newStagingSyncModel(t *testing.T, dest, stage string) *stagingSyncModel {
	t.Helper()
	m := &stagingSyncModel{t: t, dest: dest, stage: stage}
	original := syncStagingDirectory
	t.Cleanup(func() { syncStagingDirectory = original })
	syncStagingDirectory = func(d *os.File) error {
		got, err := d.Stat()
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.Stat(m.dest)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(got, want) {
			t.Fatal("the flush ran on a directory other than the destination directory")
		}
		m.events = append(m.events, "sync")
		if m.seed != "" && !exists(t, m.seed) {
			t.Fatal("the seed was released before the destination flush")
		}
		m.stagePresent = exists(t, m.stage)
		if m.fail != nil {
			return m.fail
		}
		m.durable = true
		return nil
	}
	return m
}

// watchRecordRemoval wraps the record remover of h. Replaying a power loss
// right after the record deletion must not leave the staging entry behind.
func (m *stagingSyncModel) watchRecordRemoval(h *harness) {
	m.t.Helper()
	remove := h.srv.writes.removeRecord
	h.srv.writes.removeRecord = func(path string) error {
		m.events = append(m.events, "record-remove")
		if !m.durable {
			m.t.Fatal("the record was removed before the destination directory was flushed")
		}
		if m.seed != "" && exists(m.t, m.seed) {
			m.t.Fatal("the seed was still present when the record was removed")
		}
		return remove(path)
	}
}

func syncModelFixture(t *testing.T) (h *harness, dest string, req *ownsandv1.WriteFileRequest, model *stagingSyncModel) {
	t.Helper()
	h = newHarness(t, nil)
	releaseOnCleanup(t, h)
	dest = t.TempDir()
	req = writePartialTo(t, h, filepath.Join(dest, "target"))
	stage := tempPath(req.GetPath(), req.GetWriteId())
	if !exists(t, stage) {
		t.Fatal("staging link was not created")
	}
	model = newStagingSyncModel(t, dest, stage)
	h.srv.writes.mu.Lock()
	entry := h.srv.writes.entries[req.GetWriteId()]
	model.seed = entry.reservation.file()
	h.srv.writes.mu.Unlock()
	return h, dest, req, model
}

func assertTargetBytes(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("file %s = %q, %v; want %q", filepath.Base(path), got, err, want)
	}
}

// Ordinary expiry flushes the destination directory after the unlink and
// before it releases the seed or removes the record.
func TestWriteExpiryFlushesDestinationBeforeReleasingRecord(t *testing.T) { //nolint:paralleltest // Replaces syncStagingDirectory.
	h, _, req, model := syncModelFixture(t)
	model.watchRecordRemoval(h)

	h.clock.Advance(OperationRetention)
	h.srv.Sweep()

	if want := []string{"sync", "record-remove"}; !slices.Equal(model.events, want) {
		t.Fatalf("operation order = %v, want %v", model.events, want)
	}
	if model.stagePresent {
		t.Fatal("the staging name was still present at the flush")
	}
	if names := recordFiles(t, h); len(names) != 0 {
		t.Fatalf("write records after expiry = %v", names)
	}
	if exists(t, model.seed) || exists(t, model.stage) {
		t.Fatal("the seed or the staging name survived expiry")
	}
	assertTargetBytes(t, req.GetPath(), "old")
}

// A flush that fails after the unlink keeps the record and the seed, the
// expired ID keeps answering not_found, and a later sweep completes the cleanup.
func TestWriteExpiryFlushFailureKeepsRecordUntilRetry(t *testing.T) { //nolint:paralleltest // Replaces syncStagingDirectory.
	h, _, req, model := syncModelFixture(t)
	model.watchRecordRemoval(h)
	model.fail = syscall.EIO

	h.clock.Advance(OperationRetention)
	h.srv.Sweep()

	if names := recordFiles(t, h); len(names) != 1 {
		t.Fatalf("write records after the failed flush = %v", names)
	}
	if !exists(t, model.seed) {
		t.Fatal("the seed was released after a failed flush")
	}
	if slices.Contains(model.events, "record-remove") {
		t.Fatal("the record was removed after a failed flush")
	}
	chunk := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: req.GetWriteId(), Path: req.GetPath(), BindingSalt: make([]byte, 32), Offset: 7, Data: []byte("x")}
	if _, errd := h.write(chunk); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("write after the failed cleanup = %v, want not_found", errd)
	}

	model.fail = nil
	h.srv.Sweep()

	if names := recordFiles(t, h); len(names) != 0 {
		t.Fatalf("write records after the retry = %v", names)
	}
	if exists(t, model.seed) {
		t.Fatal("the seed stayed after the retry")
	}
	if want := []string{"sync", "sync", "record-remove"}; !slices.Equal(model.events, want) {
		t.Fatalf("operation order = %v, want %v", model.events, want)
	}
	assertTargetBytes(t, req.GetPath(), "old")
}

// A helper that restarts while the unlink is visible but its flush failed
// repeats the flush before it retires the record.
func TestWriteRestartRepeatsFlushBeforeRetiringRecord(t *testing.T) { //nolint:paralleltest // Replaces syncStagingDirectory.
	h, _, req, model := syncModelFixture(t)
	model.fail = syscall.EIO

	h.clock.Advance(OperationRetention)
	h.srv.Sweep()
	if names := recordFiles(t, h); len(names) != 1 {
		t.Fatalf("write records after the failed flush = %v", names)
	}

	// The restarted helper still fails its first flush at startup.
	h2 := restart(t, h, nil)
	if names := recordFiles(t, h2); len(names) != 1 || !exists(t, model.seed) {
		t.Fatalf("record or seed lost at startup with a failing flush: %v", names)
	}
	model.watchRecordRemoval(h2)
	model.fail = nil
	h2.srv.Sweep()

	if names := recordFiles(t, h2); len(names) != 0 {
		t.Fatalf("write records after the restart retry = %v", names)
	}
	if exists(t, model.seed) {
		t.Fatal("the seed stayed after the restart retry")
	}
	if n := len(model.events); n < 2 || model.events[n-2] != "sync" || model.events[n-1] != "record-remove" {
		t.Fatalf("operation order = %v, want a flush before the record removal", model.events)
	}
	assertTargetBytes(t, req.GetPath(), "old")
}

// When only the state side rolled back, the unlink is durable and a record
// without its staging entry remains. Startup flushes the existing directory
// and retires the record.
func TestWriteStartupFlushesDestinationBeforeRetiringRecord(t *testing.T) { //nolint:paralleltest // Replaces syncStagingDirectory.
	h, _, req, model := syncModelFixture(t)
	if err := os.Remove(model.stage); err != nil {
		t.Fatal(err)
	}

	h2 := restart(t, h, nil)
	if names := recordFiles(t, h2); len(names) != 0 {
		t.Fatalf("write records after startup = %v", names)
	}
	if !slices.Equal(model.events, []string{"sync"}) {
		t.Fatalf("operation order = %v, want one flush", model.events)
	}
	if exists(t, model.seed) {
		t.Fatal("the seed stayed after startup retired the record")
	}
	assertTargetBytes(t, req.GetPath(), "old")
}

// A replacement at the staging path, and the target, keep their bytes.
func TestWriteExpiryFlushKeepsReplacementAndTarget(t *testing.T) { //nolint:paralleltest // Replaces syncStagingDirectory.
	h, _, req, model := syncModelFixture(t)
	if err := os.Remove(model.stage); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model.stage, []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}

	h.clock.Advance(OperationRetention)
	h.srv.Sweep()

	if !slices.Equal(model.events, []string{"sync"}) {
		t.Fatalf("operation order = %v, want one flush", model.events)
	}
	assertTargetBytes(t, model.stage, "replacement")
	assertTargetBytes(t, req.GetPath(), "old")
}
