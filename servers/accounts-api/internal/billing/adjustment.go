// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
)

// lockPurchase takes a transaction-scoped advisory lock on a Polar
// transaction. The grant of a purchase and the adjustments of the
// purchase run one after another, in either delivery order, because both
// webhook paths take this lock first and the billing account lock second.
// Without it, an adjustment that finds no grant and a grant that finds no
// pending adjustment could commit at the same time and lose the reversal.
func lockPurchase(ctx context.Context, tx pgx.Tx, transactionID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('paddle_credit_txn:' || $1::text, 0))`, transactionID)
	return err
}

// onRefund applies a refund when it succeeded.
func (s *Service) onRefund(ctx context.Context, tx pgx.Tx, observations *TxObservations, ev polar.Event, now time.Time) (eventOutcome, error) {
	var refund polar.Refund
	if err := json.Unmarshal(ev.Data, &refund); err != nil || refund.ID == "" {
		return eventOutcome{Result: webhookInvalidPayload}, nil
	}
	adj, ok := refund.Adjustment()
	if !ok {
		return eventOutcome{TransactionID: refund.OrderID, Result: webhookIgnored}, nil
	}
	return s.onAdjustment(ctx, tx, observations, ev, adj, now)
}

// onDispute applies a dispute: an open or lost dispute is a chargeback, and a
// won one restores it. It also records whether the dispute is open. Open
// disputes of recorded purchases stop new charges of the billing account.
func (s *Service) onDispute(ctx context.Context, tx pgx.Tx, observations *TxObservations, ev polar.Event, now time.Time) (eventOutcome, error) {
	var dispute polar.Dispute
	if err := json.Unmarshal(ev.Data, &dispute); err != nil || dispute.ID == "" {
		return eventOutcome{Result: webhookInvalidPayload}, nil
	}
	adj, ok := dispute.Adjustment()
	if !ok {
		return eventOutcome{TransactionID: dispute.OrderID, Result: webhookIgnored}, nil
	}
	if dispute.OrderID != "" {
		// Take the purchase lock first, like every path that touches the
		// adjustments of a purchase. Polar does not order its deliveries, so a
		// dispute that is decided stays decided.
		if err := lockPurchase(ctx, tx, dispute.OrderID); err != nil {
			return eventOutcome{}, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO payment_disputes (dispute_id, order_id, open, update_time)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (dispute_id) DO UPDATE SET open = payment_disputes.open AND EXCLUDED.open,
				update_time = EXCLUDED.update_time`, dispute.ID, dispute.OrderID, dispute.Open(), now); err != nil {
			return eventOutcome{}, fmt.Errorf("record dispute: %w", err)
		}
	}
	return s.onAdjustment(ctx, tx, observations, ev, adj, now)
}

