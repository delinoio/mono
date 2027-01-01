// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// This file holds the memory-state pause of
// docs/cmds-ownsand-agent-foundation.md: a pause saves the VM memory to disk and
// stops the VM, and a resume restores it into a new VM.

// SetHypervisorChecks records the checks of a capability sample. The manager
// pauses to disk only while the memory-state-pause check passes, so the control
// plane and the manager follow the same sample.
func (m *Manager) SetHypervisorChecks(checks []*ownsandv1.HypervisorCheck) {
	m.mu.Lock()
	m.memoryPauseOffered = m.pauser != nil && vmruntime.OffersMemoryStatePause(checks)
	m.mu.Unlock()
}

// deleteRuntimeFiles stops the VM of the sandbox and removes its runtime files
// and its saved memory state. It is idempotent.
func (m *Manager) deleteRuntimeFiles(ctx context.Context, id string) error {
	if err := m.rt.Delete(ctx, id); err != nil {
		return err
	}
	// The VM is gone, so nothing reads the memory state any more.
	if err := m.st.DeleteSandboxFiles(id); err != nil {
		return fmt.Errorf("sandboxes: remove the memory state: %w", err)
	}
	return nil
}

// runtimeSpec returns the runtime description of a recorded sandbox.
func (m *Manager) runtimeSpec(r *Record) vmruntime.Spec {
	return vmruntime.Spec{
		SandboxID:   r.SandboxID,
		Dir:         m.st.Path(store.VMsDir, r.SandboxID),
		Resources:   &ownsandv1.Resources{VcpuCount: r.VCPUCount, MemoryMib: r.MemoryMiB, DiskGib: r.DiskGiB},
		NetworkMode: r.NetworkMode,
		GuestOS:     r.GuestOS,
		BaseImage:   r.BaseImage,
	}
}

// keepSavedStateLocked handles the saved state of a sandbox with no surviving
// VM. A RUNNING record can have a completed save if the pause revision could
// not be written and the restore that would undo the pause could not run.
// The caller has exclusive access.
func (m *Manager) keepSavedStateLocked(sb *sandbox) bool {
	savedPause := sb.rec.SavedPause()
	if (!savedPause && sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING) || m.pauser == nil ||
		sb.rec.endReasonAt(m.now()) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
		return false
	}
	id := sb.rec.SandboxID
	dir, err := m.st.MemoryStateDir(id)
	if err != nil {
		return false
	}
	size, err := m.pauser.CheckSavedState(dir)
	unreadable := errors.Is(err, vmruntime.ErrUnreadableSavedState)
	if err != nil && !unreadable {
		if savedPause {
			m.logger.Error("the saved memory state of a paused sandbox is missing or incomplete; the sandbox is lost", "sandbox_id", id, "error", err)
		}
		return false
	}
	if !savedPause {
		sb.pauseRollbackPending = true
		m.logger.Info("sandbox registered for recovery of an unrecorded pause", "sandbox_id", id, "error", err)
	} else if unreadable {
		m.logger.Warn("paused sandbox kept because its saved memory state is unreadable", "sandbox_id", id, "error", err)
	} else {
		m.logger.Info("paused sandbox registered from its saved memory state", "sandbox_id", id, "memory_state_bytes", size)
	}
	return true
}

// removeStaleSandboxFiles deletes the memory states of sandboxes that have no
// live record, which an interrupted end or an older agent can leave behind. It
// runs at startup, after the records were reconciled. A failure only logs: the
// next start tries again.
func (m *Manager) removeStaleSandboxFiles() {
	ids, err := m.st.SandboxFileDirs()
	if err != nil {
		m.logger.Warn("list saved memory states failed", "error", err)
		return
	}
	for _, id := range ids {
		if sb := m.sandboxes[id]; sb != nil && sb.rec.Live() {
			continue
		}
		if err := m.st.DeleteSandboxFiles(id); err != nil {
			m.logger.Warn("remove a stale memory state failed", "sandbox_id", id, "error", err)
			continue
		}
		m.logger.Info("removed a stale memory state", "sandbox_id", id)
	}
}

