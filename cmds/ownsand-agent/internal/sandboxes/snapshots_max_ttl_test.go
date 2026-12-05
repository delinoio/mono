// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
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

// TestMaxTTLCancelsUnpublishedCapture holds a capture across the maximum
// deadline. Tick cancels it, so it publishes no READY snapshot, and the end
// proceeds once the runtime call returns. A published snapshot stays.
func TestMaxTTLCancelsUnpublishedCapture(t *testing.T) {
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

// TestIdleTTLLeavesCaptureRunning keeps the idle-TTL behavior: the capture
// publishes, and the sandbox ends afterward.
func TestIdleTTLLeavesCaptureRunning(t *testing.T) {
	e := newEnv(t)
	sandboxID := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	snapID, _ := uuidv7.NewString()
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
