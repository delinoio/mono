// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/internal/fsutil"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

var _ vmruntime.MemoryStatePauser = (*Runtime)(nil)

// savedMemoryFile stands for the memory file of a real runtime. A host process
// has no memory that the runtime can save, so the file only marks the state.
const savedMemoryFile = "memory"

// errNoFrozenProcess reports the restore of a sandbox whose frozen helper ended.
var errNoFrozenProcess = errors.New("processrt: the frozen guest helper of the paused sandbox ended")

// beginVM makes ch the exit channel of the VM that the processes of v belong
// to now.
func (v *vm) beginVM(ch chan struct{}) {
	v.stateMu.Lock()
	v.live = ch
	v.stateMu.Unlock()
}

// endVM closes the exit channel of the current VM of v, if it has one.
func (v *vm) endVM() {
	v.stateMu.Lock()
	ch := v.live
	v.live = nil
	v.stateMu.Unlock()
	if ch != nil {
		close(ch)
	}
}

// suspended reports whether a memory-state pause gave up the VM of v while its
// frozen processes still exist.
func (v *vm) suspended() bool {
	v.stateMu.Lock()
	defer v.stateMu.Unlock()
	return v.ended != nil && v.live == nil && !v.hasExited()
}

// restoredVM is the VM of a restored sandbox. A restore returns a new VM, so
// that a watcher of the VM that the pause ended cannot mistake one for the
// other.
type restoredVM struct {
	*vm
	ended <-chan struct{}
}

func (v *restoredVM) Exited() <-chan struct{} { return v.ended }

func (v *restoredVM) RestorePath() ownsandv1.SandboxRestorePath {
	return ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE
}

// PauseToMemoryState implements vmruntime.MemoryStatePauser for tests of the
// agent and the control plane. A host process cannot be saved to a file, so the
// runtime freezes the processes of the sandbox, writes a state that marks the
// pause and ends the VM that the manager sees. A restore in the same agent
// process continues the frozen processes. Close and a crash of the agent end
// them, and a restore by a later agent process starts a new helper on the kept
// files: the files survive, the processes do not.
func (r *Runtime) PauseToMemoryState(ctx context.Context, m vmruntime.VM, dir string) (vmruntime.SavedStateInfo, error) {
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	if err := vmruntime.ResetSavedStateDir(dir); err != nil {
		return vmruntime.SavedStateInfo{}, err
	}
	if err := r.Pause(ctx, m); err != nil {
		return vmruntime.SavedStateInfo{}, errors.Join(err, os.RemoveAll(dir))
	}
	size, err := r.saveState(v, dir)
	if err != nil {
		err = errors.Join(fmt.Errorf("processrt: save the state of sandbox %s: %w", v.id, err), os.RemoveAll(dir))
		// The resume does not depend on the command context, which can have
		// ended.
		if rerr := r.Resume(context.WithoutCancel(ctx), m); rerr != nil {
			return vmruntime.SavedStateInfo{}, errors.Join(vmruntime.ErrStateUncertain, err, rerr)
		}
		return vmruntime.SavedStateInfo{}, err
	}
	v.endVM()
	r.logger.Info("process sandbox frozen", "sandbox_id", v.id)
	return vmruntime.SavedStateInfo{Dir: dir, SizeBytes: size}, nil
}

func (r *Runtime) saveState(v *vm, dir string) (int64, error) {
	if r.hooks.Save != nil {
		if err := r.hooks.Save(v.id); err != nil {
			return 0, err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, savedMemoryFile), []byte("process test runtime\n"), 0o600); err != nil {
		return 0, err
	}
	// The process runtime applies no resources or network mode, so the state
	// names only the sandbox.
	size, err := vmruntime.StageSavedState(dir, vmruntime.SavedState{SandboxID: v.id, GuestOS: hostGuestOS}, savedMemoryFile)
	if err != nil {
		return 0, err
	}
	return size, vmruntime.CompleteSavedState(dir)
}

// HasCompleteSavedState implements vmruntime.MemoryStatePauser.
func (r *Runtime) HasCompleteSavedState(dir string) (int64, bool) {
	_, size, err := vmruntime.ReadSavedState(dir)
	return size, err == nil
}

