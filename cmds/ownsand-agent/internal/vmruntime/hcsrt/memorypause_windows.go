// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

var _ vmruntime.MemoryStatePauser = (*Runtime)(nil)

// savedStateMiBPerSecond is the slowest disk rate that a save or a restore is
// given time for. The time limit grows with the VM memory by it.
const savedStateMiBPerSecond = 50

// savedStateFlushTimeout bounds the wait until the Hyper-V worker of a stopped
// VM released its state file.
const savedStateFlushTimeout = 5 * time.Second

// savedStateTimeout bounds the native save or restore of memoryMiB.
func savedStateTimeout(memoryMiB uint64) time.Duration {
	return hcsOperationTimeout + time.Duration(memoryMiB/savedStateMiBPerSecond)*time.Second
}

// pendingSavedState is a memory state that the HCS wrote for a VM that is not
// confirmed stopped.
type pendingSavedState struct {
	dir   string
	state savedState
}

// memoryPauseOps lets tests pause without an HCS.
type memoryPauseOps struct {
	createStateFile func(path string) error
	grantVM         func(id, path string) error
}

// PauseToMemoryState implements vmruntime.MemoryStatePauser. The result can
// wrap vmruntime.ErrStateUncertain:
//   - the pause of the vCPUs is unconfirmed (see Pause);
//   - the save failed and so did the resume after it, so the VM is still
//     paused, and a later Resume or PauseToMemoryState tries again;
//   - the state is saved but the exit of the VM is not confirmed or the state
//     could not be completed. The error then wraps vmruntime.ErrSaveUnfinished,
//     and a later PauseToMemoryState with the same stateDir stops the VM again
//     and completes the state.
//
// A successful pause closes the Exited channel of the VM. ctx ends the pause only
// before the save starts: the HCS cannot cancel a save.
func (r *Runtime) PauseToMemoryState(ctx context.Context, m vmruntime.VM, stateDir string) (vmruntime.SavedStateInfo, error) {
	if !r.opts.MemoryStatePause {
		return vmruntime.SavedStateInfo{}, fmt.Errorf("%w: the memory-state pause is not enabled for the Hyper-V runtime", vmruntime.ErrUnsupported)
	}
	if err := hcsLoadMemoryStateFunc(); err != nil {
		return vmruntime.SavedStateInfo{}, fmt.Errorf("%w: the Host Compute Service cannot save a VM to a file: %v", vmruntime.ErrUnsupported, err)
	}
	return r.pauseToMemoryState(ctx, m, stateDir, memoryPauseOps{createStateFile: createRuntimeStateFile, grantVM: grantVM})
}

func (r *Runtime) pauseToMemoryState(ctx context.Context, m vmruntime.VM, stateDir string, ops memoryPauseOps) (vmruntime.SavedStateInfo, error) {
	// Like a create, the pause owns the VM until it returns: Close and Delete
	// wait for it. Otherwise the sweep of Close could remove the disk of a VM
	// whose state is being saved.
	ctx, release, err := r.creates.Admit(ctx, m.SandboxID(), errRuntimeClosed)
	if err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	start := time.Now()
	v.mu.Lock()
	saved := v.saved
	wasPaused := v.paused && !v.stateUncertain
	v.mu.Unlock()
	if saved != nil {
		if saved.dir != stateDir {
			return vmruntime.SavedStateInfo{}, fmt.Errorf("hcsrt: the memory state of sandbox %s is already saved in another directory", v.id)
		}
		return r.finishMemoryPause(v, saved, start)
	}

	// Prepare the files first, so a failure does not touch the VM.
	state := savedState{Version: savedStateVersion, SandboxID: v.id, GuestOS: v.guestOS, NetworkMode: v.network,
		VCPUs: v.vcpus, MemoryMiB: v.memoryMiB, GatewayMAC: v.gatewayMAC.String(),
		// The worker of a restored VM can hold the file that it restored, so
		// every save uses a new name.
		StateFile: fmt.Sprintf("memory-%d%s", start.UnixNano(), savedStateFileExt)}
	path := filepath.Join(stateDir, state.StateFile)
	if err := invalidateSavedState(stateDir); err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	r.removeSavedState(v.id, stateDir)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	err = ops.createStateFile(path)
	if err == nil {
		err = ops.grantVM(systemID(v.id), path)
	}
	if err == nil && !wasPaused {
		err = r.Pause(ctx, m)
	}
	if err == nil {
		err = ctx.Err()
		if err != nil {
			err = r.resumeAfterFailedSave(v, wasPaused, err)
		}
	}
	if err != nil {
		r.removeSavedState(v.id, stateDir)
		return vmruntime.SavedStateInfo{}, err
	}
	sys, err := v.system()
	if err == nil {
		err = sys.save(path, savedStateTimeout(v.memoryMiB))
	}
	if err == nil {
		err = v.freeze.save(stateDir, state)
	}
	if err == nil {
		err = reserveSavedState(stateDir, state)
	}
	if err != nil {
		err = r.resumeAfterFailedSave(v, wasPaused, fmt.Errorf("hcsrt: save the memory state: %w", err))
		r.removeSavedState(v.id, stateDir)
		return vmruntime.SavedStateInfo{}, err
	}
	saved = &pendingSavedState{dir: stateDir, state: state}
	v.mu.Lock()
	v.saved = saved
	v.mu.Unlock()
	return r.finishMemoryPause(v, saved, start)
}

