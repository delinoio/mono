// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// markerGate blocks marker calls of a read manager until released. Each call
// reports its start on started, so a test knows the call is inside the gate.
type markerGate struct {
	started chan string
	wait    chan struct{}
	release func()
}

func newMarkerGate(t *testing.T) *markerGate {
	t.Helper()
	g := &markerGate{started: make(chan string, 8), wait: make(chan struct{})}
	g.release = sync.OnceFunc(func() { close(g.wait) })
	t.Cleanup(g.release)
	return g
}

// entryFor returns the entry of a read_id once it is registered.
func (m *readManager) entryFor(readID string) *readEntry {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		e := m.entries[readID]
		m.mu.Unlock()
		if e != nil {
			return e
		}
		time.Sleep(time.Millisecond)
	}
	return nil
}

func (g *markerGate) block(op, path string) {
	g.started <- op + " " + filepath.Base(path)
	<-g.wait
}

func (g *markerGate) waitStarted(t *testing.T) string {
	t.Helper()
	select {
	case op := <-g.started:
		return op
	case <-time.After(10 * time.Second):
		t.Fatal("no marker call reached the gate")
		return ""
	}
}

func writeMarkerSource(t *testing.T) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src")
	if err := os.WriteFile(src, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	return src
}

// Ending a call queues the marker time and never waits for the marker call or
// takes the manager lock around it.
func TestReadEndDoesNotWaitForMarkerTouch(t *testing.T) { //nolint:paralleltest // Replaces readCloseGrace.
	// Not parallel: setReadCloseGrace replaces a package-level variable.
	setReadCloseGrace(t, 50*time.Millisecond)
	m := newPreparationTestReadManager(t, time.Now)
	gate := newMarkerGate(t)
	var touches atomic.Int32
	m.touchMarker = func(path string, _ time.Time, create bool) error {
		if create {
			return nil
		}
		touches.Add(1)
		gate.block("touch", path)
		return nil
	}
	src := writeMarkerSource(t)
	e, err := m.begin("end-id", src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	done := make(chan struct{})
	go func() {
		m.end("end-id", e)
		// The manager lock is free while the marker call is stalled.
		m.mu.Lock()
		m.mu.Unlock() //nolint:staticcheck // Proves that the lock is free.
		close(done)
	}()
	waitClosed(t, done)
	gate.waitStarted(t)
	if _, err := m.begin("other-id", src); err != nil {
		t.Fatalf("begin while a marker call is stalled: %v", err)
	}
	// close fences and reaches its grace timer with the marker call stalled.
	start := time.Now()
	if m.close(readCloseGrace) {
		t.Fatal("close reported that all work ended while a marker call is stalled")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("close took %v", d)
	}
	if _, err := m.begin("late", src); err == nil {
		t.Fatal("a closed manager accepted a read")
	}
	gate.release()
	m.wg.Wait()
}

// A marker publish that stalls in preparation neither blocks a cancelled
// handler nor close, and a read that was not published serves no bytes.
func TestReadCancelAndCloseWithStalledMarkerPublish(t *testing.T) { //nolint:paralleltest // Replaces readCloseGrace.
	// Not parallel: setReadCloseGrace replaces a package-level variable.
	setReadCloseGrace(t, 50*time.Millisecond)
	h := newHarness(t, nil)
	h.srv.reads.forceCopy = true
	gate := newMarkerGate(t)
	h.srv.reads.touchMarker = func(path string, _ time.Time, create bool) error {
		gate.block("touch", path)
		return nil
	}
	req := readReq(t, writeMarkerSource(t))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := h.open(ctx)
	s.send(3, req)
	gate.waitStarted(t)
	// The marker is not recorded yet, so the snapshot is not readable.
	e := h.srv.reads.entryFor(req.GetReadId())
	select {
	case <-e.ready:
		t.Fatal("snapshot was published before its marker was recorded")
	default:
	}
	cancel()
	h.waitReadCallsEnded(req.GetReadId())

	start := time.Now()
	if h.srv.reads.close(readCloseGrace) {
		t.Fatal("close reported that all work ended")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("close took %v", d)
	}
	gate.release()
	h.srv.reads.wg.Wait()
	waitClosed(t, e.ready)
	if e.err == nil {
		t.Fatal("a read that close ended published its snapshot")
	}
}

// A stalled marker lookup is not on the call path: the handler returns when the
// call is cancelled.
func TestReadCancelWithStalledMarkerLookup(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	gate := newMarkerGate(t)
	h.srv.reads.statMarker = func(path string) error {
		gate.block("stat", path)
		return os.ErrNotExist
	}
	req := readReq(t, writeMarkerSource(t))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := h.open(ctx)
	s.send(3, req)
	if op := gate.waitStarted(t); op == "" {
		t.Fatal("no lookup")
	}
	cancel()
	h.waitReadCallsEnded(req.GetReadId())
	// Another read_id is admitted meanwhile.
	if _, err := h.srv.reads.begin("meanwhile", req.GetPath()); err != nil {
		t.Fatalf("begin during a stalled lookup: %v", err)
	}
	gate.release()
}

// Marker updates that were queued behind a stalled call never start after
// close, so a stopped manager cannot touch the marker of the replacement
// helper that owns the state directory.
func TestReadQueuedMarkerUpdatesDoNotStartAfterClose(t *testing.T) { //nolint:paralleltest // Replaces readCloseGrace.
	// Not parallel: setReadCloseGrace replaces a package-level variable.
	setReadCloseGrace(t, 50*time.Millisecond)
	dir := t.TempDir()
	src := writeMarkerSource(t)
	var now atomic.Int64
	base := time.Now()
	clock := func() time.Time { return base.Add(time.Duration(now.Load())) }
	first := newCloseTestServer(t, dir)
	first.reads.now = clock
	gate := newMarkerGate(t)
	var removed atomic.Int32
	first.reads.removeMarker = func(path string) error {
		removed.Add(1)
		gate.block("remove", path)
		return nil
	}
	for _, id := range []string{"a", "b", "c"} {
		e, err := first.reads.begin(id, src)
		if err != nil {
			t.Fatal(err)
		}
		waitClosed(t, e.ready)
		first.reads.end(id, e)
	}
	now.Store(int64(OperationRetention))
	// Admission retires the idle reads and queues their marker removals.
	for _, id := range []string{"a", "b", "c"} {
		if _, err := first.reads.begin(id, src); err == nil {
			t.Fatalf("idle read %q was not retired", id)
		}
	}
	gate.waitStarted(t)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second := newCloseTestServer(t, dir)
	_ = second
	gate.release()
	first.reads.wg.Wait()
	if got := removed.Load(); got != 1 {
		t.Fatalf("marker removals after close: %d, want only the one that was already submitted", got)
	}
	// The gated call removed nothing, and the two queued removals never ran.
	if left := len(filesUnder(t, filepath.Join(dir, readIDDirName))); left != 3 {
		t.Fatalf("markers left: %d, want 3", left)
	}
}

// A marker is written before the snapshot is readable, a retained snapshot
// stays, and an expired read_id can be used again.
func TestReadMarkerIsRecordedBeforePublishAndReuseAfterExpiry(t *testing.T) {
	t.Parallel()
	m := newPreparationTestReadManager(t, time.Now)
	src := writeMarkerSource(t)
	var sawReady atomic.Bool
	var entry atomic.Pointer[readEntry]
	m.touchMarker = func(path string, at time.Time, create bool) error {
		if e := entry.Load(); e != nil {
			select {
			case <-e.ready:
				sawReady.Store(true)
			default:
			}
		}
		if _, err := os.Stat(path); err == nil && create {
			t.Error("marker existed before the first record")
		}
		if !create {
			// A time refresh must never recreate a removed marker.
			return nil
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		return f.Close()
	}
	e, err := m.begin("pub", src)
	if err != nil {
		t.Fatal(err)
	}
	entry.Store(e)
	waitClosed(t, e.ready)
	if e.err != nil || sawReady.Load() {
		t.Fatalf("snapshot error %v, published before marker: %v", e.err, sawReady.Load())
	}
	if _, err := os.Stat(m.readIDMarker("pub")); err != nil {
		t.Fatalf("marker after publish: %v", err)
	}
	m.end("pub", e)
	// A call before the expiry reuses the retained snapshot.
	e2, err := m.begin("pub", src)
	if err != nil || e2 != e {
		t.Fatalf("retained snapshot call: %v", err)
	}
	m.end("pub", e2)
	// After the retention time the read_id expires and its marker goes away.
	now := time.Now().Add(OperationRetention + time.Minute)
	m.sweep(now)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(m.readIDMarker("pub")); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("expired marker was not removed")
		}
		time.Sleep(time.Millisecond)
	}
}

