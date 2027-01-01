// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/ownsand/validate"
	"github.com/delinoio/mono/internal/fsutil"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// watchVM ends a sandbox whose VM ended without a command.
func (m *Manager) watchVM(sb *sandbox, vm vmruntime.VM) {
	<-vm.Exited()
	m.mu.Lock()
	expected := m.closed || m.removing || sb.ending || sb.vm != vm
	if !expected {
		m.bg.Add(1)
	}
	m.mu.Unlock()
	if expected {
		return
	}
	defer m.bg.Done()
	if m.afterExitWatcherAdmitted != nil {
		m.afterExitWatcherAdmitted()
	}
	sb.cmdMu.Lock()
	defer sb.cmdMu.Unlock()
	owned := func() bool {
		return !m.closed && !m.removing && !sb.ending && sb.vm == vm && sb.rec.Live()
	}
	m.mu.Lock()
	recorded := sb.rec.SavedPause()
	finishSave := owned() && (sb.savePending || (recorded && sb.runtimeStateUncertain))
	m.mu.Unlock()
	if finishSave {
		// The pause to disk that had no definite result can have stopped the
		// VM. When its state is saved, the sandbox is paused and not lost.
		m.finishSave(context.Background(), sb, vm, recorded)
	}
	m.mu.Lock()
	if !owned() {
		m.mu.Unlock()
		return
	}
	if finishSave && sb.saveUnfinished {
		// The state is still on disk. Tick repeats the pause, and
		// noteSaveError starts this watcher again when the state is lost.
		sb.exitWatchDeferred = true
		m.mu.Unlock()
		return
	}
	reason := sb.endReasonAt(m.now())
	if reason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED &&
		sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_DELETING &&
		(sb.rec.EndReason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER ||
			sb.rec.EndReason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED) {
		// A failed caller delete left the record in DELETING with the caller
		// reason. Without a passed deadline, the VM exit completes that delete
		// and does not turn it into a lost VM, as the retried delete and
		// reconcile also keep the caller reason. A failed create keeps its
		// CREATE_FAILED reason the same way, because the VM exit only finishes
		// the cleanup that the failed create started. A recorded lost VM
		// keeps the lost-VM outcome of the exit.
		reason = sb.rec.EndReason
	}
	sb.ending = true
	m.mu.Unlock()
	if reason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
		reason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
	}
	m.logger.Warn("sandbox VM ended unexpectedly", "sandbox_id", sb.rec.SandboxID)
	if _, err := m.endLocked(context.Background(), sb, finalStateFor(reason), reason); err != nil {
		m.logger.Error("record lost sandbox failed", "sandbox_id", sb.rec.SandboxID, "error", err)
	}
}

// endLocked stops the VM and records the end. The caller holds sb.cmdMu.
// When the attempt fails, it clears sb.ending so that a later Tick or
// Delete can retry the end. The record may stay in DELETING until then. The
// retry runs under sb.cmdMu, so ends still cannot overlap. A retry does not
// repeat the exec tracker notification.
func (m *Manager) endLocked(ctx context.Context, sb *sandbox, state ownsandv1.SandboxState, reason ownsandv1.SandboxEndReason) (entry *ownsandv1.SandboxStateEntry, err error) {
	m.mu.Lock()
	sb.ending = true
	guest := sb.guest
	execs := m.execs
	stopped := sb.stopped
	cleanupTracked := sb.createCleanupTracked
	if sb.rec.Terminal() {
		entry := sb.rec.Entry(m.epoch)
		m.mu.Unlock()
		return entry, nil
	}
	m.mu.Unlock()
	defer func() {
		if err == nil {
			return
		}
		m.mu.Lock()
		if !m.closed && !sb.rec.Terminal() {
			// The watcher may have returned while this end owned the sandbox.
			// Retain a confirmed exit if the end failed before recording DELETING.
			if sb.vm != nil && sb.rec.Live() && sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
				select {
				case <-sb.vm.Exited():
					sb.vmExitPending = true
				default:
				}
			}
			sb.ending = false
		}
		m.mu.Unlock()
	}()
	if !stopped {
		if m.beforeEndCommit != nil {
			m.beforeEndCommit()
		}
		if err := m.commitEndStart(sb, reason); err != nil {
			return nil, err
		}
		if err := m.deleteVM(ctx, sb.rec.SandboxID, cleanupTracked); err != nil {
			m.logger.Error("runtime delete failed", "sandbox_id", sb.rec.SandboxID, "error", err)
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "sandbox VM could not be stopped")
		}
		if execs != nil {
			execs.SandboxEnded(sb.rec.SandboxID, reason)
		}
		if guest != nil {
			guest.Close()
		}
		m.mu.Lock()
		sb.vm, sb.guest, sb.stopped = nil, nil, true
		sb.endState = state
		sb.releaseRestoreDiskReservationLocked()
		m.mu.Unlock()
	}
	// stopped still holds the value from before this attempt, so it is true
	// only when the attempt retries the terminal save alone.
	return m.commitEnd(sb, stopped)
}

