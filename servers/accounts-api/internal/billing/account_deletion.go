// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
)

const (
	// accountDeletionSettleTimeout bounds local cleanup after an external Logto
	// user deletion has succeeded.
	accountDeletionSettleTimeout = 10 * time.Second
	// accountDeletionReconcileBudget bounds how long one worker pass spends
	// reconciling pending account deletions so a Logto outage cannot consume
	// the shared worker deadline and starve later billing tasks.
	accountDeletionReconcileBudget = 15 * time.Second
	// accountDeletionReconcilePassShare caps the budget of a pass whose context
	// has a deadline at this fraction of the remaining pass time.
	accountDeletionReconcilePassShare = 4
	// accountDeletionCallTimeout bounds one Logto DeleteUser call during
	// background reconciliation.
	accountDeletionCallTimeout = 5 * time.Second
)

var errAccountDeletionReconcileBudgetSpent = errors.New("account deletion reconcile budget spent")

// ErrAccountDeletionBlocked reports that ownership or a personal product
// billing link prevents a pending account deletion from finishing.
var ErrAccountDeletionBlocked = errors.New("account deletion blocked")

// LockAccountOrganizations serializes account deletion with organization
// ownership and billing link changes. Call it before locking billing accounts.
func LockAccountOrganizations(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, `SELECT organization_id FROM organizations
		WHERE organization_id IN (
			SELECT organization_id FROM organization_members WHERE user_id = $1
			UNION ALL
			SELECT organization_id FROM organizations WHERE personal_user_id = $1
		)
		ORDER BY organization_id FOR UPDATE`, userID)
	return err
}

// AccountOrganizationBlockers describes why a user's organizations can
// prevent account deletion.
type AccountOrganizationBlockers struct {
	OwnsTeam              bool
	PersonalBillingLinked bool
}

