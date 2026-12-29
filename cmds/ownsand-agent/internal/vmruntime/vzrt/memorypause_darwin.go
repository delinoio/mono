// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Code-Hex/vz/v3"
	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

var _ vmruntime.MemoryStatePauser = (*Runtime)(nil)

// savedStateMinMacOS is the first macOS release that saves the state of a VM.
const savedStateMinMacOS = 14

// memoryStatePauseProblem returns why this host cannot save the state of a VM,
// or "".
func memoryStatePauseProblem() string {
	if !memoryStateSupported {
		return "a memory-state pause needs an Apple silicon Mac"
	}
	version, err := unix.Sysctl("kern.osproductversion")
	if err != nil {
		return "the macOS version is unknown"
	}
	major, err := strconv.Atoi(strings.SplitN(version, ".", 2)[0])
	if err != nil || major < savedStateMinMacOS {
		return fmt.Sprintf("a memory-state pause needs macOS %d or later, not %s", savedStateMinMacOS, version)
	}
	return ""
}

// memoryStateOps are the native steps of a memory-state pause and restore.
type memoryStateOps struct {
	// save writes the state of the paused VM of v to path.
	save func(v *vm, path string) error
	// stop ends the VM of v and releases its network and console pipes.
	stop func(v *vm) error
	// load creates the VM of v with the machine identifier and restores the
	// state at path into it. The VM is paused after it.
	load func(v *vm, spec vmruntime.Spec, machineID []byte, path string) error
	// start continues the restored VM and waits for the guest helper.
	start    func(ctx context.Context, v *vm) error
	setClock func(ctx context.Context, v *vm, now time.Time) error
}

func (r *Runtime) memoryOps() memoryStateOps {
	if r.stateOps != nil {
		return *r.stateOps
	}
	return memoryStateOps{
		save: func(v *vm, path string) error {
			machine, _, err := v.current()
			if err != nil {
				return err
			}
			return saveMemory(machine, path)
		},
		stop: r.stopVM,
		load: func(v *vm, spec vmruntime.Spec, machineID []byte, path string) error {
			if v.guestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
				if err := r.configureMacOS(v, spec, machineID); err != nil {
					return err
				}
			} else {
				cfg, err := r.configure(v, spec, machineID)
				if err != nil {
					return err
				}
				if err := r.newMachine(v, cfg); err != nil {
					return err
				}
			}
			return restoreMemory(v.machine, path)
		},
		start: func(ctx context.Context, v *vm) error {
			if err := v.machine.Resume(); err != nil {
				return fmt.Errorf("resume the restored VM: %w", err)
			}
			return r.waitGuest(ctx, v)
		},
		setClock: func(ctx context.Context, v *vm, now time.Time) error {
			return guestclient.SetClockOnce(ctx, v.Dial, now)
		},
	}
}

// PauseToMemoryState implements vmruntime.MemoryStatePauser with
// saveMachineStateTo. ctx ends the pause only before the save starts, because
// the framework cannot interrupt a save.
//
// The error wraps vmruntime.ErrStateUncertain when the pause of the vCPUs is
// unconfirmed, when the resume after a failed save failed too, or when the
// state is saved and the VM did not stop or the state could not be completed. In
// the last case it wraps vmruntime.ErrSaveUnfinished, and a repeated call stops the
// VM again and completes the state.
func (r *Runtime) PauseToMemoryState(ctx context.Context, m vmruntime.VM, stateDir string) (vmruntime.SavedStateInfo, error) {
	if !r.opts.MemoryStatePause {
		return vmruntime.SavedStateInfo{}, fmt.Errorf("%w: the memory-state pause is not enabled for the Virtualization.framework runtime", vmruntime.ErrUnsupported)
	}
	if problem := memoryStatePauseProblem(); problem != "" {
		return vmruntime.SavedStateInfo{}, fmt.Errorf("%w: %s", vmruntime.ErrUnsupported, problem)
	}
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	start := time.Now()
	v.mu.Lock()
	savedDir, wasPaused := v.savedDir, v.paused && !v.stateUncertain
	v.mu.Unlock()
	if savedDir != "" {
		if savedDir != stateDir {
			return vmruntime.SavedStateInfo{}, fmt.Errorf("vzrt: the memory state of sandbox %s is already saved in another directory", v.id)
		}
		return r.finishMemoryPause(v, stateDir, start)
	}
	if err := vmruntime.ResetSavedStateDir(stateDir); err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	if !wasPaused {
		err = r.Pause(ctx, v)
	}
	if err == nil {
		if err = ctx.Err(); err == nil {
			err = r.writeMemoryState(v, stateDir)
		}
		if err != nil {
			err = r.resumeAfterFailedSave(v, wasPaused, fmt.Errorf("vzrt: save the memory state: %w", err))
		}
	}
	if err != nil {
		if rerr := os.RemoveAll(stateDir); rerr != nil {
			r.logger.Warn("remove the partial memory state failed", "sandbox_id", v.id, "error", rerr)
		}
		return vmruntime.SavedStateInfo{}, err
	}
	v.mu.Lock()
	v.savedDir = stateDir
	v.mu.Unlock()
	return r.finishMemoryPause(v, stateDir, start)
}

