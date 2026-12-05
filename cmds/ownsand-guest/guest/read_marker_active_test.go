// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// restartableReads is a read manager root that a test restarts with start,
// like a helper restart on the same state directory under a fake clock.
type restartableReads struct {
	t     *testing.T
	root  string
	clock *fakeClock
}

func newRestartableReads(t *testing.T) *restartableReads {
	t.Helper()
	return &restartableReads{t: t, root: filepath.Join(t.TempDir(), "reads"), clock: &fakeClock{now: time.Now()}}
}

// start creates a manager on the root: it clears the snapshots of the earlier
// manager and prunes the markers, as a helper start does.
func (r *restartableReads) start() *readManager {
	r.t.Helper()
	m, err := newReadManager(r.root, r.clock.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		r.t.Fatal(err)
	}
	m.forceCopy = true
	r.t.Cleanup(func() { m.close(readCloseGrace) })
	return m
}

// beginReady starts a call and waits for its snapshot. The call stays open.
func beginReady(t *testing.T, m *readManager, readID, src string) *readEntry {
	t.Helper()
	e, err := m.begin(readID, src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	return e
}

// requireAborted fails unless the preparation of e failed with aborted.
func requireAborted(t *testing.T, e *readEntry) {
	t.Helper()
	var op *opError
	if !errors.As(e.err, &op) || op.code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
		t.Fatalf("resume after restart: %v, want aborted", e.err)
	}
}

// requireSnapshotOf fails unless the snapshot of e is ready and holds want.
func requireSnapshotOf(t *testing.T, e *readEntry, want string) {
	t.Helper()
	if e.err != nil {
		t.Fatalf("snapshot error: %v", e.err)
	}
	got, err := os.ReadFile(e.snapshot)
	if err != nil || string(got) != want {
		t.Fatalf("snapshot content %q, error %v, want %q", got, err, want)
	}
}

func writeVersion(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// waitMarkerQuiet waits until the marker worker has applied every update.
func waitMarkerQuiet(t *testing.T, m *readManager) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		m.mu.Lock()
		quiet := len(m.markerQueue) == 0 && len(m.markerBusy) == 0
		m.mu.Unlock()
		if quiet {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the marker worker did not drain its queue")
		}
		time.Sleep(time.Millisecond)
	}
}

// requireMarkerState fails unless the marker of readID holds the state byte.
func requireMarkerState(t *testing.T, m *readManager, readID string, want byte) {
	t.Helper()
	if got := readMarkerState(m.readIDMarker(readID)); got != want {
		t.Fatalf("marker state %q, want %q", got, want)
	}
}

// A call that stays open for longer than the retention time keeps its read_id
// across a helper restart: the marker survives the start, the retry fails with
// aborted, and no snapshot of the changed file is made.
func TestReadInterruptedActiveReadAbortsAfterRestart(t *testing.T) {
	t.Parallel()
	r := newRestartableReads(t)
	src := filepath.Join(t.TempDir(), "data")
	const versionA, versionB = "AAAAAAAAAA", "BBBBBBBBBB"
	writeVersion(t, src, versionA)

	first := r.start()
	e := beginReady(t, first, "long-call", src)
	requireSnapshotOf(t, e, versionA)
	requireMarkerState(t, first, "long-call", markerStateActive)
	// The call stays open past the retention time, and the sweep keeps its
	// snapshot while the call is open.
	r.clock.Advance(OperationRetention + time.Hour)
	first.sweep(r.clock.Now())
	if _, err := os.Stat(e.snapshot); err != nil {
		t.Fatalf("snapshot of an open call after the sweep: %v", err)
	}
	// The helper stops without the call-end update, then restarts.
	first.close(readCloseGrace)
	// Same size as version A, so only the content tells the versions apart.
	writeVersion(t, src, versionB)
	second := r.start()
	e2 := beginReady(t, second, "long-call", src)
	requireAborted(t, e2)
	if files := filesUnder(t, second.dir); len(files) != 0 {
		t.Fatalf("snapshot files after the aborted retry: %v", files)
	}
	// The interrupted call ended at the restart: the marker is idle now.
	requireMarkerState(t, second, "long-call", markerStateIdle)
	second.end("long-call", e2)

	// A fresh read_id snapshots the current file.
	fresh := beginReady(t, second, "fresh", src)
	requireSnapshotOf(t, fresh, versionB)
	second.end("fresh", fresh)

	// The marker of the interrupted read expires one retention time after the
	// restart, like the marker of a completed read, so the read_id is not
	// blocked for good.
	r.clock.Advance(OperationRetention - time.Minute)
	second.close(readCloseGrace)
	early := r.start()
	e3 := beginReady(t, early, "long-call", src)
	requireAborted(t, e3)
	early.end("long-call", e3)
	r.clock.Advance(2 * time.Minute)
	early.close(readCloseGrace)
	late := r.start()
	e4 := beginReady(t, late, "long-call", src)
	requireSnapshotOf(t, e4, versionB)
	late.end("long-call", e4)
}

