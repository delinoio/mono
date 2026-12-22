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

// requireResumeAborted starts a call for readID, fails unless it is aborted
// without a snapshot, and ends the call.
func requireResumeAborted(t *testing.T, m *readManager, readID, src string) {
	t.Helper()
	e := beginReady(t, m, readID, src)
	requireAborted(t, e)
	m.end(readID, e)
	if files := filesUnder(t, m.dir); len(files) != 0 {
		t.Fatalf("snapshot files after the aborted resume: %v", files)
	}
}

// sweepAfter advances the clock by d and runs one sweep.
func (r *restartableReads) sweepAfter(m *readManager, d time.Duration) {
	r.clock.Advance(d)
	m.sweep(r.clock.Now())
}

// requireMarker fails unless the marker of readID exists as want says.
func requireMarker(t *testing.T, m *readManager, readID string, want bool) {
	t.Helper()
	exists, err := m.readIDMarkerExists(readID)
	if err != nil || exists != want {
		t.Fatalf("marker of %q exists %t, error %v, want %t", readID, exists, err, want)
	}
}

// seedMarker writes a marker with content and a modification time of age before
// the clock.
func (r *restartableReads) seedMarker(m *readManager, readID string, content []byte, age time.Duration) {
	r.t.Helper()
	path := m.readIDMarker(readID)
	writeVersion(r.t, path, string(content))
	r.setMarkerAge(path, age)
}

func (r *restartableReads) setMarkerAge(path string, age time.Duration) {
	r.t.Helper()
	at := r.clock.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		r.t.Fatal(err)
	}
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

// readMarkerState returns the state byte of the marker at path, or zero when
// the marker is empty or cannot be read.
func readMarkerState(path string) byte {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return 0
	}
	return b[0]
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
	requireResumeAborted(t, second, "long-call", src)

	// A fresh read_id snapshots the current file.
	fresh := beginReady(t, second, "fresh", src)
	requireSnapshotOf(t, fresh, versionB)
	second.end("fresh", fresh)

	// The interrupted read expires one inherited retention after its last
	// call on the replacement, so the read_id is not blocked for good.
	r.sweepAfter(second, inheritedMarkerRetention-time.Second)
	requireMarker(t, second, "long-call", true)
	r.sweepAfter(second, time.Second)
	requireMarker(t, second, "long-call", false)
	e2 := beginReady(t, second, "long-call", src)
	requireSnapshotOf(t, e2, versionB)
	second.end("long-call", e2)
}

// A completed read whose marker looks expired by the guest wall clock keeps the
// marker at start: the agent expires the read on its own elapsed time, and it
// can resume it before its next sweep. The marker is removed after the
// inherited retention of the replacement.
func TestReadSettledIdleMarkerOutlivesTheStart(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// skew is how far the guest clock moves between the call end and the
		// start of the replacement.
		skew time.Duration
	}{
		{"before the next sweep of the agent", OperationRetention + time.Second},
		{"guest wall time far ahead of the agent", 24 * time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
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

			r.clock.Advance(tc.skew)
			writeVersion(t, src, "version-b")
			second := r.start()
			second.sweep(r.clock.Now())
			requireResumeAborted(t, second, "done", src)
			fresh := beginReady(t, second, "fresh-id", src)
			requireSnapshotOf(t, fresh, "version-b")
			second.end("fresh-id", fresh)

			r.sweepAfter(second, inheritedMarkerRetention)
			requireMarker(t, second, "done", false)
		})
	}
}

// A call that reopens an idle read queues the active marker. A helper that stops
// before the marker worker applies it leaves an old idle marker, which must
// still abort the resume.
func TestReadPendingActiveUpdateAbortsAfterRestart(t *testing.T) {
	t.Parallel()
	r := newRestartableReads(t)
	src := filepath.Join(t.TempDir(), "data")
	writeVersion(t, src, "version-a")
	first := r.start()
	e := beginReady(t, first, "reopened", src)
	first.end("reopened", e)
	waitMarkerQuiet(t, first)
	// The marker worker never gets to the update of the reopened call.
	gate := newMarkerGate(t)
	first.touchMarker = func(path string, _ time.Time, _ bool) error {
		gate.block("touch", path)
		return nil
	}
	r.clock.Advance(OperationRetention - time.Second)
	if _, err := first.begin("reopened", src); err != nil {
		t.Fatal(err)
	}
	gate.waitStarted(t)
	first.close(0)
	r.setMarkerAge(first.readIDMarker("reopened"), 2*OperationRetention)
	requireMarkerState(t, first, "reopened", markerStateIdle)

	writeVersion(t, src, "version-b")
	second := r.start()
	requireResumeAborted(t, second, "reopened", src)
}