// hasOpenDispute reports whether a purchase matched to the billing account
// through a recorded checkout, subscription or top-up has an open dispute.
func hasOpenDispute(ctx context.Context, q db.Querier, accountID string) (bool, error) {
	var open bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM payment_disputes d
		JOIN credit_grants g ON g.paddle_transaction_id = d.order_id
		WHERE g.billing_account_id = $1 AND g.account_match = $2 AND d.open)`, accountID, grantMatchRecorded).Scan(&open)
	if err != nil {
		return false, fmt.Errorf("check open disputes: %w", err)
	}
	return open, nil
}

// onAdjustment removes credit for a refund or chargeback of a purchase, or
// restores it for a won dispute. Each adjustment applies once, although Polar
// sends several events for one refund or dispute. The amount excludes the tax
// and is at most the credit of the purchase that is not refunded yet; the
// balance can become negative. Polar does not order its deliveries, so an
// adjustment whose purchase has no credit grant yet is stored as pending, and
// the webhook that creates the grant applies it. The removal first expires the
// credit that is due when the purchase and account locks are held, so a grant
// that expired while the adjustment waited for them is not consumed: its
// expiry is an EXPIRY entry before the REFUND entry.
func (s *Service) onAdjustment(ctx context.Context, tx pgx.Tx, observations *TxObservations, ev polar.Event, adj polar.Adjustment, now time.Time) (eventOutcome, error) {
	out := eventOutcome{TransactionID: adj.OrderID}
	reversal := adj.Action == polar.AdjustmentChargebackReverse
	if adj.AmountCents < 0 {
		out.Result = webhookInvalidPayload
		return out, nil
	}
	amount, err := CentsToMicros(adj.AmountCents)
	if err != nil {
		return out, err
	}
	if adj.OrderID == "" {
		s.logger.WarnContext(ctx, "billing_refund_without_grant",
			slog.String("provider_event_id", ev.ID), slog.String("provider_adjustment_id", adj.ID))
		out.Result = webhookUnmatched
		return out, nil
	}
	if err := lockPurchase(ctx, tx, adj.OrderID); err != nil {
		return out, err
	}
	var grantID, accountID string
	err = tx.QueryRow(ctx, `SELECT credit_grant_id::text, billing_account_id::text FROM credit_grants
		WHERE paddle_transaction_id = $1`, adj.OrderID).Scan(&grantID, &accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := s.storePendingAdjustment(ctx, tx, observations, ev.ID, pendingAdjustment{
			ID: adj.ID, TransactionID: adj.OrderID, Action: adj.Action, Amount: amount,
		}, now); err != nil {
			return out, err
		}
		out.Result = webhookPending
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.BillingAccountID = accountID
	acct, err := lockAccount(ctx, tx, accountID)
	if err != nil {
		return out, err
	}
	if acct.Deleted {
		out.Result = webhookIgnored
		return out, nil
	}
	// The wait for the two locks can take long, and the credit of a grant can
	// expire during it. Read the clock again, so that the expiry check and
	// the credit consumption of the adjustment use the time at which it holds
	// the locks. The reading of applyEvent stays the time of the event record
	// and of a pending row.
	now = s.timestamp()
	// A purchase can hold pending adjustments although its grant exists: the
	// previous release created the grant during a rollout and did not drain
	// them, and the worker has not reconciled them yet. Apply them before the
	// incoming adjustment, in the order of the pending paths (refunds and
	// chargebacks, then reversals, each oldest first), so a fresh
	// notification cannot take the credit of the purchase ahead of an older
	// pending adjustment and change the per-adjustment amounts. The drain
	// deletes the pending row of the incoming adjustment when it has one, and
	// credit_refunds and credit_reversals keep the incoming adjustment from
	// applying twice below.
	wasPending, err := pendingAdjustmentStored(ctx, tx, adj.ID)
	if err != nil {
		return out, err
	}
	if _, err := s.applyPendingAdjustments(ctx, tx, observations, acct, grantID, adj.OrderID, now); err != nil {
		return out, err
	}
	// The drain applied the incoming adjustment when its pending row is gone.
	var drained bool
	if wasPending {
		stored, err := pendingAdjustmentStored(ctx, tx, adj.ID)
		if err != nil {
			return out, err
		}
		drained = !stored
	}
	pendingAdj := pendingAdjustment{ID: adj.ID, TransactionID: adj.OrderID, Action: adj.Action, Amount: amount}
	if reversal {
		outcome, err := s.applyReversal(ctx, tx, observations, acct, grantID, pendingAdj, false, now)
		if err != nil {
			return out, err
		}
		switch outcome {
		case reversalApplied:
			out.Result = webhookApplied
		case reversalDeferred:
			// The grant has no chargeback to reverse yet; the chargeback
			// that it reverses can still arrive.
			if err := s.storePendingAdjustment(ctx, tx, observations, ev.ID, pendingAdj, now); err != nil {
				return out, err
			}
			out.Result = webhookPending
		default:
			out.Result = webhookIgnored
			if drained {
				out.Result = webhookApplied
			}
		}
		return out, nil
	}
	applied, err := s.applyAdjustment(ctx, tx, observations, acct, grantID, pendingAdj, false, now)
	if err != nil {
		return out, err
	}
	out.Result = webhookIgnored
	if applied || drained {
		out.Result = webhookApplied
	}
	return out, nil
}

// storePendingAdjustment stores an adjustment that cannot apply yet:
// its purchase has no credit grant, or a reversal finds no chargeback to reverse.
// The adjustment ID keeps the row unique, so a repeated delivery stores one
// row.
func (s *Service) storePendingAdjustment(ctx context.Context, tx pgx.Tx, observations *TxObservations, eventID string, adj pendingAdjustment, now time.Time) error {
	var tag pgconn.CommandTag
	var err error
	if adj.Action == polar.AdjustmentChargebackReverse {
		// A reversal never waits in pending_credit_adjustments, which the
		// release before the reversal support drains as debits. A legacy row
		// of the same adjustment (stored by the release that predates
		// pending_credit_reversals) counts as the stored row.
		tag, err = tx.Exec(ctx, `INSERT INTO pending_credit_reversals (paddle_adjustment_id, paddle_transaction_id,
				amount_usd_micros, create_time)
			SELECT $1, $2, $3, $4
			WHERE NOT EXISTS (SELECT 1 FROM pending_credit_adjustments WHERE paddle_adjustment_id = $1)
			ON CONFLICT (paddle_adjustment_id) DO NOTHING`, adj.ID, adj.TransactionID, adj.Amount, now)
	} else {
		tag, err = tx.Exec(ctx, `INSERT INTO pending_credit_adjustments (paddle_adjustment_id, paddle_transaction_id,
				action, amount_usd_micros, create_time) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (paddle_adjustment_id) DO NOTHING`, adj.ID, adj.TransactionID, adj.Action, adj.Amount, now)
	}
	if err != nil {
		return err
	}
	attrs := []slog.Attr{
		slog.String("provider_event_id", eventID),
		slog.String("provider_transaction_id", adj.TransactionID),
		slog.String("provider_adjustment_id", adj.ID),
		slog.String("action", string(adj.Action)),
		slog.Int64("amount_usd_micros", adj.Amount),
		slog.Bool("stored", tag.RowsAffected() > 0),
	}
	observations.pending = append(observations.pending, func() {
		s.logger.LogAttrs(ctx, slog.LevelWarn, "billing_refund_pending", attrs...)
	})
	return nil
}

// reversalOutcome is the result of applyReversal.
type reversalOutcome int

const (
	// reversalApplied: credit_reversals recorded the reversal.
	reversalApplied reversalOutcome = iota
	// reversalDuplicate: credit_reversals already had the adjustment ID.
	reversalDuplicate
	// reversalDeferred: no chargeback of the grant is left to reverse.
	reversalDeferred
)

// chargebackExposureSQL is a SQL expression for the chargeback exposure of
// the grant that grantExpr names: the amount that the chargebacks of the grant
// requested, minus the part of it that reversals consumed. A refund is not a
// chargeback and never counts. A row without an action (written before
// migration 00019 or by the previous release) counts as a chargeback, with the
// applied amount as its requested amount, so the exposure of such a grant is
// the credit that it lost, like the cap before the migration.
func chargebackExposureSQL(grantExpr string) string {
	return `(COALESCE((SELECT SUM(COALESCE(r.requested_usd_micros, r.amount_usd_micros))
			FROM credit_refunds r WHERE r.credit_grant_id = ` + grantExpr + ` AND r.action IS DISTINCT FROM 'refund'), 0)
		- COALESCE((SELECT SUM(COALESCE(v.consumed_usd_micros, v.amount_usd_micros))
			FROM credit_reversals v WHERE v.credit_grant_id = ` + grantExpr + `), 0))::bigint`
}

// chargebackBalances reads the chargeback accounting of a grant:
//
//   - exposure: what chargebacks asked for and reversals have not consumed;
//   - outstanding: the credit that chargebacks removed and reversals have not
//     restored, at most the credit that the grant lost.
//
// exposure - outstanding is the shortfall of chargebacks that the cap of the
// grant kept from removing credit and that a reversal has not cancelled. The
// caller holds the purchase lock and the grant row lock.
func chargebackBalances(ctx context.Context, tx pgx.Tx, grantID string) (exposure, outstanding int64, err error) {
	err = tx.QueryRow(ctx, `SELECT `+chargebackExposureSQL("$1::uuid")+`,
		(COALESCE((SELECT SUM(r.amount_usd_micros) FROM credit_refunds r
			WHERE r.credit_grant_id = $1::uuid AND r.action IS DISTINCT FROM 'refund'), 0)
		- COALESCE((SELECT SUM(v.amount_usd_micros) FROM credit_reversals v
			WHERE v.credit_grant_id = $1::uuid), 0))::bigint`, grantID).Scan(&exposure, &outstanding)
	return max(exposure, 0), max(outstanding, 0), err
}

// reversalReadySQL is a SQL condition that a pending reversal can apply: the
// grant that grantExpr names has chargeback exposure and, for the reversal of
// a dispute (its adjustment ID ends with polar.ReversalIDSuffix), the chargeback
// of the same dispute has arrived. Without the second part, a reversal would
// apply against the exposure of another chargeback of the purchase (see
// applyReversal). A reversal with another ID shape, which an earlier release
// stored, has no chargeback to name and needs only the grant exposure.
func reversalReadySQL(grantExpr, adjustmentIDExpr string) string {
	return `(` + chargebackExposureSQL(grantExpr) + ` > 0
		AND (right(` + adjustmentIDExpr + `, ` + fmt.Sprint(len(polar.ReversalIDSuffix)) + `) <> '` + polar.ReversalIDSuffix + `'
			OR left(` + adjustmentIDExpr + `, -` + fmt.Sprint(len(polar.ReversalIDSuffix)) + `) = ''
			OR EXISTS (SELECT 1 FROM credit_refunds c
				WHERE c.paddle_adjustment_id = left(` + adjustmentIDExpr + `, -` + fmt.Sprint(len(polar.ReversalIDSuffix)) + `)
				AND c.credit_grant_id = ` + grantExpr + ` AND c.action IS DISTINCT FROM 'refund')))`
}

// ownChargebackRequest returns the amount that the chargeback of the dispute
// of reversalID asked for, and whether the grant has that chargeback. The
// caller holds the purchase lock and the grant row lock.
func ownChargebackRequest(ctx context.Context, tx pgx.Tx, grantID, reversalID string) (requested int64, found bool, err error) {
	chargebackID, ok := polar.ChargebackIDOfReversal(reversalID)
	if !ok {
		return 0, false, nil
	}
	err = tx.QueryRow(ctx, `SELECT COALESCE(requested_usd_micros, amount_usd_micros) FROM credit_refunds
		WHERE paddle_adjustment_id = $1 AND credit_grant_id = $2 AND action IS DISTINCT FROM 'refund'`,
		chargebackID, grantID).Scan(&requested)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return requested, err == nil, err
}

// applyReversal restores the credit of one won dispute to the
// grant of its purchase. A reversal consumes at most the chargeback exposure
// of the grant: min(amount, chargebacks not reversed yet), and at most the
// amount that its own chargeback asked for. The own chargeback is the one of
// the same dispute (see polar.ChargebackIDOfReversal), so a reversal that
// arrives before its chargeback waits for it and never consumes the exposure of
// another chargeback of the purchase. Of the consumed
// amount it restores the credit that chargebacks removed and it cancels the
// rest, which a chargeback could not remove because the cap of the grant
// held it back. A refund of the purchase is not chargeback credit, so a
// reversal never restores it. Restored credit lets adjustments that reached
// the cap remove more credit, with chargebacks before refunds (see
// reapplyAdjustmentShortfalls).
//
// It records the adjustment ID in credit_reversals, so a repeated delivery
// restores nothing. It restores nothing and records nothing while the grant
// has no chargeback exposure (reversalDeferred), because the chargeback that
// it reverses can still arrive, also when the grant lost credit to a refund.
// The caller holds the purchase lock and the lock of acct, owns tx and passes
// the clock read after both locks.
func (s *Service) applyReversal(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, grantID string, adj pendingAdjustment, fromPending bool, now time.Time) (reversalOutcome, error) {
	var refunded int64
	var expireTime time.Time
	if err := tx.QueryRow(ctx, `SELECT refunded_usd_micros, expire_time FROM credit_grants
		WHERE credit_grant_id = $1 FOR UPDATE`, grantID).Scan(&refunded, &expireTime); err != nil {
		return reversalDuplicate, err
	}
	var done bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM credit_reversals WHERE paddle_adjustment_id = $1)`,
		adj.ID).Scan(&done); err != nil {
		return reversalDuplicate, err
	}
	if done {
		return reversalDuplicate, nil
	}
	exposure, outstanding, err := chargebackBalances(ctx, tx, grantID)
	if err != nil {
		return reversalDuplicate, err
	}
	limit := exposure
	if requested, found, err := ownChargebackRequest(ctx, tx, grantID, adj.ID); err != nil {
		return reversalDuplicate, err
	} else if found {
		limit = min(limit, requested)
	} else if _, linked := polar.ChargebackIDOfReversal(adj.ID); linked && adj.Amount > 0 {
		// The chargeback of the dispute has not arrived. The exposure of
		// another chargeback is not its to consume: a reversal that did would
		// discard the part of its amount beyond that exposure and leave the
		// chargeback of its own dispute without a reversal.
		return reversalDeferred, nil
	}
	consumed := min(adj.Amount, limit)
	if consumed <= 0 && adj.Amount > 0 {
		return reversalDeferred, nil
	}
	amount := min(consumed, outstanding, refunded)
	var entryID *string
	if amount > 0 {
		id, err := s.restoreCredit(ctx, tx, observations, acct, grantID, adj.TransactionID, amount, now)
		if err != nil {
			return reversalDuplicate, err
		}
		entryID = &id
	}
	if _, err := tx.Exec(ctx, `INSERT INTO credit_reversals (paddle_adjustment_id, credit_grant_id, amount_usd_micros,
			consumed_usd_micros, ledger_entry_id, create_time) VALUES ($1, $2, $3, $4, $5, $6)`,
		adj.ID, grantID, amount, consumed, entryID, now); err != nil {
		return reversalDuplicate, err
	}
	if _, err := tx.Exec(ctx, `UPDATE credit_grants SET refunded_usd_micros = refunded_usd_micros - $2
		WHERE credit_grant_id = $1`, grantID, amount); err != nil {
		return reversalDuplicate, err
	}
	attrs := []slog.Attr{
		slog.String("billing_account_id", acct.ID),
		slog.String("credit_grant_id", grantID),
		slog.String("provider_transaction_id", adj.TransactionID),
		slog.String("provider_adjustment_id", adj.ID),
		slog.Int64("amount_usd_micros", amount),
		slog.Int64("consumed_usd_micros", consumed),
		slog.Int64("balance_after_usd_micros", acct.Balance),
		slog.Bool("from_pending", fromPending),
	}
	observations.pending = append(observations.pending, func() {
		s.logger.LogAttrs(ctx, slog.LevelInfo, "billing_credit_restored", attrs...)
	})
	// A reversal of an expired grant leaves no usable credit for a capped
	// refund. Reapplying it would debit other grants or create debt after
	// restoreCredit already expired the restored credit of this grant.
	canReapplyRefunds := amount > 0 && expireTime.After(now)
	if err := s.reapplyAdjustmentShortfalls(ctx, tx, observations, acct, grantID, adj.TransactionID, canReapplyRefunds, fromPending, now); err != nil {
		return reversalDuplicate, err
	}
	return reversalApplied, nil
}

