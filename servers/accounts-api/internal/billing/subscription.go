// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
)

// Subscription is the stored subscription of a billing account.
type Subscription struct {
	Status                SubscriptionStatus
	PaddleSubscriptionID  string
	CheckoutTransactionID string
	CancelAtPeriodEnd     bool
	CurrentPeriodEnd      *time.Time
	PaddleUpdateTime      *time.Time
	exists                bool
}

// Proto returns the protobuf message.
func (s Subscription) Proto() *accountsv1.Subscription {
	out := &accountsv1.Subscription{
		Status:            s.Status.Proto(),
		CancelAtPeriodEnd: s.CancelAtPeriodEnd,
		PriceUsdMicros:    SubscriptionPriceUSDMicros,
	}
	if s.CurrentPeriodEnd != nil && s.Status != SubscriptionPending {
		out.CurrentPeriodEnd = timestamppb.New(*s.CurrentPeriodEnd)
	}
	return out
}

// Manageable reports whether the subscription can be canceled or resumed.
func (s Subscription) Manageable() bool {
	return s.Status == SubscriptionActive || s.Status == SubscriptionPastDue
}

// cancellationDue uses the paid period end of the confirmed Paddle schedule.
func (s Subscription) cancellationDue(now time.Time) bool {
	return s.PaddleSubscriptionID != "" && s.CancelAtPeriodEnd &&
		s.CurrentPeriodEnd != nil && !s.CurrentPeriodEnd.IsZero() && !now.Before(*s.CurrentPeriodEnd)
}

// LoadSubscription reads the subscription; a billing account without one has
// SubscriptionNone. lock locks the row for the transaction.
func LoadSubscription(ctx context.Context, q db.Querier, accountID string, lock bool) (Subscription, error) {
	query := `SELECT status, COALESCE(paddle_subscription_id, ''), COALESCE(checkout_transaction_id, ''),
			cancel_at_period_end, current_period_end, paddle_update_time
		FROM subscriptions WHERE billing_account_id = $1`
	if lock {
		query += " FOR UPDATE"
	}
	var sub Subscription
	var status string
	err := q.QueryRow(ctx, query, accountID).Scan(&status, &sub.PaddleSubscriptionID, &sub.CheckoutTransactionID,
		&sub.CancelAtPeriodEnd, &sub.CurrentPeriodEnd, &sub.PaddleUpdateTime)
	if errors.Is(err, pgx.ErrNoRows) {
		return Subscription{Status: SubscriptionNone}, nil
	}
	if err != nil {
		return Subscription{}, err
	}
	sub.Status = SubscriptionStatus(status)
	sub.exists = true
	return sub, nil
}

// saveSubscription writes the subscription row.
func saveSubscription(ctx context.Context, tx pgx.Tx, accountID string, sub Subscription, customerID string, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO subscriptions (billing_account_id, status, paddle_subscription_id, paddle_customer_id,
			checkout_transaction_id, cancel_at_period_end, current_period_end, paddle_update_time, create_time, update_time)
		VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), NULLIF($5, ''), $6, $7, $8, $9, $9)
		ON CONFLICT (billing_account_id) DO UPDATE SET status = EXCLUDED.status,
			paddle_subscription_id = EXCLUDED.paddle_subscription_id,
			paddle_customer_id = COALESCE(EXCLUDED.paddle_customer_id, subscriptions.paddle_customer_id),
			checkout_transaction_id = EXCLUDED.checkout_transaction_id,
			cancel_at_period_end = EXCLUDED.cancel_at_period_end, current_period_end = EXCLUDED.current_period_end,
			paddle_update_time = EXCLUDED.paddle_update_time, update_time = EXCLUDED.update_time`,
		accountID, string(sub.Status), sub.PaddleSubscriptionID, customerID, sub.CheckoutTransactionID,
		sub.CancelAtPeriodEnd, sub.CurrentPeriodEnd, sub.PaddleUpdateTime, now)
	return err
}

// mapPaddleStatus maps a Paddle subscription status. accounts-api never
// pauses or trials subscriptions; a paused subscription is not active and
// counts as PAST_DUE, a trialing one as ACTIVE.
func mapPaddleStatus(status string) (SubscriptionStatus, bool) {
	switch status {
	case paddle.SubscriptionStatusActive, paddle.SubscriptionStatusTrialing:
		return SubscriptionActive, true
	case paddle.SubscriptionStatusPastDue, paddle.SubscriptionStatusPaused:
		return SubscriptionPastDue, true
	case paddle.SubscriptionStatusCanceled:
		return SubscriptionCanceled, true
	default:
		return "", false
	}
}

// recordPaddleSubscription remembers which billing account a Paddle
// subscription belongs to.
func recordPaddleSubscription(ctx context.Context, tx pgx.Tx, paddleID, accountID string, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO paddle_subscriptions (paddle_subscription_id, billing_account_id, create_time)
		VALUES ($1, $2, $3) ON CONFLICT (paddle_subscription_id) DO NOTHING`, paddleID, accountID, now)
	return err
}

