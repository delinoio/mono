// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// startBlockedCapture starts a snapshot create whose runtime call blocks
// until the returned release func runs.
func startBlockedCapture(t *testing.T, e *env, sandboxID, snapID string) (release func(), done chan claimedCreateResult) {
	t.Helper()
	e.rt.snapStarted = make(chan struct{})
	e.rt.snapBlock = make(chan struct{})
	release = sync.OnceFunc(func() { close(e.rt.snapBlock) })
	t.Cleanup(release)
	done = make(chan claimedCreateResult, 1)
	go func() {
		entry, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID})
		done <- claimedCreateResult{entry, err}
	}()
	select {
	case <-e.rt.snapStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("snapshot did not enter the runtime")
	}
	return release, done
}

// teardownBoundary names a point at which an expiry teardown of the source
// sandbox is observed.
type teardownBoundary string

const (
	// teardownStart is the entry of the end, before it records DELETING.
	teardownStart teardownBoundary = "teardown start"
	// teardownRuntimeDelete is the first runtime delete call of the end.
	teardownRuntimeDelete teardownBoundary = "first runtime delete"
)

// teardownObservation is what a capture milestone check reported at one
// teardown boundary: nil when the milestone had already been reached.
type teardownObservation struct {
	boundary  teardownBoundary
	milestone error
}

// teardownObserver collects the capture milestone state at the teardown
// boundaries. The hooks run on the expiry worker goroutine, so the test
// goroutine reads the observations after the sandbox ended, through require.
type teardownObserver struct {
	mu   sync.Mutex
	seen []teardownObservation
}

// observeTeardown installs the teardown hooks of the manager and the fake
// runtime. At each boundary it runs milestone, which must not hold or wait for
// the command lock of the source sandbox.
func observeTeardown(e *env, milestone func() error) *teardownObserver {
	o := &teardownObserver{}
	record := func(boundary teardownBoundary) {
		err := milestone()
		o.mu.Lock()
		defer o.mu.Unlock()
		o.seen = append(o.seen, teardownObservation{boundary: boundary, milestone: err})
	}
	e.m.beforeEndCommit = func() { record(teardownStart) }
	e.rt.onDelete = func(string) { record(teardownRuntimeDelete) }
	return o
}

// require checks that the teardown reached both boundaries, in order, and that
// the capture milestone preceded each of them.
func (o *teardownObserver) require(t *testing.T) {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	want := []teardownBoundary{teardownStart, teardownRuntimeDelete}
	if len(o.seen) != len(want) {
		t.Fatalf("teardown boundaries observed = %v, want %v", o.seen, want)
	}
	for i, obs := range o.seen {
		if obs.boundary != want[i] {
			t.Fatalf("teardown boundary %d = %q, want %q", i, obs.boundary, want[i])
		}
		if obs.milestone != nil {
			t.Errorf("at the %s the capture milestone was not reached: %v", obs.boundary, obs.milestone)
		}
	}
}

// unpublishedCaptureCleaned reports whether the canceled capture left no
// record, no report entry, no content directory and no running capture. The
// pending entry itself can still exist: it ends when the create command
// releases its claim, after the command lock of the source sandbox is free.
func unpublishedCaptureCleaned(e *env, snapID string) error {
	var problems []error
	if e.m.HasSnapshot(snapID) {
		problems = append(problems, errors.New("the canceled capture is known to the manager"))
	}
	for _, snap := range e.m.StateReport(2, nil).GetSnapshots() {
		if snap.GetSnapshotId() == snapID {
			problems = append(problems, fmt.Errorf("the state report holds the canceled capture: %v", snap))
		}
	}
	if dir, err := e.m.ImportDir(snapID); err != nil {
		problems = append(problems, err)
	} else if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		problems = append(problems, fmt.Errorf("the canceled capture directory still exists: %v", err))
	}
	e.m.mu.Lock()
	if pending := e.m.pending[snapID]; pending != nil && pending.capturing {
		problems = append(problems, errors.New("the canceled capture still runs"))
	}
	e.m.mu.Unlock()
	return errors.Join(problems...)
}

// snapshotPublishedReady reports whether the snapshot was published as READY.
func snapshotPublishedReady(e *env, snapID string) error {
	if !e.m.HasSnapshot(snapID) {
		return errors.New("the snapshot is not published")
	}
	for _, snap := range e.m.StateReport(2, nil).GetSnapshots() {
		if snap.GetSnapshotId() == snapID {
			if snap.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
				return fmt.Errorf("snapshot state = %v, want READY", snap.GetState())
			}
			return nil
		}
	}
	return errors.New("the state report has no entry for the snapshot")
}

