// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// flakyMarkerRemover fails marker removals while fail is set and otherwise
// removes the marker for real. onRemove, when set, runs before each call.
type flakyMarkerRemover struct {
	fail     atomic.Bool
	calls    atomic.Int32
	onRemove func(path string)
}

func (f *flakyMarkerRemover) remove(path string) error {
	f.calls.Add(1)
	if f.onRemove != nil {
		f.onRemove(path)
	}
	if f.fail.Load() {
		return &fs.PathError{Op: "remove", Path: path, Err: errors.New("device busy")}
	}
	return os.Remove(path)
}

func markerExists(t *testing.T, m *readManager, readID string) bool {
	t.Helper()
	_, err := os.Stat(m.readIDMarker(readID))
	if err == nil {
		return true
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return false
}

func pendingMarkerCount(m *readManager) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pendingMarkers)
}

func waitPendingMarker(t *testing.T, m *readManager, want int) {
	t.Helper()
	deadline := time.Now().Add(signalWaitLimit)
	for pendingMarkerCount(m) != want {
		if time.Now().After(deadline) {
			t.Fatalf("pending markers: %d, want %d", pendingMarkerCount(m), want)
		}
		time.Sleep(time.Millisecond)
	}
}

// A marker removal that fails once in the expiry sweep stays pending after the
// snapshot file is gone, and the next sweep removes it.
func TestReadSweepRetriesMarkerRemovalAfterTransientFailure(t *testing.T) {
	t.Parallel()
	m, clock := newClockedReadManager(t)
	rm := &flakyMarkerRemover{}
	rm.fail.Store(true)
	m.removeMarker = rm.remove
	src := writeMarkerSource(t)
	now := retireOneRead(t, m, "periodic", src, clock)
	snapshot := filepath.Join(m.dir, "periodic")

	m.sweep(now)
	if _, err := os.Stat(snapshot); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("snapshot after the sweep: %v, want removed", err)
	}
	if !markerExists(t, m, "periodic") || pendingMarkerCount(m) != 1 {
		t.Fatal("the failed removal left no marker or no pending record")
	}
	if got := rm.calls.Load(); got != 1 {
		t.Fatalf("removal attempts after the first sweep: %d, want 1", got)
	}
	// The read stays expired while the marker is pending.
	_, err := m.begin("periodic", src)
	if detailOf(err).GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("begin during the expiry window = %v, want not_found", err)
	}

	rm.fail.Store(false)
	rm.onRemove = func(string) {
		if _, err := os.Stat(snapshot); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the retry ran before the snapshot cleanup: %v", err)
		}
	}
	m.sweep(now.Add(time.Second))
	if markerExists(t, m, "periodic") || pendingMarkerCount(m) != 0 {
		t.Fatal("the next sweep did not remove the marker")
	}
	if got := rm.calls.Load(); got != 2 {
		t.Fatalf("removal attempts after the second sweep: %d, want 2", got)
	}
	// A cleared record is not retried.
	m.sweep(now.Add(2 * time.Second))
	if got := rm.calls.Load(); got != 2 {
		t.Fatalf("removal attempts after a settled marker: %d, want 2", got)
	}
}

// The same holds for the removal that admission queues for an idle read.
func TestReadAdmissionExpiryMarkerRemovalIsRetriedBySweep(t *testing.T) {
	t.Parallel()
	m, clock := newClockedReadManager(t)
	rm := &flakyMarkerRemover{}
	rm.fail.Store(true)
	m.removeMarker = rm.remove
	src := writeMarkerSource(t)
	now := retireOneRead(t, m, "admitted", src, clock)
	snapshot := filepath.Join(m.dir, "admitted")

	_, err := m.begin("admitted", src)
	if detailOf(err).GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("begin after retention = %v, want not_found", err)
	}
	waitPendingMarker(t, m, 1)
	if !markerExists(t, m, "admitted") {
		t.Fatal("the failed removal left no marker")
	}

	rm.fail.Store(false)
	rm.onRemove = func(string) {
		if _, err := os.Stat(snapshot); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the retry ran before the snapshot cleanup: %v", err)
		}
	}
	m.sweep(now)
	if markerExists(t, m, "admitted") || pendingMarkerCount(m) != 0 {
		t.Fatal("the sweep did not remove the marker")
	}
}