// resumeAfterFailedSave continues the VM that this pause stopped and returns
// cause. When the resume fails too, the VM can still be paused while its
// record says running, so the error also wraps vmruntime.ErrStateUncertain and
// the next command reads the live state. A VM that was paused before stays so.
func (r *Runtime) resumeAfterFailedSave(v *vm, wasPaused bool, cause error) error {
	if wasPaused {
		return cause
	}
	// The resume does not depend on the command context, which can have ended.
	err := r.Resume(context.Background(), v)
	if err == nil {
		r.logger.Warn("memory-state pause failed; the VM runs again", "sandbox_id", v.id, "error", cause)
		return cause
	}
	r.logger.Error("resume after a failed memory-state pause failed", "sandbox_id", v.id, "error", err, "cause", cause)
	if v.exitConfirmed() {
		return errors.Join(cause, err)
	}
	v.mu.Lock()
	v.stateUncertain = true
	v.mu.Unlock()
	return fmt.Errorf("%w: %w; resume the VM: %w", vmruntime.ErrStateUncertain, cause, err)
}

// finishMemoryPause stops the VM whose state is saved, completes the state and
// releases the VM. The VM directory with the disk stays for the restore.
func (r *Runtime) finishMemoryPause(v *vm, saved *pendingSavedState, start time.Time) (vmruntime.SavedStateInfo, error) {
	savedAt := time.Now()
	if err := r.stopVM(v); err != nil {
		// The VM may still hold its disk and memory, so the state stays
		// incomplete and the registration stays for a retry or a delete.
		return vmruntime.SavedStateInfo{}, fmt.Errorf("%w: stop the VM after its memory state was saved: %w", vmruntime.ErrSaveUnfinished, err)
	}
	if err := flushFile(filepath.Join(saved.dir, saved.state.StateFile), savedStateFlushTimeout); err != nil {
		// The state still survives an agent restart, only not a power loss
		// before the system writes its cache.
		r.logger.Warn("flush the saved memory state failed", "sandbox_id", v.id, "error", err)
	}
	size, err := commitSavedState(saved.dir, saved.state)
	if err != nil {
		// The registration stays, so that a repeated call can complete the state.
		return vmruntime.SavedStateInfo{}, err
	}
	r.unregister(v)
	r.logger.Info("VM memory state saved", "sandbox_id", v.id, "guest_os", v.guestOS.String(), "bytes", size,
		"save_ms", savedAt.Sub(start).Milliseconds(), "stop_ms", time.Since(savedAt).Milliseconds())
	return vmruntime.SavedStateInfo{Dir: saved.dir, SizeBytes: size}, nil
}

// flushFile writes the cached content of path to the disk. It retries the open
// for up to timeout while the Hyper-V worker still holds the file.
func flushFile(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err == nil {
			return errors.Join(f.Sync(), f.Close())
		}
		if errors.Is(err, os.ErrNotExist) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// removeSavedState removes a memory state directory that is of no more use. A
// worker can hold a state file open, so a failure only logs: without its
// record the rest is a partial state, and the next pause or the delete of the
// sandbox removes it.
func (r *Runtime) removeSavedState(sandboxID, dir string) {
	if err := os.RemoveAll(dir); err != nil {
		r.logger.Warn("remove the memory state directory failed", "sandbox_id", sandboxID, "error", err)
	}
}

// unregister drops v from the tracked VMs.
func (r *Runtime) unregister(v *vm) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.vms[v.id] == v {
		delete(r.vms, v.id)
	}
}