// writeMemoryState saves the paused VM and stages the record of its state with
// everything that its configuration needs again: the machine identifier, the
// link addresses and, for a macOS guest, the hardware model.
func (r *Runtime) writeMemoryState(v *vm, stateDir string) error {
	if err := r.memoryOps().save(v, filepath.Join(stateDir, snapState)); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stateDir, snapMachineID), v.machineID, 0o600); err != nil {
		return err
	}
	files := []string{snapState, snapMachineID}
	if v.guestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
		if err := os.WriteFile(filepath.Join(stateDir, images.MacOSHardwareModel), v.hardwareModel, 0o600); err != nil {
			return err
		}
		files = append(files, images.MacOSHardwareModel)
	}
	state := vmruntime.NewSavedState(vmruntime.Spec{SandboxID: v.id, GuestOS: v.guestOS, NetworkMode: v.network,
		Resources: &ownsandv1.Resources{VcpuCount: v.vcpu, MemoryMib: v.memMiB}})
	state.GuestMAC, state.GatewayMAC = v.guestMAC.String(), v.gatewayMAC.String()
	_, err := vmruntime.StageSavedState(stateDir, state, files...)
	return err
}

// resumeAfterFailedSave continues the VM that this pause stopped and returns
// cause. When the resume fails too, the error also wraps
// vmruntime.ErrStateUncertain, unless the VM ended. A VM that was paused before
// stays so.
func (r *Runtime) resumeAfterFailedSave(v *vm, wasPaused bool, cause error) error {
	if wasPaused {
		return cause
	}
	// The resume does not depend on the command context, which can have ended.
	ctx, cancel := context.WithTimeout(context.Background(), snapshotResumeTimeout)
	defer cancel()
	err := r.Resume(ctx, v)
	if err == nil {
		r.logger.Warn("memory-state pause failed; the VM runs again", "sandbox_id", v.id, "error", cause)
		return cause
	}
	r.logger.Error("resume after a failed memory-state pause failed", "sandbox_id", v.id, "error", err, "cause", cause)
	if errors.Is(err, errVMTerminalState) {
		return errors.Join(cause, err)
	}
	v.mu.Lock()
	v.stateUncertain = true
	v.mu.Unlock()
	return fmt.Errorf("%w: %w; resume the VM: %w", vmruntime.ErrStateUncertain, cause, err)
}

// finishMemoryPause stops the VM whose state is staged, completes the state and
// releases the VM. The VM directory with the disk stays for the restore.
func (r *Runtime) finishMemoryPause(v *vm, stateDir string, start time.Time) (vmruntime.SavedStateInfo, error) {
	savedAt := time.Now()
	if err := r.memoryOps().stop(v); err != nil {
		// The VM may still hold its disk, so the state stays incomplete and the
		// registration stays for a retry or a delete.
		return vmruntime.SavedStateInfo{}, fmt.Errorf("%w: stop the VM after its memory state was saved: %w", vmruntime.ErrSaveUnfinished, err)
	}
	size, err := vmruntime.FinishSavedState(stateDir)
	if err != nil {
		// The registration stays, so that a repeated call can finish the state.
		return vmruntime.SavedStateInfo{}, err
	}
	r.release(v)
	r.logger.Info("VM memory state saved", "sandbox_id", v.id, "guest_os", v.guestOS.String(), "bytes", size,
		"save_ms", savedAt.Sub(start).Milliseconds(), "stop_ms", time.Since(savedAt).Milliseconds())
	return vmruntime.SavedStateInfo{Dir: stateDir, SizeBytes: size}, nil
}

