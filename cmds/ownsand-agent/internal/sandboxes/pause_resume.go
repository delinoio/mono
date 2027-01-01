// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Pause runs a pause command. When the runtime offers the memory-state pause, it
// saves the VM memory to disk and stops the VM; otherwise it keeps the VM in
// memory with its vCPUs stopped.
func (m *Manager) Pause(ctx context.Context, cmd *ownsandv1.PauseSandboxCommand) (*ownsandv1.SandboxStateEntry, error) {
	return m.pauseResume(ctx, cmd.GetSandboxId(), true)
}

// Resume runs a resume command. A sandbox with a saved memory state gets a new
// VM from it. After the resume the guest clock is set.
func (m *Manager) Resume(ctx context.Context, cmd *ownsandv1.ResumeSandboxCommand) (*ownsandv1.SandboxStateEntry, error) {
	return m.pauseResume(ctx, cmd.GetSandboxId(), false)
}

func (m *Manager) pauseResume(ctx context.Context, id string, pause bool) (*ownsandv1.SandboxStateEntry, error) {
	sb, ok := m.get(id)
	if !ok {
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "sandbox is unknown on this device")
	}
	sb.cmdMu.Lock()
	defer sb.cmdMu.Unlock()
	// Removal waits on cmdMu for any command admitted before its fence.
	// Hold m.mu from admission through the recovery write so that removal
	// or replacement cannot take precedence between them.
	m.mu.Lock()
	if err := m.pauseResumeAdmissionLocked(ctx, sb); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if sb.pauseRollbackPending {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "sandbox is recovering from an unrecorded pause")
	}
	recovered, err := m.reconcileSnapshotPauseLocked(sb)
	if err != nil {
		m.mu.Unlock()
		if errors.Is(err, errSandboxGone) {
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox is ending or no longer live")
		}
		m.logger.Warn("sandbox command could not record the paused snapshot source", "sandbox_id", id, "error", err)
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent could not record the paused snapshot source")
	}
	if recovered != nil {
		outbox := m.outbox
		m.mu.Unlock()
		m.sendUpdate(outbox, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, recovered)
		// Admission may have changed while the update was sent.
		m.mu.Lock()
		if err := m.pauseResumeAdmissionLocked(ctx, sb); err != nil {
			m.mu.Unlock()
			return nil, err
		}
	}
	if !pause && sb.savePending && sb.vm != nil {
		// The last pause can have stopped the VM. Settle it first, so that the
		// resume finds either a running VM or a saved state.
		vm := sb.vm
		m.mu.Unlock()
		if entry, err := m.saveMemoryState(ctx, sb, vm); sb.savePending {
			return entry, err
		}
		m.mu.Lock()
		if err := m.pauseResumeAdmissionLocked(ctx, sb); err != nil {
			m.mu.Unlock()
			return nil, err
		}
	}
	if sb.restoreDiskRelease != nil && m.canPublishPauseResumeLocked(sb, m.now()) {
		switch {
		case sb.pauseResumeSavePending && !sb.rec.SavedPause():
			// A previous command moved the VM in memory. Make its record
			// durable before another transition can try to reserve disk again.
			if err := m.saveCurrentRecordLocked(sb); err != nil {
				m.mu.Unlock()
				return nil, err
			}
		case sb.vm != nil && sb.rec.SavedPause() && (sb.saveUnfinished || vmExited(sb.vm)):
			// Only a live VM without a staged save can be moved in memory.
			vm := sb.vm
			m.mu.Unlock()
			m.finishSave(ctx, sb, vm, true)
			m.mu.Lock()
			if err := m.pauseResumeAdmissionLocked(ctx, sb); err != nil {
				m.mu.Unlock()
				return nil, err
			}
			if sb.vm != nil {
				m.mu.Unlock()
				return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "sandbox VM state could not be confirmed")
			}
		}
	}
	from, to := ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
	if !pause {
		from, to = to, from
	}
	state, vm, guest, entry := sb.rec.State, sb.vm, sb.guest, sb.reportedRecordLocked().Entry(m.epoch)
	uncertain := sb.runtimeStateUncertain
	savedPause := vm == nil && sb.rec.SavedPause() && !sb.restoreFailed
	recoveringLiveRestore := sb.restoreDiskRelease != nil && sb.rec.SavedPause()
	toDisk := pause && state == from && m.pauser != nil && (m.memoryPauseOffered || sb.savePending)
	switch {
	case state != from && state != to:
		m.mu.Unlock()
		return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox is %s", strings.ToLower(strings.TrimPrefix(state.String(), "SANDBOX_STATE_")))
	case vm == nil && !savedPause:
		// A record kept live for a pending restart cleanup has no VM.
		m.mu.Unlock()
		return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox VM is not available")
	case !m.canPublishPauseResumeLocked(sb, m.now()):
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox is ending or no longer live")
	case state == to && !uncertain:
		defer m.mu.Unlock()
		if sb.pauseResumeSavePending {
			if err := m.saveCurrentRecordLocked(sb); err != nil {
				return nil, err
			}
		}
		return entry, nil
	}
	m.mu.Unlock()
	if savedPause {
		return m.restoreMemoryState(ctx, sb)
	}
	if toDisk {
		entry, err := m.saveMemoryState(ctx, sb, vm)
		if !errors.Is(err, vmruntime.ErrUnsupported) {
			return entry, err
		}
		// The runtime cannot save this VM and did not touch it: keep it in
		// memory, as on a runtime without the memory-state pause.
		m.logger.Warn("the runtime cannot save the memory state of the sandbox; keeping the paused VM in memory", "sandbox_id", id, "error", err)
	}
	if uncertain {
		// The old entry cannot describe the runtime if this attempt also fails.
		entry = nil
	}
	move, verb := m.rt.Resume, "resumed"
	if pause {
		move, verb = m.rt.Pause, "paused"
	}
	if err := move(ctx, vm); err != nil {
		m.logger.Error("sandbox state change failed", "sandbox_id", id, "target_state", to.String(), "error", err)
		if errors.Is(err, vmruntime.ErrStateUncertain) {
			m.mu.Lock()
			sb.runtimeStateUncertain = true
			m.mu.Unlock()
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "sandbox VM state could not be confirmed")
		}
		return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "sandbox could not be %s", verb)
	}
	if pause {
		select {
		case <-vm.Exited():
			// The runtime can report a pause for a VM whose helper was reaped
			// meanwhile. The exit watcher waits for the command lock, so the
			// record still says RUNNING: do not publish PAUSED for a dead VM.
			m.logger.Error("sandbox VM exited during pause", "sandbox_id", id)
			return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "sandbox could not be %s", verb)
		default:
		}
	}
	if !pause {
		m.setGuestClockAfterResume(ctx, id, guest)
	}
	// The VM can exit after the runtime reported the move, while the exit
	// watcher still waits for the command lock that this command holds.
	// Publishing the new state of such a VM would, after a resume, also reset
	// the idle deadline of a sandbox that is already lost.
	updated, err := m.updateIfRechecked(sb, vm, func() bool {
		return m.canPublishPauseResumeLocked(sb, m.now())
	}, func(r *Record) {
		r.State = to
		// Only a VM in memory gets here.
		r.MemoryStateSaved, r.MemoryStateBytes = false, 0
		if !pause {
			r.IdleDeadline = m.now().Add(r.IdleTTL)
		}
		sb.runtimeStateUncertain = false
		// The revision is already allocated. The record write may still fail.
		sb.pauseResumeSavePending = true
	})
	switch {
	case errors.Is(err, errSandboxGone):
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox is ending or no longer live")
	case recoveringLiveRestore:
		// A revision failure leaves the original disk record and its pending
		// recovery intact. A record write failure leaves the live move pending.
		return updated, err
	case err != nil && state == from:
		err = m.undoRuntimeMove(sb, id, from, err)
	case err != nil:
		// The runtime reached the state already in the record. There is no
		// state change to undo if the revision write failed.
		m.mu.Lock()
		sb.runtimeStateUncertain = false
		m.mu.Unlock()
	}
	return updated, err
}