// A completed read whose retention expired is cleaned at the next start, and
// its read_id snapshots the current file.
func TestReadCompletedExpiredReadIsPrunedAtRestart(t *testing.T) {
	t.Parallel()
	r := newRestartableReads(t)
	src := filepath.Join(t.TempDir(), "data")
	writeVersion(t, src, "version-a")

	first := r.start()
	e := beginReady(t, first, "done", src)
	first.end("done", e)
	waitMarkerQuiet(t, first)
	requireMarkerState(t, first, "done", markerStateIdle)
	first.close(readCloseGrace)

	r.clock.Advance(OperationRetention + time.Minute)
	writeVersion(t, src, "version-b")
	second := r.start()
	if _, err := os.Stat(second.readIDMarker("done")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker of a completed and expired read after the start: %v, want it removed", err)
	}
	e2 := beginReady(t, second, "done", src)
	requireSnapshotOf(t, e2, "version-b")
	second.end("done", e2)
	fresh := beginReady(t, second, "fresh-id", src)
	requireSnapshotOf(t, fresh, "version-b")
	second.end("fresh-id", fresh)
}

// A completed read whose retention has not expired keeps its marker across a
// restart, so a resumed read still fails with aborted.
func TestReadCompletedRecentReadKeepsMarkerAtRestart(t *testing.T) {
	t.Parallel()
	r := newRestartableReads(t)
	src := filepath.Join(t.TempDir(), "data")
	writeVersion(t, src, "version-a")
	first := r.start()
	e := beginReady(t, first, "recent", src)
	first.end("recent", e)
	waitMarkerQuiet(t, first)
	first.close(readCloseGrace)

	r.clock.Advance(OperationRetention - time.Minute)
	writeVersion(t, src, "version-b")
	second := r.start()
	e2 := beginReady(t, second, "recent", src)
	requireAborted(t, e2)
	second.end("recent", e2)
}

// Markers of the previous helper version are empty and count as idle: they
// expire by age and are kept before.
func TestReadEmptyMarkerOfThePreviousVersionExpiresByAge(t *testing.T) {
	t.Parallel()
	r := newRestartableReads(t)
	src := filepath.Join(t.TempDir(), "data")
	writeVersion(t, src, "version-a")
	seed := r.start()
	seed.close(readCloseGrace)
	mark := func(readID string, age time.Duration) {
		t.Helper()
		path := seed.readIDMarker(readID)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		at := r.clock.Now().Add(-age)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	mark("old-empty", OperationRetention+time.Minute)
	mark("recent-empty", time.Minute)

	m := r.start()
	e := beginReady(t, m, "old-empty", src)
	requireSnapshotOf(t, e, "version-a")
	m.end("old-empty", e)
	e2 := beginReady(t, m, "recent-empty", src)
	requireAborted(t, e2)
	m.end("recent-empty", e2)
}

// The marker follows the calls of a read_id: active while a call is open and
// idle after the last call ended, also when the read_id is called again.
func TestReadMarkerStateFollowsOpenCalls(t *testing.T) {
	t.Parallel()
	r := newRestartableReads(t)
	src := filepath.Join(t.TempDir(), "data")
	writeVersion(t, src, "version-a")
	m := r.start()
	e := beginReady(t, m, "calls", src)
	requireMarkerState(t, m, "calls", markerStateActive)
	m.end("calls", e)
	waitMarkerQuiet(t, m)
	requireMarkerState(t, m, "calls", markerStateIdle)

	// Two overlapping calls: the marker stays active until the last one ends.
	e2, err := m.begin("calls", src)
	if err != nil {
		t.Fatal(err)
	}
	e3, err := m.begin("calls", src)
	if err != nil {
		t.Fatal(err)
	}
	waitMarkerQuiet(t, m)
	requireMarkerState(t, m, "calls", markerStateActive)
	m.end("calls", e2)
	waitMarkerQuiet(t, m)
	requireMarkerState(t, m, "calls", markerStateActive)
	m.end("calls", e3)
	waitMarkerQuiet(t, m)
	requireMarkerState(t, m, "calls", markerStateIdle)
}
