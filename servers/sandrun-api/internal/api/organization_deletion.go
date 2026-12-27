// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

const organizationDeletionLockSQL = `SELECT pg_try_advisory_lock(hashtextextended('sandrun.organization-deletion:' || $1::text, 0))`

const maxOrganizationDeletionSessions = 4

func (s *Service) tryOrganizationDeletionSlot() bool {
	s.organizationDeletionSlotsOnce.Do(func() {
		capacity := s.organizationDeletionCapacity
		if capacity == 0 {
			capacity = maxOrganizationDeletionSessions
		}
		s.organizationDeletionSlots = make(chan struct{}, capacity)
	})
	select {
	case s.organizationDeletionSlots <- struct{}{}:
		return true
	default:
		return false
	}
}

type organizationDeletionAttempt struct {
	OrganizationDeletion
	conn    *pgx.Conn
	request context.Context
}

type organizationDeletionContextKey struct{}

// begin starts a transaction on the deletion session, for the cleanup writes
// and for the final deletion. The session does not go through the request-pool
// wrapper, so a plain BEGIN would inherit the server or role default
// isolation. Request READ COMMITTED explicitly: under REPEATABLE READ, a row
// lock that waits for a concurrent committed change fails with a serialization
// error (40001) instead of reading the new row.
func (a *organizationDeletionAttempt) begin(ctx context.Context) (pgx.Tx, error) {
	return a.conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
}

func (h OrganizationHandler) beginOrganizationDeletion(ctx context.Context, conn *pgx.Conn, orgID string) (OrganizationDeletion, error) {
	var d OrganizationDeletion
	// The dedicated session connection does not go through the request-pool
	// wrapper, so it inherits the server or role default isolation. Request
	// READ COMMITTED explicitly: under REPEATABLE READ, a concurrent deletion
	// could fail with a serialization error (40001) before the advisory-lock
	// check, which returns Internal instead of failed_precondition.
	err := pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		c, err := h.authorizeOwnerAfterLock(ctx, tx, orgID)
		if err != nil {
			return err
		}
		var acquired bool
		if err := tx.QueryRow(ctx, organizationDeletionLockSQL, c.OrganizationID).Scan(&acquired); err != nil {
			return err
		}
		if !acquired {
			return ErrPrecondition("organization deletion is in progress; try again")
		}
		// Closing the session releases its lock. An owner who acquires that
		// lock can replace any intent left behind by the previous session.
		d = OrganizationDeletion{OrganizationID: c.OrganizationID, Actor: c.Principal, AttemptID: NewID()}
		_, err = tx.Exec(ctx, "UPDATE organizations SET deletion_attempt_id = $2 WHERE organization_id = $1", d.OrganizationID, d.AttemptID)
		return err
	})
	return d, err
}

func (a *organizationDeletionAttempt) verify(ctx context.Context, q db.Querier) error {
	var current int
	err := q.QueryRow(ctx, "SELECT 1 FROM organizations WHERE organization_id = $1 AND deletion_attempt_id = $2", a.OrganizationID, a.AttemptID).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPrecondition("organization deletion attempt changed; try again")
	}
	return err
}

type deletionIntentCommitStatus uint8

const (
	deletionIntentCommitted deletionIntentCommitStatus = iota
	deletionIntentCommitUnconfirmed
)

// releaseOrganizationDeletion clears only this attempt, even if cancellation
// closed its session. For a committed attempt, session is the deletion
// session that holds the lock. It is used first, because the ordinary pool
// can have no free connection when a failed deletion releases its intent.
// The pool is the fallback when the session is nil or no longer usable. The
// UPDATE is conditional on the attempt ID, so a newer attempt is untouched.
func (s *Service) releaseOrganizationDeletion(ctx context.Context, d OrganizationDeletion, status deletionIntentCommitStatus, session *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	const clear = "UPDATE organizations SET deletion_attempt_id = NULL WHERE organization_id = $1 AND deletion_attempt_id = $2"
	var err error
	if status == deletionIntentCommitUnconfirmed {
		err = s.DB.InTx(ctx, func(tx pgx.Tx) error {
			// Wait for the initial transaction before testing the attempt ID.
			// A conditional UPDATE alone can miss an intent that has not committed yet.
			if err := LockOrganization(ctx, tx, d.OrganizationID); err != nil {
				if connect.CodeOf(err) == connect.CodeNotFound {
					return nil
				}
				return err
			}
			_, err := tx.Exec(ctx, clear, d.OrganizationID, d.AttemptID)
			return err
		})
	} else {
		err = errors.New("deletion session unavailable")
		if session != nil && !session.IsClosed() {
			_, err = session.Exec(ctx, clear, d.OrganizationID, d.AttemptID)
		}
		if err != nil {
			_, err = s.DB.Pool.Exec(ctx, clear, d.OrganizationID, d.AttemptID)
		}
	}
	if err != nil {
		s.Logger.WarnContext(ctx, "organization_deletion_intent_release_failed", slog.String("organization_id", d.OrganizationID), slog.Any("error", err))
	}
}