// Every call end restarts the retention of an inherited marker, because it also
// restarts the retention of the agent's record.
func TestReadInheritedMarkerRetentionRestartsAtCallEnd(t *testing.T) {
	t.Parallel()
	r := newRestartableReads(t)
	src := filepath.Join(t.TempDir(), "data")
	writeVersion(t, src, "version-a")
	first := r.start()
	e := beginReady(t, first, "retried", src)
	first.end("retried", e)
	waitMarkerQuiet(t, first)
	first.close(readCloseGrace)

	writeVersion(t, src, "version-b")
	second := r.start()
	for range 3 {
		r.sweepAfter(second, inheritedMarkerRetention-time.Second)
		requireResumeAborted(t, second, "retried", src)
	}
	// A call that is still open keeps the marker whatever its age.
	open := beginReady(t, second, "retried", src)
	r.sweepAfter(second, inheritedMarkerRetention)
	requireMarker(t, second, "retried", true)
	second.end("retried", open)
	r.sweepAfter(second, inheritedMarkerRetention)
	requireMarker(t, second, "retried", false)
}

// The agent can hold an interrupted read call open until the end of its stream
// while no call reaches the replacement, and resume the read_id after that. The
// marker must still be there.
func TestReadInheritedMarkerOutlastsAnAgentHeldCall(t *testing.T) {
	t.Parallel()
	r := newRestartableReads(t)
	src := filepath.Join(t.TempDir(), "data")
	writeVersion(t, src, "version-a")
	first := r.start()
	beginReady(t, first, "held", src)
	first.close(readCloseGrace)

	writeVersion(t, src, "version-b")
	second := r.start()
	// The agent releases the call at its stream limit, keeps the record for
	// OperationRetention, and the caller resumes just before that ends.
	r.sweepAfter(second, agentCallLimit+OperationRetention)
	requireMarker(t, second, "held", true)
	requireResumeAborted(t, second, "held", src)
}

// A call that starts while a sweep removes an expired inherited marker waits
// for the removal, so it never finds a marker that the sweep then deletes.
func TestReadWaitsForInheritedMarkerRemoval(t *testing.T) {
	t.Parallel()
	r := newRestartableReads(t)
	src := filepath.Join(t.TempDir(), "data")
	writeVersion(t, src, "version-a")
	seed := r.start()
	seed.close(readCloseGrace)
	r.seedMarker(seed, "due", []byte{markerStateIdle}, 0)

	writeVersion(t, src, "version-b")
	m := r.start()
	gate := newMarkerGate(t)
	m.removeMarker = func(path string) error {
		gate.block("remove", path)
		return os.Remove(path)
	}
	r.clock.Advance(inheritedMarkerRetention)
	swept := make(chan struct{})
	go func() {
		defer close(swept)
		m.sweep(r.clock.Now())
	}()
	gate.waitStarted(t)

	e, err := m.begin("due", src)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.ready:
		t.Fatalf("the call did not wait for the marker removal: %v", e.err)
	case <-time.After(100 * time.Millisecond):
	}
	gate.release()
	waitClosed(t, e.ready)
	waitClosed(t, swept)
	requireSnapshotOf(t, e, "version-b")
	requireMarker(t, m, "due", true)
	m.end("due", e)
}

// Markers of the previous helper version are empty. They are supported like the
// others: kept at start and removed after the inherited retention.
func TestReadEmptyMarkerOfThePreviousVersionExpiresAfterStart(t *testing.T) {
	t.Parallel()
	r := newRestartableReads(t)
	src := filepath.Join(t.TempDir(), "data")
	writeVersion(t, src, "version-a")
	seed := r.start()
	seed.close(readCloseGrace)
	r.seedMarker(seed, "old-empty", nil, 2*inheritedMarkerRetention)

	m := r.start()
	requireResumeAborted(t, m, "old-empty", src)
	r.sweepAfter(m, inheritedMarkerRetention)
	requireMarker(t, m, "old-empty", false)
	e := beginReady(t, m, "old-empty", src)
	requireSnapshotOf(t, e, "version-a")
	m.end("old-empty", e)
}

// A start does not read the markers, so a marker whose content cannot be read is
// not taken for an expired idle one. A directory in place of the marker has a
// successful metadata lookup and a failing read on every platform.
func TestReadUnreadableMarkerIsKeptAtStart(t *testing.T) {
	t.Parallel()
	r := newRestartableReads(t)
	src := filepath.Join(t.TempDir(), "data")
	writeVersion(t, src, "version-b")
	seed := r.start()
	seed.close(readCloseGrace)
	path := seed.readIDMarker("unreadable")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	r.setMarkerAge(path, 2*inheritedMarkerRetention)

	m := r.start()
	requireResumeAborted(t, m, "unreadable", src)
}

// An expired inherited marker is left alone after close, because a replacement
// helper can own the state directory.
func TestReadInheritedMarkerIsKeptAfterClose(t *testing.T) {
	t.Parallel()
	r := newRestartableReads(t)
	seed := r.start()
	seed.close(readCloseGrace)
	r.seedMarker(seed, "kept", []byte{markerStateIdle}, 0)

	m := r.start()
	r.clock.Advance(inheritedMarkerRetention)
	m.mu.Lock()
	due := m.dueInheritedLocked(r.clock.Now())
	m.mu.Unlock()
	if len(due) != 1 {
		t.Fatalf("due markers %v, want one", due)
	}
	m.close(readCloseGrace)
	m.removeInheritedMarker(due[0])
	requireMarker(t, m, "kept", true)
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
