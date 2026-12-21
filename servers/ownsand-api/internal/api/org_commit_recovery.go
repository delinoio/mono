// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
)

// organizationMutationCommitted reconciles a DeleteOrganization or
// TransferOwnership transaction whose callback succeeded but whose COMMIT
// returned commitErr. It returns true only when the audit event that the
// attempt wrote, found by its exact audit_event_id, is committed: the caller
// then continues with its follow-up work and returns success. Another
// mutation of the organization writes another event ID, so it is never
// credited to this attempt.
//
// It returns false, and the caller returns the internal error, when
// PostgreSQL confirmed the rejection of COMMIT, when a read confirmed that
// the event is absent (the attempt rolled back), or when the outcome stayed
// unresolved within Timing.CreateFailTimeout. Every case is logged with the
// event organization_mutation_commit_recovery.
//
// The read takes FOR KEY SHARE on the organization row first. The attempt
// held that row FOR UPDATE until its transaction ended, so the read waits
// for a commit that is still in flight and never reports the absence of an
// event that is about to commit. A deleted organization has no row, and its
// audit event survives the deletion because audit_events has no foreign key
// to organizations.
func (s *Service) organizationMutationCommitted(ctx context.Context, op, orgID, auditID string, commitErr error) bool {
	attrs := []any{slog.String("operation", op), slog.String("organization_id", orgID),
		slog.String("audit_event_id", auditID), slog.Any("commit_error", commitErr)}
	if !db.IsCommitOutcomeUnknown(commitErr) {
		// A confirmed rejection performs no audit read, so it logs zero attempts.
		s.Logger.WarnContext(ctx, "organization_mutation_commit_recovery", append(attrs, slog.Int("attempts", 0), slog.String("outcome", "rejected"))...)
		return false
	}
	var found bool
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.createFailTimeout())
	defer cancel()
	attempts, err := s.retryTransientDB(dbCtx, "organization_mutation_commit_recovery_retry", attrs, func(c context.Context) error {
		found = false
		return s.DB.InTx(c, func(tx pgx.Tx) error {
			if err := lockOrganizationShare(c, tx, orgID); err != nil && connect.CodeOf(err) != connect.CodeNotFound {
				return err
			}
			err := tx.QueryRow(c, "SELECT EXISTS (SELECT 1 FROM audit_events WHERE organization_id = $1 AND audit_event_id = $2)", orgID, auditID).Scan(&found)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			return nil
		})
	})
	attrs = append(attrs, slog.Int("attempts", attempts))
	switch {
	case err != nil:
		s.Logger.ErrorContext(ctx, "organization_mutation_commit_recovery", append(attrs, slog.String("outcome", "unresolved"), slog.Any("error", err))...)
		return false
	case found:
		s.Logger.WarnContext(ctx, "organization_mutation_commit_recovery", append(attrs, slog.String("outcome", "committed"))...)
		return true
	default:
		s.Logger.WarnContext(ctx, "organization_mutation_commit_recovery", append(attrs, slog.String("outcome", "rolled_back"))...)
		return false
	}
}