// commitEndStart saves DELETING before publishing it or letting the caller
// stop the VM. The caller holds sb.cmdMu.
func (m *Manager) commitEndStart(sb *sandbox, reason ownsandv1.SandboxEndReason) error {
	m.mu.Lock()
	rec := sb.rec
	err := m.commitLocked(&rec, func(r *Record) {
		r.PausedAtEnd = r.PausedAtEnd || r.State == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || sb.snapshotPausedVM != nil
		r.State = ownsandv1.SandboxState_SANDBOX_STATE_DELETING
		r.EndReason = reason
	})
	if err != nil {
		m.mu.Unlock()
		return err
	}
	before := sb.rec.State
	sb.rec.State, sb.rec.EndReason, sb.rec.PausedAtEnd = rec.State, rec.EndReason, rec.PausedAtEnd
	sb.rec.Revision, sb.rec.Acked = rec.Revision, rec.Acked
	// DELETING supersedes the pending write. Runtime cleanup owns the disk
	// reservation until the sandbox files are gone.
	sb.pauseResumeSavePending = false
	sb.pauseRollbackPending = false
	sb.withheld = nil
	sb.snapshotPausedVM = nil
	sb.vmExitPending = false
	entry := sb.rec.Entry(m.epoch)
	outbox := m.outbox
	m.mu.Unlock()
	m.sendUpdate(outbox, before, entry)
	return nil
}

// commitEnd keeps the saved DELETING record visible until the terminal save
// succeeds. A retry of only the terminal save records the TTL end of a lost VM
// when an applicable deadline passed since the VM stopped. The caller holds
// sb.cmdMu.
func (m *Manager) commitEnd(sb *sandbox, saveRetry bool) (*ownsandv1.SandboxStateEntry, error) {
	m.mu.Lock()
	rec := sb.rec
	state, reason := sb.endState, rec.EndReason
	if saveRetry && reason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		// The VM is gone, so a passed deadline takes precedence over
		// LOST_ON_DEVICE. Every other recorded reason is kept.
		if ttl := sb.endReasonAt(m.now()); ttl != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
			state, reason = finalStateFor(ttl), ttl
		}
	}
	err := m.commitLocked(&rec, func(r *Record) {
		r.State = state
		r.EndReason = reason
	})
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	before := sb.rec.State
	sb.rec.State, sb.rec.EndReason = rec.State, rec.EndReason
	sb.rec.Revision, sb.rec.Acked = rec.Revision, rec.Acked
	sb.startupCleanupPending = false
	entry := sb.rec.Entry(m.epoch)
	outbox := m.outbox
	m.mu.Unlock()
	m.sendUpdate(outbox, before, entry)
	return entry, nil
}