// RestoreFromMemoryState implements vmruntime.MemoryStatePauser; see
// PauseToMemoryState for what it restores.
func (r *Runtime) RestoreFromMemoryState(ctx context.Context, spec vmruntime.Spec, dir string) (vmruntime.VM, error) {
	v, err := r.pausedSandbox(ctx, spec, dir)
	if err != nil {
		return nil, err
	}
	if err := vmruntime.InvalidateSavedState(dir); err != nil {
		return nil, err
	}
	if r.hooks.Restore != nil {
		if err := r.hooks.Restore(spec.SandboxID); err != nil {
			return nil, fmt.Errorf("processrt: restore sandbox %s: %w", spec.SandboxID, err)
		}
	}
	ended := make(chan struct{})
	if v != nil {
		if err := r.Resume(ctx, v); err != nil {
			return nil, err
		}
		v.beginVM(ended)
	} else {
		if v, err = r.restartSandbox(ctx, spec, ended); err != nil {
			return nil, err
		}
	}
	if v.hasExited() {
		v.endVM()
		return nil, errNoFrozenProcess
	}
	if err := os.RemoveAll(dir); err != nil {
		r.logger.Warn("remove the saved state failed", "sandbox_id", v.id, "error", err)
	}
	r.logger.Info("process sandbox restored", "sandbox_id", v.id)
	return &restoredVM{vm: v, ended: ended}, nil
}

// pausedSandbox checks that spec has a complete state in dir and no VM, and
// returns its frozen processes, or nil when an earlier agent process had them.
func (r *Runtime) pausedSandbox(ctx context.Context, spec vmruntime.Spec, dir string) (*vm, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	saved, _, err := vmruntime.ReadSavedState(dir)
	if err != nil {
		return nil, err
	}
	if saved.SandboxID != spec.SandboxID {
		return nil, fmt.Errorf("processrt: the saved state belongs to sandbox %s, not %s", saved.SandboxID, spec.SandboxID)
	}
	v, err := r.lookup(spec.SandboxID)
	if err != nil {
		return nil, nil
	}
	if v.hasExited() {
		return nil, errNoFrozenProcess
	}
	if !v.suspended() {
		return nil, fmt.Errorf("processrt: sandbox %s still runs", spec.SandboxID)
	}
	return v, nil
}

// restartSandbox starts a new helper on the files of a sandbox that an earlier
// agent process paused. ended becomes the exit channel of its VM.
func (r *Runtime) restartSandbox(ctx context.Context, spec vmruntime.Spec, ended chan struct{}) (*vm, error) {
	dir, err := filepath.Abs(spec.Dir)
	if err != nil {
		return nil, fmt.Errorf("processrt: resolve sandbox directory %s: %w", spec.Dir, err)
	}
	if st, err := os.Stat(filepath.Join(dir, rootDir)); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("processrt: the files of paused sandbox %s are missing", spec.SandboxID)
	}
	// The socket directory of the earlier helper is of no more use. The record
	// can name any directory when it is damaged, so only a directory that the
	// sandbox owns goes; see removeRecordedSocketDir.
	old, err := recordedSocketDir(dir)
	if err != nil {
		return nil, err
	}
	if old != "" {
		if err := removeRecordedSocketDir(r.logger, spec.SandboxID, old); err != nil {
			return nil, err
		}
	}
	socket, socketDir, err := newSocket(spec.SandboxID)
	if err != nil {
		return nil, err
	}
	v := &vm{id: spec.SandboxID, dir: dir, socket: socket, socketDir: socketDir, exited: make(chan struct{}),
		ended: ended, completed: make(chan struct{}), listProcesses: r.listProcesses}
	v.beginVM(ended)
	if err := recordSocketDir(dir, socketDir); err != nil {
		return nil, r.discardUnrecorded(v, err)
	}
	if err := r.startSandbox(ctx, v); err != nil {
		return nil, err
	}
	return v, nil
}

// releaseSuspended ends the frozen processes of v and keeps its files and its
// saved state for a restore by the next agent process.
func (r *Runtime) releaseSuspended(v *vm) error {
	if err := r.stopSandbox(context.Background(), v); err != nil {
		return err
	}
	if err := r.removeSocketDir(v); err != nil {
		return err
	}
	r.mu.Lock()
	if r.vms[v.id] == v {
		delete(r.vms, v.id)
	}
	r.mu.Unlock()
	return nil
}

// SnapshotFromSavedState implements vmruntime.MemoryStatePauser. Like every
// snapshot of this runtime it holds the sandbox root directory only.
func (r *Runtime) SnapshotFromSavedState(ctx context.Context, spec vmruntime.Spec, dir, dstDir string) (vmruntime.SnapshotInfo, error) {
	if _, err := r.pausedSandbox(ctx, spec, dir); err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	return snapshotRoot(ctx, spec.Dir, dstDir)
}

// snapshotRoot copies the root directory of the sandbox directory src to dst.
func snapshotRoot(ctx context.Context, src, dst string) (vmruntime.SnapshotInfo, error) {
	if err := fsutil.CopyTreeWithFileSync(ctx, filepath.Join(src, rootDir), filepath.Join(dst, diskDir), (*os.File).Sync); err != nil {
		return vmruntime.SnapshotInfo{}, fmt.Errorf("processrt: snapshot disk: %w", err)
	}
	size, err := fsutil.TreeSizeContext(ctx, dst)
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	return vmruntime.SnapshotInfo{SizeBytes: size, FilesSynced: true}, ctx.Err()
}
