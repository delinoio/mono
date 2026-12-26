// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

type pauseFenceSupportKey struct{}

// unownedPauseReason says why a caller pause attempt took no ownership of
// the sandbox pause.
type unownedPauseReason int

const (
	// unownedPauseUndispatched: the attempt never reached an agent. It either
	// failed its marker write with an unknown outcome or had its command
	// rejected by the queue.
	unownedPauseUndispatched unownedPauseReason = iota + 1
	// unownedPauseRejected: the agent definitively rejected the attempt.
	unownedPauseRejected
)

// unownedCallerPauses remembers, by command ID, the caller pause attempts
// that took no ownership but whose marker could not be cleared. An agent
// answers a fence for such an ID with the current sandbox state, and that
// state can be the PAUSED state of an earlier billing pause. Without this
// record, that answer is indistinguishable from a confirmed caller pause and
// would transfer the pause ownership from billing to the caller.
//
// The record is process-local, like undispatchedResumes. It is lost when the
// instance restarts or the lease moves; a marker that outlives it follows the
// ordinary result and fence path, as it did before the record existed. Remove
// the record only together with a durable form of both reasons.
type unownedCallerPauses struct{ ids sync.Map } // command ID -> unownedPauseReason

func (u *unownedCallerPauses) record(commandID string, reason unownedPauseReason) {
	u.ids.Store(commandID, reason)
}

// recorded reports whether commandID is a recorded attempt. It keeps the
// record.
func (u *unownedCallerPauses) recorded(commandID string) bool {
	_, ok := u.reason(commandID)
	return ok
}

// reason returns the reason of the recorded attempt commandID. It keeps the
// record.
func (u *unownedCallerPauses) reason(commandID string) (unownedPauseReason, bool) {
	reason, ok := u.ids.Load(commandID)
	if !ok {
		return 0, false
	}
	return reason.(unownedPauseReason), true
}

// forget drops the record of commandID.
func (u *unownedCallerPauses) forget(commandID string) {
	u.ids.Delete(commandID)
}

// retireUnownedCallerPause clears the marker of a recorded caller pause
// attempt that took no ownership (see unownedCallerPauses) and returns the
// pending ID that remains. The caller holds the sandbox ordering lock. The
// write matches the exact command ID, so it keeps paused_by_billing and any
// marker of a later attempt. A marker without a record belongs to a command
// whose outcome is unknown and keeps the ordinary result and fence handling.
//
// The record stays until the clear has committed. A result or fence answer
// can settle the same marker while this write is pending, because settlement
// does not take the ordering lock, and it must still see that the attempt
// took no ownership.
func (s *Service) retireUnownedCallerPause(ctx context.Context, conn *pgx.Conn, sandboxID, pending string) (string, error) {
	reason, ok := s.unownedCallerPauses.reason(pending)
	if !ok {
		return pending, nil
	}
	if _, err := conn.Exec(ctx, `UPDATE sandboxes SET caller_pause_command_id = NULL
		WHERE sandbox_id = $1 AND caller_pause_command_id = $2`, sandboxID, pending); err != nil {
		// The write did not commit, or its outcome is unknown. The record
		// stays, so the next pass retries the exact clear.
		return pending, err
	}
	s.unownedCallerPauses.forget(pending)
	event := "caller_pause_undispatched_marker_retired"
	if reason == unownedPauseRejected {
		event = "caller_pause_rejected_marker_retired"
	}
	s.Logger.InfoContext(ctx, event, slog.String("sandbox_id", sandboxID), slog.String("command_id", pending))
	return "", nil
}

// enqueueCallerPause records the attempt before the agent can receive it.
// Billing cannot act on the sandbox while the attempt is unresolved. Keep any
// prior billing mark until the result establishes who owns the pause.
func (s *Service) enqueueCallerPause(ctx context.Context, conn *pgx.Conn, orgID, sandboxID, commandID string, send func() error) error {
	tag, err := conn.Exec(ctx, `UPDATE sandboxes SET caller_pause_command_id = $3
		WHERE organization_id = $1 AND sandbox_id = $2 AND caller_pause_command_id IS NULL
		AND agent_state IN ($4, $5) AND NOT delete_pending`, orgID, sandboxID, commandID,
		int16(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING), int16(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED))
	if err != nil {
		// The write can have committed even though it reported an error (a
		// lost acknowledgement). Nothing was sent, so no agent can ever
		// answer this ID: release it, or it blocks billing's resume.
		s.releaseUndispatchedCallerPause(ctx, sandboxID, commandID, "caller_pause_record_cleanup_failed")
		return s.internal(ctx, "record caller pause", err)
	}
	if tag.RowsAffected() == 0 {
		return errUnavailable("the sandbox state changed or a caller pause is still unresolved; retry the pause")
	}
	if err := send(); err != nil {
		s.releaseUndispatchedCallerPause(ctx, sandboxID, commandID, "caller_pause_queue_rejection_cleanup_failed")
		return err
	}
	return nil
}