// reapplyAdjustmentShortfalls gives chargebacks the first claim on the credit
// that the grant can lose again, within the chargeback shortfall that no
// reversal cancelled. When the reversal restores credit to an unexpired
// grant, refunds can use the rest of the cap without using chargeback exposure.
// The caller holds the purchase lock, the grant row lock and the lock of acct.
func (s *Service) reapplyAdjustmentShortfalls(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, grantID, transactionID string, canReapplyRefunds, fromPending bool, now time.Time) error {
	var original, refunded int64
	if err := tx.QueryRow(ctx, `SELECT original_usd_micros, refunded_usd_micros FROM credit_grants
		WHERE credit_grant_id = $1 FOR UPDATE`, grantID).Scan(&original, &refunded); err != nil {
		return err
	}
	exposure, outstanding, err := chargebackBalances(ctx, tx, grantID)
	if err != nil {
		return err
	}
	available := original - refunded
	removed, err := s.reapplyShortfalls(ctx, tx, observations, acct, grantID, transactionID, polar.AdjustmentChargeback, min(exposure-outstanding, available), fromPending, now)
	if err != nil || !canReapplyRefunds {
		return err
	}
	_, err = s.reapplyShortfalls(ctx, tx, observations, acct, grantID, transactionID, polar.AdjustmentRefund, available-removed, fromPending, now)
	return err
}

