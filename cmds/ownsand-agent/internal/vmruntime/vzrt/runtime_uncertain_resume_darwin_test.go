// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/Code-Hex/vz/v3"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// snapshotRig is a runtime with one VM whose native state is a test double
// that the test steers: the native calls succeed, but the observed state
// follows the test, not the call.
type snapshotRig struct {
	r       *Runtime
	v       *vm
	calls   *pauseNativeCalls
	flushes *atomic.Int32
	state   *atomic.Int64
	// stallResume keeps the state Resuming after a successful native Resume.
	stallResume atomic.Bool
	// failResume makes the native Resume return an error.
	failResume atomic.Bool
}

func newSnapshotRig(t *testing.T) *snapshotRig {
	t.Helper()
	var flushes atomic.Int32
	r, v, calls := newPauseTestRuntime(t, false, func(context.Context, *vm) error { flushes.Add(1); return nil })
	rig := &snapshotRig{r: r, v: v, calls: calls, flushes: &flushes, state: new(atomic.Int64)}
	rig.state.Store(int64(vz.VirtualMachineStateRunning))
	v.ops = &machineOps{
		pause: func() error {
			calls.pause.Add(1)
			rig.state.Store(int64(vz.VirtualMachineStatePaused))
			return nil
		},
		resume: func() error {
			calls.resume.Add(1)
			if rig.failResume.Load() {
				return errors.New("resume rejected")
			}
			if rig.stallResume.Load() {
				rig.state.Store(int64(vz.VirtualMachineStateResuming))
				return nil
			}
			rig.state.Store(int64(vz.VirtualMachineStateRunning))
			return nil
		},
		state: func() vz.VirtualMachineState { return vz.VirtualMachineState(rig.state.Load()) },
	}
	// A disk-only capture of a Linux guest: it copies disk.img.
	v.dir = t.TempDir()
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	return rig
}

func (rig *snapshotRig) setState(s vz.VirtualMachineState) { rig.state.Store(int64(s)) }

func (rig *snapshotRig) stateUncertain() bool {
	rig.v.mu.Lock()
	defer rig.v.mu.Unlock()
	return rig.v.stateUncertain
}

// captured reports whether a disk copy exists in dir.
func captured(t *testing.T, dir string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(dir, snapDisk))
	return err == nil
}

// snapshotWithStalledResume runs a snapshot of the running source whose
// post-resume poll expires, and checks the uncertain outcome. The caller sets
// the native state afterwards: the transition can finish after the poll ended.
func snapshotWithStalledResume(t *testing.T, rig *snapshotRig) {
	t.Helper()
	rig.stallResume.Store(true)
	dir := filepath.Join(t.TempDir(), "first")
	info, err := rig.r.Snapshot(t.Context(), rig.v, dir)
	if !errors.Is(err, vmruntime.ErrStateUncertain) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Snapshot = %v, want ErrStateUncertain and the deadline cause", err)
	}
	// The conservative PAUSED claim and the uncertainty reach the manager,
	// which then saves no READY record and refuses a fresh capture.
	if info.SourceState != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || !info.SourceStateUncertain {
		t.Fatalf("Snapshot info = %+v, want PAUSED and uncertain", info)
	}
	if !rig.stateUncertain() {
		t.Fatal("the adapter trusts its paused flag after an unconfirmed resume")
	}
	rig.stallResume.Store(false)
}

// TestSnapshotResumeTimeoutThenRunningNeedsAFreshPause covers the transition
// that finishes after the poll stopped: the adapter must not copy the disk of
// the running source on its stale paused flag.
func TestSnapshotResumeTimeoutThenRunningNeedsAFreshPause(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		rig := newSnapshotRig(t)
		snapshotWithStalledResume(t, rig)
		rig.setState(vz.VirtualMachineStateRunning)
		if n := rig.calls.pause.Load(); n != 1 {
			t.Fatalf("first snapshot made %d native pauses, want 1", n)
		}

		dir := filepath.Join(t.TempDir(), "second")
		info, err := rig.r.Snapshot(t.Context(), rig.v, dir)
		if err != nil {
			t.Fatalf("second Snapshot = %v", err)
		}
		if info.SourceStateUncertain || info.SourceState != ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED {
			t.Fatalf("second Snapshot info = %+v, want a settled source", info)
		}
		// The running VM was flushed and paused again before the copy.
		if n, f := rig.calls.pause.Load(), rig.flushes.Load(); n != 2 || f != 2 {
			t.Fatalf("pauses = %d, flushes = %d, want 2 and 2", n, f)
		}
		if !captured(t, dir) || pausedFlag(rig.v) || rig.stateUncertain() {
			t.Fatalf("captured = %v, paused = %v, uncertain = %v", captured(t, dir), pausedFlag(rig.v), rig.stateUncertain())
		}
	})
}