// release drops a VM that stopped, without its files.
func (r *Runtime) release(v *vm) {
	r.closeConsole(v)
	r.mu.Lock()
	if r.vms[v.id] == v {
		delete(r.vms, v.id)
	}
	r.mu.Unlock()
}

// CheckSavedState implements vmruntime.MemoryStatePauser.
func (r *Runtime) CheckSavedState(stateDir string) (int64, error) {
	_, size, err := vmruntime.ReadSavedState(stateDir)
	return size, err
}

// RestoreFromMemoryState implements vmruntime.MemoryStatePauser. It creates the
// VM with the configuration of the paused one, on the disk of the VM directory,
// and restores the state into it. A failure stops the VM and keeps the VM
// directory for Delete; it never boots the disk. The state stays complete until
// the restored vCPUs start.
func (r *Runtime) RestoreFromMemoryState(ctx context.Context, spec vmruntime.Spec, stateDir string) (vmruntime.VM, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	start := time.Now()
	saved, size, err := r.stoppedSavedState(spec, stateDir)
	if err != nil {
		return nil, err
	}
	v := &vm{id: spec.SandboxID, dir: spec.Dir, network: spec.NetworkMode, guestOS: spec.GuestOS,
		vcpu: spec.Resources.GetVcpuCount(), memMiB: spec.Resources.GetMemoryMib(),
		restore: ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE}
	if v.guestMAC, err = vmruntime.ParseSavedMAC(saved.GuestMAC); err != nil {
		return nil, err
	}
	if v.gatewayMAC, err = vmruntime.ParseSavedMAC(saved.GatewayMAC); err != nil {
		return nil, err
	}
	machineID, err := vmruntime.ReadSavedStateFile(filepath.Join(stateDir, snapMachineID))
	if err != nil {
		return nil, err
	}
	if err := checkRestoreMachineID(machineID, snapMachineID); err != nil {
		return nil, err
	}
	if v.guestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
		if v.hardwareModel, err = vmruntime.ReadSavedStateFile(filepath.Join(stateDir, images.MacOSHardwareModel)); err != nil {
			return nil, err
		}
	} else if v.console, err = vmruntime.OpenCappedLog(filepath.Join(spec.Dir, consoleFile), vmruntime.ConsoleLogLimit,
		r.logger, v.id, vmruntime.ConsoleLogKindConsole); err != nil {
		return nil, fmt.Errorf("vzrt: open the console log: %w", err)
	}
	r.mu.Lock()
	r.vms[v.id] = v
	r.mu.Unlock()
	ops := r.memoryOps()
	loadErr := ops.load(v, spec, machineID, filepath.Join(stateDir, snapState))
	err = loadErr
	var loadAccessErr error
	var loadCheckErr error
	if loadErr != nil {
		// Virtualization.framework can report the same code for an access
		// error and corrupt state. Check access before stopping the VM, since
		// stopping it can resolve an access error.
		_, loadCheckErr = r.CheckSavedState(stateDir)
		if errors.Is(loadCheckErr, vmruntime.ErrUnreadableSavedState) {
			loadAccessErr = loadCheckErr
		} else if isSavedMemoryReadError(loadErr) {
			loadAccessErr = vmruntime.ErrUnreadableSavedState
		}
	} else {
		err = r.startRestoredMemoryState(ctx, v, stateDir, ops)
	}
	if err != nil {
		err = fmt.Errorf("vzrt: restore the memory state of sandbox %s: %w", v.id, err)
		if serr := ops.stop(v); serr != nil {
			r.logger.Error("failed restore keeps the VM because its stop is not confirmed", "sandbox_id", v.id, "error", serr)
			return nil, errors.Join(err, fmt.Errorf("%w: %w", ErrVMMayRun, serr))
		}
		r.release(v)
		if loadErr != nil && !errors.Is(loadCheckErr, vmruntime.ErrIncompleteSavedState) {
			state, _, checkErr := vmruntime.ReadSavedState(stateDir)
			if len(state.Files) != 0 && state.CheckSpec(spec) != nil {
				return nil, err
			}
			// If the completion record itself is unreadable after the stop,
			// preserve the files. The next restore must pass preflight again.
			if errors.Is(checkErr, vmruntime.ErrUnreadableSavedState) || (checkErr == nil && loadAccessErr != nil) {
				return nil, errors.Join(err, loadAccessErr, checkErr)
			}
		}
		return nil, err
	}
	if err := os.RemoveAll(stateDir); err != nil {
		r.logger.Warn("remove the restored memory state failed", "sandbox_id", v.id, "error", err)
	}
	r.logger.Info("VM restored from its memory state", "sandbox_id", v.id, "guest_os", v.guestOS.String(), "bytes", size,
		"total_ms", time.Since(start).Milliseconds())
	return v, nil
}