// lockPaddleSubscription serializes webhook discovery of a subscription's
// owner and its first binding. A payment takes its purchase lock first.
// Both webhook paths take the subscription lock before any account lock.
func lockPaddleSubscription(ctx context.Context, tx pgx.Tx, paddleID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('paddle_subscription:' || $1::text, 0))`, paddleID)
	return err
}

func storePendingSubscriptionCancellation(ctx context.Context, tx pgx.Tx, paddleID, eventID string, updateTime time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO pending_subscription_cancellations (paddle_subscription_id, paddle_event_id, paddle_update_time)
		VALUES ($1, $2, $3)
		ON CONFLICT (paddle_subscription_id) DO UPDATE
		SET paddle_event_id = EXCLUDED.paddle_event_id, paddle_update_time = EXCLUDED.paddle_update_time
		WHERE pending_subscription_cancellations.paddle_update_time IS NULL
			OR EXCLUDED.paddle_update_time >= pending_subscription_cancellations.paddle_update_time`,
		paddleID, eventID, nullTime(updateTime))
	return err
}

// reconcileCheckoutCancellation consumes an early cancellation for a trusted
// checkout binding and reports whether it takes precedence. A payment has no
// subscription update time, so it cannot supersede a cancellation.
func reconcileCheckoutCancellation(ctx context.Context, tx pgx.Tx, next *Subscription) (bool, error) {
	var canceledAt *time.Time
	err := tx.QueryRow(ctx, `DELETE FROM pending_subscription_cancellations WHERE paddle_subscription_id = $1
		RETURNING paddle_update_time`, next.PaddleSubscriptionID).Scan(&canceledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !cancellationTakesPrecedence(canceledAt, next.PaddleUpdateTime) {
		return false, nil
	}
	next.Status = SubscriptionCanceled
	next.CancelAtPeriodEnd = false
	next.CurrentPeriodEnd = nil
	next.PaddleUpdateTime = canceledAt
	return true, nil
}

// cancellationTakesPrecedence compares updates of the same subscription.
// A cancellation wins a tie. A timestamped entity wins over an undated one.
func cancellationTakesPrecedence(canceledAt, otherUpdateTime *time.Time) bool {
	return otherUpdateTime == nil || (canceledAt != nil && !canceledAt.Before(*otherUpdateTime))
}

// applyPaddleSubscription stores a Paddle subscription entity (from a
// webhook or an API response) as the subscription of the billing account,
// which tx holds locked. It ignores an entity older than the stored one and
// a subscription that is not the current one while the current one is
// ACTIVE or PAST_DUE. applied reports whether the row changed. The status
// transition log waits in observations until the transaction commits.
func (s *Service) applyPaddleSubscription(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, entity paddle.Subscription, now time.Time) (bool, error) {
	status, ok := mapPaddleStatus(entity.Status)
	if !ok || entity.ID == "" {
		return false, nil
	}
	// Look the ID up before it is recorded: whether an earlier event or
	// payment already named this subscription decides how a pending checkout
	// treats the entity.
	var knownEarlier bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM paddle_subscriptions
		WHERE paddle_subscription_id = $1 AND billing_account_id = $2)`, entity.ID, acct.ID).Scan(&knownEarlier); err != nil {
		return false, err
	}
	current, err := LoadSubscription(ctx, tx, acct.ID, true)
	if err != nil {
		return false, err
	}
	pending := current.Status == SubscriptionPending && current.PaddleSubscriptionID == ""
	completesCheckout := pending && current.CheckoutTransactionID != "" && entity.TransactionID == current.CheckoutTransactionID
	if completesCheckout && status == SubscriptionPastDue {
		// The entity cannot confirm activation. Leave the ID unbound so a
		// later cancellation without a checkout ID can be saved for reconciliation.
		return false, nil
	}
	if err := recordPaddleSubscription(ctx, tx, entity.ID, acct.ID, now); err != nil {
		return false, err
	}
	if current.PaddleSubscriptionID != "" && current.PaddleSubscriptionID != entity.ID && current.Manageable() {
		s.logger.WarnContext(ctx, "billing_subscription_not_current",
			slog.String("billing_account_id", acct.ID),
			slog.String("paddle_subscription_id", entity.ID))
		return false, nil
	}
	// An entity older than the stored one is ignored whether or not it
	// belongs to the stored subscription. A late event of an earlier
	// subscription must not replace a later, canceled subscription, or the
	// row would turn ACTIVE again and StartSubscription would fail with
	// already_exists.
	updateTime := nullTime(entity.UpdatedAt.UTC())
	older := current.PaddleUpdateTime != nil && updateTime != nil && updateTime.Before(*current.PaddleUpdateTime)
	if current.PaddleSubscriptionID == entity.ID {
		switch {
		case status == SubscriptionCanceled:
			older = !cancellationTakesPrecedence(updateTime, current.PaddleUpdateTime)
		case current.Status == SubscriptionCanceled:
			older = cancellationTakesPrecedence(current.PaddleUpdateTime, updateTime)
		}
	}
	if older {
		s.logger.InfoContext(ctx, "billing_subscription_entity_ignored",
			slog.String("billing_account_id", acct.ID),
			slog.String("paddle_subscription_id", entity.ID),
			slog.String("reason", "older_than_stored_entity"))
		return false, nil
	}
	if pending && !completesCheckout {
		if status == SubscriptionCanceled {
			return false, nil
		}
		if current.CheckoutTransactionID != "" && (knownEarlier || entity.TransactionID != "") {
			// A late event for an earlier subscription or a different
			// checkout must leave the pending checkout open.
			s.logger.InfoContext(ctx, "billing_subscription_entity_ignored",
				slog.String("billing_account_id", acct.ID),
				slog.String("paddle_subscription_id", entity.ID),
				slog.String("checkout_transaction_id", current.CheckoutTransactionID))
			return false, nil
		}
	}
	next := Subscription{
		Status:               status,
		PaddleSubscriptionID: entity.ID,
		CancelAtPeriodEnd:    status != SubscriptionCanceled && entity.CancelsAtPeriodEnd(),
		PaddleUpdateTime:     updateTime,
	}
	if entity.CurrentBillingPeriod != nil && status != SubscriptionCanceled {
		t := entity.CurrentBillingPeriod.EndsAt.UTC()
		next.CurrentPeriodEnd = &t
	}
	if completesCheckout {
		if _, err := reconcileCheckoutCancellation(ctx, tx, &next); err != nil {
			return false, err
		}
	}
	if acct.Deleted && next.Status != SubscriptionCanceled {
		// A checkout that finished after the deletion. Operators cancel it
		// in the Paddle dashboard; the log names it.
		s.logger.WarnContext(ctx, "billing_subscription_of_deleted_account",
			slog.String("billing_account_id", acct.ID),
			slog.String("paddle_subscription_id", entity.ID))
	}
	if err := saveSubscription(ctx, tx, acct.ID, next, entity.CustomerID, now); err != nil {
		return false, err
	}
	if current.Status != next.Status {
		// Capture the values: the logs run only after the commit.
		from, to := current.Status, next.Status
		observations.pending = append(observations.pending, func() {
			s.logger.InfoContext(ctx, "billing_subscription_status_changed",
				slog.String("billing_account_id", acct.ID),
				slog.String("paddle_subscription_id", entity.ID),
				slog.String("from", string(from)),
				slog.String("to", string(to)))
		})
	}
	return true, nil
}

// activateFromPayment updates the subscription after a verified payment.
// When the payment completes a checkout, an early cancellation takes
// precedence over activation. While a checkout is open, only its payment
// can update the subscription. grantExisted reports that the credit grant of
// the transaction came from an earlier event.
func (s *Service) activateFromPayment(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, eventID string, txn paddle.Transaction, grantExisted bool, now time.Time) error {
	if txn.SubscriptionID == "" {
		return nil
	}
	if err := recordPaddleSubscription(ctx, tx, txn.SubscriptionID, acct.ID, now); err != nil {
		return err
	}
	current, err := LoadSubscription(ctx, tx, acct.ID, true)
	if err != nil {
		return err
	}
	if current.Status == SubscriptionPending && current.PaddleSubscriptionID == "" &&
		current.CheckoutTransactionID != "" && txn.ID != current.CheckoutTransactionID {
		// A late payment of an earlier subscription while a new checkout is
		// open. Only the payment of the open checkout transaction completes
		// it. The credit grant and the recorded subscription stay.
		s.logger.InfoContext(ctx, "billing_subscription_payment_ignored",
			slog.String("billing_account_id", acct.ID),
			slog.String("paddle_subscription_id", txn.SubscriptionID),
			slog.String("paddle_transaction_id", txn.ID),
			slog.String("checkout_transaction_id", current.CheckoutTransactionID))
		return nil
	}
	if current.PaddleSubscriptionID != "" && current.PaddleSubscriptionID != txn.SubscriptionID && current.Manageable() {
		return nil
	}
	if current.PaddleSubscriptionID == txn.SubscriptionID && current.Status == SubscriptionCanceled {
		// The payment of a subscription that has ended already, for example
		// a webhook that arrived late. The subscription webhooks own the
		// state.
		return nil
	}
	if current.Status == SubscriptionCanceled && current.PaddleSubscriptionID != "" {
		// StartSubscription records a pending checkout before a new
		// subscription can complete. Keep the canceled row here and
		// retain the credit grant and mapping for this payment.
		s.logger.InfoContext(ctx, "billing_subscription_payment_ignored",
			slog.String("billing_account_id", acct.ID),
			slog.String("paddle_subscription_id", txn.SubscriptionID),
			slog.String("paddle_transaction_id", txn.ID),
			slog.String("reason", "different_canceled_subscription"))
		return nil
	}
	if current.PaddleSubscriptionID == txn.SubscriptionID && current.Status == SubscriptionPastDue &&
		txn.BillingPeriod != nil && current.CurrentPeriodEnd != nil &&
		txn.BillingPeriod.EndsAt.Before(*current.CurrentPeriodEnd) {
		// A payment of an older billing period, for example a renewal whose
		// webhook arrived after the newer failed renewal moved the
		// subscription to PAST_DUE. It does not show that the current period
		// is paid, so the subscription webhooks keep owning the status. The
		// credit grant of the payment stays.
		s.logger.InfoContext(ctx, "billing_subscription_payment_ignored",
			slog.String("billing_account_id", acct.ID),
			slog.String("paddle_subscription_id", txn.SubscriptionID),
			slog.String("paddle_transaction_id", txn.ID),
			slog.String("reason", "older_billing_period"),
			slog.Time("payment_period_end", txn.BillingPeriod.EndsAt.UTC()),
			slog.Time("current_period_end", current.CurrentPeriodEnd.UTC()))
		return nil
	}
	if grantExisted && current.PaddleSubscriptionID == txn.SubscriptionID && current.Status == SubscriptionPastDue &&
		!paymentPeriodIsNewer(txn, current) {
		// A repeated completion of a payment that was applied before the
		// applied_subscription_payments table existed: its grant exists, but
		// no marker row records the application. A grant alone is no proof of
		// an application, because an untrusted custom-data payment adds a
		// grant and no activation, but a payment of the subscription that
		// shows no newer billing period cannot be told apart from a replay
		// either. Recovering the standing on a replay would hide a later
		// failed renewal, so the subscription webhooks keep owning the
		// status and no marker is recorded. A payment of a newer billing
		// period, a payment of another transaction and the payment of the
		// open checkout (the status is then PENDING) still update the
		// subscription.
		// Remove this check when no pre-marker payment can be redelivered,
		// that is, after the Paddle webhook retry window of the release that
		// introduced the table has passed on every deployment.
		s.logger.InfoContext(ctx, "billing_subscription_payment_ignored",
			slog.String("billing_account_id", acct.ID),
			slog.String("paddle_subscription_id", txn.SubscriptionID),
			slog.String("paddle_transaction_id", txn.ID),
			slog.String("reason", "legacy_payment_ambiguous"))
		return nil
	}
	// The payment is about to update the subscription. Record that, so that
	// a repeated completion of the same transaction in a new event does not
	// update it again. A credit grant alone is no proof of an activation,
	// because an untrusted custom-data payment adds a grant and no activation.
	applied, err := markSubscriptionPaymentApplied(ctx, tx, acct.ID, eventID, txn.ID, now)
	if err != nil {
		return err
	}
	if !applied {
		s.logger.InfoContext(ctx, "billing_subscription_payment_ignored",
			slog.String("billing_account_id", acct.ID),
			slog.String("paddle_subscription_id", txn.SubscriptionID),
			slog.String("paddle_transaction_id", txn.ID),
			slog.String("reason", "already_applied"))
		return nil
	}
	next := current
	next.Status = SubscriptionActive
	next.PaddleSubscriptionID = txn.SubscriptionID
	next.CheckoutTransactionID = ""
	if current.PaddleSubscriptionID != txn.SubscriptionID {
		next.CancelAtPeriodEnd = false
		next.PaddleUpdateTime = nil
	}
	// A payment does not confirm a change to the scheduled cancellation.
	if txn.BillingPeriod != nil && !next.CancelAtPeriodEnd {
		end := txn.BillingPeriod.EndsAt.UTC()
		if next.CurrentPeriodEnd == nil || end.After(*next.CurrentPeriodEnd) {
			next.CurrentPeriodEnd = &end
		}
	}
	if current.Status == SubscriptionPending && current.CheckoutTransactionID == txn.ID {
		if _, err := reconcileCheckoutCancellation(ctx, tx, &next); err != nil {
			return err
		}
	}
	if err := saveSubscription(ctx, tx, acct.ID, next, txn.CustomerID, now); err != nil {
		return err
	}
	if current.Status != next.Status {
		// Capture the values: the logs run only after the commit.
		from, to := current.Status, next.Status
		observations.pending = append(observations.pending, func() {
			s.logger.InfoContext(ctx, "billing_subscription_status_changed",
				slog.String("billing_account_id", acct.ID),
				slog.String("paddle_subscription_id", txn.SubscriptionID),
				slog.String("paddle_transaction_id", txn.ID),
				slog.String("from", string(from)),
				slog.String("to", string(to)))
		})
	}
	return nil
}

// paymentPeriodIsNewer reports whether the billing period of the payment ends
// after the current period of the subscription, which a replay of an applied
// payment never does.
func paymentPeriodIsNewer(txn paddle.Transaction, current Subscription) bool {
	if txn.BillingPeriod == nil {
		return false
	}
	return current.CurrentPeriodEnd == nil || txn.BillingPeriod.EndsAt.After(*current.CurrentPeriodEnd)
}

// markSubscriptionPaymentApplied records that the payment of a transaction
// updated the subscription and reports whether this call recorded it. It
// reports false when an earlier event of the same transaction did. The event
// row of eventID exists already, because the handler inserts it before it runs.
func markSubscriptionPaymentApplied(ctx context.Context, tx pgx.Tx, accountID, eventID, transactionID string, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO applied_subscription_payments
		(paddle_transaction_id, billing_account_id, paddle_event_id, apply_time)
		VALUES ($1, $2, $3, $4) ON CONFLICT (paddle_transaction_id) DO NOTHING`,
		transactionID, accountID, eventID, now)
	if err != nil {
		return false, fmt.Errorf("record applied subscription payment: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// paddleError maps a Paddle failure of a user action to a Connect error.
func paddleError(err error, action string) error {
	switch paddle.Classify(err) {
	case paddle.OutcomeRejected, paddle.OutcomeNotFound:
		return failedPrecondition("the payment provider rejected the " + action)
	default:
		return unavailable("the payment provider is unavailable; try again later")
	}
}

// pendingCheckoutPayable checks whether an existing checkout can be reused.
// A false result without an error confirms that it can be replaced.
func (s *Service) pendingCheckoutPayable(ctx context.Context, accountID, transactionID string) (bool, error) {
	current, err := s.paddle.GetTransaction(ctx, transactionID)
	if err != nil {
		if paddle.Classify(err) == paddle.OutcomeNotFound && paddle.ErrorCode(err) == paddle.CodeNotFound {
			return false, nil
		}
		s.logger.WarnContext(ctx, "billing_paddle_call_failed",
			slog.String("operation", "get_checkout_transaction"),
			slog.String("billing_account_id", accountID),
			slog.String("paddle_transaction_id", transactionID),
			slog.String("paddle_error_code", paddle.ErrorCode(err)),
			slog.Any("error", err))
		return false, unavailable("the payment provider is unavailable; try again later")
	}
	if current.ID == transactionID {
		switch current.Status {
		case paddle.TransactionStatusCanceled:
			return false, nil
		case paddle.TransactionStatusPaid, paddle.TransactionStatusCompleted:
			return false, unavailable("the checkout payment is being confirmed; try again later")
		}
		if current.IsPayableCheckout() {
			return true, nil
		}
	}
	s.logger.WarnContext(ctx, "billing_checkout_transaction_unconfirmed",
		slog.String("billing_account_id", accountID),
		slog.String("paddle_transaction_id", transactionID))
	return false, unavailable("the payment provider is unavailable; try again later")
}

// StartSubscription returns the checkout transaction of the subscription.
// tx holds the billing account lock. With ACTIVE or PAST_DUE, the call fails
// with already_exists. While PENDING, it reuses a checkout Paddle confirms is
// payable and replaces one Paddle confirms is canceled or missing. If there
// is no checkout, it creates a Paddle transaction for the subscription price.
// created reports whether a new checkout was created. A new checkout also
// recomputes the link statuses of the account in tx; a reused one changes
// nothing. The checkout created log waits in observations until the
// caller's transaction commits. now is the handler clock sample taken after
// the account lock; a new checkout and its subscription row use it as their
// local times.
func (s *Service) StartSubscription(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID string, now time.Time) (txnID string, sub Subscription, created bool, err error) {
	sub, err = LoadSubscription(ctx, tx, accountID, true)
	if err != nil {
		return "", Subscription{}, false, err
	}
	switch sub.Status {
	case SubscriptionActive, SubscriptionPastDue:
		return "", Subscription{}, false, alreadyExists("the billing account already has a subscription")
	case SubscriptionPending:
		if sub.CheckoutTransactionID != "" {
			payable, err := s.pendingCheckoutPayable(ctx, accountID, sub.CheckoutTransactionID)
			if err != nil {
				return "", Subscription{}, false, err
			}
			if payable {
				return sub.CheckoutTransactionID, sub, false, nil
			}
		}
	}
	txn, err := s.paddle.CreateCheckoutTransaction(ctx, s.priceID, paddle.CustomData{paddle.CustomDataBillingAccountID: accountID})
	if err != nil {
		s.logger.WarnContext(ctx, "billing_paddle_call_failed",
			slog.String("operation", "create_checkout_transaction"),
			slog.String("billing_account_id", accountID),
			slog.String("paddle_error_code", paddle.ErrorCode(err)),
			slog.Any("error", err))
		return "", Subscription{}, false, paddleError(err, "checkout")
	}
	if _, err := tx.Exec(ctx, `INSERT INTO paddle_checkouts (paddle_transaction_id, billing_account_id, create_time)
		VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, txn.ID, accountID, now); err != nil {
		return "", Subscription{}, false, err
	}
	sub = Subscription{Status: SubscriptionPending, CheckoutTransactionID: txn.ID}
	if err := saveSubscription(ctx, tx, accountID, sub, "", now); err != nil {
		return "", Subscription{}, false, err
	}
	// SyncStatuses reads the clock again, so a deadline that passed during
	// the Paddle call applies to this recomputation.
	if err := s.SyncStatuses(ctx, tx, observations, accountID); err != nil {
		return "", Subscription{}, false, err
	}
	observations.pending = append(observations.pending, func() {
		s.logger.InfoContext(ctx, "billing_subscription_checkout_created",
			slog.String("billing_account_id", accountID),
			slog.String("paddle_transaction_id", txn.ID))
	})
	return txn.ID, sub, true, nil
}

// changeSubscription stores the confirmed result of a Paddle schedule change
// for the current subscription. tx holds the billing account and subscription
// locks. now is the handler clock sample taken after the account lock; the
// local update uses it, while provider timestamps stay unchanged.
func (s *Service) changeSubscription(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID, operation string, now time.Time, sub Subscription, call func(id string) (paddle.Subscription, error)) (Subscription, error) {
	acct, err := lockAccount(ctx, tx, accountID)
	if err != nil {
		return Subscription{}, err
	}
	entity, err := call(sub.PaddleSubscriptionID)
	if err != nil {
		s.logger.WarnContext(ctx, "billing_paddle_call_failed",
			slog.String("operation", operation),
			slog.String("billing_account_id", accountID),
			slog.String("paddle_subscription_id", sub.PaddleSubscriptionID),
			slog.String("paddle_error_code", paddle.ErrorCode(err)),
			slog.Any("error", err))
		return Subscription{}, paddleError(err, "subscription change")
	}
	status, _ := mapPaddleStatus(entity.Status)
	if entity.ID != sub.PaddleSubscriptionID || entity.UpdatedAt.IsZero() ||
		(status != SubscriptionActive && status != SubscriptionPastDue) {
		s.logger.WarnContext(ctx, "billing_subscription_change_unconfirmed",
			slog.String("operation", operation),
			slog.String("billing_account_id", accountID),
			slog.String("paddle_subscription_id", sub.PaddleSubscriptionID))
		return Subscription{}, unavailable("the payment provider did not confirm the subscription change; try again later")
	}
	applied, err := s.applyPaddleSubscription(ctx, tx, observations, acct, entity, now)
	if err != nil {
		return Subscription{}, err
	}
	if !applied {
		return Subscription{}, unavailable("the payment provider did not confirm the subscription change; try again later")
	}
	if err := s.SyncStatuses(ctx, tx, observations, accountID); err != nil {
		return Subscription{}, err
	}
	return LoadSubscription(ctx, tx, accountID, false)
}

// CancelSubscription schedules the cancellation at the end of the paid
// period. tx holds the billing account lock. A scheduled cancellation is
// kept unchanged. now is the handler clock sample taken after the account
// lock.
func (s *Service) CancelSubscription(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID string, now time.Time) (Subscription, bool, error) {
	sub, err := LoadSubscription(ctx, tx, accountID, true)
	if err != nil {
		return Subscription{}, false, err
	}
	if !sub.Manageable() || sub.PaddleSubscriptionID == "" {
		return Subscription{}, false, failedPrecondition("the subscription is not active or past due")
	}
	if sub.CancelAtPeriodEnd {
		return sub, false, nil
	}
	sub, err = s.changeSubscription(ctx, tx, observations, accountID, "cancel_subscription", now, sub, func(id string) (paddle.Subscription, error) {
		return s.paddle.CancelSubscription(ctx, id, paddle.EffectiveNextBillingPeriod)
	})
	return sub, err == nil, err
}

// ResumeSubscription removes a scheduled cancellation. tx holds the billing
// account lock. Without a scheduled cancellation nothing changes. now is the
// handler clock sample taken after the account lock.
func (s *Service) ResumeSubscription(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID string, now time.Time) (Subscription, bool, error) {
	sub, err := LoadSubscription(ctx, tx, accountID, true)
	if err != nil {
		return Subscription{}, false, err
	}
	if !sub.Manageable() || sub.PaddleSubscriptionID == "" {
		return Subscription{}, false, failedPrecondition("the subscription is not active or past due")
	}
	if !sub.CancelAtPeriodEnd {
		return sub, false, nil
	}
	sub, err = s.changeSubscription(ctx, tx, observations, accountID, "resume_subscription", now, sub, func(id string) (paddle.Subscription, error) {
		return s.paddle.RemoveScheduledChange(ctx, id)
	})
	return sub, err == nil, err
}

// InvoiceURL returns the Paddle invoice link of a purchase of the billing
// account. A transaction of another billing account is not_found.
func (s *Service) InvoiceURL(ctx context.Context, q db.Querier, accountID, transactionID string) (string, error) {
	var exists bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM billing_invoices
		WHERE billing_account_id = $1 AND paddle_transaction_id = $2)`, accountID, transactionID).Scan(&exists); err != nil {
		return "", err
	}
	if !exists {
		return "", notFound("transaction not found")
	}
	link, err := s.paddle.InvoiceURL(ctx, transactionID)
	if err != nil {
		s.logger.WarnContext(ctx, "billing_paddle_call_failed",
			slog.String("operation", "get_invoice"),
			slog.String("billing_account_id", accountID),
			slog.String("paddle_transaction_id", transactionID),
			slog.String("paddle_error_code", paddle.ErrorCode(err)),
			slog.Any("error", err))
		// A request timeout (408) is a transient provider condition, not a
		// statement that the invoice does not exist. paddle.Classify keeps
		// treating it as a rejection because write recovery depends on that,
		// so only this read maps it to unavailable.
		var apiErr *paddle.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusRequestTimeout {
			return "", unavailable("the payment provider is unavailable; try again later")
		}
		switch paddle.Classify(err) {
		case paddle.OutcomeRejected, paddle.OutcomeNotFound:
			return "", failedPrecondition("the transaction has no invoice yet")
		default:
			return "", unavailable("the payment provider is unavailable; try again later")
		}
	}
	return link, nil
}
