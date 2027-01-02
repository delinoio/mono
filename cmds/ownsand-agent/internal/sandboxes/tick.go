// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// endReasonAt applies paused TTL rules even while the confirmed pause waits
// for storage and while a pause saves the memory state. The caller holds m.mu.
func (sb *sandbox) endReasonAt(now time.Time) ownsandv1.SandboxEndReason {
	rec := sb.rec
	if sb.snapshotPausedVM != nil || (sb.savingState && rec.State == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING) {
		rec.State = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
	}
	return rec.endReasonAt(now)
}

// retryReasonBeforeDeadline returns the reason for a failed end that Tick
// can retry before a TTL deadline. The caller holds m.mu.
func (sb *sandbox) retryReasonBeforeDeadline() ownsandv1.SandboxEndReason {
	if sb.vmExitPending {
		return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
	}
	if sb.startupCleanupPending {
		// A passed deadline took precedence in the caller. A recorded end
		// keeps its reason; a live record that lost its VM ends as lost.
		if sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_DELETING &&
			sb.rec.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
			return sb.rec.EndReason
		}
		return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
	}
	if sb.restoreFailed {
		return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_RESTORE_FAILED
	}
	if sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED
	}
	switch sb.rec.EndReason {
	case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE:
		return sb.rec.EndReason
	case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER:
		if sb.stopped {
			// The runtime already removed the VM and only the terminal
			// record save failed, so Tick can commit it without a TTL.
			return sb.rec.EndReason
		}
		if sb.createCleanupTracked && sb.vm == nil {
			// The caller took over a failed create's cleanup. The CREATING
			// retry no longer applies and there is no VM exit to wait for.
			return sb.rec.EndReason
		}
		if sb.vm != nil {
			// The watcher may have seen the VM exit while Delete still owned the end.
			select {
			case <-sb.vm.Exited():
				return sb.rec.EndReason
			default:
			}
		}
	case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED:
		if sb.stopped {
			// The runtime already removed the VM and only the terminal
			// record save failed, so Tick can commit it without a TTL.
			return sb.rec.EndReason
		}
		if sb.vm != nil {
			// The VM exited while the failed create's end owned the sandbox,
			// so the watcher did not record it. A running VM keeps waiting
			// for a TTL deadline, a delete or its own exit.
			select {
			case <-sb.vm.Exited():
				return sb.rec.EndReason
			default:
			}
		}
	}
	return ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED
}

// idleReport holds a pending idle-deadline report and the previous throttle
// timestamp. If publication fails, the manager can restore both.
type idleReport struct {
	sb       *sandbox
	previous time.Time
}

