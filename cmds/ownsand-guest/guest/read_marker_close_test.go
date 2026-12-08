// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// retireOneRead prepares a read for readID on m, ends its call and returns the
// time at which a sweep expires it.
func retireOneRead(t *testing.T, m *readManager, readID, src string, clock *atomic.Int64) time.Time {
	t.Helper()
	e, err := m.begin(readID, src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	if e.err != nil {
		t.Fatalf("snapshot: %v", e.err)
	}
	m.end(readID, e)
	clock.Store(int64(OperationRetention))
	return m.now()
}

func newClockedReadManager(t *testing.T) (*readManager, *atomic.Int64) {
	t.Helper()
	var clock atomic.Int64
	base := time.Now()
	m := newPreparationTestReadManager(t, func() time.Time { return base.Add(time.Duration(clock.Load())) })
	return m, &clock
}

// The expiry sweep removes the marker inside the wait group, so close gives the
// removal the read grace and reports the bounded expiry while it stays pending.
func TestReadSweepMarkerRemovalIsWaitedForByClose(t *testing.T) {
	t.Parallel()
	m, clock := newClockedReadManager(t)
	gate := newMarkerGate(t)
	m.removeMarker = func(path string) error {
		gate.block("remove", path)
		return nil
	}
	src := writeMarkerSource(t)
	now := retireOneRead(t, m, "sweep-id", src, clock)
	swept := make(chan struct{})
	go func() {
		defer close(swept)
		m.sweep(now)
	}()
	gate.waitStarted(t)
	// The unlink is the only work in flight: before it was registered, close
	// saw an empty wait group and reported that all work ended at once.
	start := time.Now()
	if m.close(20 * time.Millisecond) {
		t.Fatal("close reported that all work ended while the sweep unlink is pending")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("close took %v", d)
	}
	gate.release()
	waitClosed(t, swept)
	m.wg.Wait()
	if !m.close(readCloseGrace) {
		t.Fatal("close did not report completion after the unlink ended")
	}
}

// A sweep that is blocked on a busy marker call must not remove the marker when
// close comes first, even if the busy call ends at the same moment.
func TestReadSweepMarkerRemovalRechecksCloseAfterWaitingForBusyMarker(t *testing.T) {
	t.Parallel()
	m := newPreparationTestReadManager(t, time.Now)
	var removed atomic.Int32
	m.removeMarker = func(string) error {
		removed.Add(1)
		return nil
	}
	busy := make(chan struct{})
	m.mu.Lock()
	m.markerBusy["busy-id"] = busy
	m.markerQueue["busy-id"] = markerUpdate{}
	m.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.removeMarkerNow("busy-id")
	}()
	// removeMarkerNow takes over the queued update in the same critical section
	// that admits it, so the removal is admitted once the update is gone.
	for {
		m.mu.Lock()
		_, queued := m.markerQueue["busy-id"]
		m.mu.Unlock()
		if !queued {
			break
		}
		runtime.Gosched()
	}
	// Fence first, then end the busy call.
	m.mu.Lock()
	m.closed = true
	close(m.stop)
	m.mu.Unlock()
	close(busy)
	waitClosed(t, done)
	if got := removed.Load(); got != 0 {
		t.Fatalf("%d marker removals after close", got)
	}
}

// Close that comes between the clock read of a preparation and its marker call
// rejects the call: no marker call starts after the fence, and no marker stays
// without a published snapshot, so a retry snapshots again.
func TestReadPreparationAdmitsMarkerCallAtomicallyWithClose(t *testing.T) {
	t.Parallel()
	var closeNow atomic.Bool
	var m *readManager
	m = newPreparationTestReadManager(t, func() time.Time {
		if closeNow.CompareAndSwap(true, false) {
			// The fence arrives after the stop check of the old code and before
			// its marker call.
			m.close(time.Millisecond)
		}
		return time.Now()
	})
	var touched atomic.Int32
	m.touchMarker = func(string, time.Time, bool) error {
		touched.Add(1)
		return nil
	}
	m.copyHook = func() { closeNow.Store(true) }
	e, err := m.begin("admit-id", writeMarkerSource(t))
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	if e.err == nil {
		t.Fatal("a preparation that close ended published its snapshot")
	}
	m.wg.Wait()
	if got := touched.Load(); got != 0 {
		t.Fatalf("%d marker calls started after close", got)
	}
}

// The default marker write, not only the test hook, is rejected after close and
// leaves no marker file behind.
func TestReadPreparationClosedBeforeMarkerLeavesNoMarker(t *testing.T) {
	t.Parallel()
	var closeNow atomic.Bool
	var m *readManager
	m = newPreparationTestReadManager(t, func() time.Time {
		if closeNow.CompareAndSwap(true, false) {
			m.close(time.Millisecond)
		}
		return time.Now()
	})
	m.copyHook = func() { closeNow.Store(true) }
	e, err := m.begin("no-marker", writeMarkerSource(t))
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	if e.err == nil {
		t.Fatal("a preparation that close ended published its snapshot")
	}
	m.wg.Wait()
	if _, err := os.Stat(m.readIDMarker("no-marker")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker after a preparation that close rejected: %v, want none", err)
	}
}

// A failed marker publication that close overtakes does not remove the marker:
// the cleanup is a new marker call, and a replacement helper can own the
// marker of the read_id by now.
func TestReadFailedMarkerPublicationDoesNotCleanUpAfterClose(t *testing.T) {
	t.Parallel()
	m := newPreparationTestReadManager(t, time.Now)
	errInjected := errors.New("injected marker failure")
	m.chtimesMarker = func(string, time.Time, time.Time) error {
		m.close(time.Millisecond)
		return errInjected
	}
	var removed atomic.Int32
	m.removeMarker = func(path string) error {
		removed.Add(1)
		return os.Remove(path)
	}
	err := m.writeReadIDMarker("closed-cleanup", time.Now(), true, true)
	if !errors.Is(err, errInjected) {
		t.Fatalf("writeReadIDMarker: %v, want the injected error", err)
	}
	if got := removed.Load(); got != 0 {
		t.Fatalf("%d marker removals after close", got)
	}
}