// TestSnapshotUnsettledStateCapturesNothing keeps the source uncertain while
// the native resume has not settled.
func TestSnapshotUnsettledStateCapturesNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		rig := newSnapshotRig(t)
		snapshotWithStalledResume(t, rig)
		rig.setState(vz.VirtualMachineStateResuming)

		dir := filepath.Join(t.TempDir(), "second")
		info, err := rig.r.Snapshot(t.Context(), rig.v, dir)
		if !errors.Is(err, vmruntime.ErrStateUncertain) || !info.SourceStateUncertain {
			t.Fatalf("Snapshot = %+v, %v, want ErrStateUncertain and an uncertain source", info, err)
		}
		if info.SourceState != ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED {
			t.Fatalf("Snapshot claims state %v without a confirmed state", info.SourceState)
		}
		if captured(t, dir) || rig.calls.pause.Load() != 1 || rig.calls.resume.Load() != 1 {
			t.Fatalf("captured = %v, pauses = %d, resumes = %d, want no capture and no new native call",
				captured(t, dir), rig.calls.pause.Load(), rig.calls.resume.Load())
		}
		if !rig.stateUncertain() {
			t.Fatal("an unsettled state cleared the uncertainty")
		}
	})
}

// TestResumeReconcilesARunningVMAfterAnUncertainResume covers the recovery
// command: a VM that the timed-out resume already moved to Running needs no
// native call.
func TestResumeReconcilesARunningVMAfterAnUncertainResume(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		rig := newSnapshotRig(t)
		snapshotWithStalledResume(t, rig)
		rig.setState(vz.VirtualMachineStateRunning)

		if err := rig.r.Resume(t.Context(), rig.v); err != nil {
			t.Fatalf("Resume = %v", err)
		}
		if n := rig.calls.resume.Load(); n != 1 {
			t.Fatalf("Resume made a native call on a running VM: %d resume calls, want 1", n)
		}
		if pausedFlag(rig.v) || rig.stateUncertain() {
			t.Fatalf("paused = %v, uncertain = %v after the reconcile", pausedFlag(rig.v), rig.stateUncertain())
		}
	})
}

// TestPauseReconcilesAPausedVMAfterAnUncertainPause covers a pause that took
// effect after its poll stopped: the guest is stopped, so the next Pause needs
// neither a flush nor a native call.
func TestPauseReconcilesAPausedVMAfterAnUncertainPause(t *testing.T) {
	t.Parallel()
	rig := newSnapshotRig(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rig.v.ops.pause = func() error {
		rig.calls.pause.Add(1)
		rig.setState(vz.VirtualMachineStatePausing)
		cancel()
		return nil
	}
	if err := rig.r.Pause(ctx, rig.v); !errors.Is(err, vmruntime.ErrStateUncertain) {
		t.Fatalf("Pause = %v, want ErrStateUncertain", err)
	}
	if pausedFlag(rig.v) || !rig.stateUncertain() {
		t.Fatalf("paused = %v, uncertain = %v after an unconfirmed pause", pausedFlag(rig.v), rig.stateUncertain())
	}
	rig.setState(vz.VirtualMachineStatePaused)

	if err := rig.r.Pause(t.Context(), rig.v); err != nil {
		t.Fatalf("second Pause = %v", err)
	}
	if n, f := rig.calls.pause.Load(), rig.flushes.Load(); n != 1 || f != 1 {
		t.Fatalf("pauses = %d, flushes = %d, want 1 and 1 (no flush or native call on a paused VM)", n, f)
	}
	if !pausedFlag(rig.v) || rig.stateUncertain() {
		t.Fatalf("paused = %v, uncertain = %v after the reconcile", pausedFlag(rig.v), rig.stateUncertain())
	}
}

// TestUncertainStateKeepsTerminalObservations keeps the exit path: a VM that
// ended after an unconfirmed transition reports the terminal error, not a
// state uncertainty, and a snapshot claims no source state.
func TestUncertainStateKeepsTerminalObservations(t *testing.T) {
	t.Parallel()
	for _, terminal := range []vz.VirtualMachineState{vz.VirtualMachineStateStopped, vz.VirtualMachineStateError} {
		t.Run(terminal.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rig := newSnapshotRig(t)
				snapshotWithStalledResume(t, rig)
				rig.setState(terminal)

				if err := rig.r.Resume(t.Context(), rig.v); !errors.Is(err, errVMTerminalState) || errors.Is(err, vmruntime.ErrStateUncertain) {
					t.Fatalf("Resume = %v, want errVMTerminalState without ErrStateUncertain", err)
				}
				if err := rig.r.Pause(t.Context(), rig.v); !errors.Is(err, errVMTerminalState) || errors.Is(err, vmruntime.ErrStateUncertain) {
					t.Fatalf("Pause = %v, want errVMTerminalState without ErrStateUncertain", err)
				}
				dir := filepath.Join(t.TempDir(), "second")
				info, err := rig.r.Snapshot(t.Context(), rig.v, dir)
				if !errors.Is(err, errVMTerminalState) || errors.Is(err, vmruntime.ErrStateUncertain) {
					t.Fatalf("Snapshot = %v, want errVMTerminalState without ErrStateUncertain", err)
				}
				if info.SourceStateUncertain || info.SourceState != ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED || captured(t, dir) {
					t.Fatalf("Snapshot info = %+v, captured = %v, want no claim and no capture", info, captured(t, dir))
				}
			})
		})
	}
}