// A removal that keeps failing past the expiry memory fails the later read with
// the pending-cleanup error and leaves the marker. After removal succeeds, the
// read publishes, and its new marker survives further sweeps.
func TestReadMarkerRemovalHeldPastExpiryMemoryThenSucceeds(t *testing.T) {
	t.Parallel()
	m, clock := newClockedReadManager(t)
	rm := &flakyMarkerRemover{}
	rm.fail.Store(true)
	m.removeMarker = rm.remove
	src := writeMarkerSource(t)
	now := retireOneRead(t, m, "held", src, clock)

	m.sweep(now)
	late := now.Add(ExpiredMemory)
	clock.Store(int64(OperationRetention + ExpiredMemory))
	m.sweep(late)
	m.mu.Lock()
	_, remembered := m.expired["held"]
	m.mu.Unlock()
	if remembered {
		t.Fatal("the expiry memory outlived ExpiredMemory")
	}
	if !markerExists(t, m, "held") || pendingMarkerCount(m) != 1 {
		t.Fatal("the pending marker did not outlive the expiry memory")
	}

	// The read is no longer expired: it fails with the pending-cleanup error and
	// publishes nothing.
	e, err := m.begin("held", src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	if detailOf(e.err).GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("read with a pending marker = %v, want unavailable", e.err)
	}
	m.end("held", e)
	if !markerExists(t, m, "held") || pendingMarkerCount(m) != 1 {
		t.Fatal("the failed read dropped the pending marker")
	}

	rm.fail.Store(false)
	e, err = m.begin("held", src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	if e.err != nil {
		t.Fatalf("read after the removal succeeded: %v", e.err)
	}
	m.end("held", e)
	if pendingMarkerCount(m) != 0 {
		t.Fatal("the pending record outlived the removal")
	}
	removals := rm.calls.Load()
	for i := 1; i <= 3; i++ {
		m.sweep(m.now().Add(time.Duration(i) * time.Second))
	}
	if !markerExists(t, m, "held") {
		t.Fatal("a sweep removed the marker of the later read")
	}
	if got := rm.calls.Load(); got != removals {
		t.Fatalf("sweeps retried a settled marker: %d calls, want %d", got, removals)
	}
	e, err = m.begin("held", src)
	if err != nil || e.err != nil {
		t.Fatalf("the later read does not serve its snapshot: %v %v", err, e)
	}
	m.end("held", e)
}

// A later read of the same read_id waits for a retry that runs, so the retry
// never removes the marker that the read publishes.
func TestReadMarkerRetryIsSerialisedWithSameIDPublication(t *testing.T) {
	t.Parallel()
	m, clock := newClockedReadManager(t)
	rm := &flakyMarkerRemover{}
	rm.fail.Store(true)
	m.removeMarker = rm.remove
	src := writeMarkerSource(t)
	now := retireOneRead(t, m, "same", src, clock)
	m.sweep(now)
	if pendingMarkerCount(m) != 1 {
		t.Fatal("no pending marker")
	}

	gate := newMarkerGate(t)
	rm.onRemove = func(path string) { gate.block("remove", path) }
	rm.fail.Store(false)
	clock.Store(int64(OperationRetention + ExpiredMemory))
	swept := make(chan struct{})
	go func() {
		defer close(swept)
		m.sweep(m.now())
	}()
	gate.waitStarted(t)

	e, err := m.begin("same", src)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.ready:
		t.Fatal("the read published while the retry of the old marker ran")
	case <-time.After(100 * time.Millisecond):
	}
	gate.release()
	waitClosed(t, swept)
	waitClosed(t, e.ready)
	if e.err != nil {
		t.Fatalf("read after the retry: %v", e.err)
	}
	m.end("same", e)
	if !markerExists(t, m, "same") {
		t.Fatal("the retry removed the marker of the later read")
	}
	if got := rm.calls.Load(); got != 2 {
		t.Fatalf("removal attempts: %d, want the failed one and the one retry", got)
	}
}

