// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

// abandonCreditExpiryNotice retires the notice and keeps prior recipient records.
func (s *Service) abandonCreditExpiryNotice(ctx context.Context, n notification, reason string) error {
	return s.settle(ctx, func(ctx context.Context) error {
		if _, err := s.db.Pool.Exec(ctx, `UPDATE billing_notifications SET abandon_time = $2 WHERE notification_id = $1`,
			n.ID, s.timestamp()); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "billing_notification_suppressed",
			slog.String("billing_account_id", n.BillingAccountID),
			slog.String("kind", string(n.Kind)),
			slog.String("notification_id", n.ID),
			slog.String("reason", reason))
		return nil
	})
}

// resumeCreditExpiryNotice makes the abandoned expiry notice of a grant due
// again after a chargeback reversal restored credit to the unexpired grant.
// The worker abandons a notice whose grant has no remaining credit, but the
// grant keeps its expiry notice time, so neither the expiry scanner nor the
// enqueue deduplication would queue the notice again.
//
// The notice keeps its row, deduplication key, recipient delivery records and
// saved amounts, so the Resend idempotency keys stay the same. A notice that
// reached any recipient is final and stays abandoned. A notice abandoned for
// an expired grant or a deleted account stays abandoned too, because the
// caller restores credit only to an unexpired grant of an active account. The
// caller holds the lock of the billing account and the grant.
func (s *Service) resumeCreditExpiryNotice(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID, grantID string, now time.Time) error {
	var id string
	err := tx.QueryRow(ctx, `UPDATE billing_notifications n
		SET abandon_time = NULL, attempts = 0, resume_after_user_id = NULL,
			details = n.details || jsonb_build_object($4::text, g.remaining_usd_micros::text),
			next_attempt_time = CASE WHEN n.expiry_next_attempt_time IS NULL THEN $3::timestamptz ELSE n.next_attempt_time END,
			expiry_next_attempt_time = CASE WHEN n.expiry_next_attempt_time IS NOT NULL THEN $3::timestamptz END
		FROM credit_grants g
		WHERE n.dedup_key = $1 AND n.billing_account_id = $2 AND n.kind = $5
			AND n.abandon_time IS NOT NULL AND n.send_time IS NULL
			AND g.credit_grant_id = $6::uuid AND g.billing_account_id = n.billing_account_id
			AND g.remaining_usd_micros > 0 AND g.expire_time > $3::timestamptz
			AND NOT EXISTS (SELECT 1 FROM billing_notification_deliveries d WHERE d.notification_id = n.notification_id)
		RETURNING n.notification_id::text`,
		creditExpiryNotificationPrefix+grantID, accountID, now, notifyDetailAmount, string(NotifyCreditExpiry), grantID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resume credit expiry notice: %w", err)
	}
	observations.pending = append(observations.pending, func() {
		s.logger.InfoContext(ctx, "billing_notification_resumed",
			slog.String("billing_account_id", accountID),
			slog.String("kind", string(NotifyCreditExpiry)),
			slog.String("notification_id", id),
			slog.String("credit_grant_id", grantID))
	})
	return nil
}

const creditExpiryNotificationPrefix = "credit_expiry/"

type creditExpiryGrant struct {
	remaining int64
	expiry    time.Time
}

func (g creditExpiryGrant) suppressionReason(now time.Time) string {
	if !g.expiry.After(now) {
		return "credit_expired"
	}
	if g.remaining <= 0 {
		return "no_remaining_credit"
	}
	return ""
}

// readCreditExpiryGrant reads committed credit without locking the grant
// during the send. Apply the earlier of the grant and notification deadlines.
func (s *Service) readCreditExpiryGrant(ctx context.Context, n notification, grantID string, queuedExpiry time.Time) (creditExpiryGrant, error) {
	var grant creditExpiryGrant
	err := s.db.Pool.QueryRow(ctx, `SELECT remaining_usd_micros, expire_time FROM credit_grants
		WHERE credit_grant_id = $1 AND billing_account_id = $2`, grantID, n.BillingAccountID).Scan(&grant.remaining, &grant.expiry)
	if errors.Is(err, pgx.ErrNoRows) {
		return creditExpiryGrant{expiry: queuedExpiry}, nil
	}
	if err != nil {
		return creditExpiryGrant{}, fmt.Errorf("read credit expiry grant: %w", err)
	}
	if queuedExpiry.Before(grant.expiry) {
		grant.expiry = queuedExpiry
	}
	return grant, nil
}