// reapplyShortfalls removes credit for capped adjustments of one action,
// oldest first. It returns how much credit it removed from the budget.
func (s *Service) reapplyShortfalls(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, grantID, transactionID string, action polar.AdjustmentAction, budget int64, fromPending bool, now time.Time) (int64, error) {
	if budget <= 0 {
		return 0, nil
	}
	type shortfall struct {
		AdjustmentID string
		Amount       int64
		Requested    int64
	}
	rows, err := tx.Query(ctx, `SELECT paddle_adjustment_id, requested_usd_micros - amount_usd_micros, requested_usd_micros FROM credit_refunds
		WHERE credit_grant_id = $1 AND action = $2 AND requested_usd_micros > amount_usd_micros
		ORDER BY create_time, paddle_adjustment_id FOR UPDATE`, grantID, action)
	if err != nil {
		return 0, err
	}
	shortfalls, err := pgx.CollectRows(rows, pgx.RowToStructByPos[shortfall])
	if err != nil {
		return 0, err
	}
	var removed int64
	for _, sf := range shortfalls {
		if removed == budget {
			break
		}
		entryID, take, err := s.removeCredit(ctx, tx, observations, acct, grantID, transactionID, min(budget-removed, sf.Amount), now)
		if err != nil {
			return 0, err
		}
		if take == 0 {
			// The grant of a metadata match has no credit left to remove.
			break
		}
		if _, err := tx.Exec(ctx, `UPDATE credit_refunds SET amount_usd_micros = amount_usd_micros + $2,
				ledger_entry_id = COALESCE(ledger_entry_id, $3) WHERE paddle_adjustment_id = $1`,
			sf.AdjustmentID, take, entryID); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, `UPDATE credit_grants SET refunded_usd_micros = refunded_usd_micros + $2
			WHERE credit_grant_id = $1`, grantID, take); err != nil {
			return 0, err
		}
		removed += take
		attrs := []slog.Attr{
			slog.String("billing_account_id", acct.ID),
			slog.String("credit_grant_id", grantID),
			slog.String("provider_transaction_id", transactionID),
			slog.String("provider_adjustment_id", sf.AdjustmentID),
			slog.String("action", string(action)),
			slog.Int64("amount_usd_micros", take),
			slog.Int64("requested_usd_micros", sf.Requested),
			slog.Bool("from_pending", fromPending),
			slog.Bool("shortfall_reapplied", true),
			slog.Int64("balance_after_usd_micros", acct.Balance),
		}
		observations.pending = append(observations.pending, func() {
			s.logger.LogAttrs(ctx, slog.LevelInfo, "billing_credit_refunded", attrs...)
		})
	}
	return removed, nil
}