// After close no retry starts, because a replacement helper can own the state
// directory and the marker of the read_id.
func TestReadMarkerRetryStartsNoCallAfterClose(t *testing.T) {
	t.Parallel()
	m, clock := newClockedReadManager(t)
	rm := &flakyMarkerRemover{}
	rm.fail.Store(true)
	m.removeMarker = rm.remove
	src := writeMarkerSource(t)
	now := retireOneRead(t, m, "closed", src, clock)
	m.sweep(now)
	if pendingMarkerCount(m) != 1 {
		t.Fatal("no pending marker")
	}
	rm.fail.Store(false)
	if !m.close(readCloseGrace) {
		t.Fatal("close did not finish")
	}
	calls := rm.calls.Load()
	m.sweep(now.Add(time.Second))
	if err := m.retryPendingMarker("closed"); err == nil {
		t.Fatal("a retry after close reported success")
	}
	if got := rm.calls.Load(); got != calls {
		t.Fatalf("a marker call started after close: %d calls, want %d", got, calls)
	}
	if !markerExists(t, m, "closed") {
		t.Fatal("the marker disappeared after close")
	}
}

// failedPublicationRead runs one read of readID whose marker publication fails
// after the marker file exists while removal fails too, and ends its call. It
// returns the manager that the test then uses with the unavailable file system.
func failedPublicationRead(t *testing.T, readID, src string) (*readManager, *flakyMarkerRemover) {
	t.Helper()
	m := newPreparationTestReadManager(t, time.Now)
	rm := &flakyMarkerRemover{}
	rm.fail.Store(true)
	m.removeMarker = rm.remove
	errInjected := errors.New("injected marker failure")
	m.chtimesMarker = func(string, time.Time, time.Time) error { return errInjected }
	e, err := m.begin(readID, src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	var op *opError
	if !errors.As(e.err, &op) || op.code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("failed publication: %v, want its mapped internal error", e.err)
	}
	m.end(readID, e)
	// The failed publication serves nothing and keeps no snapshot.
	if _, err := os.Stat(filepath.Join(m.dir, readID)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("snapshot of the failed publication: %v, want removed", err)
	}
	// The rollback could not remove the marker, so the helper keeps its record.
	if !markerExists(t, m, readID) {
		t.Fatal("the failing rollback removed the marker")
	}
	if got := pendingMarkerCount(m); got != 1 {
		t.Fatalf("pending markers after the failed rollback: %d, want 1", got)
	}
	m.chtimesMarker = nil
	return m, rm
}

func expectUnavailable(t *testing.T, err error) {
	t.Helper()
	var op *opError
	if !errors.As(err, &op) || op.code != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("error: %v, want unavailable", err)
	}
}

