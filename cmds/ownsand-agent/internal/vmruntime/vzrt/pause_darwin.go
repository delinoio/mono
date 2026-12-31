// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Code-Hex/vz/v3"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestsync"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// waitState waits until the VM reaches want, exits, or the context ends.
func waitState(ctx context.Context, state func() vz.VirtualMachineState, want vz.VirtualMachineState) error {
	t := time.NewTicker(10 * time.Millisecond)
	defer t.Stop()
	for {
		current := state()
		if current == want {
			return nil
		}
		if terminalState(current) {
			return fmt.Errorf("vzrt: VM state %v, want %v: %w", current, want, errVMTerminalState)
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("vzrt: VM state %v, want %v: %w", current, want, err)
		}
		select {
		case <-ctx.Done():
		case <-t.C:
		}
	}
}

// confirmTransition waits for the VM to reach want after a native pause or
// resume call that returned success. The VM can still reach want after the
// context ends, so an unconfirmed transition wraps vmruntime.ErrStateUncertain
// next to the context cause: the sandbox manager then reconciles the live VM
// on the next request and does not answer from its cached state. A terminal
// VM state is a confirmed outcome and keeps its own error.
func confirmTransition(ctx context.Context, state func() vz.VirtualMachineState, want vz.VirtualMachineState) error {
	err := waitState(ctx, state, want)
	if err == nil || errors.Is(err, errVMTerminalState) {
		return err
	}
	return fmt.Errorf("%w: %w", vmruntime.ErrStateUncertain, err)
}

// Pause flushes the guest page cache and then stops the vCPUs and keeps the
// memory. The flush makes a later disk copy of the paused VM hold every
// write completed before the pause.
//
// Pause starts no native call once ctx has ended: the check runs before the
// flush and again after it, because the flush can return late (or fail) when
// the command was canceled while it ran. A flush failure with a live ctx only
// logs, so the pause still happens.
func (r *Runtime) Pause(ctx context.Context, m vmruntime.VM) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return err
	}
	machine, _, err := v.current()
	if err != nil {
		return err
	}
	live, read, err := v.reconcileState(v.nativeOps(machine).state)
	if err != nil {
		return err
	}
	if read && live == vz.VirtualMachineStatePaused {
		// An earlier pause took effect although its poll saw no Paused state.
		// The guest is stopped, so neither a flush nor a native call can run.
		r.logger.Info("VM already paused", "sandbox_id", v.id)
		return nil
	}
	r.flushForPause(ctx, v)
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.pauseVM(ctx, v)
}

func (r *Runtime) flushForPause(ctx context.Context, v *vm) {
	flush := func(ctx context.Context, v *vm) error { return guestsync.Sync(ctx, v.id, v.Dial) }
	if r.flushGuestFn != nil {
		flush = r.flushGuestFn
	}
	if err := flush(ctx, v); err != nil {
		r.logger.Warn("guest sync before pause failed", "sandbox_id", v.id, "error", err)
	}
}

func (r *Runtime) pauseVM(ctx context.Context, v *vm) error {
	machine, _, err := v.current()
	if err != nil {
		return err
	}
	ops := v.nativeOps(machine)
	if err := ops.pause(); err != nil {
		return fmt.Errorf("vzrt: pause: %w", err)
	}
	if err := confirmTransition(ctx, ops.state, vz.VirtualMachineStatePaused); err != nil {
		v.recordTransitionError(err)
		return err
	}
	v.recordTransition(true)
	return nil
}

// recordTransition records the confirmed outcome of a pause or resume.
func (v *vm) recordTransition(paused bool) {
	v.mu.Lock()
	v.paused, v.stateUncertain = paused, false
	v.mu.Unlock()
}

// recordTransitionError remembers that a pause or resume whose native call
// succeeded may still reach its target state. A definite outcome leaves the
// record as it is. The cached paused flag stays as it was, but stateUncertain
// stops every later command from trusting it.
func (v *vm) recordTransitionError(err error) {
	if !errors.Is(err, vmruntime.ErrStateUncertain) {
		return
	}
	v.mu.Lock()
	v.stateUncertain = true
	v.mu.Unlock()
}

// reconcileState replaces the paused flag with the native state while an
// earlier pause or resume is unconfirmed. It returns the native state it read
// and true, or false when the flag is trusted because nothing was unconfirmed.
//
// A native Paused or Running state is a confirmed outcome and clears the
// uncertainty. A terminal state returns errVMTerminalState, the same error as
// a terminal observation during a transition, so the exit watcher reconciles
// the VM. A transitional state (Pausing, Resuming and so on) leaves the VM
// uncertain and returns an error that wraps vmruntime.ErrStateUncertain: the
// transition that the timed-out command started has not settled, and the
// manager sends the command again.
func (v *vm) reconcileState(state func() vz.VirtualMachineState) (vz.VirtualMachineState, bool, error) {
	v.mu.Lock()
	uncertain := v.stateUncertain
	v.mu.Unlock()
	if !uncertain {
		return 0, false, nil
	}
	live := state()
	switch {
	case live == vz.VirtualMachineStatePaused:
		v.recordTransition(true)
	case live == vz.VirtualMachineStateRunning:
		v.recordTransition(false)
	case terminalState(live):
		return live, true, fmt.Errorf("vzrt: VM state %v after an unconfirmed pause or resume: %w", live, errVMTerminalState)
	default:
		return live, true, fmt.Errorf("%w: VM state %v after an unconfirmed pause or resume", vmruntime.ErrStateUncertain, live)
	}
	return live, true, nil
}