// memoryBytes returns the size of the memory of a sandbox, capped at MaxInt64.
func (m *Manager) memoryBytes(memoryMiB int64) int64 {
	return int64(min(vmruntime.EffectiveMemoryMiB(m.rt.Kind(), memoryMiB), math.MaxInt64>>20)) << 20
}

// admitMemoryStateSave takes the disk sample under the same lock as release.
// The sample can precede writes by an in-flight save, so its reservation must
// still count even if the save finishes as the sample comes back.
func (m *Manager) admitMemoryStateSave(id string, need int64, retry bool) (func(), error) {
	// A repeated pause can have its state on disk already. It must proceed
	// to settle the runtime state even when the disk has little space left.
	if retry {
		return m.reserveMemoryStateDisk(need), nil
	}
	m.memoryStateDiskMu.Lock()
	free, err := m.freeDisk()
	reservedMiB := m.memoryStateReservedMiB
	if err == nil && (free < need || (free-need)>>20 < reservedMiB) {
		m.memoryStateDiskMu.Unlock()
		m.logger.Warn("sandbox pause refused: not enough free disk space for the memory state", "sandbox_id", id, "free_bytes", free, "memory_bytes", need, "reserved_memory_mib", reservedMiB)
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "the state directory does not have enough free disk space for the sandbox memory")
	}
	release := m.reserveMemoryStateDiskLocked(need)
	m.memoryStateDiskMu.Unlock()
	return release, nil
}

// reserveMemoryStateDisk accounts for recovery space without a disk check.
func (m *Manager) reserveMemoryStateDisk(need int64) func() {
	m.memoryStateDiskMu.Lock()
	defer m.memoryStateDiskMu.Unlock()
	return m.reserveMemoryStateDiskLocked(need)
}

func (m *Manager) reserveMemoryStateDiskLocked(need int64) func() {
	needMiB := need >> 20
	m.memoryStateReservedMiB += needMiB
	return func() {
		m.memoryStateDiskMu.Lock()
		m.memoryStateReservedMiB -= needMiB
		m.memoryStateDiskMu.Unlock()
	}
}

// beginStateMoveLocked marks a save or a restore under m.mu and returns its context,
// which Tick cancels at the maximum TTL, and the function that ends the mark.
func (m *Manager) beginStateMoveLocked(ctx context.Context, sb *sandbox, active *bool) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	*active = true
	sb.captureCancel = cancel
	return ctx, func() {
		m.mu.Lock()
		*active = false
		sb.captureCancel = nil
		m.mu.Unlock()
		cancel()
	}
}

// canPublishSaveLocked is canPublishPauseResumeLocked for a pause that saves the
// memory state: the idle TTL is suspended from the start of the save.
func (m *Manager) canPublishSaveLocked(sb *sandbox) bool {
	return !m.closed && !m.removing && !sb.ending && m.sandboxes[sb.rec.SandboxID] == sb &&
		sb.endReasonAt(m.now()) == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED
}