// A rollback that cannot remove the marker of a failed publication stays
// pending after the last call ended. A retry of the read_id fails with
// unavailable, and starts no snapshot, while the removal still fails. Once the
// removal works, the retry prepares a fresh snapshot, and the pending removal
// does not remove the marker that it publishes.
func TestReadFailedRollbackIsRetriedByTheNextPreparation(t *testing.T) {
	t.Parallel()
	src := writeMarkerSource(t)
	m, rm := failedPublicationRead(t, "rollback", src)

	e, err := m.begin("rollback", src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	expectUnavailable(t, e.err)
	m.end("rollback", e)
	if _, err := os.Stat(filepath.Join(m.dir, "rollback")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("snapshot while the removal still fails: %v, want none", err)
	}
	if got := pendingMarkerCount(m); got != 1 {
		t.Fatalf("pending markers after a failed retry: %d, want 1", got)
	}

	rm.fail.Store(false)
	e, err = m.begin("rollback", src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	if e.err != nil {
		t.Fatalf("retry after the removal recovered: %v", e.err)
	}
	got, err := os.ReadFile(e.snapshot)
	if err != nil || string(got) != "0123456789" {
		t.Fatalf("snapshot content: %q, %v", got, err)
	}
	if e.size != 10 {
		t.Fatalf("snapshot size: %d, want 10", e.size)
	}
	m.end("rollback", e)
	waitPendingMarker(t, m, 0)
	calls := rm.calls.Load()
	if !markerExists(t, m, "rollback") {
		t.Fatal("the retry did not publish a marker")
	}
	if err := m.retryPendingMarker("rollback"); err != nil {
		t.Fatal(err)
	}
	m.sweep(m.now())
	if rm.calls.Load() != calls || !markerExists(t, m, "rollback") {
		t.Fatal("a settled rollback removed the marker that the retry published")
	}
}

// A sweep removes the marker of a failed publication when no read of the
// read_id comes back.
func TestReadSweepClearsFailedRollbackWithoutLaterRead(t *testing.T) {
	t.Parallel()
	src := writeMarkerSource(t)
	m, rm := failedPublicationRead(t, "swept", src)

	m.sweep(m.now())
	if got := pendingMarkerCount(m); got != 1 || !markerExists(t, m, "swept") {
		t.Fatalf("a sweep with a failing removal: %d pending, marker %v, want 1 and kept", got, markerExists(t, m, "swept"))
	}
	rm.fail.Store(false)
	m.sweep(m.now())
	if got := pendingMarkerCount(m); got != 0 || markerExists(t, m, "swept") {
		t.Fatalf("a sweep after recovery: %d pending, marker %v, want 0 and removed", got, markerExists(t, m, "swept"))
	}
}

// A failed rollback that close overtakes starts no removal: a replacement
// helper can own the marker of the read_id.
func TestReadFailedRollbackStartsNoRemovalAfterClose(t *testing.T) {
	t.Parallel()
	src := writeMarkerSource(t)
	m, rm := failedPublicationRead(t, "closed-rollback", src)
	rm.fail.Store(false)
	if !m.close(readCloseGrace) {
		t.Fatal("close did not finish")
	}
	calls := rm.calls.Load()
	m.sweep(m.now())
	if err := m.retryPendingMarker("closed-rollback"); err == nil {
		t.Fatal("a retry after close reported success")
	}
	if _, err := m.begin("closed-rollback", src); err == nil {
		t.Fatal("a read was admitted after close")
	}
	if got := rm.calls.Load(); got != calls {
		t.Fatalf("a marker removal started after close: %d calls, want %d", got, calls)
	}
	if !markerExists(t, m, "closed-rollback") {
		t.Fatal("the marker disappeared after close")
	}
}

// A published marker whose snapshot is lost still aborts, with no rollback
// record, and an uncertain marker lookup keeps its mapped error.
func TestReadRollbackRecordDoesNotChangeMarkerLookupOutcomes(t *testing.T) {
	t.Parallel()
	src := writeMarkerSource(t)
	m := newPreparationTestReadManager(t, time.Now)
	if err := os.WriteFile(m.readIDMarker("lost"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := m.begin("lost", src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	var op *opError
	if !errors.As(e.err, &op) || op.code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
		t.Fatalf("lost snapshot: %v, want aborted", e.err)
	}
	m.end("lost", e)
	if got := pendingMarkerCount(m); got != 0 {
		t.Fatalf("pending markers after an aborted read: %d, want 0", got)
	}

	m.statMarker = func(string) error {
		return &fs.PathError{Op: "stat", Path: "marker", Err: errors.New("input/output error")}
	}
	e, err = m.begin("uncertain", src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	if !errors.As(e.err, &op) || op.code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("uncertain lookup: %v, want its mapped error", e.err)
	}
	m.end("uncertain", e)
	if got := pendingMarkerCount(m); got != 0 {
		t.Fatalf("pending markers after an uncertain lookup: %d, want 0", got)
	}
}
