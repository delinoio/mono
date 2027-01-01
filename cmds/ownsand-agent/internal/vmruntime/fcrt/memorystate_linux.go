// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

var _ vmruntime.MemoryStatePauser = (*Runtime)(nil)

// savedStateMiBPerSecond is the slowest disk rate that a save or a restore is
// given time for.
const savedStateMiBPerSecond = 50

// savedStateTimeout bounds the API request that writes or loads memMiB.
func savedStateTimeout(memMiB int64) time.Duration {
	return apiRequestTimeout + time.Duration(memMiB/savedStateMiBPerSecond)*time.Second
}

// PauseToMemoryState implements vmruntime.MemoryStatePauser. Firecracker writes
// a full snapshot of the paused microVM and syncs its files, and the runtime
// then ends the process. ctx ends the pause only before the save starts,
// because Firecracker cannot cancel a snapshot.
//
// The error wraps vmruntime.ErrStateUncertain when the pause of the vCPUs is
// unconfirmed, when the resume after a failed save failed too, or when the
// state is saved and the process did not end or the state could not be completed.
// In the last case it wraps vmruntime.ErrSaveUnfinished, and a repeated call stops
// the process again and completes the state.
func (r *Runtime) PauseToMemoryState(ctx context.Context, m vmruntime.VM, stateDir string) (vmruntime.SavedStateInfo, error) {
	if !r.opts.MemoryStatePause {
		return vmruntime.SavedStateInfo{}, fmt.Errorf("%w: the memory-state pause is not enabled for the Firecracker runtime", vmruntime.ErrUnsupported)
	}
	// Like a create, the pause owns the VM until it returns: Close and Delete
	// wait for it.
	ctx, release, err := r.creates.Admit(ctx, m.SandboxID(), errRuntimeClosed)
	if err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	defer release()
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	stateDir, err = filepath.Abs(stateDir)
	if err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	start := time.Now()
	v.mu.Lock()
	savedDir, wasPaused := v.savedDir, v.paused
	v.mu.Unlock()
	if savedDir != "" {
		if savedDir != stateDir {
			return vmruntime.SavedStateInfo{}, fmt.Errorf("fcrt: the memory state of sandbox %s is already saved in another directory", v.id)
		}
		return r.finishMemoryPause(v, stateDir, start)
	}
	if v.hasExited() {
		return vmruntime.SavedStateInfo{}, fmt.Errorf("fcrt: the microVM of sandbox %s ended", v.id)
	}
	if err := vmruntime.ResetSavedStateDir(stateDir); err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	if !wasPaused {
		err = r.Pause(ctx, v)
	}
	if err == nil {
		if err = ctx.Err(); err == nil {
			err = r.writeMemoryState(ctx, v, stateDir)
		}
		if err != nil {
			err = r.resumeAfterFailedSave(v, wasPaused, fmt.Errorf("fcrt: save the memory state: %w", err))
		}
	}
	if err != nil {
		if r.opts.Network != nil {
			_ = os.Remove(filepath.Join(v.dir, linkFile))
			r.opts.Network.ReleaseLink(v.id)
		}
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

// writeMemoryState saves the paused microVM and stages the record of its state.
// For an OUTBOUND sandbox it also reserves the network link, whose addresses
// the guest memory holds.
func (r *Runtime) writeMemoryState(ctx context.Context, v *vm, stateDir string) error {
	if err := v.captureSnapshot(context.WithoutCancel(ctx), stateDir, false); err != nil {
		return err
	}
	names := []string{snapState, snapMemory}
	if v.network == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		if v.diskFreeze.generation != 0 {
			if err := v.diskFreeze.save(stateDir); err != nil {
				return err
			}
			names = append(names, diskFreezeFile)
		}
		if err := store.WriteFileAtomic(filepath.Join(v.dir, linkFile), []byte(strconv.Itoa(v.link.Index)), 0o600); err != nil {
			return err
		}
		if err := r.opts.Network.HoldLink(v.id, v.link.Index); err != nil {
			return err
		}
	}
	spec := vmruntime.Spec{SandboxID: v.id, GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX, NetworkMode: v.network,
		Resources: &ownsandv1.Resources{VcpuCount: v.vcpu, MemoryMib: v.memMiB}}
	_, err := vmruntime.StageSavedState(stateDir, vmruntime.NewSavedState(spec), names...)
	return err
}

// resumeAfterFailedSave continues the microVM that this pause stopped and
// returns cause. When the resume fails too, the error also wraps
// vmruntime.ErrStateUncertain. A microVM that was paused before stays so.
func (r *Runtime) resumeAfterFailedSave(v *vm, wasPaused bool, cause error) error {
	if wasPaused {
		return cause
	}
	// The resume does not depend on the command context, which can have ended.
	err := v.resume(context.Background())
	if err == nil {
		r.logger.Warn("memory-state pause failed; the microVM runs again", "sandbox_id", v.id, "error", cause)
		return cause
	}
	r.logger.Error("resume after a failed memory-state pause failed", "sandbox_id", v.id, "error", err, "cause", cause)
	if v.hasExited() {
		return errors.Join(cause, err)
	}
	return fmt.Errorf("%w: %w; resume the microVM: %w", vmruntime.ErrStateUncertain, cause, err)
}

// finishMemoryPause ends the process whose state is staged, completes the state
// and releases the microVM. The VM directory with the disk stays for the
// restore.
func (r *Runtime) finishMemoryPause(v *vm, stateDir string, start time.Time) (vmruntime.SavedStateInfo, error) {
	savedAt := time.Now()
	if err := r.stop(v); err != nil {
		// The process may still hold the disk, so the state stays incomplete and
		// the registration stays for a retry or a delete.
		return vmruntime.SavedStateInfo{}, fmt.Errorf("%w: stop the microVM after its memory state was saved: %w", vmruntime.ErrSaveUnfinished, err)
	}
	size, err := vmruntime.FinishSavedState(stateDir)
	if err != nil {
		// The registration stays, so that a repeated call can finish the state.
		return vmruntime.SavedStateInfo{}, err
	}
	r.release(v)
	r.logger.Info("microVM memory state saved", "sandbox_id", v.id, "bytes", size,
		"save_ms", savedAt.Sub(start).Milliseconds(), "stop_ms", time.Since(savedAt).Milliseconds())
	return vmruntime.SavedStateInfo{Dir: stateDir, SizeBytes: size}, nil
}

// release drops a microVM whose process ended, without its files.
func (r *Runtime) release(v *vm) {
	r.mu.Lock()
	if r.vms[v.id] == v {
		delete(r.vms, v.id)
	}
	r.mu.Unlock()
	v.dirFile.Close()
}

// CheckSavedState implements vmruntime.MemoryStatePauser.
func (r *Runtime) CheckSavedState(stateDir string) (int64, error) {
	_, size, err := vmruntime.ReadSavedState(stateDir)
	return size, err
}

// RestoreFromMemoryState implements vmruntime.MemoryStatePauser. It loads the
// state into a new Firecracker process on the disk of the VM directory. A
// failure ends that process and keeps the VM directory for Delete; it never
// boots the disk. The state stays complete until the load starts, because the
// loaded guest runs at once and changes the disk.
//
// Firecracker maps the memory file for the lifetime of the microVM. Removing the
// state directory only unlinks the file, so its disk space returns when the
// microVM ends.
func (r *Runtime) RestoreFromMemoryState(ctx context.Context, spec vmruntime.Spec, stateDir string) (vmruntime.VM, error) {
	ctx, release, err := r.creates.Admit(ctx, spec.SandboxID, errRuntimeClosed)
	if err != nil {
		return nil, err
	}
	defer release()
	if r.jailErr != nil {
		return nil, fmt.Errorf("%w: %w", vmruntime.ErrUnsupported, r.jailErr)
	}
	start := time.Now()
	stateDir, err = filepath.Abs(stateDir)
	if err != nil {
		return nil, err
	}
	saved, size, err := r.stoppedSavedState(spec, stateDir)
	if err != nil {
		return nil, err
	}
	outbound := spec.NetworkMode == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	var freeze diskFreeze
	link := 0
	if outbound {
		if freeze, err = readSavedDiskFreeze(stateDir, saved); err != nil {
			return nil, err
		}
		if problem := r.outboundProblem(); problem != "" {
			return nil, fmt.Errorf("fcrt: OUTBOUND sandboxes need CAP_NET_ADMIN, ip and nft: %s", problem)
		}
		if link, err = readSavedLink(spec.Dir); err != nil {
			return nil, err
		}
		if err := r.opts.Network.HoldLink(spec.SandboxID, link); err != nil {
			return nil, err
		}
	}
	// The process of the pause has a confirmed exit. A process of an earlier
	// agent on the same disk would corrupt it.
	procs, err := r.ownedProcesses(spec.SandboxID, true)
	if err != nil {
		for _, p := range procs {
			p.handle.close()
		}
		return nil, err
	}
	if err := r.killOwned(procs); err != nil {
		return nil, err
	}
	dirFile, err := os.Open(spec.Dir)
	if err != nil {
		return nil, err
	}
	v := &vm{id: spec.SandboxID, dir: spec.Dir, dirFile: dirFile, network: spec.NetworkMode,
		vcpu: spec.Resources.GetVcpuCount(), memMiB: spec.Resources.GetMemoryMib(),
		restore: ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE, diskFreeze: freeze}
	if err := r.register(v); err != nil {
		dirFile.Close()
		return nil, err
	}
	if err := r.loadMemoryState(ctx, v, stateDir, link); err != nil {
		err = fmt.Errorf("fcrt: restore the memory state of sandbox %s: %w", v.id, err)
		if serr := r.stop(v); serr != nil {
			r.logger.Error("failed restore left a firecracker process running", "sandbox_id", v.id, "error", serr)
			stopErr := fmt.Errorf("%w: %w", vmruntime.ErrStateUncertain, serr)
			if errors.Is(err, vmruntime.ErrUnreadableSavedState) {
				// The sandbox can stay paused only after a confirmed stop.
				return nil, fmt.Errorf("%v; stop the restore process: %w", err, stopErr)
			}
			return nil, errors.Join(err, stopErr)
		}
		r.release(v)
		return nil, err
	}
	if outbound {
		if err := os.Remove(filepath.Join(v.dir, linkFile)); err != nil {
			r.logger.Warn("remove the saved link failed", "sandbox_id", v.id, "error", err)
		}
		r.opts.Network.ReleaseLink(v.id)
	}
	if err := os.RemoveAll(stateDir); err != nil {
		r.logger.Warn("remove the restored memory state failed", "sandbox_id", v.id, "error", err)
	}
	r.logger.Info("microVM restored from its memory state", "sandbox_id", v.id, "bytes", size, "total_ms", time.Since(start).Milliseconds())
	return v, nil
}

// loadMemoryState starts the process of v, loads the state in stateDir, which
// resumes the vCPUs, releases the disk freeze, waits for the guest helper and
// sets the guest clock.
func (r *Runtime) loadMemoryState(ctx context.Context, v *vm, stateDir string, link int) error {
	if err := r.startProcess(ctx, v); err != nil {
		return err
	}
	if link != 0 {
		// The state names the tap device, whose name follows from the link.
		got, _, err := r.opts.Network.AttachForUser(ctx, v.id, v.uid)
		if err != nil {
			return err
		}
		v.attached, v.link = true, got
		if got.Index != link {
			return fmt.Errorf("the sandbox got network link %d in place of its link %d", got.Index, link)
		}
	}
	if err := v.loadSnapshot(ctx, stateDir, true); err != nil {
		return err
	}
	if err := r.waitRestoredGuest(ctx, v); err != nil {
		return err
	}
	clockCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	clockErr := r.setClock(clockCtx, v, time.Now())
	cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkGuestExit(v.Exited()); err != nil {
		return err
	}
	if clockErr != nil {
		r.logger.Warn("set guest clock after memory restore failed", "sandbox_id", v.id, "error", clockErr)
	}
	return nil
}

// waitRestoredGuest shares the readiness deadline between thaw and the guest
// helper probe. The helper may need to write before it can report readiness.
func (r *Runtime) waitRestoredGuest(ctx context.Context, v *vm) error {
	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	if err := v.waitRestoredDiskThaw(ctx); err != nil {
		return err
	}
	return r.waitGuest(ctx, v)
}

func (v *vm) loadSnapshot(ctx context.Context, dir string, invalidate bool) error {
	base, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	for _, name := range []string{snapState, snapMemory} {
		source := filepath.Join(base, name)
		if v.uid != 0 {
			defer os.Remove(filepath.Join(v.dir, jailDir, name))
			if err := v.stageReadOnly(ctx, source, name, 0o444); err != nil {
				// File operations on the source carry its path. Errors from
				// writing, truncating or changing the mode of the staged
				// file carry its destination path.
				var pathErr *fs.PathError
				if invalidate && errors.As(err, &pathErr) && pathErr.Path == source && !errors.Is(err, fs.ErrNotExist) {
					err = fmt.Errorf("%w: %w", vmruntime.ErrUnreadableSavedState, err)
				}
				return fmt.Errorf("fcrt: stage jail restore: %w", err)
			}
		} else if invalidate {
			// The unjailed test runtime loads directly from the source.
			if err := vmruntime.CheckSavedStateFileReadable(source); err != nil {
				return err
			}
		}
	}
	if v.uid != 0 {
		base = ""
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if invalidate {
		if err := vmruntime.InvalidateSavedState(dir); err != nil {
			return err
		}
	}
	api := v.api.withTimeout(savedStateTimeout(v.memMiB))
	return api.call(ctx, http.MethodPut, "/snapshot/load", snapshotLoad{
		SnapshotPath:  filepath.Join(base, snapState),
		MemBackend:    memBackend{BackendType: "File", BackendPath: filepath.Join(base, snapMemory)},
		ResumeVM:      true,
		VsockOverride: &vsockOverride{UDSPath: v.socketName(vsockSocket)},
		ClockRealtime: true,
	})
}

func (v *vm) captureSnapshot(ctx context.Context, dir string, syncJailModes bool) error {
	base, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	names := []string{snapState, snapMemory}
	if v.uid != 0 {
		for _, name := range names {
			path := filepath.Join(v.dir, jailDir, name)
			file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			defer os.Remove(path)
			if err := errors.Join(file.Chown(-1, v.uid), file.Chmod(0o660), file.Close()); err != nil {
				return err
			}
		}
		base = ""
	}
	api := v.api.withTimeout(savedStateTimeout(v.memMiB))
	// Firecracker flushes its writing descriptors before it replies. Keep
	// the default sync_snapshot_files behavior so older versions that do
	// not accept that field still use their built-in flush.
	if err := api.call(ctx, http.MethodPut, "/snapshot/create", snapshotCreate{
		SnapshotType: "Full",
		SnapshotPath: filepath.Join(base, snapState),
		MemFilePath:  filepath.Join(base, snapMemory),
	}); err != nil {
		return err
	}
	if v.uid != 0 {
		for _, name := range names {
			path := filepath.Join(v.dir, jailDir, name)
			if err := os.Chmod(path, 0o600); err != nil {
				return err
			}
			info, err := os.Stat(path)
			if err != nil {
				return err
			}
			if info.Size() == 0 {
				return fmt.Errorf("fcrt: empty jail snapshot file %s", name)
			}
			// Firecracker already flushed the data. A publishable snapshot
			// also needs the final private mode set above to survive a crash.
			// Memory-state pause flushes that mode when it stages its record.
			if syncJailModes {
				if err := ctx.Err(); err != nil {
					return err
				}
				f, err := os.Open(path)
				if err != nil {
					return err
				}
				if err := errors.Join(f.Sync(), f.Close()); err != nil {
					return err
				}
			}
			if err := os.Rename(path, filepath.Join(dir, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

// stoppedSavedState checks that stateDir holds the complete state of spec, that
// the disk of the sandbox exists and that the sandbox has no microVM.
func (r *Runtime) stoppedSavedState(spec vmruntime.Spec, stateDir string) (vmruntime.SavedState, int64, error) {
	saved, size, err := vmruntime.ReadSavedState(stateDir)
	if err != nil {
		return vmruntime.SavedState{}, 0, err
	}
	if err := saved.CheckSpec(spec); err != nil {
		return vmruntime.SavedState{}, 0, err
	}
	if _, err := r.lookup(spec.SandboxID); err == nil {
		return vmruntime.SavedState{}, 0, fmt.Errorf("fcrt: sandbox %s still has a microVM", spec.SandboxID)
	}
	if !fileExists(filepath.Join(spec.Dir, diskFile)) {
		return vmruntime.SavedState{}, 0, fmt.Errorf("fcrt: the disk of paused sandbox %s is missing", spec.SandboxID)
	}
	return saved, size, nil
}

// SnapshotFromSavedState implements vmruntime.MemoryStatePauser. The snapshot
// has the content of a snapshot of a paused microVM: the disk and, for a NONE
// sandbox, the memory state. A disk-only capture requires the freeze that was
// held when the vCPUs paused and the memory was saved.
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
	if spec.NetworkMode == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		freeze, err := readSavedDiskFreeze(stateDir, saved)
		if err != nil || !freeze.held {
			return vmruntime.SnapshotInfo{}, errors.Join(vmruntime.ErrSnapshotBoundary, err)
		}
	}
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	copies := [][2]string{{filepath.Join(spec.Dir, diskFile), snapDisk}}
	memory := spec.NetworkMode == ownsandv1.NetworkMode_NETWORK_MODE_NONE
	if memory {
		copies = append(copies, [2]string{filepath.Join(stateDir, snapState), snapState}, [2]string{filepath.Join(stateDir, snapMemory), snapMemory})
	}
	for _, c := range copies {
		if err := copySnapshotDisk(ctx, c[0], filepath.Join(dstDir, c[1])); err != nil {
			return vmruntime.SnapshotInfo{}, err
		}
	}
	size, err := r.snapshotArtifactSize(dstDir, memory)
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	return vmruntime.SnapshotInfo{HasMemoryState: memory, SizeBytes: size, FilesSynced: true}, nil
}

// readSavedLink returns the network link index that the VM directory dir
// records for a paused OUTBOUND sandbox.
func readSavedLink(dir string) (int, error) {
	b, err := vmruntime.ReadSavedStateFile(filepath.Join(dir, linkFile))
	if err != nil {
		return 0, fmt.Errorf("fcrt: read the saved network link: %w", err)
	}
	index, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, fmt.Errorf("fcrt: the saved network link is damaged: %w", err)
	}
	return index, nil
}

// holdSavedLinks reserves the network links of the paused OUTBOUND sandboxes of
// an earlier agent process before any other sandbox can get them.
func holdSavedLinks(network *netpolicy.Manager, vmsDir string, logger *slog.Logger) {
	if vmsDir == "" {
		return
	}
	entries, err := os.ReadDir(vmsDir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			logger.Error("list the saved network links failed", "error", err)
		}
		return
	}
	for _, e := range entries {
		index, err := readSavedLink(filepath.Join(vmsDir, e.Name()))
		if errors.Is(err, os.ErrNotExist) || !e.IsDir() {
			continue
		}
		if err == nil {
			err = network.HoldLink(e.Name(), index)
		}
		if err != nil {
			logger.Error("reserve the network link of a paused sandbox failed", "sandbox_id", e.Name(), "error", err)
		}
	}
}