// saveMemoryState pauses vm to disk and records PAUSED after the state is saved
// and the VM stopped. The caller holds sb.cmdMu. An error that matches
// vmruntime.ErrUnsupported means that the runtime did not touch the VM.
//
// After an uncertain result the sandbox stays RUNNING with savePending set, and
// the next pause, resume or Tick repeats the pause until its result is definite.
// An unfinished save keeps the sandbox also after the exit of its VM.
func (m *Manager) saveMemoryState(ctx context.Context, sb *sandbox, vm vmruntime.VM) (*ownsandv1.SandboxStateEntry, error) {
	id := sb.rec.SandboxID
	dir, err := m.st.MemoryStateDir(id)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	entry, retry := sb.reportedRecordLocked().Entry(m.epoch), sb.savePending
	need := m.memoryBytes(sb.rec.MemoryMiB)
	m.mu.Unlock()
	release, err := m.admitMemoryStateSave(id, need, retry)
	if err != nil {
		return entry, err
	}
	defer release()
	m.mu.Lock()
	ctx, done := m.beginStateMoveLocked(ctx, sb, &sb.savingState)
	m.mu.Unlock()
	defer done()
	info, err := m.pauser.PauseToMemoryState(ctx, vm, dir)
	if err != nil {
		uncertain := errors.Is(err, vmruntime.ErrStateUncertain)
		m.noteSaveError(sb, vm, err)
		m.mu.Lock()
		sb.runtimeStateUncertain, sb.savePending = uncertain, uncertain
		guest, ending := sb.guest, sb.ending
		m.mu.Unlock()
		switch {
		case uncertain:
			m.logger.Error("sandbox state change failed", "sandbox_id", id, "target_state", ownsandv1.SandboxState_SANDBOX_STATE_PAUSED.String(), "uncertain", true, "error", err)
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "sandbox VM state could not be confirmed")
		case errors.Is(err, vmruntime.ErrUnsupported):
			return entry, err
		case ending:
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox is ending or no longer live")
		}
		m.logger.Error("sandbox state change failed", "sandbox_id", id, "target_state", ownsandv1.SandboxState_SANDBOX_STATE_PAUSED.String(), "error", err)
		if !vmExited(vm) {
			// The runtime resumed the VM, whose clock stood still meanwhile.
			m.setGuestClockAfterResume(context.WithoutCancel(ctx), id, guest)
		}
		return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "sandbox could not be paused")
	}
	// The pause stopped the VM: without the VM reference, the exit watcher does
	// not take the exit for a lost sandbox.
	m.dropVM(sb)
	updated, err := m.updateIfRecheck(sb, func() bool { return m.canPublishSaveLocked(sb) }, true, nil, func(r *Record) {
		r.State = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
		r.MemoryStateSaved, r.MemoryStateBytes = true, info.SizeBytes
		// The revision is already allocated. The record write may still fail.
		sb.pauseResumeSavePending = true
	})
	switch {
	case errors.Is(err, errSandboxGone):
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox is ending or no longer live")
	case err != nil:
		return nil, m.undoSave(sb, err)
	}
	m.logger.Info("sandbox paused to disk", "sandbox_id", id, "memory_state_bytes", info.SizeBytes)
	return updated, nil
}

// noteSaveError records whether the failed pause of vm can still be finished. When
// it no longer can and the exit watcher of vm returned for it, the watcher runs
// again and ends the sandbox. The caller holds sb.cmdMu.
func (m *Manager) noteSaveError(sb *sandbox, vm vmruntime.VM, err error) {
	m.mu.Lock()
	sb.saveUnfinished = errors.Is(err, vmruntime.ErrSaveUnfinished)
	watch := sb.exitWatchDeferred && !sb.saveUnfinished
	if watch {
		sb.exitWatchDeferred = false
	}
	m.mu.Unlock()
	if watch {
		go m.watchVM(sb, vm)
	}
}

// dropVM forgets the VM that a memory-state pause stopped and ends the calls to
// its guest helper. The exec bookkeeping attaches again after the restore.
// The caller holds sb.cmdMu.
func (m *Manager) dropVM(sb *sandbox) {
	m.mu.Lock()
	guest := sb.guest
	sb.vm, sb.guest = nil, nil
	sb.runtimeStateUncertain, sb.savePending = false, false
	sb.saveUnfinished, sb.exitWatchDeferred = false, false
	sb.releaseRestoreDiskReservationLocked()
	m.mu.Unlock()
	if guest != nil {
		guest.Disconnect()
	}
}