// pendingAdjustment is an adjustment of a purchase: the adjustment ID, the
// order of the purchase, the action and the tax-exclusive amount.
type pendingAdjustment struct {
	ID            string
	TransactionID string
	Action        polar.AdjustmentAction
	Amount        int64
}

// applyAdjustment removes the credit of one adjustment from the
// grant of its purchase, with the cap of what the purchase added and was not
// removed yet, and records it in credit_refunds. It does nothing for an
// adjustment ID that credit_refunds already has, so a repeated delivery or a
// second notification of the same adjustment removes nothing. The caller
// holds the purchase lock and the lock of acct, and owns tx. It reports
// whether it applied the adjustment; false means credit_refunds had it.
func (s *Service) applyAdjustment(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, grantID string, adj pendingAdjustment, fromPending bool, now time.Time) (bool, error) {
	var original, refunded int64
	if err := tx.QueryRow(ctx, `SELECT original_usd_micros, refunded_usd_micros FROM credit_grants
		WHERE credit_grant_id = $1 FOR UPDATE`, grantID).Scan(&original, &refunded); err != nil {
		return false, err
	}
	var done bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM credit_refunds WHERE paddle_adjustment_id = $1)`,
		adj.ID).Scan(&done); err != nil {
		return false, err
	}
	if done {
		return false, nil
	}
	amount := min(adj.Amount, original-refunded)
	var entryID *string
	if amount > 0 {
		id, removed, err := s.removeCredit(ctx, tx, observations, acct, grantID, adj.TransactionID, amount, now)
		if err != nil {
			return false, err
		}
		amount = removed
		if removed > 0 {
			entryID = &id
		}
	}
	// The row keeps the action and the requested amount: a chargeback
	// reversal restores only chargeback credit. The amount held back by the
	// cap stays eligible to apply when a reversal frees credit.
	if _, err := tx.Exec(ctx, `INSERT INTO credit_refunds (paddle_adjustment_id, credit_grant_id, amount_usd_micros,
			ledger_entry_id, create_time, action, requested_usd_micros) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		adj.ID, grantID, amount, entryID, now, adj.Action, adj.Amount); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE credit_grants SET refunded_usd_micros = refunded_usd_micros + $2
		WHERE credit_grant_id = $1`, grantID, amount); err != nil {
		return false, err
	}
	attrs := []slog.Attr{
		slog.String("billing_account_id", acct.ID),
		slog.String("credit_grant_id", grantID),
		slog.String("provider_transaction_id", adj.TransactionID),
		slog.String("provider_adjustment_id", adj.ID),
		slog.String("action", string(adj.Action)),
		slog.Int64("amount_usd_micros", amount),
		slog.Int64("requested_usd_micros", adj.Amount),
		slog.Bool("from_pending", fromPending),
		slog.Int64("balance_after_usd_micros", acct.Balance),
	}
	observations.pending = append(observations.pending, func() {
		s.logger.LogAttrs(ctx, slog.LevelInfo, "billing_credit_refunded", attrs...)
	})
	return true, nil
}

// applyPendingAdjustments applies the adjustments that arrived
// before the credit grant of the purchase, and deletes each applied pending
// row in the same transaction. Refunds and chargebacks apply first, oldest
// first, and reversals apply after them, oldest first, so a reversal finds the
// credit that the chargeback it reverses removed. A reversal stays pending
// while the grant has no chargeback to reverse. It returns the number of
// pending adjustments that it cleared, which excludes the reversals that stay
// pending and counts an adjustment with a row in both tables once. The caller
// holds the purchase lock and the lock of acct.
func (s *Service) applyPendingAdjustments(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, grantID, transactionID string, now time.Time) (cleared int, err error) {
	pending, err := pendingAdjustmentsOf(ctx, tx, transactionID)
	if err != nil {
		return 0, err
	}
	for _, adj := range pending {
		if adj.Action == polar.AdjustmentChargebackReverse {
			outcome, err := s.applyReversal(ctx, tx, observations, acct, grantID, adj, true, now)
			if err != nil {
				return 0, err
			}
			if outcome == reversalDeferred {
				continue
			}
		} else if _, err := s.applyAdjustment(ctx, tx, observations, acct, grantID, adj, true, now); err != nil {
			return 0, err
		}
		// A reversal can have a row in both tables (a redelivery during the
		// overlap with the release that stores reversals in the legacy
		// table), so delete the adjustment ID from the tables of its kind.
		if adj.Action == polar.AdjustmentChargebackReverse {
			if _, err := tx.Exec(ctx, `DELETE FROM pending_credit_reversals WHERE paddle_adjustment_id = $1`, adj.ID); err != nil {
				return 0, err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM pending_credit_adjustments WHERE paddle_adjustment_id = $1`, adj.ID); err != nil {
			return 0, err
		}
		cleared++
	}
	return cleared, nil
}