// TestSnapshotConfirmedPausedResumeFailureKeepsPausedHandling keeps the
// existing outcome of a resume that the framework rejected: the source is
// known to be paused, so the flag stays and the snapshot claims no uncertainty.
func TestSnapshotConfirmedPausedResumeFailureKeepsPausedHandling(t *testing.T) {
	t.Parallel()
	rig := newSnapshotRig(t)
	rig.failResume.Store(true)
	dir := filepath.Join(t.TempDir(), "first")
	info, err := rig.r.Snapshot(t.Context(), rig.v, dir)
	if err == nil || errors.Is(err, vmruntime.ErrStateUncertain) {
		t.Fatalf("Snapshot = %v, want a resume error without ErrStateUncertain", err)
	}
	if info.SourceState != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || info.SourceStateUncertain {
		t.Fatalf("Snapshot info = %+v, want PAUSED and certain", info)
	}
	if !pausedFlag(rig.v) || rig.stateUncertain() {
		t.Fatalf("paused = %v, uncertain = %v, want a trusted paused flag", pausedFlag(rig.v), rig.stateUncertain())
	}

	// The paused source is captured as it is: no new pause, flush or copy
	// before the next capture, and no resume of a VM that this call did not pause.
	rig.failResume.Store(false)
	second := filepath.Join(t.TempDir(), "second")
	if _, err := rig.r.Snapshot(t.Context(), rig.v, second); err != nil {
		t.Fatalf("second Snapshot = %v", err)
	}
	if n, f, res := rig.calls.pause.Load(), rig.flushes.Load(), rig.calls.resume.Load(); n != 1 || f != 1 || res != 1 {
		t.Fatalf("pauses = %d, flushes = %d, resumes = %d, want 1, 1 and 1", n, f, res)
	}
	if !captured(t, second) {
		t.Fatal("the paused source was not captured")
	}
}

// TestSnapshotFailsWhenAnArtifactSizeCannotBeRead keeps a capture with an
// unreadable required artifact from reaching the manager as a success, which
// would publish a READY snapshot.
func TestSnapshotFailsWhenAnArtifactSizeCannotBeRead(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		rig := newSnapshotRig(t)
		injected := errors.New("injected stat failure")
		dir := filepath.Join(t.TempDir(), "snapshot")
		rig.r.statArtifact = func(path string) (os.FileInfo, error) {
			// The disk copy already exists when its size is read.
			if !captured(t, dir) {
				t.Error("the size was read before the disk copy")
			}
			return nil, injected
		}
		info, err := rig.r.Snapshot(t.Context(), rig.v, dir)
		if !errors.Is(err, injected) || info.SizeBytes != 0 {
			t.Fatalf("Snapshot = %+v, %v, want the stat failure", info, err)
		}
	})
}
