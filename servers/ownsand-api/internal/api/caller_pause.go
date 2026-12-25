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

// undispatchedCallerPauses remembers, per sandbox, the ID of a caller pause
// attempt that never reached an agent but whose marker could not be cleared
// within callerPauseFinishTimeout. The attempt either failed its marker write
// with an unknown outcome or had its command rejected by the queue, so no agent
// holds its command ID. An agent answers a fence for such an ID with the
// current sandbox state, and that state can be the PAUSED state of an earlier
// billing pause. Without this record, that answer is indistinguishable from a
// confirmed caller pause and would transfer the pause ownership from billing
// to the caller.
//
// The record is process-local, like undispatchedResumes. It is lost when the
// instance restarts or the lease moves; a marker that outlives it follows the
// ordinary result and fence path, as it did before the record existed. Remove
// the record only together with a durable never-dispatched marker.
type undispatchedCallerPauses struct{ ids sync.Map } // sandbox ID -> command ID

func (u *undispatchedCallerPauses) record(sandboxID, commandID string) {
	u.ids.Store(sandboxID, commandID)
}

// recorded reports whether commandID is the recorded undispatched attempt of
// the sandbox. It keeps the record.
func (u *undispatchedCallerPauses) recorded(sandboxID, commandID string) bool {
	id, ok := u.ids.Load(sandboxID)
	return ok && id.(string) == commandID
}

// forget drops the record of the sandbox when it still holds commandID.
func (u *undispatchedCallerPauses) forget(sandboxID, commandID string) {
	u.ids.CompareAndDelete(sandboxID, commandID)
}

// take returns the recorded ID of the sandbox and forgets it.
func (u *undispatchedCallerPauses) take(sandboxID string) (string, bool) {
	id, ok := u.ids.LoadAndDelete(sandboxID)
	if !ok {
		return "", false
	}
	return id.(string), true
}

// retireUndispatchedCallerPause clears the marker of a caller pause attempt
// that never reached dispatch and that releaseUndispatchedCallerPause could
// not clear, and returns the pending ID that remains. The caller holds the
// sandbox ordering lock. The write matches the exact command ID, so it keeps
// paused_by_billing and any marker of a later attempt. A marker that does not
// match the record belongs to a command that may have reached the device and
// keeps the ordinary result and fence handling.
func (s *Service) retireUndispatchedCallerPause(ctx context.Context, conn *pgx.Conn, sandboxID, pending string) (string, error) {
	recorded, ok := s.undispatchedCallerPauses.take(sandboxID)
	if !ok || recorded != pending {
		return pending, nil
	}
	if _, err := conn.Exec(ctx, `UPDATE sandboxes SET caller_pause_command_id = NULL
		WHERE sandbox_id = $1 AND caller_pause_command_id = $2`, sandboxID, recorded); err != nil {
		// The write did not commit, or its outcome is unknown. Keep the
		// record so that the next pass retries the exact clear.
		s.undispatchedCallerPauses.record(sandboxID, recorded)
		return pending, err
	}
	s.Logger.InfoContext(ctx, "caller_pause_undispatched_marker_retired",
		slog.String("sandbox_id", sandboxID), slog.String("command_id", recorded))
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
// (see undispatchedCallerPauses); the caller's own error is returned either
// way.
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
		s.undispatchedCallerPauses.record(sandboxID, commandID)
		s.Logger.WarnContext(cleanupCtx, event, append(attrs, slog.Int("attempts", attempts), slog.Any("error", err))...)
		return
	}
	s.undispatchedCallerPauses.forget(sandboxID, commandID)
}

// settleCallerPause applies the state and releases the attempt atomically.
// A definitive rejection or a fence without state releases the attempt
// and preserves prior billing ownership. A result or fence that confirms
// PAUSED transfers ownership. It reports whether this call found the pending
// ID and records its side effects in settlement, which the caller runs.
func (s *Service) settleCallerPause(ctx context.Context, conn *hub.Conn, commandID string, entry *ownsandv1.SandboxStateEntry, rejected bool, settlement *commandSettlement) (bool, error) {
	if !uuidv7.Valid(commandID) || (entry == nil && !rejected) {
		return false, nil
	}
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
		// the PAUSED state of an earlier billing pause. An attempt that never
		// reached dispatch took no ownership, so it settles as a rejection.
		if s.undispatchedCallerPauses.recorded(sandboxID, commandID) {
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
		return matched, err
	}
	// An invalid state entry leaves the marker pending. Keep the record of an
	// undispatched attempt then, so that billing can still retire it.
	switch {
	case settled:
		s.undispatchedCallerPauses.forget(sandboxID, commandID)
	case matched:
		s.Logger.WarnContext(ctx, "caller_pause_result_unsettled", slog.String("sandbox_id", sandboxID),
			slog.String("command_id", commandID), slog.String("device_id", conn.DeviceID))
	}
	return matched, nil
}