// Delete runs a delete command. It is idempotent; a delete before the
// create leaves a delete marker.
func (m *Manager) Delete(ctx context.Context, cmd *ownsandv1.DeleteSandboxCommand) (*ownsandv1.SandboxStateEntry, error) {
	id := cmd.GetSandboxId()
	if err := validate.UUIDv7("sandbox_id", id); err != nil {
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "%v", err)
	}
	reason := cmd.GetEndReason()
	if reason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
		reason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER
	}
	m.mu.Lock()
	if m.removing {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "device removal is in progress")
	}
	sb, ok := m.sandboxes[id]
	if !ok {
		sb = &sandbox{rec: Record{SandboxID: id, State: ownsandv1.SandboxState_SANDBOX_STATE_DELETED, EndReason: reason, DeleteMarker: true, CreateTime: m.now()}}
		// Publish and save the marker in one m.mu section. A marker that
		// is only in memory must never be visible: a retried delete would
		// find it terminal and report success although a restart would lose
		// it, and a delayed create would then start the sandbox.
		m.sandboxes[id] = sb
		err := m.commitLocked(&sb.rec, func(*Record) {})
		if err != nil {
			// Unpublish the unsaved marker, as Create does for its
			// record, so that a retry of the delete saves it again.
			delete(m.sandboxes, id)
		} else {
			delete(m.pendingCreates, id)
		}
		entry := sb.rec.Entry(m.epoch)
		outbox := m.outbox
		m.mu.Unlock()
		if err != nil {
			m.logger.Error("delete marker failed", "sandbox_id", id, "error", err)
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent could not record the delete marker")
		}
		m.logger.Info("delete before create; leaving a delete marker", "sandbox_id", id)
		if outbox != nil {
			outbox.SendSandboxUpdate(entry)
		}
		return entry, nil
	}
	if cancel := sb.createCancel; cancel != nil {
		sb.ending = true
		cancel()
	}
	m.mu.Unlock()
	sb.cmdMu.Lock()
	defer sb.cmdMu.Unlock()
	// Removal waits on cmdMu for teardown that passed the fence.
	m.mu.Lock()
	if m.removing {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "device removal is in progress")
	}
	if sb.rec.Terminal() {
		entry := sb.rec.Entry(m.epoch)
		m.mu.Unlock()
		return entry, nil
	}
	if m.sandboxes[id] != sb {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "sandbox is unknown on this device")
	}
	m.mu.Unlock()
	return m.endLocked(ctx, sb, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, reason)
}

// RemoveAll stops and deletes every sandbox in the runtime for device
// removal, including pending cleanup with no sandbox record. It also clears
// the snapshot inventory. If runtime deletion or durable marker removal
// fails, it keeps the ID tracked so removal can retry before the local wipe.
func (m *Manager) RemoveAll(ctx context.Context) error {
	if err := m.fenceSnapshotImports(ctx); err != nil {
		return err
	}
	type removalTarget struct {
		sb             *sandbox
		cleanupTracked bool
	}
	m.mu.Lock()
	targets := make(map[string]removalTarget, len(m.sandboxes)+len(m.cleanupPending))
	for id := range m.cleanupPending {
		targets[id] = removalTarget{cleanupTracked: true}
	}
	for id, sb := range m.sandboxes {
		target := targets[id]
		target.sb = sb
		targets[id] = target
		if sb.createCancel != nil {
			sb.createCancel()
		}
	}
	execs := m.execs
	m.mu.Unlock()

	var errs []error
	deleted := make([]string, 0, len(targets))
	for id, target := range targets {
		sb := target.sb
		if sb != nil {
			sb.cmdMu.Lock()
			m.mu.Lock()
			sb.ending = true
			// An admitted create can add a pending cleanup while removal
			// waits for its sandbox command lock.
			target.cleanupTracked = target.cleanupTracked || sb.createCleanupTracked || sb.stopped
			m.mu.Unlock()
		}
		if err := m.deleteVM(ctx, id, target.cleanupTracked); err != nil {
			errs = append(errs, fmt.Errorf("remove sandbox %s: %w", id, err))
		} else {
			deleted = append(deleted, id)
			// Drop the completed sandbox durably now. If a later sandbox
			// fails, a restart then no longer finds this record and does not
			// delete the VM again or commit LOST_ON_DEVICE for it. A record
			// file that cannot be removed stays in recordRemovals, which
			// Tick retries.
			m.mu.Lock()
			if sb != nil {
				sb.releaseRestoreDiskReservationLocked()
			}
			delete(m.sandboxes, id)
			m.removeRecordLocked(id)
			m.mu.Unlock()
		}
		if sb != nil {
			if execs != nil {
				execs.SandboxEnded(id, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DEVICE_REMOVED)
			}
			sb.cmdMu.Unlock()
		}
	}
	// Forget only the sandboxes that the runtime deleted. A sandbox whose
	// deletion failed stays tracked, together with its record and VM files
	// on disk, so that the retry of the removal deletes it again instead of
	// leaving a running VM that no record refers to.
	m.mu.Lock()
	for _, id := range deleted {
		delete(m.sandboxes, id)
	}
	if len(errs) == 0 {
		m.snapshots = map[string]*snapshot{}
	}
	m.mu.Unlock()
	return errors.Join(errs...)
}

// removeDirIfExists removes a directory tree.
func removeDirIfExists(dir string) error {
	if err := fsutil.RemoveAll(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