// setGuestClockAfterResume sets the guest clock from the host clock after the
// runtime resumed the VM of a sandbox. The guest clock stands still while the
// VM is paused, so every successful resume must follow with this call: the
// explicit resume, both recoveries that resume a VM after a failed pause and
// the resume inside the runtime capture of a RUNNING sandbox.
// It samples the host time after the resume, bounds the call with its own
// timeout under parent and never holds m.mu. The update is best effort: a
// failure only logs a warning, because the VM is already running.
func (m *Manager) setGuestClockAfterResume(parent context.Context, id string, guest *guestclient.Client) {
	if guest == nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	if err := guest.SetClock(ctx, m.now()); err != nil {
		m.logger.Warn("set guest clock after resume failed", "sandbox_id", id, "error", err)
	}
}

// pauseResumeAdmissionLocked checks the queued command with m.mu held.
func (m *Manager) pauseResumeAdmissionLocked(ctx context.Context, sb *sandbox) error {
	if err := ctx.Err(); err != nil {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "sandbox command was canceled: %v", err)
	}
	if m.removing {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "device removal is in progress")
	}
	if m.sandboxes[sb.rec.SandboxID] != sb {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "sandbox is unknown on this device")
	}
	return nil
}

// canPublishPauseResumeLocked checks that the current record still owns a
// live sandbox and that no end or device removal has taken precedence.
func (m *Manager) canPublishPauseResumeLocked(sb *sandbox, now time.Time) bool {
	return !m.closed && !m.removing && !sb.ending && !sb.vmExitPending &&
		m.sandboxes[sb.rec.SandboxID] == sb &&
		sb.rec.endReasonAt(now) == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED
}