// TestMaxTTLCancelsUnpublishedCapture holds a capture across the maximum
// deadline. Tick cancels it, so it publishes no READY snapshot, and the end
// proceeds once the runtime call returns. A published snapshot stays. The
// teardown must start and first delete the VM only after the canceled capture
// completed its cleanup, even when the test sees the capture result later.
func TestMaxTTLCancelsUnpublishedCapture(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sandboxID := e.create(10*time.Minute, 30*time.Minute).GetSandboxId()
	// A paused sandbox has no idle clock, so only the maximum TTL expires.
	if _, err := e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: sandboxID}); err != nil {
		t.Fatal(err)
	}
	keptID, _ := uuidv7.NewString()
	if _, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: keptID, SandboxId: sandboxID}); err != nil {
		t.Fatalf("published snapshot: %v", err)
	}
	e.rt.snapStarted, e.rt.snapBlock = nil, nil

	snapID, _ := uuidv7.NewString()
	teardown := observeTeardown(e, func() error { return unpublishedCaptureCleaned(e, snapID) })
	release, done := startBlockedCapture(t, e, sandboxID, snapID)
	e.clk.Advance(31 * time.Minute)
	e.m.Tick(t.Context(), false)
	// The runtime ignores the cancellation, as a disk copy can. The end
	// waits for the capture to return.
	if got, _ := e.m.State(sandboxID); got == ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatal("sandbox ended while the runtime still held the capture")
	}
	release()
	select {
	case res := <-done:
		requireErrCode(t, res.err, ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "capture across the maximum deadline")
		if res.entry != nil {
			t.Fatalf("capture published %v", res.entry)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("capture did not return")
	}
	waitState(t, e.m, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	teardown.require(t)
	if reason := endReason(e.m, sandboxID); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("end reason %v, want MAX_TTL_EXPIRED", reason)
	}
	if e.m.HasSnapshot(snapID) {
		t.Error("the canceled capture is known to the manager")
	}
	if n := e.pendingCount(); n != 0 {
		t.Errorf("pending snapshots = %d, want 0", n)
	}
	if !e.m.HasSnapshot(keptID) {
		t.Error("the published snapshot was removed")
	}
	for _, snap := range e.m.StateReport(2, nil).GetSnapshots() {
		if snap.GetSnapshotId() == snapID {
			t.Errorf("state report holds the canceled capture: %v", snap)
		}
	}
}

// startCancelableCapture starts a capture whose runtime call returns as soon
// as the capture context ends and never returns otherwise.
func startCancelableCapture(t *testing.T, e *env, sandboxID, snapID string) chan claimedCreateResult {
	t.Helper()
	e.rt.snapReturnsOnCancel = true
	_, done := startBlockedCapture(t, e, sandboxID, snapID)
	return done
}

// TestMaxTTLCancelsCaptureWhenIdleDeadlineIsEarlier passes both deadlines
// before a tick. The selected end reason is IDLE_TTL_EXPIRED, yet the passed
// maximum deadline still cancels the unpublished capture.
func TestMaxTTLCancelsCaptureWhenIdleDeadlineIsEarlier(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sandboxID := e.create(10*time.Minute, 30*time.Minute).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	done := startCancelableCapture(t, e, sandboxID, snapID)
	e.clk.Advance(31 * time.Minute)
	e.m.Tick(t.Context(), false)
	requireMaxTTLAbort(t, e, awaitCapture(t, done), snapID)
	waitState(t, e.m, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if reason := endReason(e.m, sandboxID); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("end reason %v, want IDLE_TTL_EXPIRED", reason)
	}
}

// TestMaxTTLCancelsCaptureAfterIdleTeardownStarted ticks at the idle
// deadline, which sets the ending flag and leaves the capture running, and
// ticks again after the maximum deadline. The second tick cancels the capture.
func TestMaxTTLCancelsCaptureAfterIdleTeardownStarted(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sandboxID := e.create(10*time.Minute, 30*time.Minute).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	done := startCancelableCapture(t, e, sandboxID, snapID)
	e.clk.Advance(11 * time.Minute)
	e.m.Tick(t.Context(), false)
	select {
	case res := <-done:
		t.Fatalf("capture returned at the idle deadline: %v, %v", res.entry, res.err)
	case <-time.After(100 * time.Millisecond):
	}
	e.clk.Advance(20 * time.Minute)
	e.m.Tick(t.Context(), false)
	requireMaxTTLAbort(t, e, awaitCapture(t, done), snapID)
	waitState(t, e.m, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if reason := endReason(e.m, sandboxID); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("end reason %v, want IDLE_TTL_EXPIRED", reason)
	}
}

