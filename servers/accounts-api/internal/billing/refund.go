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

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
)

// onRefund applies the latest financial state of a refund.
func (s *Service) onRefund(ctx context.Context, tx pgx.Tx, observations *TxObservations, ev polar.Event, now time.Time) (eventOutcome, error) {
	var refund polar.Refund
	if err := json.Unmarshal(ev.Data, &refund); err != nil || refund.ID == "" {
		return eventOutcome{Result: webhookInvalidPayload}, nil
	}
	adj, succeeded := refund.Adjustment()
	out := eventOutcome{TransactionID: refund.OrderID, Result: webhookIgnored}
	if !succeeded && refund.Status != polar.RefundStatusFailed && refund.Status != polar.RefundStatusCanceled {
		return out, nil
	}
	if adj.AmountCents < 0 {
		out.Result = webhookInvalidPayload
		return out, nil
	}
	if adj.OrderID == "" {
		return s.onLockedAdjustment(ctx, tx, observations, ev, adj, now)
	}
	if err := lockPurchase(ctx, tx, refund.OrderID); err != nil {
		return out, err
	}
	// Polar can redeliver an older snapshot with a fresh delivery ID. An
	// unsuccessful state wins ties, and an ID stays bound to its original order.
	tag, err := tx.Exec(ctx, `INSERT INTO polar_refund_states (refund_id, order_id, provider_update_time, succeeded)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (refund_id) DO UPDATE SET provider_update_time = EXCLUDED.provider_update_time, succeeded = EXCLUDED.succeeded
		WHERE polar_refund_states.order_id = EXCLUDED.order_id
			AND (polar_refund_states.provider_update_time < EXCLUDED.provider_update_time
				OR (polar_refund_states.provider_update_time = EXCLUDED.provider_update_time AND polar_refund_states.succeeded))`,
		refund.ID, refund.OrderID, refund.UpdatedAt(ev.Timestamp), succeeded)
	if err != nil {
		return out, fmt.Errorf("record refund state: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return out, nil
	}
	if succeeded {
		return s.onLockedAdjustment(ctx, tx, observations, ev, adj, now)
	}
	return s.reverseRefund(ctx, tx, observations, refund)
}

// reverseRefund cancels a pending debit or restores the credit that this
// refund removed. The caller holds the purchase lock and has recorded the
// unsuccessful state, so payment and adjustment deliveries see it atomically.
func (s *Service) reverseRefund(ctx context.Context, tx pgx.Tx, observations *TxObservations, refund polar.Refund) (eventOutcome, error) {
	out := eventOutcome{TransactionID: refund.OrderID, Result: webhookIgnored}
	tag, err := tx.Exec(ctx, `DELETE FROM pending_credit_adjustments
		WHERE paddle_adjustment_id = $1 AND paddle_transaction_id = $2 AND action = 'refund'`, refund.ID, refund.OrderID)
	if err != nil {
		return out, fmt.Errorf("cancel pending refund: %w", err)
	}
	if tag.RowsAffected() != 0 {
		out.Result = webhookApplied
	}

	var grantID, accountID string
	var expireTime time.Time
	err = tx.QueryRow(ctx, `SELECT g.credit_grant_id, g.billing_account_id, g.expire_time
		FROM credit_grants g JOIN credit_refunds r USING (credit_grant_id)
		WHERE g.paddle_transaction_id = $1 AND r.paddle_adjustment_id = $2 AND r.action = 'refund'`,
		refund.OrderID, refund.ID).Scan(&grantID, &accountID, &expireTime)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("find applied refund: %w", err)
	}
	out.BillingAccountID = accountID
	acct, err := lockAccount(ctx, tx, accountID)
	if err != nil {
		return out, err
	}
	if acct.Deleted {
		return out, nil
	}
	now := s.timestamp()

	// Retire the active debit so its capped shortfall cannot be applied later.
	// The ledger retains the debit and the new refund state blocks stale events.
	var amount int64
	if err := tx.QueryRow(ctx, `DELETE FROM credit_refunds
		WHERE paddle_adjustment_id = $1 AND credit_grant_id = $2 AND action = 'refund'
		RETURNING amount_usd_micros`, refund.ID, grantID).Scan(&amount); err != nil {
		return out, fmt.Errorf("retire applied refund: %w", err)
	}
	out.Result = webhookApplied
	if amount == 0 {
		return out, nil
	}
	if _, err := s.restoreCredit(ctx, tx, observations, acct, grantID, refund.OrderID, LedgerRefundReversal, amount, now); err != nil {
		return out, err
	}
	if _, err := tx.Exec(ctx, `UPDATE credit_grants SET refunded_usd_micros = refunded_usd_micros - $2
		WHERE credit_grant_id = $1`, grantID, amount); err != nil {
		return out, fmt.Errorf("restore refund capacity: %w", err)
	}
	attrs := []slog.Attr{
		slog.String("billing_account_id", accountID),
		slog.String("credit_grant_id", grantID),
		slog.String("provider_transaction_id", refund.OrderID),
		slog.String("provider_adjustment_id", refund.ID),
		slog.String("status", string(refund.Status)),
		slog.Int64("amount_usd_micros", amount),
		slog.Int64("balance_after_usd_micros", acct.Balance),
	}
	observations.pending = append(observations.pending, func() {
		s.logger.LogAttrs(ctx, slog.LevelInfo, "billing_refund_credit_restored", attrs...)
	})
	return out, s.reapplyAdjustmentShortfalls(ctx, tx, observations, acct, grantID, refund.OrderID, expireTime.After(now), false, now)
}