// saveCurrentRecordLocked saves the record as it exists under m.mu, with
// its current revision and acknowledgement.
func (m *Manager) saveCurrentRecordLocked(sb *sandbox) error {
	if err := m.saveRecordLocked(&sb.rec); err != nil {
		return err
	}
	sb.completePauseResumeSaveLocked()
	return nil
}

// completePauseResumeSaveLocked clears the pending write. A durable live state
// no longer needs a rewrite of the previous saved state. The caller holds m.mu.
func (sb *sandbox) completePauseResumeSaveLocked() {
	if sb.pauseResumeSavePending && !sb.rec.SavedPause() {
		sb.releaseRestoreDiskReservationLocked()
	}
	sb.pauseResumeSavePending = false
}

// undoRuntimeMove runs after a pause or resume that the runtime accepted but
// whose record update failed. When the record is still in state from, nextRevision
// failed before the change applied, so the VM is in the opposite state from
// the record: it moves the VM back, because a later opposite command would
// otherwise see the old state as its target, return success and never reach
// the runtime. When the record already holds the new state, SaveSandbox failed
// after the change applied. The VM matches the record, so nothing is undone
// and the pending save can retry. It returns updateErr, joined with the
// error of the undo when the undo fails.
//
// The undo calls the runtime directly and uses a fresh bounded context: the
// request context can already be canceled, and the undo must not depend on it.
// An undo that resumes the VM also sets the guest clock, like an explicit resume.
func (m *Manager) undoRuntimeMove(sb *sandbox, id string, from ownsandv1.SandboxState, updateErr error) error {
	m.mu.Lock()
	if sb.rec.State != from {
		m.mu.Unlock()
		return updateErr
	}
	vm, guest := sb.vm, sb.guest
	sb.runtimeStateUncertain = true
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var err error
	if from == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		// The runtime paused the VM; the record is still RUNNING.
		err = m.rt.Resume(ctx, vm)
	} else {
		err = m.rt.Pause(ctx, vm)
	}
	if err != nil {
		m.logger.Error("undo of the runtime move after a failed record update failed; the VM state is unknown", "sandbox_id", id, "state", from.String(), "error", err)
		return errors.Join(updateErr, err)
	}
	m.mu.Lock()
	sb.runtimeStateUncertain = false
	m.mu.Unlock()
	m.logger.Warn("undid the runtime move after a failed record update", "sandbox_id", id, "state", from.String(), "error", updateErr)
	if from == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		// The undo resumed the VM: the guest clock stood still while it was
		// paused. A failed clock update never changes the returned error.
		m.setGuestClockAfterResume(context.WithoutCancel(ctx), id, guest)
	}
	return updateErr
}