// releaseUndispatchedCallerPause clears the marker of a caller pause attempt
// that never reached an agent, because its marker write reported an error or
// the queue rejected the command. The write matches the exact command ID, so
// it never clears the marker of another attempt, and it keeps
// paused_by_billing. It runs through the request pool, not the connection
// that holds the sandbox ordering lock: that connection can be the cause of
// the failure, and the lock stays on it until the caller returns. A
// transient database error is retried until callerPauseFinishTimeout ends.
// The context keeps the values of ctx but not its cancellation, because a
// canceled request is a common cause of the failure. When the budget ends
// the marker stays and the attempt is recorded as undispatched, so the next
// billing pass clears it and a fence answer for it settles as a rejection
// (see unownedCallerPauses); the caller's own error is returned either way.
func (s *Service) releaseUndispatchedCallerPause(ctx context.Context, sandboxID, commandID, event string) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callerPauseFinishTimeout)
	defer cancel()
	attrs := []any{slog.String("sandbox_id", sandboxID), slog.String("command_id", commandID)}
	attempts, err := s.retryTransientDB(cleanupCtx, event+"_retry", attrs, func(ctx context.Context) error {
		_, err := s.DB.Pool.Exec(ctx, `UPDATE sandboxes SET caller_pause_command_id = NULL
			WHERE sandbox_id = $1 AND caller_pause_command_id = $2`, sandboxID, commandID)
		return err
	})
	if err != nil {
		s.unownedCallerPauses.record(commandID, unownedPauseUndispatched)
		s.Logger.WarnContext(cleanupCtx, event, append(attrs, slog.Int("attempts", attempts), slog.Any("error", err))...)
		return
	}
	s.unownedCallerPauses.forget(commandID)
}

// settleCallerPause applies the state and releases the attempt atomically.
// A definitive rejection or a fence without state releases the attempt
// and preserves prior billing ownership. A result or fence that confirms
// PAUSED transfers ownership. It reports whether this call found the pending
// ID and records its side effects in settlement, which the caller runs. A
// rejection that it fails to record stays in unownedCallerPauses.
func (s *Service) settleCallerPause(ctx context.Context, conn *hub.Conn, commandID string, entry *ownsandv1.SandboxStateEntry, rejected bool, settlement *commandSettlement) (bool, error) {
	if !uuidv7.Valid(commandID) || (entry == nil && !rejected) {
		return false, nil
	}
	agentRejected := rejected
	var matched, settled bool
	var applied entryResult
	var sandboxID string
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT sandbox_id::text FROM sandboxes
			WHERE caller_pause_command_id = $1 AND device_id = $2 FOR UPDATE`, commandID, conn.DeviceID).Scan(&sandboxID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		matched, settlement.matched = true, true
		// A fence answer reports the current state of the VM, which can be
		// the PAUSED state of an earlier billing pause. A recorded attempt
		// took no ownership, so it settles as a rejection.
		if s.unownedCallerPauses.recorded(commandID) {
			rejected = true
		}
		if entry != nil {
			if !uuidv7.Valid(entry.GetSandboxId()) || canonicalUUID(entry.GetSandboxId()) != sandboxID {
				return nil
			}
			applied, err = s.applySandboxEntry(ctx, tx, conn.DeviceID, entry, sandboxEntryFromCommandResult, "")
			if err != nil || !applied.known {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE sandboxes SET caller_pause_command_id = NULL,
			paused_by_billing = paused_by_billing AND NOT $2 WHERE sandbox_id = $1`, sandboxID,
			!rejected && entry.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
		settled = err == nil
		return err
	})
	settlement.record(sandboxID, applied)
	if err != nil {
		// The marker does not carry the rejection, so remember it: otherwise a
		// later fence that reports the PAUSED state of an earlier billing pause
		// would give that pause to the caller.
		if agentRejected {
			s.unownedCallerPauses.record(commandID, unownedPauseRejected)
		}
		return matched, err
	}
	// An invalid state entry leaves the marker pending. Keep the record of an
	// unowned attempt then, so that billing can still retire it.
	switch {
	case settled:
		s.unownedCallerPauses.forget(commandID)
	case matched:
		s.Logger.WarnContext(ctx, "caller_pause_result_unsettled", slog.String("sandbox_id", sandboxID),
			slog.String("command_id", commandID), slog.String("device_id", conn.DeviceID))
	}
	return matched, nil
}