func isSavedMemoryReadError(err error) bool {
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, unix.EIO) {
		return true
	}
	var native *vz.NSError
	if !errors.As(err, &native) {
		return false
	}
	switch native.Domain {
	case "NSCocoaErrorDomain":
		const nsFileReadNoPermissionError = 257 // NSFileReadNoPermissionError in FoundationErrors.h.
		return native.Code == nsFileReadNoPermissionError
	case "NSPOSIXErrorDomain":
		code := unix.Errno(native.Code)
		return errors.Is(code, fs.ErrPermission) || code == unix.EIO
	}
	return false
}

func (r *Runtime) startRestoredMemoryState(ctx context.Context, v *vm, stateDir string, ops memoryStateOps) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := vmruntime.InvalidateSavedState(stateDir); err != nil {
		return err
	}
	if err := ops.start(ctx, v); err != nil {
		return err
	}
	return syncRestoreClock(ctx, r.logger, v.id, func(ctx context.Context, now time.Time) error { return ops.setClock(ctx, v, now) })
}

// stoppedSavedState reads the complete state of spec in stateDir and checks that
// the disk of the sandbox exists and that the sandbox has no VM.
func (r *Runtime) stoppedSavedState(spec vmruntime.Spec, stateDir string) (vmruntime.SavedState, int64, error) {
	saved, size, err := vmruntime.ReadSavedState(stateDir)
	if err != nil {
		return saved, 0, err
	}
	if err := saved.CheckSpec(spec); err != nil {
		return saved, 0, err
	}
	if _, err := r.lookup(spec.SandboxID); err == nil {
		return saved, 0, fmt.Errorf("vzrt: sandbox %s still has a VM", spec.SandboxID)
	}
	if !fileExists(filepath.Join(spec.Dir, diskFile)) {
		return saved, 0, fmt.Errorf("vzrt: the disk of paused sandbox %s is missing", spec.SandboxID)
	}
	return saved, size, nil
}

// SnapshotFromSavedState implements vmruntime.MemoryStatePauser. The snapshot
// has the content of a snapshot of a paused VM: the disk and the files of the
// guest OS and, for a NONE sandbox, the machine state.
func (r *Runtime) SnapshotFromSavedState(ctx context.Context, spec vmruntime.Spec, stateDir, dstDir string) (vmruntime.SnapshotInfo, error) {
	if _, _, err := r.stoppedSavedState(spec, stateDir); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	info := vmruntime.SnapshotInfo{HasMemoryState: spec.NetworkMode == ownsandv1.NetworkMode_NETWORK_MODE_NONE}
	type artifact struct{ dir, name, snapshotName string }
	files := []artifact{{spec.Dir, diskFile, snapDisk}}
	if info.HasMemoryState {
		files = append(files, artifact{stateDir, snapState, snapState})
	}
	if spec.GuestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
		files = append(files, artifact{spec.Dir, auxFile, images.MacOSAuxStorage},
			artifact{stateDir, snapMachineID, images.MacOSMachineID}, artifact{stateDir, images.MacOSHardwareModel, images.MacOSHardwareModel})
		var err error
		if info.MacOSHardwareModel, err = os.ReadFile(filepath.Join(stateDir, images.MacOSHardwareModel)); err != nil {
			return vmruntime.SnapshotInfo{}, err
		}
	} else if info.HasMemoryState {
		files = append(files, artifact{stateDir, snapMachineID, snapMachineID})
	}
	for _, f := range files {
		if err := copyFile(ctx, filepath.Join(f.dir, f.name), filepath.Join(dstDir, f.snapshotName)); err != nil {
			return vmruntime.SnapshotInfo{}, err
		}
	}
	size, err := captureSize(dstDir, spec.GuestOS, info.HasMemoryState, r.statArtifact)
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	info.SizeBytes = size
	return info, ctx.Err()
}