// recoverRuntimeState moves the VM of a sandbox with an uncertain runtime
// state toward the state in its record, without a new revision: a failed pause
// or resume whose record write and inverse move both failed leaves the VM in
// the opposite state. The caller holds sb.cmdMu, so the recovery cannot overlap
// a command. The sandbox, its VM and its teardown status are rechecked under
// m.mu before the native call and after it, so a delete, TTL expiry or VM exit
// that took ownership meanwhile never gets a stale move. Only a successful
// move clears the uncertainty; a failure leaves it for the next tick.
// Like undoRuntimeMove, it uses a fresh bounded context.
func (m *Manager) recoverRuntimeState(ctx context.Context, sb *sandbox) {
	m.mu.Lock()
	if !m.canPublishPauseResumeLocked(sb, m.now()) {
		m.mu.Unlock()
		return
	}
	if sb.pauseRollbackPending {
		ctx, done := m.beginStateMoveLocked(context.WithoutCancel(ctx), sb, &sb.restoring)
		m.mu.Unlock()
		defer done()
		if err := m.restoreAfterFailedPause(ctx, sb); err == nil {
			m.logger.Info("restored the VM of an unrecorded pause", "sandbox_id", sb.rec.SandboxID)
		}
		return
	}
	if !sb.runtimeStateUncertain || sb.vm == nil || sb.snapshotPausedVM != nil {
		m.mu.Unlock()
		return
	}
	id, vm, guest, state := sb.rec.SandboxID, sb.vm, sb.guest, sb.rec.State
	savePending, savedPause := sb.savePending, sb.rec.SavedPause()
	m.mu.Unlock()
	if savePending || savedPause {
		// A pause to disk or the undo of a restore has no definite result.
		m.finishSave(ctx, sb, vm, savedPause)
		return
	}
	var move func(context.Context, vmruntime.VM) error
	switch state {
	case ownsandv1.SandboxState_SANDBOX_STATE_RUNNING:
		move = m.rt.Resume
	case ownsandv1.SandboxState_SANDBOX_STATE_PAUSED:
		move = m.rt.Pause
	default:
		return
	}
	moveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := move(moveCtx, vm); err != nil {
		m.logger.Warn("restore of the recorded sandbox state failed; retrying on a later tick", "sandbox_id", id, "state", state.String(), "error", err)
		return
	}
	m.mu.Lock()
	// The record and the VM must still be the ones that the move targeted.
	if sb.vm == vm && sb.rec.State == state && m.sandboxes[id] == sb && !sb.ending {
		sb.runtimeStateUncertain = false
	}
	m.mu.Unlock()
	m.logger.Info("restored the recorded sandbox state", "sandbox_id", id, "state", state.String())
	if state == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		// The move resumed the VM: the guest clock stood still while it was
		// paused. The update runs outside m.mu on its own bounded context and
		// leaves the record, its revision and the idle deadline unchanged.
		m.setGuestClockAfterResume(context.WithoutCancel(ctx), id, guest)
	}
}