// pendingAdjustmentStored reports whether a pending row of the adjustment
// exists in either pending table.
func pendingAdjustmentStored(ctx context.Context, tx pgx.Tx, adjustmentID string) (bool, error) {
	var stored bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pending_credit_adjustments WHERE paddle_adjustment_id = $1)
		OR EXISTS (SELECT 1 FROM pending_credit_reversals WHERE paddle_adjustment_id = $1)`, adjustmentID).Scan(&stored)
	return stored, err
}

// pendingAdjustmentsOf locks and returns the pending adjustments of a
// purchase in application order: refunds and chargebacks first, then
// reversals, each oldest first. Reversals come from pending_credit_reversals
// and, for a purchase that the release before pending_credit_reversals
// stored, from pending_credit_adjustments rows with the action
// `chargeback_reverse`; a reversal with a row in both tables appears once.
func pendingAdjustmentsOf(ctx context.Context, tx pgx.Tx, transactionID string) ([]pendingAdjustment, error) {
	rows, err := tx.Query(ctx, `SELECT paddle_adjustment_id, paddle_transaction_id, action, amount_usd_micros
		FROM pending_credit_adjustments WHERE paddle_transaction_id = $1 AND action <> 'chargeback_reverse'
		ORDER BY create_time, paddle_adjustment_id FOR UPDATE`, transactionID)
	if err != nil {
		return nil, err
	}
	pending, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pendingAdjustment])
	if err != nil {
		return nil, err
	}
	type pendingReversal struct {
		pendingAdjustment
		CreateTime time.Time
	}
	// Each table is read with its own row lock; the purchase lock that the
	// caller holds already serializes every writer of these rows.
	var found []pendingReversal
	for _, query := range []string{
		`SELECT paddle_adjustment_id, paddle_transaction_id, 'chargeback_reverse', amount_usd_micros, create_time
			FROM pending_credit_reversals WHERE paddle_transaction_id = $1 FOR UPDATE`,
		`SELECT paddle_adjustment_id, paddle_transaction_id, action, amount_usd_micros, create_time
			FROM pending_credit_adjustments WHERE paddle_transaction_id = $1 AND action = 'chargeback_reverse' FOR UPDATE`,
	} {
		rows, err := tx.Query(ctx, query, transactionID)
		if err != nil {
			return nil, err
		}
		part, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (pendingReversal, error) {
			var r pendingReversal
			err := row.Scan(&r.ID, &r.TransactionID, &r.Action, &r.Amount, &r.CreateTime)
			return r, err
		})
		if err != nil {
			return nil, err
		}
		found = append(found, part...)
	}
	sort.SliceStable(found, func(i, j int) bool {
		if !found[i].CreateTime.Equal(found[j].CreateTime) {
			return found[i].CreateTime.Before(found[j].CreateTime)
		}
		return found[i].ID < found[j].ID
	})
	seen := make(map[string]bool, len(found))
	for _, r := range found {
		if seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		pending = append(pending, r.pendingAdjustment)
	}
	return pending, nil
}

// reconcilePendingBatch bounds the purchases attempted in one run.
const reconcilePendingBatch = 100

// ReconcilePendingAdjustments applies and deletes the pending adjustments
// whose purchase has a credit grant. The webhook that creates a grant drains
// the pending rows of its purchase, but a grant that another release created
// does not (for example, the previous release during a rollout or rollback,
// which has no pending adjustment table), and a repeated delivery of the
// payment event is a no-op by the event record. The worker retries eligible
// purchases in order, rotating past failed attempts between runs. Each
// purchase runs in its own transaction that takes the purchase lock before the lock of the
// billing account, like the webhook paths. applyAdjustment records every
// adjustment ID in credit_refunds, so a row that was applied before is only
// deleted, and the credit of an adjustment is never removed twice. A row of a
// purchase without a grant, and a row of a deleted billing account, stay
// stored.
func (s *Service) ReconcilePendingAdjustments(ctx context.Context) error {
	select {
	case s.pendingReconcileRun <- struct{}{}:
		defer func() { <-s.pendingReconcileRun }()
	case <-ctx.Done():
		return ctx.Err()
	}
	cursor := s.pendingReconcileCursor
	transactions, err := s.pendingAdjustmentPurchases(ctx, cursor, false, reconcilePendingBatch)
	if err != nil {
		return err
	}
	// Wrap only through the starting cursor so a purchase is selected at
	// most once per run, even if it fails and stays pending.
	if remaining := reconcilePendingBatch - len(transactions); cursor != nil && remaining > 0 {
		wrapped, err := s.pendingAdjustmentPurchases(ctx, cursor, true, remaining)
		if err != nil {
			return err
		}
		transactions = append(transactions, wrapped...)
	}

	var firstErr error
	failed := 0
	for _, transactionID := range transactions {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.pendingReconcileCursor = &transactionID
		if err := s.reconcilePurchase(ctx, transactionID); err != nil {
			failed++
			if firstErr == nil {
				firstErr = fmt.Errorf("reconcile pending adjustments of purchase %s: %w", transactionID, err)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if firstErr != nil {
		return fmt.Errorf("%d pending adjustment purchases failed: %w", failed, firstErr)
	}
	return nil
}

// pendingAdjustmentRowsSQL lists every pending adjustment of both pending
// tables with a flag for reversals. A reversal that has a row in both tables
// (a redelivery during the overlap with the release that stores reversals in
// pending_credit_adjustments) counts once.
const pendingAdjustmentRowsSQL = `
	SELECT paddle_adjustment_id, paddle_transaction_id, false AS reversal
		FROM pending_credit_adjustments WHERE action <> 'chargeback_reverse'
	UNION
	SELECT paddle_adjustment_id, paddle_transaction_id, true AS reversal
		FROM pending_credit_adjustments WHERE action = 'chargeback_reverse'
	UNION
	SELECT paddle_adjustment_id, paddle_transaction_id, true AS reversal
		FROM pending_credit_reversals`

func (s *Service) pendingAdjustmentPurchases(ctx context.Context, cursor *string, wrap bool, limit int) ([]string, error) {
	// A reversal is a row of pending_credit_reversals or, from the release
	// before that table, a pending_credit_adjustments row with the action
	// `chargeback_reverse`.
	query := `SELECT DISTINCT p.paddle_transaction_id FROM (` + pendingAdjustmentRowsSQL + `) p
		JOIN credit_grants g ON g.paddle_transaction_id = p.paddle_transaction_id
		JOIN billing_accounts a ON a.billing_account_id = g.billing_account_id
		WHERE a.delete_time IS NULL
		AND (NOT p.reversal OR ` + reversalReadySQL("g.credit_grant_id", "p.paddle_adjustment_id") + `)`
	args := []any{limit}
	if cursor != nil {
		if wrap {
			query += " AND p.paddle_transaction_id <= $2"
		} else {
			query += " AND p.paddle_transaction_id > $2"
		}
		args = append(args, *cursor)
	}
	rows, err := s.db.Pool.Query(ctx, query+" ORDER BY p.paddle_transaction_id LIMIT $1", args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// reconcilePurchase applies the pending adjustments of one purchase that has
// a credit grant.
func (s *Service) reconcilePurchase(ctx context.Context, transactionID string) error {
	return s.InObservedTx(ctx, func(tx pgx.Tx, observations *TxObservations) error {
		if err := lockPurchase(ctx, tx, transactionID); err != nil {
			return err
		}
		var grantID, accountID string
		err := tx.QueryRow(ctx, `SELECT credit_grant_id::text, billing_account_id::text FROM credit_grants
			WHERE paddle_transaction_id = $1`, transactionID).Scan(&grantID, &accountID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		acct, err := lockAccount(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if acct.Deleted {
			return nil
		}
		// A reversal that finds no chargeback exposure stays pending and does
		// not count, like it does not select the purchase.
		var eligible bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM (`+pendingAdjustmentRowsSQL+`) p
			WHERE p.paddle_transaction_id = $1
			AND (NOT p.reversal OR `+reversalReadySQL("$2::uuid", "p.paddle_adjustment_id")+`))`,
			transactionID, grantID).Scan(&eligible); err != nil {
			return err
		}
		if !eligible {
			return nil
		}
		// Read the clock only now that the purchase lock and the account lock
		// are held: a grant that expired while this task waited for them must
		// be expired first and must not be consumed.
		now := s.timestamp()
		// Applying the rows changes which reversals are eligible, so only the
		// apply step knows how many rows this transaction clears.
		cleared, err := s.applyPendingAdjustments(ctx, tx, observations, acct, grantID, transactionID, now)
		if err != nil {
			return err
		}
		attrs := []slog.Attr{
			slog.String("billing_account_id", acct.ID),
			slog.String("credit_grant_id", grantID),
			slog.String("provider_transaction_id", transactionID),
			slog.Int("pending_rows", cleared),
			slog.Int64("balance_after_usd_micros", acct.Balance),
		}
		observations.pending = append(observations.pending, func() {
			s.logger.LogAttrs(ctx, slog.LevelInfo, "billing_pending_adjustments_reconciled", attrs...)
		})
		// A reversal can change the billing status of the linked
		// organizations, like the webhook that applies one.
		return s.syncStatuses(ctx, tx, observations, acct.ID, now)
	})
}