// ReadAccountOrganizationBlockers reads the blockers from one snapshot. For
// deletion, read them in a new statement after LockAccountOrganizations so
// changes committed during the lock wait are visible.
func ReadAccountOrganizationBlockers(ctx context.Context, tx pgx.Tx, userID string) (AccountOrganizationBlockers, error) {
	var blockers AccountOrganizationBlockers
	err := tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM organizations o JOIN organization_members m USING (organization_id)
			WHERE m.user_id = $1 AND m.role = $2 AND o.personal_user_id IS NULL AND o.delete_time IS NULL
		), EXISTS (
			SELECT 1 FROM organizations o JOIN organization_links l ON l.organization_id = o.organization_id::text
			WHERE o.personal_user_id = $1 AND o.delete_time IS NULL AND l.service = ANY($3) AND l.unlink_time IS NULL
		)`, userID, accountsv1.OrganizationRole_ORGANIZATION_ROLE_OWNER, SharedProductBillingServices()).
		Scan(&blockers.OwnsTeam, &blockers.PersonalBillingLinked)
	return blockers, err
}

// CompleteAccountDeletion finishes the local cleanup for a persisted pending
// account_deletions record after Logto confirms deletion or absence. It retires
// the personal organization, removes organization and non-owner billing
// memberships (writing member_removed billing audit events for billing),
// revokes the user's pending invitations
// in those accounts, deletes profile, preferences and export rows, records the
// account_deleted audit event and stamps complete_time.
// It is idempotent when the deletion is already complete or absent.
func (s *Service) CompleteAccountDeletion(ctx context.Context, userID string) error {
	var removedAccounts []string
	var invitationAudit AuditLog
	var completedNow bool
	err := s.db.InTx(ctx, func(tx pgx.Tx) error {
		removedAccounts = nil
		completedNow = false
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('account_delete:' || $1, 0))`, userID); err != nil {
			return fmt.Errorf("lock account deletion: %w", err)
		}
		var completed bool
		err := tx.QueryRow(ctx, `SELECT complete_time IS NOT NULL FROM account_deletions WHERE user_id = $1 FOR UPDATE`, userID).Scan(&completed)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && completed) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read account deletion: %w", err)
		}

		if err := LockAccountOrganizations(ctx, tx, userID); err != nil {
			return fmt.Errorf("lock account organizations: %w", err)
		}
		blockers, err := ReadAccountOrganizationBlockers(ctx, tx, userID)
		if err != nil {
			return fmt.Errorf("read organization deletion blockers: %w", err)
		}
		if blockers.OwnsTeam {
			return fmt.Errorf("%w: owned team", ErrAccountDeletionBlocked)
		}
		if blockers.PersonalBillingLinked {
			return fmt.Errorf("%w: live personal product billing link", ErrAccountDeletionBlocked)
		}

		// Lock live billing accounts in deterministic ID order, then
		// re-read memberships in a second statement so PostgreSQL READ
		// COMMITTED sees committed ownership changes.
		lockRows, err := tx.Query(ctx, `SELECT ba.billing_account_id::text
			FROM billing_accounts ba
			WHERE ba.delete_time IS NULL
				AND EXISTS (
					SELECT 1 FROM billing_account_members m
					WHERE m.billing_account_id = ba.billing_account_id AND m.user_id = $1
				)
			ORDER BY ba.billing_account_id ASC
			FOR UPDATE`, userID)
		if err != nil {
			return fmt.Errorf("lock billing accounts: %w", err)
		}
		lockedAccounts := make(map[string]struct{})
		for lockRows.Next() {
			var accountID string
			if err := lockRows.Scan(&accountID); err != nil {
				lockRows.Close()
				return fmt.Errorf("scan locked billing account: %w", err)
			}
			lockedAccounts[accountID] = struct{}{}
		}
		lockRows.Close()
		if err := lockRows.Err(); err != nil {
			return fmt.Errorf("iterate locked billing accounts: %w", err)
		}

		rows, err := tx.Query(ctx, `SELECT ba.billing_account_id::text, m.role
			FROM billing_account_members m
			JOIN billing_accounts ba ON ba.billing_account_id = m.billing_account_id
			WHERE m.user_id = $1 AND ba.delete_time IS NULL
			ORDER BY ba.billing_account_id ASC`, userID)
		if err != nil {
			return fmt.Errorf("read memberships: %w", err)
		}
		var nonOwnerAccountIDs []string
		hasOwned := false
		hasUnlocked := false
		for rows.Next() {
			var accountID, role string
			if err := rows.Scan(&accountID, &role); err != nil {
				rows.Close()
				return fmt.Errorf("scan membership: %w", err)
			}
			if role == "owner" {
				hasOwned = true
			} else {
				if _, ok := lockedAccounts[accountID]; !ok {
					hasUnlocked = true
				}
				nonOwnerAccountIDs = append(nonOwnerAccountIDs, accountID)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate memberships: %w", err)
		}
		if hasOwned {
			return fmt.Errorf("%w: owned billing account", ErrAccountDeletionBlocked)
		}
		if hasUnlocked {
			return errors.New("billing account memberships changed during account deletion")
		}

		now := s.timestamp()
		if _, err := tx.Exec(ctx, `UPDATE organizations SET delete_time = $2 WHERE personal_user_id = $1 AND delete_time IS NULL`, userID, now); err != nil {
			return fmt.Errorf("retire personal organization: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM organization_members WHERE user_id = $1`, userID); err != nil {
			return fmt.Errorf("remove organization memberships: %w", err)
		}
		auditDetails, err := json.Marshal(map[string]string{"reason": "account_deleted"})
		if err != nil {
			return err
		}
		for _, accountID := range nonOwnerAccountIDs {
			tag, err := tx.Exec(ctx, `DELETE FROM billing_account_members
				WHERE billing_account_id = $1 AND user_id = $2 AND role <> 'owner'`, accountID, userID)
			if err != nil {
				return fmt.Errorf("remove billing membership: %w", err)
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			auditID, err := newID()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO billing_audit_events
				(audit_event_id, billing_account_id, kind, actor_user_id, target_user_id, invitation_id, details, create_time)
				VALUES ($1, $2, 'member_removed', $3, $3, NULL, $4, $5)`,
				auditID, accountID, userID, auditDetails, now); err != nil {
				return fmt.Errorf("insert member_removed audit: %w", err)
			}
			if err := RevokeInviterInvitations(ctx, tx, &invitationAudit, accountID, userID, userID, now); err != nil {
				return err
			}
			removedAccounts = append(removedAccounts, accountID)
		}

		for _, stmt := range []string{
			`DELETE FROM account_profiles WHERE user_id = $1`,
			`DELETE FROM account_preferences WHERE user_id = $1`,
			`DELETE FROM account_data_exports WHERE user_id = $1`,
		} {
			if _, err := tx.Exec(ctx, stmt, userID); err != nil {
				return fmt.Errorf("delete account data: %w", err)
			}
		}

		accountAuditID, err := newID()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO account_audit_events (audit_event_id, user_id, kind, details, create_time)
			VALUES ($1, $2, 'account_deleted', '{}'::jsonb, $3)`,
			accountAuditID, userID, now); err != nil {
			return fmt.Errorf("insert account_deleted audit: %w", err)
		}

		if _, err := tx.Exec(ctx, `UPDATE account_deletions SET complete_time = $2
			WHERE user_id = $1 AND complete_time IS NULL`, userID, now); err != nil {
			return fmt.Errorf("complete account deletion: %w", err)
		}
		completedNow = true
		return nil
	})
	if err != nil {
		return err
	}
	if completedNow {
		for _, accountID := range removedAccounts {
			s.logger.InfoContext(ctx, "billing_audit_event",
				slog.String("kind", "member_removed"),
				slog.String("billing_account_id", accountID),
				slog.String("actor_user_id", userID),
				slog.String("target_user_id", userID))
		}
		invitationAudit.Flush(ctx, s.logger)
		s.logger.InfoContext(ctx, "account_deleted", slog.String("user_id", userID))
	}
	return nil
}