// TestIdleTTLLeavesCaptureRunning keeps the idle-TTL behavior: the capture
// publishes, and the sandbox ends afterward. The teardown must start and first
// delete the VM only after the READY snapshot was published, even when the test
// sees the capture result later.
func TestIdleTTLLeavesCaptureRunning(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sandboxID := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	teardown := observeTeardown(e, func() error { return snapshotPublishedReady(e, snapID) })
	release, done := startBlockedCapture(t, e, sandboxID, snapID)
	e.clk.Advance(11 * time.Minute)
	e.m.Tick(t.Context(), false)
	release()
	select {
	case res := <-done:
		if res.err != nil || res.entry.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
			t.Fatalf("capture across the idle deadline = %v, %v; want READY", res.entry, res.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("capture did not return")
	}
	waitState(t, e.m, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	teardown.require(t)
	if reason := endReason(e.m, sandboxID); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("end reason %v, want IDLE_TTL_EXPIRED", reason)
	}
}

// awaitCapture waits for the result of a started capture.
func awaitCapture(t *testing.T, done chan claimedCreateResult) claimedCreateResult {
	t.Helper()
	select {
	case res := <-done:
		return res
	case <-time.After(5 * time.Second):
		t.Fatal("capture did not return")
		return claimedCreateResult{}
	}
}

// requireMaxTTLAbort checks that a capture result is ABORTED and left no
// published snapshot.
func requireMaxTTLAbort(t *testing.T, e *env, res claimedCreateResult, snapID string) {
	t.Helper()
	requireErrCode(t, res.err, ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "capture at the maximum deadline")
	if res.entry != nil {
		t.Fatalf("capture published %v", res.entry)
	}
	requireNoSnapshotTrace(t, e, snapID)
}

// TestMaxTTLAbortsCaptureBeforeTick finishes a capture after the maximum
// deadline passed but before the manager ticked. It must not publish.
func TestMaxTTLAbortsCaptureBeforeTick(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sandboxID := e.create(10*time.Minute, 30*time.Minute).GetSandboxId()
	// A paused sandbox has no idle clock, so only the maximum TTL expires.
	if _, err := e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: sandboxID}); err != nil {
		t.Fatal(err)
	}
	snapID, _ := uuidv7.NewString()
	release, done := startBlockedCapture(t, e, sandboxID, snapID)
	e.clk.Advance(31 * time.Minute)
	release()
	requireMaxTTLAbort(t, e, awaitCapture(t, done), snapID)
}

// TestMaxTTLAbortsCaptureDuringIdleTeardown finishes a capture after the
// idle teardown began and the maximum deadline passed without a tick. The
// capture is not published.
func TestMaxTTLAbortsCaptureDuringIdleTeardown(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sandboxID := e.create(10*time.Minute, 30*time.Minute).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	release, done := startBlockedCapture(t, e, sandboxID, snapID)
	// The idle tick starts the teardown, which waits for the capture.
	e.clk.Advance(11 * time.Minute)
	e.m.Tick(t.Context(), false)
	e.clk.Advance(20 * time.Minute)
	release()
	requireMaxTTLAbort(t, e, awaitCapture(t, done), snapID)
	waitState(t, e.m, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
}

// TestMaxTTLAbortsCaptureCrossingMaxAfterStaging moves the clock across the
// maximum deadline after the capture record is staged. The staged record is
// removed.
func TestMaxTTLAbortsCaptureCrossingMaxAfterStaging(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sandboxID := e.create(10*time.Minute, 30*time.Minute).GetSandboxId()
	if _, err := e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: sandboxID}); err != nil {
		t.Fatal(err)
	}
	snapID, _ := uuidv7.NewString()
	e.m.SetSnapshotPublishHookForTest(func(string) { e.clk.Advance(31 * time.Minute) })
	entry, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID})
	requireMaxTTLAbort(t, e, claimedCreateResult{entry, err}, snapID)
}

// TestMaxTTLAbortsCaptureAdmittedAtMax rejects a capture that starts at the
// maximum deadline before any tick.
func TestMaxTTLAbortsCaptureAdmittedAtMax(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sandboxID := e.create(10*time.Minute, 30*time.Minute).GetSandboxId()
	if _, err := e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: sandboxID}); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(30 * time.Minute)
	snapID, _ := uuidv7.NewString()
	entry, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: sandboxID})
	requireMaxTTLAbort(t, e, claimedCreateResult{entry, err}, snapID)
}

// TestIdleExpiryBeforeMaxStillPublishesCapture is the control: a capture
// that finishes after the idle deadline and before the maximum deadline,
// without a tick, publishes.
func TestIdleExpiryBeforeMaxStillPublishesCapture(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sandboxID := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
	release, done := startBlockedCapture(t, e, sandboxID, snapID)
	e.clk.Advance(11 * time.Minute)
	release()
	res := awaitCapture(t, done)
	if res.err != nil || res.entry.GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("capture after the idle deadline = %v, %v; want READY", res.entry, res.err)
	}
}