// Tick enforces the TTLs, retries failed creates, cleanup of exited VMs and
// unsaved pause and resume records and pauses from failed snapshots. It
// removes acknowledged terminal records from disk, reports moved idle
// deadlines at most once per minute, and resends unacknowledged updates when
// resend is true.
func (m *Manager) Tick(ctx context.Context, resend bool) {
	now := m.now()
	type expiry struct {
		sb     *sandbox
		reason ownsandv1.SandboxEndReason
		// retry marks cleanup that is due without a passed deadline.
		retry bool
	}
	var expired []expiry
	var reports []idleReport
	var snapshotPauses, stateRecoveries []*sandbox
	var failedCreates, unacked []*ownsandv1.SandboxStateEntry
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	for id := range m.recordRemovals {
		m.removeRecordLocked(id)
	}
	execs := m.execs
	for _, sb := range m.sandboxes {
		// The maximum TTL is a hard limit: an unpublished capture, a save or
		// a restore must not delay the end or publish after the deadline.
		// Cancel it whenever the maximum deadline has passed, whichever end
		// reason Tick selects below and also once an idle expiry has set
		// ending. An idle-TTL expiry before the maximum deadline leaves the
		// capture running.
		if sb.captureCancel != nil && m.pastMaxDeadlineLocked(sb) {
			sb.captureCancel()
		}
		if sb.ending {
			// endLocked leaves ending set after a successful end, so a
			// terminal record that the control plane has not acknowledged
			// still needs its resend. A record whose end is in progress is
			// not terminal yet and stays skipped.
			if resend && sb.rec.Terminal() && !sb.rec.Acked {
				unacked = append(unacked, sb.rec.Entry(m.epoch))
			}
			continue
		}
		if sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING && sb.vm != nil && !sb.vmExitPending && sb.snapshotPausedVM == nil &&
			execs != nil && !now.Before(sb.rec.IdleDeadline) && !vmExited(sb.vm) && execs.HasRunningExec(sb.rec.SandboxID) {
			// A running exec keeps the sandbox active until the VM exits. The
			// exec bookkeeping can outlast the VM, so check the exit first.
			sb.rec.IdleDeadline = now.Add(sb.rec.IdleTTL)
			sb.idleDirty = true
		}
		if !m.removing && sb.rec.Live() {
			if reason := sb.endReasonAt(now); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
				sb.ending = true
				sb.createExpiryClaimed = sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_CREATING
				if sb.createCancel != nil {
					sb.createCancel()
				}
				expired = append(expired, expiry{sb: sb, reason: reason})
				if resend && !sb.rec.Acked {
					// The end may fail to commit DELETING, so keep the
					// last published record visible to the control plane.
					unacked = append(unacked, sb.reportedRecordLocked().Entry(m.epoch))
				}
				continue
			}
			if reason := sb.retryReasonBeforeDeadline(); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
				sb.ending = true
				expired = append(expired, expiry{sb: sb, reason: reason, retry: true})
				if resend && !sb.rec.Acked {
					// The retry may fail to save, so keep the last saved
					// record visible to the control plane meanwhile.
					unacked = append(unacked, sb.reportedRecordLocked().Entry(m.epoch))
				}
				continue
			}
		}
		if !m.removing && sb.createCleanupTracked && sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
			entry, err := m.commitCreateFailureLocked(sb)
			if err == nil {
				failedCreates = append(failedCreates, entry)
				continue
			}
			m.logger.Warn("save failed sandbox create; retrying on a later tick", "sandbox_id", sb.rec.SandboxID, "error", err)
		}
		if sb.snapshotPausedVM != nil {
			snapshotPauses = append(snapshotPauses, sb)
			continue
		}
		if (sb.pauseRollbackPending || (sb.runtimeStateUncertain && sb.vm != nil)) &&
			!sb.stateRecoveryInFlight && m.canPublishPauseResumeLocked(sb, now) {
			// Admit the recovery under m.mu while the manager is open, so
			// Close and RemoveAll can drain it through m.bg.
			sb.stateRecoveryInFlight = true
			m.bg.Add(1)
			stateRecoveries = append(stateRecoveries, sb)
		}
		if sb.pauseResumeSavePending && m.canPublishPauseResumeLocked(sb, now) {
			if err := m.saveCurrentRecordLocked(sb); err != nil {
				m.logger.Warn("retry pause or resume record save failed", "sandbox_id", sb.rec.SandboxID, "revision", sb.rec.Revision, "error", err)
			}
		}
		if sb.idleDirty && now.Sub(sb.lastIdleReport) >= IdleReportInterval {
			reports = append(reports, idleReport{sb: sb, previous: sb.lastIdleReport})
			sb.idleDirty = false
			sb.lastIdleReport = now
		}
		if resend && !sb.rec.Acked {
			unacked = append(unacked, sb.reportedRecordLocked().Entry(m.epoch))
		}
	}
	// A live record owns its VM. Its end calls runtime Delete, so the
	// background retry waits until the record is terminal or dropped.
	for id := range m.cleanupPending {
		if m.cleanupInFlight[id] != nil {
			continue
		}
		if sb, ok := m.sandboxes[id]; ok && sb.rec.Live() {
			continue
		}
		m.startCleanupLocked(ctx, id)
	}
	outbox := m.outbox
	m.bg.Add(len(expired))
	m.mu.Unlock()
	for _, entry := range failedCreates {
		m.sendUpdate(outbox, ownsandv1.SandboxState_SANDBOX_STATE_CREATING, entry)
	}
	for _, e := range expired {
		if e.retry {
			m.logger.Info("retrying sandbox cleanup", "sandbox_id", e.sb.rec.SandboxID, "end_reason", e.reason.String())
		} else {
			m.logger.Info("sandbox TTL expired", "sandbox_id", e.sb.rec.SandboxID, "end_reason", e.reason.String())
		}
		go func(e expiry) {
			defer m.bg.Done()
			e.sb.cmdMu.Lock()
			defer e.sb.cmdMu.Unlock()
			// Removal waits on cmdMu for any end admitted before its fence.
			// A queued end must still own the registered sandbox to proceed.
			m.mu.Lock()
			admitted := !m.removing && m.sandboxes[e.sb.rec.SandboxID] == e.sb
			// An end that held cmdMu first, such as a caller delete whose
			// runtime stop failed, may have recorded its reason after the tick
			// selected e.reason. This end then retries it and keeps that reason.
			reason := e.reason
			if kept := e.sb.rec.keptEndReason(); kept != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
				reason = kept
			}
			m.mu.Unlock()
			if !admitted {
				return
			}
			if reason != e.reason {
				m.logger.Info("keeping the recorded sandbox end reason", "sandbox_id", e.sb.rec.SandboxID,
					"end_reason", reason.String(), "queued_end_reason", e.reason.String())
			}
			if _, err := m.endLocked(ctx, e.sb, finalStateFor(reason), reason); err != nil {
				m.logger.Error("end sandbox failed", "sandbox_id", e.sb.rec.SandboxID, "error", err)
			}
		}(e)
	}
	for _, sb := range snapshotPauses {
		// Leave busy sandboxes for a later tick so their commands cannot
		// delay housekeeping for other sandboxes.
		if !sb.cmdMu.TryLock() {
			continue
		}
		if err := m.reconcileSnapshotPause(sb); err != nil && !errors.Is(err, errSandboxGone) {
			m.logger.Warn("retry paused snapshot source record failed", "sandbox_id", sb.rec.SandboxID, "error", err)
		}
		sb.cmdMu.Unlock()
	}
	for _, sb := range stateRecoveries {
		// Leave busy sandboxes for a later tick. A command in flight owns
		// the runtime state and reconciles it itself.
		if !sb.cmdMu.TryLock() {
			m.mu.Lock()
			sb.stateRecoveryInFlight = false
			m.mu.Unlock()
			m.bg.Done()
			continue
		}
		// A recovery may wait on the runtime, so it runs outside the
		// housekeeping scan. A blocked
		// recovery of one sandbox must not delay the expiry of the others.
		// The goroutine inherits the command lock that TryLock took, so the
		// recovery stays serialized with the commands of the sandbox.
		go func(sb *sandbox) {
			defer m.bg.Done()
			defer func() {
				m.mu.Lock()
				sb.stateRecoveryInFlight = false
				m.mu.Unlock()
			}()
			defer sb.cmdMu.Unlock()
			m.recoverRuntimeState(ctx, sb)
		}(sb)
	}
	if m.beforeIdleReports != nil {
		m.beforeIdleReports(reports)
	}
	for _, r := range reports {
		m.reportIdle(r.sb, r.previous)
	}
	if outbox != nil {
		for _, e := range unacked {
			outbox.SendSandboxUpdate(e)
		}
	}
}

