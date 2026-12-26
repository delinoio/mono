// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"errors"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/internal/backoff"
)

// requestRemoval fences the updater as soon as a channel or session receives
// an authenticated removal notice. Run owns the durable clean-up.
func (a *Agent) requestRemoval() {
	a.removalOnce.Do(func() {
		a.updater.FenceForRemoval()
		close(a.removal)
	})
}

// removeDevice runs the device removal: it records the authenticated
// removal notice, drains the updater, deletes every local sandbox, snapshot
// and image, records the finished clean-up, and deletes the runtime's host
// network resources (see vmruntime.HostCleaner). It confirms removal with a
// signed nonce, records the confirmation and then deletes the device key and
// the other local entries, agent.json last. An unknown device means an earlier
// confirmation succeeded.
func (a *Agent) removeDevice(ctx context.Context) (err error) {
	installDone := a.updater.FenceForRemoval()
	// Fence the status file before cleanup: statusLoop is still running when the
	// removal notice arrives through Authenticate or the clean-up command,
	// and a write during the local wipe would be deleted or would race the
	// delete. The fence lifts after the wipe (see startStatusRenewal) so that
	// status.json exists while the removal confirmation retries, and it is set
	// again before the final deletion. A removal that fails keeps the agent
	// enrolled and retries, so it lifts the fence to keep the status renewing
	// and writes the status once: a restarted agent that continues an
	// interrupted removal runs no statusLoop, and a failed attempt ends it.
	a.stopStatusWriter()
	// The exec retention sweep and the exec admission write execs.json on
	// their own schedule, so fence them the same way: a save after the wipe
	// would leave a file where only enrollment.lock may remain.
	a.Ops.FenceForRemoval()
	var renewal *statusRenewal
	// finalDeletion is true once the final deletion started. It can delete
	// status.json and then fail, so a failure after that point must not
	// write the file again here.
	finalDeletion := false
	defer func() {
		renewal.stop()
		if !errors.Is(err, ErrRemoved) {
			a.resumeStatusWriter()
			if !finalDeletion {
				a.writeStatus(ctx)
			}
			a.Ops.ResumeAfterFailedRemoval()
		}
	}()
	st, err := a.st.UpdateAgent(func(s *store.AgentState) error {
		s.Removal.NoticeReceived = true
		return nil
	})
	if err != nil {
		return err
	}
	a.dataPath.Close()
	// Cancel the running snapshot exports and wait until each of them has
	// closed and deleted its temporary archive: the channel can stop before
	// an export worker ends, and the local wipe must not meet an archive
	// that is still open (Windows cannot delete it). The wait ends with ctx.
	if err := a.exports.drain(ctx, a.logger); err != nil {
		return err
	}
	if installDone != nil {
		if a.installerDrainHook != nil {
			a.installerDrainHook()
		}
		select {
		case <-installDone:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	// Record the notice before waiting so new builders are refused while
	// already admitted builders finish. Keep the guard through final reset.
	cleanup, err := a.st.LockCleanup(ctx)
	if err != nil {
		return err
	}
	defer cleanup.Close()
	if !st.Removal.CleanupDone {
		if err := a.Sandboxes.RemoveAll(ctx); err != nil {
			a.logger.Error("removal clean-up failed", "error", err)
			return err
		}
		if err := cleanup.WipeLocalData(); err != nil {
			a.logger.Error("removal clean-up failed", "error", err)
			return err
		}
		if _, err := a.st.UpdateAgent(func(s *store.AgentState) error {
			s.Removal.CleanupDone = true
			return nil
		}); err != nil {
			return err
		}
		a.logger.Info("removal clean-up finished")
	}
	// A removed agent exits for good (the service manager does not restart
	// the not-enrolled exit status), so the host network clean-up of the
	// next agent start never runs: delete the tap devices and the nftables
	// table of the Linux Firecracker runtime now. This is best effort, like
	// the clean-up of the agent start: each failed resource is logged, and
	// `ownsand-agent reset` deletes what is left. It runs also when an
	// earlier process finished the sandbox clean-up, because it is
	// idempotent.
	if hc, ok := a.rt.(vmruntime.HostCleaner); ok {
		if err := hc.CleanupHost(); err != nil {
			a.logger.Warn("removal host network clean-up failed", "error", err)
		} else {
			a.logger.Info("removal host network clean-up finished")
		}
	}
	// A confirmed record means an earlier process already got the confirmation
	// (the control plane deleted the tombstone), so only the final deletion is
	// left and the control plane is not contacted again.
	if !st.Removal.Confirmed {
		// The wipe deleted status.json and the confirmation can retry for a
		// long time, so write the status again and renew it until the final
		// deletion. `ownsand-agent status` then shows an agent that has run
		// with the removal in progress. This also covers a restart that
		// continues an interrupted removal, which runs no statusLoop.
		renewal = a.startStatusRenewal(ctx)
		b := backoff.Backoff{Min: a.opts.BackoffMin, Max: max(a.opts.BackoffMax, a.opts.BackoffMin)}
		for {
			err := a.cp.ConfirmRemoval(ctx, a.DeviceID(), a.key)
			if err == nil || errors.Is(err, cpclient.ErrUnknownDevice) {
				a.logger.Info("removal confirmed", "unknown_device", err != nil)
				break
			}
			delay := b.Next()
			a.logger.Warn("confirm removal failed; retrying", "error", err, "retry_in_ms", delay.Milliseconds())
			if backoff.Sleep(ctx, delay) != nil {
				return ctx.Err()
			}
		}
		// Save the confirmation before the final deletion. The final deletion
		// removes the identity before the record, so an interruption or a failed
		// deletion leaves a record that the next start finishes locally (see
		// store.FinishConfirmedRemoval) instead of an enrolled identity without
		// a removal record. A failed save keeps the older record, and the next
		// start repeats the confirmation, which the control plane answers with
		// an unknown device.
		if _, err := a.st.UpdateAgent(func(s *store.AgentState) error {
			s.Removal.Confirmed = true
			return nil
		}); err != nil {
			return err
		}
	}
	// Fence the status file again: the final deletion deletes status.json and
	// no renewal may re-create it afterwards.
	renewal.stop()
	finalDeletion = true
	if err := cleanup.FinishRemoval(); err != nil {
		a.logger.Error("removal final clean-up failed; the next start continues it", "error", err)
		return err
	}
	a.logger.Info("device key deleted; the agent is no longer enrolled")
	return ErrRemoved
}