// Resume continues the vCPUs. It starts no native call once ctx has ended.
// When an earlier pause or resume is unconfirmed, it first reads the native
// state: a VM that is already running needs no native call, which would fail.
// The context check runs again after lookup and state reconciliation, because
// either step can block until the command is canceled.
func (r *Runtime) Resume(ctx context.Context, m vmruntime.VM) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return err
	}
	machine, _, err := v.current()
	if err != nil {
		return err
	}
	ops := v.nativeOps(machine)
	live, read, err := v.reconcileState(ops.state)
	if err != nil {
		return err
	}
	if read && live == vz.VirtualMachineStateRunning {
		// An earlier resume took effect although its poll saw no Running state.
		r.logger.Info("VM already running", "sandbox_id", v.id)
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ops.resume(); err != nil {
		return fmt.Errorf("vzrt: resume: %w", err)
	}
	if err := confirmTransition(ctx, ops.state, vz.VirtualMachineStateRunning); err != nil {
		v.recordTransitionError(err)
		return err
	}
	v.recordTransition(false)
	return nil
}

// Snapshot writes the disk and, for NONE sandboxes on Apple silicon, the
// memory state. OUTBOUND sandboxes get disk-only snapshots: their guest
// network configuration is in memory and would not match a restored
// sandbox's network stack.
func (r *Runtime) Snapshot(ctx context.Context, m vmruntime.VM, dir string) (vmruntime.SnapshotInfo, error) {
	if err := ctx.Err(); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	// An unconfirmed pause or resume can leave the paused flag stale, and a
	// stale flag would copy the disk of a running VM without a pause or flush,
	// or skip the resume of a source that was paused before the snapshot.
	if machine, _, cerr := v.current(); cerr == nil {
		if _, _, rerr := v.reconcileState(v.nativeOps(machine).state); rerr != nil {
			// No capture runs. A terminal VM claims no state (the exit watcher
			// reconciles it); an unsettled one stays uncertain for the manager.
			return vmruntime.SnapshotInfo{SourceStateUncertain: errors.Is(rerr, vmruntime.ErrStateUncertain)}, rerr
		}
	}
	v.mu.Lock()
	wasPaused := v.paused
	v.mu.Unlock()
	// A paused VM was flushed by its Pause; flush a running one before capture.
	info, err := vmruntime.SnapshotWithPause(r.logger, v.id, wasPaused,
		func() error {
			r.flushForPause(ctx, v)
			if err := ctx.Err(); err != nil {
				return err
			}
			// Wait for a pause that started so SnapshotWithPause can resume
			// the VM even if the channel closes during the native transition.
			pauseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), StopTimeout)
			defer cancel()
			return r.pauseVM(pauseCtx, v)
		},
		func() error {
			// Recover the source even when the snapshot context has ended.
			// The deadline bounds the state poll after the native Resume call.
			resumeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), snapshotResumeTimeout)
			defer cancel()
			return r.Resume(resumeCtx, m)
		},
		func() (vmruntime.SnapshotInfo, error) { return r.capture(ctx, v, dir) })
	if errors.Is(err, errVMTerminalState) {
		// The VM exit watcher reconciles a terminal source after Snapshot
		// returns and the command lock is released.
		info.SourceState = ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED
	}
	return info, err
}

// capture writes the snapshot content of the paused VM v into dir.
func (r *Runtime) capture(ctx context.Context, v *vm, dir string) (vmruntime.SnapshotInfo, error) {
	if err := ctx.Err(); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if v.guestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
		return r.snapshotMacOS(ctx, v, dir)
	}
	info := vmruntime.SnapshotInfo{}
	if memoryStateSupported && v.network == ownsandv1.NetworkMode_NETWORK_MODE_NONE {
		saved, err := r.saveSnapshotMemory(ctx, v, filepath.Join(dir, snapState))
		if err != nil {
			return vmruntime.SnapshotInfo{}, err
		}
		if saved {
			if err := os.WriteFile(filepath.Join(dir, snapMachineID), v.machineID, 0o600); err != nil {
				return vmruntime.SnapshotInfo{}, err
			}
			info.HasMemoryState = true
		}
	}
	if err := copyFile(ctx, filepath.Join(v.dir, diskFile), filepath.Join(dir, snapDisk)); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	size, err := captureSize(dir, v.guestOS, info.HasMemoryState, r.statArtifact)
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	info.SizeBytes = size
	return info, ctx.Err()
}

// saveSnapshotMemory waits for the native save, which cannot be interrupted.
// A native save error permits a disk-only snapshot if the channel is still open.
func (r *Runtime) saveSnapshotMemory(ctx context.Context, v *vm, path string) (bool, error) {
	machine, _, err := v.current()
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	saveErr := saveMemory(machine, path)
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if saveErr != nil {
		r.logger.Warn("saving the memory state failed; taking a disk-only snapshot", "sandbox_id", v.id, "error", saveErr)
		os.Remove(path)
		return false, nil
	}
	return true, nil
}