// saveCreditExpiryAmount commits the amount before the provider call and
// returns the original amount if a previous attempt used this recipient key.
func (s *Service) saveCreditExpiryAmount(ctx context.Context, notificationID, userID string, remaining int64) (int64, error) {
	var amount int64
	err := s.db.Pool.QueryRow(ctx, `INSERT INTO billing_notification_expiry_amounts AS saved (notification_id, user_id, amount_usd_micros)
		VALUES ($1, $2, $3) ON CONFLICT (notification_id, user_id)
		DO UPDATE SET amount_usd_micros = saved.amount_usd_micros RETURNING amount_usd_micros`,
		notificationID, userID, remaining).Scan(&amount)
	if err != nil {
		return 0, fmt.Errorf("save credit expiry amount: %w", err)
	}
	return amount, nil
}

func creditExpiryLines(expires, amount string) []string {
	if t, err := time.Parse(time.RFC3339Nano, expires); err == nil {
		expires = t.UTC().Format("January 2, 2006 15:04 UTC")
	}
	return []string{
		fmt.Sprintf("Expiring balance: %s on %s.", amount, expires),
		"Unused credit is removed from your balance when it expires.",
	}
}

// QueueExpiryNotices queues the email for grants that expire within 7 days
// and still have credit.
func (s *Service) QueueExpiryNotices(ctx context.Context) error {
	now := s.timestamp()
	rows, err := s.db.Pool.Query(ctx, `SELECT credit_grant_id::text, billing_account_id::text FROM credit_grants
		WHERE remaining_usd_micros > 0 AND expiry_notice_time IS NULL AND expire_time > $1 AND expire_time <= $2
		ORDER BY expire_time LIMIT 100`, now, now.Add(ExpiryNoticeLead))
	if err != nil {
		return err
	}
	type ref struct{ GrantID, AccountID string }
	refs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ref])
	if err != nil {
		return err
	}
	for _, r := range refs {
		err := s.InObservedTx(ctx, func(tx pgx.Tx, observations *TxObservations) error {
			acct, err := lockAccount(ctx, tx, r.AccountID)
			if err != nil {
				return err
			}
			var remaining int64
			var expire time.Time
			var noticed *time.Time
			if err := tx.QueryRow(ctx, `SELECT remaining_usd_micros, expire_time, expiry_notice_time FROM credit_grants
				WHERE credit_grant_id = $1 FOR UPDATE`, r.GrantID).Scan(&remaining, &expire, &noticed); err != nil {
				return err
			}
			if noticed != nil {
				return nil
			}
			// The lock waits above can cross the expiry. Read a fresh time
			// under the locks. Leave an expired grant unmarked and queue no
			// notice. ExpireGrants removes the expired credit.
			fresh := s.timestamp()
			if !expire.After(fresh) {
				return nil
			}
			// Credit consumed while the job waited for the locks leaves the
			// grant unmarked, so credit that a chargeback reversal restores
			// before the expiry still gets its reminder.
			if remaining <= 0 {
				return nil
			}
			// A deleted account never gets credit back: mark the grant and
			// queue no notice.
			if _, err := tx.Exec(ctx, `UPDATE credit_grants SET expiry_notice_time = $2 WHERE credit_grant_id = $1`,
				r.GrantID, fresh); err != nil {
				return err
			}
			if acct.Deleted {
				return nil
			}
			return s.enqueue(ctx, tx, observations, acct.ID, NotifyCreditExpiry, creditExpiryNotificationPrefix+r.GrantID, map[string]string{
				notifyDetailAmount:     fmt.Sprint(remaining),
				notifyDetailExpireTime: expire.UTC().Format(time.RFC3339Nano),
			}, fresh)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// ExpireGrants removes the credit of expired grants with EXPIRY entries.
func (s *Service) ExpireGrants(ctx context.Context) error {
	candidateCutoff := s.timestamp()
	rows, err := s.db.Pool.Query(ctx, `SELECT DISTINCT billing_account_id::text FROM credit_grants
		WHERE remaining_usd_micros > 0 AND expire_time <= $1 LIMIT 100`, candidateCutoff)
	if err != nil {
		return err
	}
	accounts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, accountID := range accounts {
		err := s.InObservedTx(ctx, func(tx pgx.Tx, observations *TxObservations) error {
			acct, err := lockAccount(ctx, tx, accountID)
			if err != nil {
				return err
			}
			now := s.timestamp()
			before := acct.Balance
			if err := s.expireDue(ctx, tx, observations, acct, now); err != nil {
				return err
			}
			if _, err := s.afterDecrease(ctx, tx, observations, acct, before, now, false); err != nil {
				return err
			}
			return s.syncStatuses(ctx, tx, observations, acct.ID, now)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
