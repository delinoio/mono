// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// RevokeInviterInvitations revokes the creator's unexpired pending invitations
// and records their audits in the membership transaction. The caller holds the
// billing account row lock and samples at after taking it.
func RevokeInviterInvitations(ctx context.Context, tx pgx.Tx, audit *AuditLog, accountID, inviterID, actorID string, at time.Time) error {
	rows, err := tx.Query(ctx, `UPDATE billing_account_invitations SET revoke_time = $3
		WHERE billing_account_id = $1 AND inviter_user_id = $2
			AND accept_time IS NULL AND revoke_time IS NULL AND expire_time > $3
		RETURNING invitation_id::text`, accountID, inviterID, at)
	if err != nil {
		return fmt.Errorf("revoke the member's pending invitations: %w", err)
	}
	invitationIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("read IDs of revoked invitations: %w", err)
	}
	for _, invitationID := range invitationIDs {
		if err := audit.Record(ctx, tx, at, AuditEvent{
			BillingAccountID: accountID, Kind: AuditInvitationRevoked, ActorUserID: actorID, InvitationID: invitationID,
		}); err != nil {
			return fmt.Errorf("record invitation revocation: %w", err)
		}
	}
	return nil
}
