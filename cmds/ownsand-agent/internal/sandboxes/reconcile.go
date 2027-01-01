// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"fmt"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// reconcile handles records whose VM is gone after an agent restart: every
// VM is bound to the agent process, so a record in creating, running or
// paused state has lost its VM. A paused record with a complete or unreadable
// saved memory state needs no VM and stays PAUSED. A RUNNING record with
// such a save needs its VM restored (see keepSavedStateLocked).
// A passed TTL wins over LOST_ON_DEVICE. VMs
// that survived (a failed binding) are stopped. The runtime also removes the
// files of every live record before the record ends, because a lost VM
// leaves its directory and disk on the device. If removal fails, the record
// stays live. The next start or TTL tick can retry removal. A recovered
// failed create can also retry its terminal save and cleanup on a tick.
func (m *Manager) reconcile(ctx context.Context) error {
	running, err := m.rt.Running(ctx)
	if err != nil {
		return fmt.Errorf("sandboxes: list runtime VMs: %w", err)
	}
	// cleaned records the result of each startup Delete.
	cleaned := map[string]bool{}
	for _, id := range running {
		m.logger.Warn("stopping a VM that outlived its agent process", "sandbox_id", id)
		if err := m.deleteRuntimeFiles(ctx, id); err != nil {
			m.logger.Error("stop surviving VM failed", "sandbox_id", id, "error", err)
			cleaned[id] = false
			if sb := m.sandboxes[id]; sb == nil || !sb.rec.Live() {
				if _, pending := m.cleanupPending[id]; !pending {
					m.cleanupPending[id] = cleanupFromInventory
				}
			}
			continue
		}
		cleaned[id] = true
	}
	for _, sb := range m.sandboxes {
		if !sb.rec.Live() {
			continue
		}
		id := sb.rec.SandboxID
		if _, listed := cleaned[id]; !listed && m.keepSavedStateLocked(sb) {
			continue
		}
		if !cleaned[id] {
			// Delete is idempotent: it removes the runtime files of a
			// sandbox whose VM is already gone.
			if err := m.deleteRuntimeFiles(ctx, id); err != nil {
				m.logger.Error("remove runtime files at startup failed; the record stays live for a retry", "sandbox_id", id, "error", err)
				// Tick retries the end before a TTL deadline. A tracked
				// failed create keeps its own retry in Tick.
				sb.startupCleanupPending = !sb.createCleanupTracked
				continue
			}
			cleaned[id] = true
		}
		// Read the clock per record, after its cleanup: an earlier
		// record's blocked Delete can let this record's TTL pass.
		reason := sb.rec.endReasonAt(m.now())
		switch {
		case reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED:
		case sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_DELETING:
			// A failed end attempt recorded the reason that determines
			// the terminal state.
			reason = sb.rec.EndReason
		case sb.createCleanupTracked:
			reason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED
		default:
			reason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
		}
		state := finalStateFor(reason)
		m.logger.Info("sandbox ended while the agent was stopped", "sandbox_id", id, "state", state.String(), "end_reason", reason.String())
		if err := m.commitLocked(&sb.rec, func(r *Record) {
			r.State = state
			r.EndReason = reason
		}); err != nil {
			return err
		}
		if _, pending := m.cleanupPending[id]; !pending {
			// The runtime confirmed the startup Delete and no durable
			// marker tracks this ID. Remember the result in memory until
			// the record is released, so a removal before the terminal
			// acknowledgement does not repeat the Delete. A pending marker
			// keeps its own bookkeeping: finishCleanupLocked sets the flag
			// after the marker clears. The memory is not durable; a further
			// restart deletes again.
			sb.stopped = true
		}
	}
	// Live records own their deletion. Reuse its result once the record is
	// terminal. For an ID that inventory did not list, Delete can still
	// remove files that the old process left behind.
	for id := range m.cleanupPending {
		if sb := m.sandboxes[id]; sb != nil && sb.rec.Live() {
			continue
		}
		success, attempted := cleaned[id]
		if !attempted {
			if err := m.deleteRuntimeFiles(ctx, id); err != nil {
				m.logger.Warn("sandbox cleanup at startup failed", "sandbox_id", id, "error", err)
				continue
			}
			success = true
		}
		if success {
			if err := m.finishCleanupLocked(id); err != nil {
				m.logger.Warn("sandbox cleanup at startup incomplete", "sandbox_id", id, "error", err)
			}
		}
	}
	return nil
}

// finalStateFor derives the terminal state from the end reason retained in
// DELETING across cleanup retries, including after an agent restart.
// CREATE_FAILED, LOST_ON_DEVICE and RESTORE_FAILED end as FAILED. Other reasons
// end as DELETED.
func finalStateFor(reason ownsandv1.SandboxEndReason) ownsandv1.SandboxState {
	switch reason {
	case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED,
		ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE,
		ownsandv1.SandboxEndReason_SANDBOX_END_REASON_RESTORE_FAILED:
		return ownsandv1.SandboxState_SANDBOX_STATE_FAILED
	default:
		return ownsandv1.SandboxState_SANDBOX_STATE_DELETED
	}
}