// A read_id whose marker exists without an entry fails with aborted, from the
// worker and with the marker kept.
func TestReadMarkerWithoutEntryAbortsAndKeepsMarker(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := writeMarkerSource(t)
	first := newCloseTestServer(t, dir)
	e, err := first.reads.begin("lost", src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	first.reads.end("lost", e)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second := newCloseTestServer(t, dir)
	e2, err := second.reads.begin("lost", src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e2.ready)
	var op *opError
	if !errors.As(e2.err, &op) || op.code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
		t.Fatalf("resume after restart: %v, want aborted", e2.err)
	}
	second.reads.end("lost", e2)
	if _, err := os.Stat(second.reads.readIDMarker("lost")); err != nil {
		t.Fatalf("marker after aborted resume: %v", err)
	}
	// The failed entry is forgotten, so the same ID fails again, not hangs.
	e3, err := second.reads.begin("lost", src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e3.ready)
	if e3.err == nil {
		t.Fatal("second resume succeeded")
	}
	second.reads.end("lost", e3)
}

// A marker whose publication fails after the file exists is removed, so the
// failed preparation serves nothing and leaves nothing behind. A retry of the
// same read_id then snapshots, and the marker that the retry publishes still
// makes a restarted helper abort the read_id.
func TestReadMarkerPublicationFailureRemovesTheNewMarker(t *testing.T) {
	t.Parallel()
	errInjected := errors.New("injected marker failure")
	cases := []struct {
		name   string
		inject func(m *readManager)
	}{
		{"close", func(m *readManager) {
			m.closeMarker = func(f *os.File) error {
				_ = f.Close()
				return errInjected
			}
		}},
		{"chtimes", func(m *readManager) {
			m.chtimesMarker = func(string, time.Time, time.Time) error { return errInjected }
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			src := writeMarkerSource(t)
			first := newCloseTestServer(t, dir)
			tc.inject(first.reads)
			e, err := first.reads.begin("publish-fails", src)
			if err != nil {
				t.Fatal(err)
			}
			waitClosed(t, e.ready)
			var op *opError
			if !errors.As(e.err, &op) || op.code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
				t.Fatalf("failed publication: %v, want an internal error", e.err)
			}
			first.reads.end("publish-fails", e)
			if _, err := os.Stat(first.reads.readIDMarker("publish-fails")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("marker of the failed preparation: %v, want it removed", err)
			}

			// The hooks clear, and the retry snapshots instead of aborting.
			first.reads.closeMarker, first.reads.chtimesMarker = nil, nil
			e2, err := first.reads.begin("publish-fails", src)
			if err != nil {
				t.Fatal(err)
			}
			waitClosed(t, e2.ready)
			if e2.err != nil {
				t.Fatalf("retry after a failed publication: %v", e2.err)
			}
			first.reads.end("publish-fails", e2)
			if err := first.Close(); err != nil {
				t.Fatal(err)
			}

			// Control: the marker that was published completely survives a restart.
			second := newCloseTestServer(t, dir)
			e3, err := second.reads.begin("publish-fails", src)
			if err != nil {
				t.Fatal(err)
			}
			waitClosed(t, e3.ready)
			if !errors.As(e3.err, &op) || op.code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
				t.Fatalf("resume after restart: %v, want aborted", e3.err)
			}
			second.reads.end("publish-fails", e3)
		})
	}
}

// A marker that predates the failing call is not the call's to remove.
func TestReadMarkerPublicationFailureKeepsAnExistingMarker(t *testing.T) {
	t.Parallel()
	m := newPreparationTestReadManager(t, time.Now)
	errInjected := errors.New("injected marker failure")
	m.chtimesMarker = func(string, time.Time, time.Time) error { return errInjected }
	m.removeMarker = func(path string) error { return errInjected }
	path := m.readIDMarker("predates")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.writeReadIDMarker("predates", time.Now(), true, false); !errors.Is(err, errInjected) {
		t.Fatalf("writeReadIDMarker: %v, want the injected error", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("pre-existing marker after the failed call: %v", err)
	}
	// The marker is not the call's to remove, so no rollback is pending.
	if got := pendingMarkerCount(m); got != 0 {
		t.Fatalf("pending markers after the failed call: %d, want 0", got)
	}
}