type teardownCheckKey struct{}

// WithTeardownCheck attaches a link claim check to the preparation context.
func WithTeardownCheck(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, teardownCheckKey{}, check)
}

// CheckTeardown checks the link claim and organization deletion session before
// admitting a cleanup step. A provider call already admitted may have reached
// its peer.
func CheckTeardown(ctx context.Context) error {
	if check, ok := ctx.Value(teardownCheckKey{}).(func(context.Context) error); ok {
		if err := check(ctx); err != nil {
			return err
		}
	}
	a, _ := ctx.Value(organizationDeletionContextKey{}).(*organizationDeletionAttempt)
	if a == nil {
		return nil
	}
	if err := a.request.Err(); err != nil {
		return err
	}
	return a.verify(ctx, a.conn)
}

// OrganizationDeletionQuerier routes cleanup writes through the session
// that owns the deletion lock. A superseded session cannot commit a write.
// Outside organization deletion, the caller's usual querier is used.
func OrganizationDeletionQuerier(ctx context.Context, fallback db.Querier) db.Querier {
	if a, _ := ctx.Value(organizationDeletionContextKey{}).(*organizationDeletionAttempt); a != nil {
		return a.conn
	}
	return fallback
}

// InOrganizationDeletionTx applies the same session fence to cleanup writes
// that need a transaction.
func (s *Service) InOrganizationDeletionTx(ctx context.Context, fn func(pgx.Tx) error) error {
	if a, _ := ctx.Value(organizationDeletionContextKey{}).(*organizationDeletionAttempt); a != nil {
		return db.InTxWithContexts(ctx, ctx, a.begin, fn)
	}
	return s.DB.InTx(ctx, fn)
}

type organizationDeletionOutcome uint8

const (
	// organizationDeletionOutcomeRolledBack means the organization row still
	// exists after the final transaction settled, so it did not commit.
	organizationDeletionOutcomeRolledBack organizationDeletionOutcome = iota
	// organizationDeletionOutcomeCommitted means the row is gone and the
	// ORGANIZATION_DELETED audit event exists.
	organizationDeletionOutcomeCommitted
	// organizationDeletionOutcomeUnconfirmed means the read failed or its
	// evidence is inconsistent.
	organizationDeletionOutcomeUnconfirmed
)

// confirmOrganizationDeletionOutcome resolves a failed final transaction on a
// separate session, because the dedicated deletion session may be closed and a
// lost COMMIT reply leaves its result unknown. The final transaction can still
// be in flight when its client gave up: a plain read of the organization row
// does not see its uncommitted DELETE and would report a rollback. The
// recovery read therefore takes FOR KEY SHARE on the organization row first.
// That lock conflicts with the DELETE, so the read waits until PostgreSQL
// settles the final transaction, within the 5 second budget of this function.
// After the wait, a present row proves a rollback, because the same
// transaction deletes it. An absent row counts as committed only with the
// ORGANIZATION_DELETED audit event, which the same transaction writes and
// which outlives the row. If the wait or a read fails, the outcome stays
// unconfirmed and the caller runs no abort hook.
func (s *Service) confirmOrganizationDeletionOutcome(ctx context.Context, d OrganizationDeletion) organizationDeletionOutcome {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	conn, err := s.DB.ConnectSession(ctx)
	if err != nil {
		s.logOrganizationDeletionOutcomeUnconfirmed(ctx, d, err)
		return organizationDeletionOutcomeUnconfirmed
	}
	defer func() { _ = conn.Close(ctx) }()
	outcome := organizationDeletionOutcomeUnconfirmed
	// The fresh session inherits the server or role default isolation. Under
	// REPEATABLE READ, a lock wait that ends with a concurrent DELETE fails
	// with a serialization error instead of returning no row, so request
	// READ COMMITTED explicitly.
	err = pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := LockOrganizationShare(ctx, tx, d.OrganizationID); err == nil {
			// The row survived the wait, so the final transaction rolled back.
			outcome = organizationDeletionOutcomeRolledBack
			return nil
		} else if connect.CodeOf(err) != connect.CodeNotFound {
			return err
		}
		var audited bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM audit_events WHERE organization_id = $1 AND action = $2)",
			d.OrganizationID, int16(sandrunv1.AuditAction_AUDIT_ACTION_ORGANIZATION_DELETED)).Scan(&audited); err != nil {
			return err
		}
		if !audited {
			return errors.New("organization row absent without deletion audit event")
		}
		outcome = organizationDeletionOutcomeCommitted
		return nil
	})
	if err != nil {
		s.logOrganizationDeletionOutcomeUnconfirmed(ctx, d, err)
		return organizationDeletionOutcomeUnconfirmed
	}
	return outcome
}

func (s *Service) logOrganizationDeletionOutcomeUnconfirmed(ctx context.Context, d OrganizationDeletion, err error) {
	s.Logger.WarnContext(ctx, "organization_deletion_outcome_unconfirmed", slog.String("organization_id", d.OrganizationID), slog.Any("error", err))
}