// releaseRestoreDiskReservationLocked clears a reservation that recovery no
// longer needs. The caller holds Manager.mu.
func (sb *sandbox) releaseRestoreDiskReservationLocked() {
	if release := sb.restoreDiskRelease; release != nil {
		sb.restoreDiskRelease = nil
		release()
	}
}

// attachVM makes vm the VM of sb and supervises it.
func (m *Manager) attachVM(sb *sandbox, vm vmruntime.VM) {
	m.mu.Lock()
	sb.vm, sb.guest = vm, guestclient.New(vm.Dial)
	m.mu.Unlock()
	go m.watchVM(sb, vm)
}

// undoSave runs after a save whose record update failed. When the record still
// says RUNNING, no revision was allocated: the VM is restored from its state, so
// that the record is right again. When the record already says PAUSED, only its
// write failed: the sandbox matches the record and Tick retries the write. It
// returns updateErr, joined with the error of the undo.
func (m *Manager) undoSave(sb *sandbox, updateErr error) error {
	m.mu.Lock()
	if sb.rec.SavedPause() {
		m.mu.Unlock()
		return updateErr
	}
	m.mu.Unlock()
	// The undo does not depend on the command context.
	if err := m.restoreAfterFailedPause(context.Background(), sb); err != nil {
		return errors.Join(updateErr, err)
	}
	m.logger.Warn("undid the pause to disk after a failed record update", "sandbox_id", sb.rec.SandboxID, "error", updateErr)
	return updateErr
}

// restoreAfterFailedPause restores the VM of the RUNNING record. A read
// failure leaves the completed save on disk so another tick can retry.
// The caller holds sb.cmdMu.
func (m *Manager) restoreAfterFailedPause(ctx context.Context, sb *sandbox) error {
	m.mu.Lock()
	rec := sb.rec
	m.mu.Unlock()
	dir, err := m.st.MemoryStateDir(rec.SandboxID)
	if err != nil {
		return err
	}
	vm, err := m.pauser.RestoreFromMemoryState(ctx, m.runtimeSpec(&rec), dir)
	m.mu.Lock()
	sb.pauseRollbackPending = errors.Is(err, vmruntime.ErrUnreadableSavedState)
	retry := sb.pauseRollbackPending
	ending := sb.ending || m.removing || m.closed
	m.mu.Unlock()
	if err != nil {
		if retry {
			m.logger.Warn("could not access the memory state of an unrecorded pause; retrying on a later tick", "sandbox_id", rec.SandboxID, "error", err)
			return err
		}
		if ending {
			return err
		}
		m.logger.Error("undo of a pause to disk after a failed record update failed", "sandbox_id", rec.SandboxID, "error", err)
		_, endErr := m.endAfterFailedRestore(sb)
		return errors.Join(err, endErr)
	}
	m.attachVM(sb, vm)
	return nil
}