// startCleanupLocked reserves the ID until runtime deletion and marker
// removal finish. A failure leaves the ID eligible for retry. The caller
// holds m.mu and checks that the manager is open and no attempt owns the ID.
func (m *Manager) startCleanupLocked(ctx context.Context, id string) *cleanupAttempt {
	attempt := &cleanupAttempt{done: make(chan struct{})}
	m.cleanupInFlight[id] = attempt
	m.bg.Add(1)
	go func() {
		defer m.bg.Done()
		err := m.deleteRuntimeFiles(ctx, id)
		m.mu.Lock()
		if err == nil {
			err = m.finishCleanupLocked(id)
		}
		delete(m.cleanupInFlight, id)
		attempt.err = err
		close(attempt.done)
		m.mu.Unlock()

		if err != nil {
			m.logger.Warn("sandbox cleanup incomplete", "sandbox_id", id, "error", err)
			return
		}
		m.logger.Info("sandbox cleanup complete", "sandbox_id", id)
	}()
	return attempt
}

// finishCleanupLocked releases the ID only after its durable marker clears.
// The caller holds m.mu or is reconciling at startup.
func (m *Manager) finishCleanupLocked(id string) error {
	if m.cleanupPending[id] == cleanupFromFailedCreate {
		if err := m.st.DeleteSandboxCleanup(id); err != nil {
			return fmt.Errorf("clear sandbox cleanup marker: %w", err)
		}
	}
	delete(m.cleanupPending, id)
	delete(m.retained, id)
	if sb := m.sandboxes[id]; sb != nil && sb.rec.Terminal() {
		sb.stopped = true
	}
	return nil
}

