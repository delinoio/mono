// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestsync"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func (v *vm) setState(ctx context.Context, state vmAPIState) error {
	if err := v.api.call(ctx, http.MethodPatch, "/vm", vmState{State: state}); err != nil {
		return err
	}
	v.setPaused(state == vmStatePaused)
	return nil
}

func (v *vm) setPaused(paused bool) {
	v.mu.Lock()
	v.paused = paused
	v.mu.Unlock()
}

// transitionState confirms the live state when a PATCH may have applied
// before the HTTP connection failed. A canceled caller can still leave
// a changed VM, so the readback has a separate deadline.
func (v *vm) transitionState(ctx context.Context, requested, target vmAPIState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := v.setState(ctx, requested)
	if _, ambiguous := errors.AsType[*url.Error](err); !ambiguous || v.hasExited() {
		return err
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stateRecoveryRequestTimeout)
	defer cancel()
	actual, readErr := v.api.state(readCtx)
	if v.hasExited() {
		return err
	}
	if readErr != nil {
		return fmt.Errorf("%w after %w (readback: %w)", vmruntime.ErrStateUncertain, err, readErr)
	}
	v.setPaused(actual == vmStatePaused)
	if actual == target {
		return nil
	}
	return err
}

// Pause flushes the guest page cache and then stops the vCPUs and keeps the
// memory. The flush makes a later disk copy of the paused VM (Snapshot of
// an already paused sandbox) hold every write completed before the pause.
func (r *Runtime) Pause(ctx context.Context, m vmruntime.VM) error {
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return err
	}
	r.syncBeforePause(ctx, v)
	return v.transitionState(ctx, vmStatePaused, vmStatePaused)
}

func (r *Runtime) syncBeforePause(ctx context.Context, v *vm) {
	if err := guestsync.Sync(ctx, v.id, v.Dial); err != nil {
		r.logger.Warn("guest sync before pause failed", "sandbox_id", v.id, "error", err)
	}
}

// Resume continues the vCPUs.
func (r *Runtime) Resume(ctx context.Context, m vmruntime.VM) error {
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return err
	}
	return v.transitionState(ctx, vmStateResumed, vmStateRunning)
}

// recoverSnapshotPause reconciles a pause for which Firecracker did not
// return an acknowledgement. Each request gets only part of the recovery
// budget so a stalled read leaves time to resume and verify the result.
func (r *Runtime) recoverSnapshotPause(ctx context.Context, v *vm) vmruntime.SnapshotInfo {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), snapshotPauseRecoveryTimeout)
	defer cancel()
	readState := func() (vmAPIState, error) {
		reqCtx, cancel := context.WithTimeout(ctx, stateRecoveryRequestTimeout)
		defer cancel()
		return v.api.state(reqCtx)
	}

	if v.hasExited() {
		return vmruntime.SnapshotInfo{}
	}
	state, initialErr := readState()
	if state == vmStateRunning || v.hasExited() {
		return vmruntime.SnapshotInfo{}
	}

	reqCtx, cancelResume := context.WithTimeout(ctx, stateRecoveryRequestTimeout)
	resumeErr := v.setState(reqCtx, vmStateResumed)
	cancelResume()
	if resumeErr == nil || v.hasExited() {
		return vmruntime.SnapshotInfo{}
	}
	state, stateErr := readState()
	if state == vmStateRunning || v.hasExited() {
		return vmruntime.SnapshotInfo{}
	}
	r.logger.Error("recovery after lost snapshot pause reply failed", "sandbox_id", v.id,
		"initial_state_error", initialErr, "resume_error", resumeErr, "state", state, "state_error", stateErr)
	if state == vmStatePaused {
		v.setPaused(true)
		return vmruntime.SnapshotInfo{SourceState: ownsandv1.SandboxState_SANDBOX_STATE_PAUSED}
	}
	return vmruntime.SnapshotInfo{SourceStateUncertain: true}
}

// Snapshot writes the disk and, for NONE sandboxes, the memory state.
// OUTBOUND sandboxes get disk-only snapshots: their guest network
// configuration is in memory and would not match the link of a restored
// sandbox.
func (r *Runtime) Snapshot(ctx context.Context, m vmruntime.VM, dir string) (info vmruntime.SnapshotInfo, err error) {
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	v.mu.Lock()
	wasPaused := v.paused
	v.mu.Unlock()
	// An already paused VM was flushed before it paused.
	if !wasPaused {
		r.syncBeforePause(ctx, v)
		if err := ctx.Err(); err != nil {
			return vmruntime.SnapshotInfo{}, err
		}
		// Firecracker can pause the VM before it replies. Let the request
		// finish within the API client timeout so cancellation cannot hide
		// a successful pause that we need to undo.
		if err := v.setState(context.WithoutCancel(ctx), vmStatePaused); err != nil {
			// Client.Do returns a URL error when the request fails to get
			// an HTTP response. Firecracker may already have paused the VM.
			if _, uncertain := errors.AsType[*url.Error](err); uncertain {
				return r.recoverSnapshotPause(ctx, v), err
			}
			return vmruntime.SnapshotInfo{}, err
		}
		defer func() {
			rerr := v.transitionState(context.WithoutCancel(ctx), vmStateResumed, vmStateRunning)
			if rerr == nil {
				return
			}
			r.logger.Error("resume after snapshot failed", "sandbox_id", v.id, "error", rerr)
			// A VM left paused while the manager reports it running must not
			// yield a READY snapshot; an earlier capture error takes priority.
			// The exit watcher records terminal state for an exited source.
			info = vmruntime.SnapshotInfo{}
			if !v.hasExited() {
				info.SourceState = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
				info.SourceStateUncertain = errors.Is(rerr, vmruntime.ErrStateUncertain)
			}
			if err == nil {
				err = fmt.Errorf("fcrt: resume after snapshot: %w", rerr)
			}
		}()
	}
	if err := ctx.Err(); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if v.network == ownsandv1.NetworkMode_NETWORK_MODE_NONE {
		if err := v.captureSnapshot(ctx, dir, true); err != nil {
			return vmruntime.SnapshotInfo{}, err
		}
		info.HasMemoryState = true
	}
	if err := copySnapshotDisk(ctx, filepath.Join(v.dir, diskFile), filepath.Join(dir, snapDisk)); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	size, err := r.snapshotArtifactSize(dir, info.HasMemoryState)
	if err != nil {
		// No READY record may describe an incomplete artifact set.
		return vmruntime.SnapshotInfo{}, err
	}
	info.SizeBytes = size
	info.FilesSynced = true
	return info, nil
}

// snapshotArtifactSize verifies the artifact set that the capture mode
// requires (the disk image, plus the VM state and the memory file for a memory
// capture) and returns the sum of their sizes. A missing file, a file that is
// not a regular file or a size read failure is an error, so that a snapshot
// is never recorded with a missing artifact or an understated size.
func (r *Runtime) snapshotArtifactSize(dir string, memory bool) (int64, error) {
	names := []string{snapDisk}
	if memory {
		names = []string{snapState, snapMemory, snapDisk}
	}
	stat := r.statArtifact
	if stat == nil {
		stat = os.Stat
	}
	var total int64
	for _, name := range names {
		st, err := stat(filepath.Join(dir, name))
		if err != nil {
			return 0, fmt.Errorf("fcrt: verify snapshot artifact %s: %w", name, err)
		}
		if !st.Mode().IsRegular() {
			return 0, fmt.Errorf("fcrt: snapshot artifact %s is not a regular file", name)
		}
		total += st.Size()
	}
	return total, nil
}