// restoreMemoryState resumes a sandbox from its saved memory state. The caller
// holds sb.cmdMu, and the sandbox has no VM.
func (m *Manager) restoreMemoryState(ctx context.Context, sb *sandbox) (*ownsandv1.SandboxStateEntry, error) {
	id := sb.rec.SandboxID
	if m.pauser == nil {
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "the runtime of this device cannot restore the sandbox")
	}
	dir, err := m.st.MemoryStateDir(id)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	gate := m.gate
	m.mu.Unlock()
	if gate != nil {
		release, err := gate.BeginStateTransfer()
		if err != nil {
			return nil, err
		}
		defer release()
	}
	m.mu.Lock()
	entry := sb.reportedRecordLocked().Entry(m.epoch)
	if err := m.pauseResumeAdmissionLocked(ctx, sb); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if !m.canPublishPauseResumeLocked(sb, m.now()) {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox is ending or no longer live")
	}
	// The control plane reserved the resources already. This is the second
	// check, like that of a create. It has nothing to compare with before the
	// first configuration of the device.
	if m.limits != nil {
		if _, err := m.checkComputeLimitsLocked(m.limits, m.limits, sb.rec.VCPUCount, sb.rec.MemoryMiB); err != nil {
			m.mu.Unlock()
			return entry, err
		}
	}
	rec := sb.rec
	ctx, done := m.beginStateMoveLocked(ctx, sb, &sb.restoring)
	m.mu.Unlock()
	defer done()
	// The restore can remove the saved files before the revision is durable.
	// Hold space from before that removal through any save that undoes the restore.
	releaseDisk := m.reserveMemoryStateDisk(m.memoryBytes(rec.MemoryMiB))
	defer func() {
		if releaseDisk != nil {
			releaseDisk()
		}
	}()
	vm, err := m.pauser.RestoreFromMemoryState(ctx, m.runtimeSpec(&rec), dir)
	if err != nil {
		return m.failRestore(ctx, sb, dir, err)
	}
	m.attachVM(sb, vm)
	updated, err := m.updateIfRechecked(sb, vm, func() bool {
		return m.canPublishPauseResumeLocked(sb, m.now())
	}, func(r *Record) {
		r.State = ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
		r.RestorePath = ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE
		r.IdleDeadline = m.now().Add(r.IdleTTL)
		r.MemoryStateSaved, r.MemoryStateBytes = false, 0
		sb.pauseResumeSavePending = true
	})
	switch {
	case errors.Is(err, errSandboxGone):
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox is ending or no longer live")
	case err != nil:
		if saveErr := m.undoRestore(sb, vm, dir, err); saveErr != nil {
			// A failed save can leave no files on disk. Keep its space reserved
			// while the sandbox waits for recovery, then reuse it for each retry.
			m.mu.Lock()
			sb.restoreDiskRelease = releaseDisk
			m.mu.Unlock()
			releaseDisk = nil
			return nil, errors.Join(err, saveErr)
		}
		return nil, err
	}
	m.logger.Info("sandbox restored from its memory state", "sandbox_id", id)
	return updated, nil
}

// failRestore keeps the sandbox PAUSED when the runtime could not access the
// saved state before using it, or when a canceled restore left state that may
// still be complete.
func (m *Manager) failRestore(ctx context.Context, sb *sandbox, dir string, restoreErr error) (*ownsandv1.SandboxStateEntry, error) {
	id := sb.rec.SandboxID
	m.mu.Lock()
	ending := sb.ending || m.removing
	m.mu.Unlock()
	if ending {
		m.logger.Warn("sandbox restore was interrupted by teardown", "sandbox_id", id, "error", restoreErr)
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox restore was interrupted")
	}
	if errors.Is(restoreErr, vmruntime.ErrUnreadableSavedState) {
		m.logger.Warn("sandbox restore could not access the saved memory state", "sandbox_id", id, "error", restoreErr)
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "the saved memory state of the sandbox could not be accessed")
	}
	if ctx.Err() != nil && !errors.Is(restoreErr, vmruntime.ErrStateUncertain) {
		_, checkErr := m.pauser.CheckSavedState(dir)
		if checkErr == nil || errors.Is(checkErr, vmruntime.ErrUnreadableSavedState) {
			m.logger.Warn("sandbox restore was interrupted", "sandbox_id", id, "error", restoreErr, "saved_state_error", checkErr)
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox restore was interrupted")
		}
	}
	m.logger.Error("sandbox could not be restored from its memory state", "sandbox_id", id, "error", restoreErr)
	entry, err := m.endAfterFailedRestore(sb)
	if err != nil {
		m.logger.Error("end of the sandbox after a failed restore failed; retrying on a later tick", "sandbox_id", id, "error", err)
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "the saved memory state of the sandbox could not be restored")
	}
	return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "the saved memory state of the sandbox could not be restored; the sandbox ended")
}

