// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

// errCommandResultNotSettled is the cause that closes a channel whose command
// result could not settle the pending command ID that it answers.
var errCommandResultNotSettled = errors.New("the pending sandbox command result could not be recorded")

// commandSettlement collects what the attempts to settle one command result
// learned. It outlives an attempt: after a commit whose reply was lost, the
// next attempt no longer finds the pending ID, and the side effects of the
// commit must still happen.
type commandSettlement struct {
	// matched is set when an attempt found the pending ID of the command.
	matched bool
	// changedSandboxID is the sandbox whose stored state an attempt changed.
	changedSandboxID string
	// delete is the delete command that an attempt found due.
	delete *pendingDelete
}

func (c *commandSettlement) record(sandboxID string, applied entryResult) {
	if applied.applied {
		c.changedSandboxID = sandboxID
	}
	if applied.delete != nil {
		c.delete = applied.delete
	}
}

// settleSandboxCommand settles the durable pending command ID that a result
// answers (the caller pause, the automatic billing resume or the resume that
// reserved the vCPUs and memory of a sandbox) and reports whether the ID was
// pending.
//
// The agent sends a result once, so the settlement of a resume result, of a
// fence answer and of a late result (one without a command record) retries
// after a transient database error with applyResultWithRetry. Every attempt
// matches the exact command ID and the device, so it cannot clear the ID of a
// newer command, and a retry after a commit whose outcome is unknown changes
// nothing more. When the channel closes during the retry, or the retry is
// abandoned, the ID stays pending and follows the fence path: the state
// report of a replacement channel does not clear it. The result of a caller
// pause that has a command record is settled once: its waiting caller gets
// the failure.
func (s *Service) settleSandboxCommand(ctx context.Context, conn *hub.Conn, res *ownsandv1.AgentCommandResult, info commandInfo, outcome takeOutcome) (bool, error) {
	commandID := res.GetCommandId()
	entry, completedWithoutState := res.GetSandbox().GetSandbox(), res.GetError() != nil
	// resume also covers the reservation, which every resume can hold.
	var callerPause, resume bool
	retry := true
	switch {
	case res.GetFenceResume() != nil && res.GetError() == nil && (outcome == takeUnknown || info.kind == cmdFenceResume):
		fence := res.GetFenceResume()
		// The fence can confirm completion without confirming VM state
		// after a failed rollback. Release the attempt and keep ownership.
		commandID, entry = fence.GetResumeCommandId(), fence.GetSandbox()
		completedWithoutState = entry == nil
		callerPause, resume = true, true
	case outcome == takeUnknown:
		callerPause, resume = true, true
	case info.kind == cmdPauseSandbox:
		callerPause, retry = true, false
	case info.kind == cmdResumeSandbox:
		resume = true
	default:
		return false, nil
	}

	var settlement commandSettlement
	attempt := func(ctx context.Context) error {
		if callerPause {
			found, err := s.settleCallerPause(ctx, conn, commandID, entry, completedWithoutState, &settlement)
			if found || err != nil {
				return err
			}
		}
		if !resume {
			return nil
		}
		if err := s.settleBillingResume(ctx, conn, commandID, entry, completedWithoutState, &settlement); err != nil {
			return err
		}
		return s.settleResumeReservation(ctx, conn, commandID, entry, &settlement)
	}
	var err error
	if retry {
		err = s.applyResultWithRetry(ctx, conn, resultApplyEvents{
			retry:     "sandbox_command_settle_retry",
			recovered: "sandbox_command_settle_recovered",
			abandoned: "sandbox_command_settle_abandoned",
		}, errCommandResultNotSettled, []any{slog.String("device_id", conn.DeviceID), slog.String("command_id", res.GetCommandId()),
			slog.String("pending_command_id", commandID), slog.String("channel_id", conn.ID)}, attempt)
	} else {
		err = attempt(ctx)
	}
	// Also after a failure: a commit can have happened although it reported
	// an error. A wake for a rolled back change only makes watchers read
	// again, and a delete only repeats what the stored record already
	// requires.
	if settlement.changedSandboxID != "" {
		s.watch.fire(settlement.changedSandboxID)
	}
	if settlement.delete != nil {
		s.sendDelete(ctx, conn, conn.OrganizationID, *settlement.delete)
	}
	return settlement.matched, err
}