// deleteVM shares pending cleanup between sandbox ends, Tick and removal.
// Once the pending entry is gone, a caller that already observed it can skip
// runtime deletion.
func (m *Manager) deleteVM(ctx context.Context, id string, cleanupTracked bool) error {
	m.mu.Lock()
	if _, pending := m.cleanupPending[id]; !pending {
		m.mu.Unlock()
		if cleanupTracked {
			return ctx.Err()
		}
		return m.deleteRuntimeFiles(ctx, id)
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	attempt := m.cleanupInFlight[id]
	if attempt == nil {
		if m.closed {
			m.mu.Unlock()
			return errors.New("sandboxes: manager is closed")
		}
		attempt = m.startCleanupLocked(ctx, id)
	}
	m.mu.Unlock()

	select {
	case <-attempt.done:
		if attempt.err != nil {
			return attempt.err
		}
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// idleReportableLocked reports whether sb is still the live, registered
// sandbox that can publish an idle-deadline report. A sandbox that an
// acknowledgement dropped, or that is ending or terminal, must not commit a
// new revision: that would recreate its deleted record file. A sandbox whose
// saved pause or resume record is withheld must not either: a new revision
// would supersede the withheld one and publish that record. A record that is
// withheld because the save of an earlier report failed is reportable, so that
// the report is retried. The caller holds m.mu.
func (m *Manager) idleReportableLocked(sb *sandbox) bool {
	return m.sandboxes[sb.rec.SandboxID] == sb && !sb.ending && sb.snapshotPausedVM == nil && sb.rec.Live() &&
		(sb.reportedRecordLocked() == &sb.rec || sb.withheld.cause == withholdFailedIdleSave)
}

// reportIdle publishes the moved idle deadline of sb with a new revision. Tick
// consumed the pending report (idleDirty and the throttle timestamp) when it
// collected sb; previous is the timestamp from before that. When the revision
// cannot be persisted, reportIdle restores both so that a later tick retries
// without another activity event; the one-minute throttle applies only after
// a successful report. A sandbox that stopped being reportable since the
// collection is skipped.
func (m *Manager) reportIdle(sb *sandbox, previous time.Time) {
	id := sb.rec.SandboxID
	_, err := m.updateIf(sb, func() bool { return m.idleReportableLocked(sb) }, func(*Record) {})
	if err == nil {
		return
	}
	if errors.Is(err, errSandboxGone) {
		m.logger.Debug("skipped idle deadline report of a sandbox that can no longer publish it", "sandbox_id", id)
		return
	}
	m.mu.Lock()
	if m.idleReportableLocked(sb) {
		sb.idleDirty = true
		sb.lastIdleReport = previous
	}
	m.mu.Unlock()
	m.logger.Warn("report idle deadline failed; retrying on a later tick", "sandbox_id", id, "error", err)
}

// Run calls Tick every second and resends unacknowledged updates every
// ResendInterval until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	lastResend := m.now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			resend := m.now().Sub(lastResend) >= ResendInterval
			if resend {
				lastResend = m.now()
			}
			m.Tick(ctx, resend)
		}
	}
}