// endAfterFailedRestore removes the VM and the files of the sandbox and records
// FAILED with RESTORE_FAILED. Tick retries an end that fails.
func (m *Manager) endAfterFailedRestore(sb *sandbox) (*ownsandv1.SandboxStateEntry, error) {
	m.mu.Lock()
	sb.restoreFailed = true
	m.mu.Unlock()
	reason := ownsandv1.SandboxEndReason_SANDBOX_END_REASON_RESTORE_FAILED
	return m.endLocked(context.Background(), sb, finalStateFor(reason), reason)
}

// undoRestore runs after a restore whose record update failed. When the record
// still says PAUSED, the VM is saved again, so that the record is right. An undo
// that fails leaves the state uncertain, and Tick repeats it. The caller still
// holds the disk reservation it took before the restore. This returns only the
// error of the save that undoes the restore, if one was attempted.
func (m *Manager) undoRestore(sb *sandbox, vm vmruntime.VM, dir string, updateErr error) error {
	m.mu.Lock()
	if !sb.rec.SavedPause() {
		// Only the record write failed. Tick retries it.
		m.mu.Unlock()
		return nil
	}
	sb.runtimeStateUncertain = true
	m.mu.Unlock()
	if _, err := m.pauser.PauseToMemoryState(context.Background(), vm, dir); err != nil {
		m.noteSaveError(sb, vm, err)
		m.logger.Error("undo of a restore after a failed record update failed; the VM state is unknown", "sandbox_id", sb.rec.SandboxID, "error", err)
		return err
	}
	m.dropVM(sb)
	m.logger.Warn("undid the restore after a failed record update", "sandbox_id", sb.rec.SandboxID, "error", updateErr)
	return nil
}

// finishSave repeats a pause to disk without a definite result. recorded is true
// when the record already says PAUSED, which happens after a restore whose undo
// failed. The caller holds sb.cmdMu.
func (m *Manager) finishSave(ctx context.Context, sb *sandbox, vm vmruntime.VM, recorded bool) {
	// The agent waits for this recovery before it stops.
	ctx = context.WithoutCancel(ctx)
	if !recorded {
		_, _ = m.saveMemoryState(ctx, sb, vm)
		return
	}
	id := sb.rec.SandboxID
	dir, err := m.st.MemoryStateDir(id)
	if err == nil {
		// Reuse the reservation retained by the failed undo of the restore.
		_, err = m.pauser.PauseToMemoryState(ctx, vm, dir)
	}
	if err != nil {
		m.noteSaveError(sb, vm, err)
		m.logger.Warn("save of the recorded paused sandbox failed; retrying on a later tick", "sandbox_id", id, "error", err)
		return
	}
	m.dropVM(sb)
	m.logger.Info("restored the recorded sandbox state", "sandbox_id", id, "state", ownsandv1.SandboxState_SANDBOX_STATE_PAUSED.String())
}

// reserveSavedStateCapture excludes an update installation from the snapshot of a
// saved memory state, whose sandbox does not make the agent busy. Another sandbox
// needs no reservation. The caller holds sb.cmdMu, so the sandbox gets no VM
// before the capture, and not m.mu, which the updater takes under its own lock.
func (m *Manager) reserveSavedStateCapture(sb *sandbox) (release func(), err error) {
	m.mu.Lock()
	gate, saved := m.gate, sb.vm == nil && sb.rec.SavedPause()
	m.mu.Unlock()
	if gate == nil || !saved {
		return func() {}, nil
	}
	return gate.BeginStateTransfer()
}

// snapshotSavedState captures a snapshot of a paused sandbox without a VM.
func (m *Manager) snapshotSavedState(ctx context.Context, rec *Record, dst string) (vmruntime.SnapshotInfo, error) {
	dir, err := m.st.MemoryStateDir(rec.SandboxID)
	if err != nil {
		return vmruntime.SnapshotInfo{}, err
	}
	return m.pauser.SnapshotFromSavedState(ctx, m.runtimeSpec(rec), dir, dst)
}
