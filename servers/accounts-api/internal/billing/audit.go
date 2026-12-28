// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

// AuditKind is the kind of a billing audit event. The values are stored, so
// they never change.
type AuditKind string

const (
	AuditInvitationRevoked AuditKind = "invitation_revoked"

	// RevokeReasonDeliveryFailed identifies a compensation revocation when
	// the invitation email could not be delivered.
	RevokeReasonDeliveryFailed = "delivery_failed"
)

// AuditEvent is one billing audit event. Details never hold secrets or email
// addresses.
type AuditEvent struct {
	BillingAccountID string
	Kind             AuditKind
	ActorUserID      string
	TargetUserID     string
	InvitationID     string
	Details          map[string]string
}

// AuditLog collects the billing audit events that a handler inserted in a
// transaction, so that their log records are written only after that
// transaction committed. A failed or rolled-back call then logs no
// billing_audit_event record for a row that does not exist. The zero value is
// ready to use. A collector belongs to one call and is never shared.
type AuditLog struct {
	events []AuditEvent
}

// Record inserts the event in tx and adds it to the log. Flush writes the log
// record once the transaction has committed.
func (audit *AuditLog) Record(ctx context.Context, tx pgx.Tx, at time.Time, ev AuditEvent) error {
	id, err := newID()
	if err != nil {
		return err
	}
	details := ev.Details
	if details == nil {
		details = map[string]string{}
	}
	body, err := json.Marshal(details)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO billing_audit_events
		(audit_event_id, billing_account_id, kind, actor_user_id, target_user_id, invitation_id, details, create_time)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, '')::uuid, $7, $8)`,
		id, ev.BillingAccountID, string(ev.Kind), ev.ActorUserID, ev.TargetUserID, ev.InvitationID, body, at)
	if err != nil {
		return err
	}
	audit.events = append(audit.events, ev)
	return nil
}

// auditLogReason returns the reason that the log record of ev carries. Only
// the delivery_failed compensation revocation of an invitation has one, so an
// ordinary revocation and every other kind keep the same log fields. The
// stored row keeps all of Details.
func auditLogReason(ev AuditEvent) (string, bool) {
	if ev.Kind != AuditInvitationRevoked {
		return "", false
	}
	reason := ev.Details["reason"]
	return reason, reason == RevokeReasonDeliveryFailed
}

// Flush logs the events that audit collected and empties it. Call it
// only after the transaction that inserted the events committed.
func (audit *AuditLog) Flush(ctx context.Context, logger *slog.Logger) {
	for _, ev := range audit.events {
		attrs := []slog.Attr{
			slog.String("kind", string(ev.Kind)),
			slog.String("billing_account_id", ev.BillingAccountID),
			slog.String("actor_user_id", ev.ActorUserID),
			slog.String("target_user_id", ev.TargetUserID),
			slog.String("invitation_id", ev.InvitationID),
		}
		if reason, ok := auditLogReason(ev); ok {
			attrs = append(attrs, slog.String("reason", reason))
		}
		logger.LogAttrs(ctx, slog.LevelInfo, "billing_audit_event", attrs...)
	}
	audit.events = nil
}