// CheckSavedState implements vmruntime.MemoryStatePauser.
func (r *Runtime) CheckSavedState(stateDir string) (int64, error) {
	_, size, err := readSavedState(stateDir)
	return size, err
}

// checkRestoreStateRead checks ordinary Win32 read access before HCS opens
// the saved state. Unlike the Go file reader, this open has no backup intent.
func checkRestoreStateRead(path string) error {
	name, err := windows.UTF16PtrFromString(store.Win32StatePath(path))
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		pathErr := &os.PathError{Op: "open", Path: path, Err: err}
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %w", vmruntime.ErrIncompleteSavedState, pathErr)
		}
		return fmt.Errorf("%w: %w", vmruntime.ErrUnreadableSavedState, pathErr)
	}
	return windows.CloseHandle(handle)
}

func (s savedState) checkRestoreFiles(dir string) error {
	// A backup-intent read can succeed despite a sharing restriction.
	// Check every required file again before touching the stopped VM.
	files := []string{savedStateRecordFile, s.StateFile}
	if s.Version == savedStateVersion || s.freeze.Generation != 0 {
		files = append(files, s.StateFile+".freeze")
	}
	for _, name := range files {
		if err := checkRestoreStateRead(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

// isRestoreSharingViolation also recognizes HRESULT_FROM_WIN32 for a
// sharing violation reported by HCS.
func isRestoreSharingViolation(err error) bool {
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return true
	}
	var hcsErr *hcsError
	return errors.As(err, &hcsErr) && hcsErr.hr == hrSharingViolation
}

// RestoreFromMemoryState implements vmruntime.MemoryStatePauser. A failure
// keeps the VM directory for the caller, which deletes the sandbox. A failure
// before the native start also keeps the saved state complete. Once the start
// was requested, the state is no longer complete, because the guest may have
// changed the disk.
func (r *Runtime) RestoreFromMemoryState(ctx context.Context, spec vmruntime.Spec, stateDir string) (vmruntime.VM, error) {
	if err := hcsLoadMemoryStateFunc(); err != nil {
		return nil, fmt.Errorf("%w: the Host Compute Service cannot restore a VM: %v", vmruntime.ErrUnsupported, err)
	}
	return r.restoreFromMemoryState(ctx, spec, stateDir, vmCreateOps{grantVM: grantVM, createSystem: createSystem})
}

func (r *Runtime) restoreFromMemoryState(ctx context.Context, spec vmruntime.Spec, stateDir string, ops vmCreateOps) (vmruntime.VM, error) {
	ctx, release, err := r.creates.Admit(ctx, spec.SandboxID, errRuntimeClosed)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	start := time.Now()
	saved, size, err := r.stoppedSavedState(spec, stateDir)
	if err != nil {
		return nil, err
	}
	v := newVM(spec)
	v.freeze = saved.freeze
	if v.gatewayMAC, err = saved.gatewayMAC(); err != nil {
		return nil, err
	}
	vs := saved.vmSpec(spec, stateDir, r.opts.Kernel, &guestLink)
	if !fileExists(vs.Disk) {
		return nil, fmt.Errorf("hcsrt: the disk of the paused sandbox %s is missing", v.id)
	}
	if err := saved.checkRestoreFiles(stateDir); err != nil {
		return nil, err
	}
	// The VM of the pause has a confirmed exit. A system with its ID would
	// share the disk with the restored VM, so only a confirmed stop goes on.
	if err := r.stopOrphan(v.id); err != nil {
		return nil, err
	}
	if !vs.Windows {
		if err := grantKernelRead(vs.Kernel); err != nil {
			return nil, err
		}
	}
	for _, path := range []string{vs.Disk, vs.SavedState} {
		if err := ops.grantVM(systemID(v.id), path); err != nil {
			if path == vs.SavedState && isRestoreSharingViolation(err) {
				return nil, fmt.Errorf("%w: %w", vmruntime.ErrUnreadableSavedState, err)
			}
			return nil, err
		}
	}
	timeout := savedStateTimeout(v.memoryMiB)
	var startAllowed bool
	var stopErr error
	booted, ready, err := r.launchVM(ctx, v, vs, ops, vmLaunch{
		startTimeout: timeout,
		readyTimeout: readyTimeout,
		// The guest clock stood still while the sandbox was paused.
		setClock: true,
		beforeStart: func() error {
			if err := invalidateSavedState(stateDir); err != nil {
				// A reader can share reads and still block deletion. The
				// completion marker still protects a state that fits the disk.
				return fmt.Errorf("%w: %w", vmruntime.ErrUnreadableSavedState, err)
			}
			startAllowed = true
			return nil
		},
		started: func(sys *system) error {
			if err := r.continueRestored(ctx, v, sys, ops); err != nil {
				return err
			}
			return r.thawRestored(ctx, v)
		},
	}, func() error {
		if stopErr = r.stopVM(v); stopErr != nil {
			r.logger.Error("failed restore keeps the VM registration because the stop is not confirmed", "sandbox_id", v.id, "error", stopErr)
			return stopErr
		}
		r.unregister(v)
		return nil
	})
	if err != nil {
		switch {
		case stopErr != nil && errors.Is(err, vmruntime.ErrUnreadableSavedState):
			err = fmt.Errorf("%v; stop the restore system: %w: %w", err, vmruntime.ErrStateUncertain, stopErr)
		case stopErr != nil:
			err = errors.Join(err, fmt.Errorf("%w: %w", vmruntime.ErrStateUncertain, stopErr))
		case !startAllowed && !errors.Is(err, vmruntime.ErrUnreadableSavedState) && isRestoreSharingViolation(err):
			err = fmt.Errorf("%w: %w", vmruntime.ErrUnreadableSavedState, err)
		}
		return nil, fmt.Errorf("hcsrt: restore the memory state of sandbox %s: %w", v.id, err)
	}
	v.restore = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE
	r.removeSavedState(v.id, stateDir)
	r.logger.Info("VM restored from its memory state", "sandbox_id", v.id, "guest_os", v.guestOS.String(),
		"runtime_id", v.runtimeID.String(), "bytes", size, "start_ms", booted.Sub(start).Milliseconds(),
		"guest_ready_ms", ready.Sub(booted).Milliseconds(), "total_ms", time.Since(start).Milliseconds())
	return v, nil
}

// continueRestored resumes the vCPUs of a restored system that the start left
// paused: the state was saved while the VM was paused, and the HCS reference
// does not say in which state such a VM starts.
func (r *Runtime) continueRestored(ctx context.Context, v *vm, sys *system, ops vmCreateOps) error {
	props, err := ops.properties(sys)
	if err != nil {
		// The wait for the guest helper decides.
		r.logger.Warn("read the state of the restored VM failed", "sandbox_id", v.id, "error", err)
		return nil
	}
	if props.State != hcsStatePaused {
		return nil
	}
	return sys.resume(ctxDeadline(ctx))
}

// stoppedSavedState reads the complete state in stateDir for the sandbox of
// spec, which must have no tracked VM.
func (r *Runtime) stoppedSavedState(spec vmruntime.Spec, stateDir string) (savedState, int64, error) {
	saved, size, err := readSavedState(stateDir)
	if err != nil {
		return savedState{}, 0, err
	}
	if err := saved.checkSpec(spec); err != nil {
		return savedState{}, 0, err
	}
	if _, err := r.lookup(spec.SandboxID); err == nil {
		return savedState{}, 0, fmt.Errorf("hcsrt: sandbox %s still has a VM", spec.SandboxID)
	}
	return saved, size, nil
}

// SnapshotFromSavedState implements vmruntime.MemoryStatePauser. Like every
// Hyper-V snapshot it holds the disk only. The stopped VM must have a confirmed freeze.
func (r *Runtime) SnapshotFromSavedState(ctx context.Context, spec vmruntime.Spec, stateDir, dstDir string) (vmruntime.SnapshotInfo, error) {
	ctx, release, err := r.creates.Admit(ctx, spec.SandboxID, errRuntimeClosed)
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	defer release()
	saved, _, err := r.stoppedSavedState(spec, stateDir)
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	v := newVM(spec)
	v.freeze = saved.freeze
	return r.captureDisk(ctx, v, dstDir)
}