// ReconcilePendingAccountDeletions finishes any durable account_deletions jobs
// whose Logto deletion or local cleanup did not complete during the request.
// It bounds its own work budget independently of the parent worker pass so a
// Logto outage leaves the parent context active for subsequent billing tasks.
func (s *Service) ReconcilePendingAccountDeletions(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	budget := s.accountDeletionReconcileBudget
	if budget <= 0 {
		budget = accountDeletionReconcileBudget
	}
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/accountDeletionReconcilePassShare)
	}
	if budget <= 0 {
		return nil
	}
	callTimeout := s.accountDeletionCallTimeout
	if callTimeout <= 0 {
		callTimeout = accountDeletionCallTimeout
	}

	started := s.elapsed()
	reconcileCtx, cancel := context.WithTimeoutCause(ctx, budget, errAccountDeletionReconcileBudgetSpent)
	defer cancel()

	rows, err := s.db.Pool.Query(reconcileCtx, `SELECT user_id FROM account_deletions
		WHERE complete_time IS NULL
		ORDER BY request_time ASC, user_id ASC
		LIMIT 100`)
	if err != nil {
		if ctx.Err() == nil && errors.Is(context.Cause(reconcileCtx), errAccountDeletionReconcileBudgetSpent) {
			s.logger.WarnContext(ctx, "account_deletion_reconcile_budget_spent",
				slog.Int64("elapsed_ms", s.elapsed().Sub(started).Milliseconds()),
				slog.Int64("budget_ms", budget.Milliseconds()),
				slog.Int("attempted", 0),
				slog.Int("failed", 0))
			return nil
		}
		return err
	}
	userIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		if ctx.Err() == nil && errors.Is(context.Cause(reconcileCtx), errAccountDeletionReconcileBudgetSpent) {
			s.logger.WarnContext(ctx, "account_deletion_reconcile_budget_spent",
				slog.Int64("elapsed_ms", s.elapsed().Sub(started).Milliseconds()),
				slog.Int64("budget_ms", budget.Milliseconds()),
				slog.Int("attempted", 0),
				slog.Int("failed", 0))
			return nil
		}
		return err
	}

	var firstErr error
	attempted, failed := 0, 0
	for _, userID := range userIDs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if reconcileCtx.Err() != nil {
			s.logger.WarnContext(ctx, "account_deletion_reconcile_budget_spent",
				slog.Int64("elapsed_ms", s.elapsed().Sub(started).Milliseconds()),
				slog.Int64("budget_ms", budget.Milliseconds()),
				slog.Int("attempted", attempted),
				slog.Int("failed", failed))
			return firstErr
		}
		attempted++
		callCtx, callCancel := context.WithTimeout(reconcileCtx, callTimeout)
		err := directory.DeleteUser(callCtx, s.directory, userID)
		callCancel()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			failed++
			s.logger.WarnContext(ctx, "account_deletion_reconcile_logto_failed",
				slog.String("user_id", userID),
				slog.Any("error", err))
			if firstErr == nil {
				firstErr = err
			}
			if reconcileCtx.Err() != nil {
				s.logger.WarnContext(ctx, "account_deletion_reconcile_budget_spent",
					slog.Int64("elapsed_ms", s.elapsed().Sub(started).Milliseconds()),
					slog.Int64("budget_ms", budget.Milliseconds()),
					slog.Int("attempted", attempted),
					slog.Int("failed", failed))
				return firstErr
			}
			continue
		}
		settleCtx, settleCancel := context.WithTimeout(context.WithoutCancel(ctx), accountDeletionSettleTimeout)
		err = s.CompleteAccountDeletion(settleCtx, userID)
		settleCancel()
		if err != nil {
			failed++
			s.logger.WarnContext(ctx, "account_deletion_reconcile_failed",
				slog.String("user_id", userID),
				slog.Any("error", err))
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}
