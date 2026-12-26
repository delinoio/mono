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
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
)

// Subscription is the stored subscription of a billing account.
type Subscription struct {
	Status                 SubscriptionStatus
	ProviderSubscriptionID string
	// CheckoutID is the open checkout session while the status is pending.
	CheckoutID         string
	CancelAtPeriodEnd  bool
	CurrentPeriodEnd   *time.Time
	ProviderUpdateTime *time.Time
	// CustomerID is the Polar customer of the billing account.
	CustomerID string
	exists     bool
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

// cancellationDue uses the paid period end of the confirmed Polar schedule.
func (s Subscription) cancellationDue(now time.Time) bool {
	return s.ProviderSubscriptionID != "" && s.CancelAtPeriodEnd &&
		s.CurrentPeriodEnd != nil && !s.CurrentPeriodEnd.IsZero() && !now.Before(*s.CurrentPeriodEnd)
}

// LoadSubscription reads the subscription; a billing account without one has
// SubscriptionNone. lock locks the row for the transaction.
func LoadSubscription(ctx context.Context, q db.Querier, accountID string, lock bool) (Subscription, error) {
	query := `SELECT status, COALESCE(paddle_subscription_id, ''), COALESCE(checkout_transaction_id, ''),
			cancel_at_period_end, current_period_end, paddle_update_time, COALESCE(paddle_customer_id, '')
		FROM subscriptions WHERE billing_account_id = $1`
	if lock {
		query += " FOR UPDATE"
	}
	var sub Subscription
	var status string
	err := q.QueryRow(ctx, query, accountID).Scan(&status, &sub.ProviderSubscriptionID, &sub.CheckoutID,
		&sub.CancelAtPeriodEnd, &sub.CurrentPeriodEnd, &sub.ProviderUpdateTime, &sub.CustomerID)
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
		accountID, string(sub.Status), sub.ProviderSubscriptionID, customerID, sub.CheckoutID,
		sub.CancelAtPeriodEnd, sub.CurrentPeriodEnd, sub.ProviderUpdateTime, now)
	return err
}

// mapPolarStatus maps a Polar subscription status. accounts-api never pauses
// or trials subscriptions; a paused subscription is not active and counts as
// PAST_DUE, a trialing one as ACTIVE. A subscription whose first payment did
// not succeed yet (`incomplete`) has no local status.
func mapPolarStatus(status polar.SubscriptionStatus) (SubscriptionStatus, bool) {
	switch status {
	case polar.SubscriptionStatusActive, polar.SubscriptionStatusTrialing:
		return SubscriptionActive, true
	case polar.SubscriptionStatusPastDue, polar.SubscriptionStatusUnpaid, polar.SubscriptionStatusPaused:
		return SubscriptionPastDue, true
	case polar.SubscriptionStatusCanceled, polar.SubscriptionStatusIncompleteExpired, polar.SubscriptionStatusTrialEnded:
		return SubscriptionCanceled, true
	default:
		return "", false
	}
}

// recordProviderSubscription remembers which billing account a Polar
// subscription belongs to.
func recordProviderSubscription(ctx context.Context, tx pgx.Tx, providerID, accountID string, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO paddle_subscriptions (paddle_subscription_id, billing_account_id, create_time)
		VALUES ($1, $2, $3) ON CONFLICT (paddle_subscription_id) DO NOTHING`, providerID, accountID, now)
	return err
}

// lockProviderSubscription serializes webhook discovery of a subscription's
// owner and its first binding. A payment takes its purchase lock first.
// Both webhook paths take the subscription lock before any account lock.
func lockProviderSubscription(ctx context.Context, tx pgx.Tx, providerID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('paddle_subscription:' || $1::text, 0))`, providerID)
	return err
}

func storePendingSubscriptionCancellation(ctx context.Context, tx pgx.Tx, providerID, eventID string, updateTime time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO pending_subscription_cancellations (paddle_subscription_id, paddle_event_id, paddle_update_time)
		VALUES ($1, $2, $3)
		ON CONFLICT (paddle_subscription_id) DO UPDATE
		SET paddle_event_id = EXCLUDED.paddle_event_id, paddle_update_time = EXCLUDED.paddle_update_time
		WHERE pending_subscription_cancellations.paddle_update_time IS NULL
			OR EXCLUDED.paddle_update_time >= pending_subscription_cancellations.paddle_update_time`,
		providerID, eventID, nullTime(updateTime))
	return err
}

// reconcileCheckoutCancellation consumes an early cancellation for a trusted
// checkout binding and reports whether it takes precedence. A payment has no
// subscription update time, so it cannot supersede a cancellation.
func reconcileCheckoutCancellation(ctx context.Context, tx pgx.Tx, next *Subscription) (bool, error) {
	var canceledAt *time.Time
	err := tx.QueryRow(ctx, `DELETE FROM pending_subscription_cancellations WHERE paddle_subscription_id = $1
		RETURNING paddle_update_time`, next.ProviderSubscriptionID).Scan(&canceledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !cancellationTakesPrecedence(canceledAt, next.ProviderUpdateTime) {
		return false, nil
	}
	next.Status = SubscriptionCanceled
	next.CancelAtPeriodEnd = false
	next.CurrentPeriodEnd = nil
	next.ProviderUpdateTime = canceledAt
	return true, nil
}

// cancellationTakesPrecedence compares updates of the same subscription.
// A cancellation wins a tie. A timestamped entity wins over an undated one.
func cancellationTakesPrecedence(canceledAt, otherUpdateTime *time.Time) bool {
	return otherUpdateTime == nil || (canceledAt != nil && !canceledAt.Before(*otherUpdateTime))
}

// applySubscription stores a Polar subscription entity (from a
// webhook or an API response) as the subscription of the billing account,
// which tx holds locked. It ignores an entity older than the stored one and
// a subscription that is not the current one while the current one is
// ACTIVE or PAST_DUE. applied reports whether the row changed. The status
// transition log waits in observations until the transaction commits.
func (s *Service) applySubscription(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, entity polar.Subscription, now time.Time) (bool, error) {
	status, ok := mapPolarStatus(entity.Status)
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
	pending := current.Status == SubscriptionPending && current.ProviderSubscriptionID == ""
	completesCheckout := pending && current.CheckoutID != "" && entity.CheckoutID == current.CheckoutID
	if completesCheckout && status == SubscriptionPastDue {
		// The entity cannot confirm activation. Leave the ID unbound so a
		// later cancellation without a checkout ID can be saved for reconciliation.
		return false, nil
	}
	if err := recordProviderSubscription(ctx, tx, entity.ID, acct.ID, now); err != nil {
		return false, err
	}
	if current.ProviderSubscriptionID != "" && current.ProviderSubscriptionID != entity.ID && current.Manageable() {
		s.logger.WarnContext(ctx, "billing_subscription_not_current",
			slog.String("billing_account_id", acct.ID),
			slog.String("provider_subscription_id", entity.ID))
		return false, nil
	}
	// An entity older than the stored one is ignored whether or not it
	// belongs to the stored subscription. A late event of an earlier
	// subscription must not replace a later, canceled subscription, or the
	// row would turn ACTIVE again and StartSubscription would fail with
	// already_exists.
	updateTime := nullTime(entity.UpdateTime().UTC().Truncate(time.Microsecond))
	older := current.ProviderUpdateTime != nil && updateTime != nil && updateTime.Before(*current.ProviderUpdateTime)
	if current.ProviderSubscriptionID == entity.ID {
		switch {
		case status == SubscriptionCanceled:
			older = !cancellationTakesPrecedence(updateTime, current.ProviderUpdateTime)
		case current.Status == SubscriptionCanceled:
			older = cancellationTakesPrecedence(current.ProviderUpdateTime, updateTime)
		}
	}
	if older {
		s.logger.InfoContext(ctx, "billing_subscription_entity_ignored",
			slog.String("billing_account_id", acct.ID),
			slog.String("provider_subscription_id", entity.ID),
			slog.String("reason", "older_than_stored_entity"))
		return false, nil
	}
	if pending && !completesCheckout {
		if status == SubscriptionCanceled {
			return false, nil
		}
		if current.CheckoutID != "" && (knownEarlier || entity.CheckoutID != "") {
			// A late event for an earlier subscription or a different
			// checkout must leave the pending checkout open.
			s.logger.InfoContext(ctx, "billing_subscription_entity_ignored",
				slog.String("billing_account_id", acct.ID),
				slog.String("provider_subscription_id", entity.ID),
				slog.String("checkout_id", current.CheckoutID))
			return false, nil
		}
	}
	next := Subscription{
		Status:                 status,
		ProviderSubscriptionID: entity.ID,
		CancelAtPeriodEnd:      status != SubscriptionCanceled && entity.CancelAtPeriodEnd,
		ProviderUpdateTime:     updateTime,
	}
	if entity.CurrentPeriodEnd != nil && status != SubscriptionCanceled {
		t := entity.CurrentPeriodEnd.UTC()
		next.CurrentPeriodEnd = &t
	}
	if completesCheckout {
		if _, err := reconcileCheckoutCancellation(ctx, tx, &next); err != nil {
			return false, err
		}
	}
	if acct.Deleted && next.Status != SubscriptionCanceled {
		// A checkout that finished after the deletion. Operators cancel it
		// in the Polar dashboard; the log names it.
		s.logger.WarnContext(ctx, "billing_subscription_of_deleted_account",
			slog.String("billing_account_id", acct.ID),
			slog.String("provider_subscription_id", entity.ID))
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
				slog.String("provider_subscription_id", entity.ID),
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
func (s *Service) activateFromPayment(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, eventID string, order polar.Order, grantExisted bool, now time.Time) error {
	if order.SubscriptionID == "" {
		return nil
	}
	periodEnd := order.PeriodEnd()
	if err := recordProviderSubscription(ctx, tx, order.SubscriptionID, acct.ID, now); err != nil {
		return err
	}
	current, err := LoadSubscription(ctx, tx, acct.ID, true)
	if err != nil {
		return err
	}
	if current.Status == SubscriptionPending && current.ProviderSubscriptionID == "" &&
		current.CheckoutID != "" && order.CheckoutID != current.CheckoutID {
		// A late payment of an earlier subscription while a new checkout is
		// open. Only the payment of the open checkout completes
		// it. The credit grant and the recorded subscription stay.
		s.logger.InfoContext(ctx, "billing_subscription_payment_ignored",
			slog.String("billing_account_id", acct.ID),
			slog.String("provider_subscription_id", order.SubscriptionID),
			slog.String("provider_transaction_id", order.ID),
			slog.String("checkout_id", current.CheckoutID))
		return nil
	}
	if current.ProviderSubscriptionID != "" && current.ProviderSubscriptionID != order.SubscriptionID && current.Manageable() {
		return nil
	}
	if current.ProviderSubscriptionID == order.SubscriptionID && current.Status == SubscriptionCanceled {
		// The payment of a subscription that has ended already, for example
		// a webhook that arrived late. The subscription webhooks own the
		// state.
		return nil
	}
	if current.Status == SubscriptionCanceled && current.ProviderSubscriptionID != "" {
		// StartSubscription records a pending checkout before a new
		// subscription can complete. Keep the canceled row here and
		// retain the credit grant and mapping for this payment.
		s.logger.InfoContext(ctx, "billing_subscription_payment_ignored",
			slog.String("billing_account_id", acct.ID),
			slog.String("provider_subscription_id", order.SubscriptionID),
			slog.String("provider_transaction_id", order.ID),
			slog.String("reason", "different_canceled_subscription"))
		return nil
	}
	if current.ProviderSubscriptionID == order.SubscriptionID && current.Status == SubscriptionPastDue &&
		periodEnd != nil && current.CurrentPeriodEnd != nil &&
		periodEnd.Before(*current.CurrentPeriodEnd) {
		// A payment of an older billing period, for example a renewal whose
		// webhook arrived after the newer failed renewal moved the
		// subscription to PAST_DUE. It does not show that the current period
		// is paid, so the subscription webhooks keep owning the status. The
		// credit grant of the payment stays.
		s.logger.InfoContext(ctx, "billing_subscription_payment_ignored",
			slog.String("billing_account_id", acct.ID),
			slog.String("provider_subscription_id", order.SubscriptionID),
			slog.String("provider_transaction_id", order.ID),
			slog.String("reason", "older_billing_period"),
			slog.Time("payment_period_end", periodEnd.UTC()),
			slog.Time("current_period_end", current.CurrentPeriodEnd.UTC()))
		return nil
	}
	if grantExisted && current.ProviderSubscriptionID == order.SubscriptionID && current.Status == SubscriptionPastDue &&
		!paymentPeriodIsNewer(periodEnd, current) {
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
		// that is, after the Polar webhook retry window of the release that
		// introduced the table has passed on every deployment.
		s.logger.InfoContext(ctx, "billing_subscription_payment_ignored",
			slog.String("billing_account_id", acct.ID),
			slog.String("provider_subscription_id", order.SubscriptionID),
			slog.String("provider_transaction_id", order.ID),
			slog.String("reason", "legacy_payment_ambiguous"))
		return nil
	}
	// The payment is about to update the subscription. Record that, so that
	// a repeated completion of the same transaction in a new event does not
	// update it again. A credit grant alone is no proof of an activation,
	// because an untrusted custom-data payment adds a grant and no activation.
	applied, err := markSubscriptionPaymentApplied(ctx, tx, acct.ID, eventID, order.ID, now)
	if err != nil {
		return err
	}
	if !applied {
		s.logger.InfoContext(ctx, "billing_subscription_payment_ignored",
			slog.String("billing_account_id", acct.ID),
			slog.String("provider_subscription_id", order.SubscriptionID),
			slog.String("provider_transaction_id", order.ID),
			slog.String("reason", "already_applied"))
		return nil
	}
	next := current
	next.Status = SubscriptionActive
	next.ProviderSubscriptionID = order.SubscriptionID
	next.CheckoutID = ""
	if current.ProviderSubscriptionID != order.SubscriptionID {
		next.CancelAtPeriodEnd = false
		next.ProviderUpdateTime = nil
	}
	// A payment does not confirm a change to the scheduled cancellation.
	if periodEnd != nil && !next.CancelAtPeriodEnd {
		end := periodEnd.UTC()
		if next.CurrentPeriodEnd == nil || end.After(*next.CurrentPeriodEnd) {
			next.CurrentPeriodEnd = &end
		}
	}
	if current.Status == SubscriptionPending && current.CheckoutID != "" && current.CheckoutID == order.CheckoutID {
		if _, err := reconcileCheckoutCancellation(ctx, tx, &next); err != nil {
			return err
		}
	}
	if err := saveSubscription(ctx, tx, acct.ID, next, order.CustomerID, now); err != nil {
		return err
	}
	if current.Status != next.Status {
		// Capture the values: the logs run only after the commit.
		from, to := current.Status, next.Status
		observations.pending = append(observations.pending, func() {
			s.logger.InfoContext(ctx, "billing_subscription_status_changed",
				slog.String("billing_account_id", acct.ID),
				slog.String("provider_subscription_id", order.SubscriptionID),
				slog.String("provider_transaction_id", order.ID),
				slog.String("from", string(from)),
				slog.String("to", string(to)))
		})
	}
	return nil
}

// paymentPeriodIsNewer reports whether the billing period of the payment ends
// after the current period of the subscription, which a replay of an applied
// payment never does.
func paymentPeriodIsNewer(periodEnd *time.Time, current Subscription) bool {
	if periodEnd == nil {
		return false
	}
	return current.CurrentPeriodEnd == nil || periodEnd.After(*current.CurrentPeriodEnd)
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

// providerError maps a Polar failure of a user action to a Connect error.
func providerError(err error, action string) error {
	switch polar.Classify(err) {
	case polar.OutcomeRejected, polar.OutcomeNotFound:
		return failedPrecondition("the payment provider rejected the " + action)
	default:
		return unavailable("the payment provider is unavailable; try again later")
	}
}

// pendingCheckout returns the open checkout of a pending subscription when the
// customer can still pay it. ok is false without an error when Polar confirms
// that the checkout expired, failed or does not exist, so it can be replaced.
func (s *Service) pendingCheckout(ctx context.Context, accountID, checkoutID string) (checkout polar.Checkout, ok bool, err error) {
	current, err := s.polar.GetCheckout(ctx, checkoutID)
	if err != nil {
		if polar.IsNotFound(err) {
			return polar.Checkout{}, false, nil
		}
		s.logger.WarnContext(ctx, "billing_provider_call_failed",
			slog.String("operation", "get_checkout"),
			slog.String("billing_account_id", accountID),
			slog.String("checkout_id", checkoutID),
			slog.String("provider_error_code", polar.ErrorCode(err)),
			slog.Any("error", err))
		return polar.Checkout{}, false, unavailable("the payment provider is unavailable; try again later")
	}
	if current.ID == checkoutID {
		switch current.Status {
		case polar.CheckoutStatusExpired, polar.CheckoutStatusFailed:
			return polar.Checkout{}, false, nil
		case polar.CheckoutStatusConfirmed, polar.CheckoutStatusSucceeded:
			return polar.Checkout{}, false, unavailable("the checkout payment is being confirmed; try again later")
		case polar.CheckoutStatusOpen:
			if current.Payable(s.timestamp()) {
				return s.checkoutOfCurrentCustomer(ctx, accountID, current)
			}
			if !current.ExpiresAt.IsZero() && current.URL != "" {
				// The checkout is past its expiry, but Polar did not change its
				// status yet.
				return polar.Checkout{}, false, nil
			}
		}
	}
	s.logger.WarnContext(ctx, "billing_checkout_unconfirmed",
		slog.String("billing_account_id", accountID),
		slog.String("checkout_id", checkoutID))
	return polar.Checkout{}, false, unavailable("the payment provider is unavailable; try again later")
}

// checkoutOfCurrentCustomer reports whether an open checkout belongs to the
// customer of the billing account. The deletion of a billing account deletes
// the customer, and nobody can pay the checkout of a deleted customer. When a
// later write rolls that deletion back, the checkout still looks open.
func (s *Service) checkoutOfCurrentCustomer(ctx context.Context, accountID string, checkout polar.Checkout) (polar.Checkout, bool, error) {
	customer, err := s.polar.GetCustomer(ctx, accountID)
	switch {
	case polar.IsNotFound(err):
		return polar.Checkout{}, false, nil
	case err != nil:
		s.logger.WarnContext(ctx, "billing_provider_call_failed",
			slog.String("operation", "get_customer"),
			slog.String("billing_account_id", accountID),
			slog.String("provider_error_code", polar.ErrorCode(err)),
			slog.Any("error", err))
		return polar.Checkout{}, false, unavailable("the payment provider is unavailable; try again later")
	}
	return checkout, checkout.CustomerID == customer.ID, nil
}

// CheckoutOwner describes the billing account for its Polar customer.
type CheckoutOwner struct {
	// AccountName is the name of the billing account.
	AccountName string
	// Email returns the email address that receives the receipts. It is a
	// function because only a new checkout needs it.
	Email func(context.Context) (string, error)
}

// StartSubscription returns the checkout of the subscription. tx holds the
// billing account lock. With ACTIVE or PAST_DUE, the call fails with
// already_exists. While PENDING, it reuses a checkout that Polar confirms is
// payable and replaces one that Polar confirms is expired, failed or missing.
// If there is no checkout, it creates the Polar customer of the billing
// account when it does not exist, and then a checkout for the subscription
// product. created reports whether a new checkout was created. A new checkout
// also recomputes the link statuses of the account in tx; a reused one
// changes nothing. The checkout created log waits in observations until the
// caller's transaction commits. now is the handler clock sample taken after
// the account lock; a new checkout and its subscription row use it as their
// local times.
func (s *Service) StartSubscription(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID string, owner CheckoutOwner, now time.Time) (checkout polar.Checkout, sub Subscription, created bool, err error) {
	sub, err = LoadSubscription(ctx, tx, accountID, true)
	if err != nil {
		return polar.Checkout{}, Subscription{}, false, err
	}
	switch sub.Status {
	case SubscriptionActive, SubscriptionPastDue:
		return polar.Checkout{}, Subscription{}, false, alreadyExists("the billing account already has a subscription")
	case SubscriptionPending:
		if sub.CheckoutID != "" {
			open, ok, err := s.pendingCheckout(ctx, accountID, sub.CheckoutID)
			if err != nil {
				return polar.Checkout{}, Subscription{}, false, err
			}
			if ok {
				return open, sub, false, nil
			}
		}
	}
	email, err := owner.Email(ctx)
	if err != nil {
		return polar.Checkout{}, Subscription{}, false, err
	}
	fail := func(operation string, err error) (polar.Checkout, Subscription, bool, error) {
		s.logger.WarnContext(ctx, "billing_provider_call_failed",
			slog.String("operation", operation),
			slog.String("billing_account_id", accountID),
			slog.String("provider_error_code", polar.ErrorCode(err)),
			slog.Any("error", err))
		return polar.Checkout{}, Subscription{}, false, providerError(err, "checkout")
	}
	customer, err := s.polar.EnsureCustomer(ctx, accountID, owner.AccountName, email)
	if err != nil {
		return fail("ensure_customer", err)
	}
	page := s.webOrigin + "/billing/" + accountID
	checkout, err = s.polar.CreateCheckout(ctx, polar.CheckoutRequest{
		ProductID: s.subscriptionProductID, CustomerID: customer.ID, BillingAccountID: accountID,
		SuccessURL: page, ReturnURL: page,
	})
	if err != nil {
		return fail("create_checkout", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO paddle_checkouts (paddle_transaction_id, billing_account_id, create_time)
		VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, checkout.ID, accountID, now); err != nil {
		return polar.Checkout{}, Subscription{}, false, err
	}
	sub = Subscription{Status: SubscriptionPending, CheckoutID: checkout.ID, CustomerID: customer.ID}
	if err := saveSubscription(ctx, tx, accountID, sub, customer.ID, now); err != nil {
		return polar.Checkout{}, Subscription{}, false, err
	}
	// SyncStatuses reads the clock again, so a deadline that passed during
	// the Polar calls applies to this recomputation.
	if err := s.SyncStatuses(ctx, tx, observations, accountID); err != nil {
		return polar.Checkout{}, Subscription{}, false, err
	}
	observations.pending = append(observations.pending, func() {
		s.logger.InfoContext(ctx, "billing_subscription_checkout_created",
			slog.String("billing_account_id", accountID),
			slog.String("checkout_id", checkout.ID))
	})
	return checkout, sub, true, nil
}

// changeSubscription stores the confirmed result of a Polar schedule change
// for the current subscription. tx holds the billing account and subscription
// locks. now is the handler clock sample taken after the account lock; the
// local update uses it, while provider timestamps stay unchanged.
func (s *Service) changeSubscription(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID, operation string, now time.Time, sub Subscription, call func(id string) (polar.Subscription, error)) (Subscription, error) {
	acct, err := lockAccount(ctx, tx, accountID)
	if err != nil {
		return Subscription{}, err
	}
	entity, err := call(sub.ProviderSubscriptionID)
	if err != nil {
		s.logger.WarnContext(ctx, "billing_provider_call_failed",
			slog.String("operation", operation),
			slog.String("billing_account_id", accountID),
			slog.String("provider_subscription_id", sub.ProviderSubscriptionID),
			slog.String("provider_error_code", polar.ErrorCode(err)),
			slog.Any("error", err))
		return Subscription{}, providerError(err, "subscription change")
	}
	status, _ := mapPolarStatus(entity.Status)
	if entity.ID != sub.ProviderSubscriptionID || entity.UpdateTime().IsZero() ||
		(status != SubscriptionActive && status != SubscriptionPastDue) {
		s.logger.WarnContext(ctx, "billing_subscription_change_unconfirmed",
			slog.String("operation", operation),
			slog.String("billing_account_id", accountID),
			slog.String("provider_subscription_id", sub.ProviderSubscriptionID))
		return Subscription{}, unavailable("the payment provider did not confirm the subscription change; try again later")
	}
	applied, err := s.applySubscription(ctx, tx, observations, acct, entity, now)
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
	if !sub.Manageable() || sub.ProviderSubscriptionID == "" {
		return Subscription{}, false, failedPrecondition("the subscription is not active or past due")
	}
	if sub.CancelAtPeriodEnd {
		return sub, false, nil
	}
	sub, err = s.changeSubscription(ctx, tx, observations, accountID, "cancel_subscription", now, sub, func(id string) (polar.Subscription, error) {
		return s.polar.CancelSubscriptionAtPeriodEnd(ctx, id)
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
	if !sub.Manageable() || sub.ProviderSubscriptionID == "" {
		return Subscription{}, false, failedPrecondition("the subscription is not active or past due")
	}
	if !sub.CancelAtPeriodEnd {
		return sub, false, nil
	}
	sub, err = s.changeSubscription(ctx, tx, observations, accountID, "resume_subscription", now, sub, func(id string) (polar.Subscription, error) {
		return s.polar.ResumeSubscription(ctx, id)
	})
	return sub, err == nil, err
}

// AccountClosure contains the subscription ID and credit forfeiture from CloseAccount.
type AccountClosure struct {
	ProviderSubscriptionID string
	ForfeitedUSDMicros     int64
}

// CloseAccount runs the billing part of DeleteBillingAccount in tx, which
// holds the billing account lock. It returns failed_precondition if a
// top-up awaits payment confirmation. It cancels the Polar subscription
// at once (or closes the unpaid first checkout), expires due
// credit, forfeits the remaining usable credit with EXPIRY entries, fails queued automatic top-ups
// and turns automatic top-up off. A failed or unconfirmed cancellation
// leaves the billing account unchanged and returns unavailable (or
// failed_precondition when Polar rejects the cancellation). The caller
// can use the returned details after tx commits.
func (s *Service) CloseAccount(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID string) (AccountClosure, error) {
	now := s.timestamp()
	acct, err := lockAccount(ctx, tx, accountID)
	if err != nil {
		return AccountClosure{}, err
	}
	// A charge runs outside the account lock. Keep the account open while
	// the call is in flight or Polar may still confirm the payment.
	// After timeout, require recorded acceptance to keep deletion blocked.
	var unsettled bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM top_ups
		WHERE billing_account_id = $1 AND (
			status IN ('charging', 'charged', 'unknown')
			OR (status = 'failed' AND failure_reason = 'timed_out' AND provider_accept_time IS NOT NULL)
		))`, accountID).Scan(&unsettled); err != nil {
		return AccountClosure{}, fmt.Errorf("check unsettled top-ups: %w", err)
	}
	if unsettled {
		return AccountClosure{}, failedPrecondition("a top-up payment is still awaiting confirmation")
	}
	sub, err := LoadSubscription(ctx, tx, accountID, true)
	if err != nil {
		return AccountClosure{}, err
	}
	pendingCheckout := sub.Status == SubscriptionPending && sub.ProviderSubscriptionID == "" && sub.CheckoutID != ""
	if pendingCheckout {
		if err := s.checkoutClosable(ctx, accountID, sub.CheckoutID); err != nil {
			return AccountClosure{}, err
		}
	}
	if sub.ProviderSubscriptionID != "" && sub.Status != SubscriptionCanceled {
		if err := s.cancelSubscriptionNow(ctx, tx, observations, acct, sub, now); err != nil {
			return AccountClosure{}, err
		}
	}
	// A top-up that waits for the authentication of the customer has an order
	// that the customer can still pay.
	var payableOrder bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM top_ups WHERE billing_account_id = $1
		AND status = 'failed' AND failure_reason = $2)`, accountID, string(FailureActionRequired)).Scan(&payableOrder); err != nil {
		return AccountClosure{}, fmt.Errorf("check payable top-up orders: %w", err)
	}
	if pendingCheckout || payableOrder {
		if err := s.deleteCustomer(ctx, accountID); err != nil {
			return AccountClosure{}, err
		}
	}
	// The Polar calls above can take long. Sample the clock again, so that a
	// grant that became due while the cancellation was in flight expires with
	// its own EXPIRY entry and billing_credit_expired log below, and is not
	// counted as forfeited. The cutoff never moves back before the first
	// sample, which the cancellation already used.
	if confirmed := s.timestamp(); confirmed.After(now) {
		now = confirmed
	}
	if sub.exists {
		if _, err := tx.Exec(ctx, `UPDATE subscriptions SET status = 'canceled', cancel_at_period_end = false,
				current_period_end = NULL, checkout_transaction_id = NULL, update_time = $2
			WHERE billing_account_id = $1`, accountID, now); err != nil {
			return AccountClosure{}, err
		}
	}
	// Credit that is already due is expired, not forfeited: it writes its
	// EXPIRY entry and billing_credit_expired log, and it stays out of the
	// forfeited amount that the closure reports. Rolling back the
	// transaction rolls back these entries and drops the queued logs.
	if err := s.expireDue(ctx, tx, observations, acct, now); err != nil {
		return AccountClosure{}, err
	}
	rows, err := tx.Query(ctx, `SELECT credit_grant_id::text, remaining_usd_micros FROM credit_grants
		WHERE billing_account_id = $1 AND remaining_usd_micros > 0 ORDER BY expire_time, credit_grant_id FOR UPDATE`, accountID)
	if err != nil {
		return AccountClosure{}, err
	}
	grants, err := pgx.CollectRows(rows, pgx.RowToStructByPos[grantBalance])
	if err != nil {
		return AccountClosure{}, err
	}
	var forfeited int64
	for _, g := range grants {
		if err := s.forfeitGrant(ctx, tx, acct, g, now); err != nil {
			return AccountClosure{}, err
		}
		forfeited += g.Remaining
	}
	if _, err := tx.Exec(ctx, `UPDATE top_ups SET status = 'failed', failure_reason = $2, update_time = $3
		WHERE billing_account_id = $1 AND status = 'pending'`, accountID, string(FailureNoSubscription), now); err != nil {
		return AccountClosure{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE credit_settings SET auto_top_up_enabled = false, update_time = $2
		WHERE billing_account_id = $1`, accountID, now); err != nil {
		return AccountClosure{}, err
	}
	return AccountClosure{
		ProviderSubscriptionID: sub.ProviderSubscriptionID,
		ForfeitedUSDMicros:     forfeited,
	}, nil
}

// cancelSubscriptionNow cancels the Polar subscription of sub at once and
// returns only when the cancellation is confirmed, or when Polar does not know
// the subscription any more, which counts as canceled. tx holds the billing
// account lock.
//
// The cancellation cannot be rolled back, but the transaction around it can:
// a later local write of the deletion may fail after Polar confirmed. The
// local row then still shows the subscription as active, so the retry sends
// the cancellation again. Polar answers that with a rejection, so a
// rejection is checked against the subscription itself (`GET
// /subscriptions/{id}`): a subscription that Polar already shows as canceled
// is the confirmation of the earlier attempt, and the retry completes the
// local deletion once, without a second cancellation and without a second
// forfeiture (the credit is forfeited in the same transaction that finally
// commits). Polar itself is the durable record of the earlier attempt; no
// local marker is needed.
//
// A successful cancellation response must carry the stored subscription ID
// and status `canceled`. A lookup after rejection must carry the same ID and
// a known status. An inconclusive response returns unavailable before local
// changes. A lookup that confirms a non-canceled status preserves the rejection.
func (s *Service) cancelSubscriptionNow(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, sub Subscription, now time.Time) error {
	entity, err := s.polar.RevokeSubscription(ctx, sub.ProviderSubscriptionID)
	switch outcome := polar.Classify(err); outcome {
	case polar.OutcomeOK:
		return s.confirmSubscriptionCanceled(ctx, tx, observations, acct, sub, entity, now, "cancel_subscription_immediately")
	case polar.OutcomeNotFound:
		// Only a 404 that carries the error name of Polar confirms that
		// Polar no longer knows the subscription. An empty, plain-text,
		// unreadable or differently coded 404 can come from a proxy or a wrong
		// route, so it is inconclusive: the deletion fails with unavailable and
		// the owner can retry.
		if code := polar.ErrorCode(err); code != polar.CodeNotFound {
			s.logger.WarnContext(ctx, "billing_provider_call_failed",
				slog.String("operation", "cancel_subscription_immediately"),
				slog.String("billing_account_id", acct.ID),
				slog.String("provider_subscription_id", sub.ProviderSubscriptionID),
				slog.String("provider_error_code", code))
			return unavailable("the payment provider is unavailable; try again later")
		}
		s.logger.WarnContext(ctx, "billing_subscription_missing_at_provider",
			slog.String("billing_account_id", acct.ID),
			slog.String("provider_subscription_id", sub.ProviderSubscriptionID))
		return nil
	default:
		// A 2xx answer without a usable subscription (null or absent data, an
		// empty or undecodable body) is an unconfirmed cancellation, as is a
		// decoded answer that does not confirm it. Polar may have applied the
		// request, so the deletion fails with unavailable before any local
		// write. The log carries neither the error text nor the answer body.
		if outcome == polar.OutcomeUnknown && errors.Is(err, polar.ErrInvalidResponse) {
			s.logger.WarnContext(ctx, "billing_provider_cancel_unconfirmed",
				slog.String("operation", "cancel_subscription_immediately"),
				slog.String("billing_account_id", acct.ID),
				slog.String("provider_subscription_id", sub.ProviderSubscriptionID))
			return unavailable("the payment provider is unavailable; try again later")
		}
		if outcome == polar.OutcomeRejected {
			current, getErr := s.polar.GetSubscription(ctx, sub.ProviderSubscriptionID)
			if getErr != nil {
				s.logger.WarnContext(ctx, "billing_provider_call_failed",
					slog.String("operation", "get_subscription"),
					slog.String("billing_account_id", acct.ID),
					slog.String("provider_subscription_id", sub.ProviderSubscriptionID),
					slog.String("provider_error_code", polar.ErrorCode(getErr)))
				return unavailable("the payment provider is unavailable; try again later")
			}
			status, known := mapPolarStatus(current.Status)
			if current.ID != sub.ProviderSubscriptionID || !known {
				s.logger.WarnContext(ctx, "billing_provider_cancel_unconfirmed",
					slog.String("operation", "get_subscription"),
					slog.String("billing_account_id", acct.ID),
					slog.String("provider_subscription_id", sub.ProviderSubscriptionID))
				return unavailable("the payment provider is unavailable; try again later")
			}
			if status == SubscriptionCanceled {
				if err := s.confirmSubscriptionCanceled(ctx, tx, observations, acct, sub, current, now, "get_subscription"); err != nil {
					return err
				}
				observations.pending = append(observations.pending, func() {
					s.logger.InfoContext(ctx, "billing_subscription_cancellation_reconciled",
						slog.String("billing_account_id", acct.ID),
						slog.String("provider_subscription_id", sub.ProviderSubscriptionID),
						slog.String("provider_error_code", polar.ErrorCode(err)))
				})
				return nil
			}
		}
		s.logger.WarnContext(ctx, "billing_provider_call_failed",
			slog.String("operation", "cancel_subscription_immediately"),
			slog.String("billing_account_id", acct.ID),
			slog.String("provider_subscription_id", sub.ProviderSubscriptionID),
			slog.String("provider_error_code", polar.ErrorCode(err)),
			slog.Any("error", err))
		return providerError(err, "cancellation")
	}
}

// confirmSubscriptionCanceled checks that entity confirms the cancellation of
// sub and stores it. An unconfirmed answer fails with unavailable.
func (s *Service) confirmSubscriptionCanceled(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, sub Subscription, entity polar.Subscription, now time.Time, operation string) error {
	if status, ok := mapPolarStatus(entity.Status); entity.ID != sub.ProviderSubscriptionID || !ok || status != SubscriptionCanceled {
		s.logger.WarnContext(ctx, "billing_provider_cancel_unconfirmed",
			slog.String("operation", operation),
			slog.String("billing_account_id", acct.ID),
			slog.String("provider_subscription_id", sub.ProviderSubscriptionID))
		return unavailable("the payment provider is unavailable; try again later")
	}
	_, err := s.applySubscription(ctx, tx, observations, acct, entity, now)
	return err
}

// checkoutClosable reports whether the open checkout of a first subscription
// can be closed. A checkout whose payment Polar confirms at this moment must
// not be closed: the payer would lose the payment. The webhook then activates
// the subscription, and a retry of the deletion cancels it.
func (s *Service) checkoutClosable(ctx context.Context, accountID, checkoutID string) error {
	current, err := s.polar.GetCheckout(ctx, checkoutID)
	switch {
	case polar.IsNotFound(err):
		return nil
	case err != nil:
		s.logger.WarnContext(ctx, "billing_provider_call_failed",
			slog.String("operation", "get_checkout"),
			slog.String("billing_account_id", accountID),
			slog.String("checkout_id", checkoutID),
			slog.String("provider_error_code", polar.ErrorCode(err)),
			slog.Any("error", err))
		return unavailable("the payment provider is unavailable; try again later")
	}
	if current.ID == checkoutID {
		switch current.Status {
		case polar.CheckoutStatusOpen, polar.CheckoutStatusExpired, polar.CheckoutStatusFailed:
			return nil
		case polar.CheckoutStatusConfirmed, polar.CheckoutStatusSucceeded:
			return failedPrecondition("the checkout payment is being confirmed; try again later")
		}
	}
	s.logger.WarnContext(ctx, "billing_checkout_unconfirmed",
		slog.String("billing_account_id", accountID),
		slog.String("checkout_id", checkoutID))
	return unavailable("the payment provider is unavailable; try again later")
}

// deleteCustomer deletes the Polar customer of a billing account, so that
// nobody can pay its open checkout or its unpaid top-up orders after the
// deletion of the account. Polar has no call that closes a checkout. A
// customer that Polar does not know counts as deleted. The caller changes
// local rows only after the deletion is confirmed.
func (s *Service) deleteCustomer(ctx context.Context, accountID string) error {
	err := s.polar.DeleteCustomer(ctx, accountID)
	switch {
	case err == nil:
		s.logger.InfoContext(ctx, "billing_provider_customer_deleted",
			slog.String("billing_account_id", accountID))
		return nil
	case polar.IsNotFound(err):
		s.logger.WarnContext(ctx, "billing_provider_customer_missing",
			slog.String("billing_account_id", accountID))
		return nil
	}
	s.logger.WarnContext(ctx, "billing_provider_call_failed",
		slog.String("operation", "delete_customer"),
		slog.String("billing_account_id", accountID),
		slog.String("provider_error_code", polar.ErrorCode(err)),
		slog.Any("error", err))
	if polar.Classify(err) == polar.OutcomeNotFound {
		// A 404 without the error name of Polar confirms nothing.
		return unavailable("the payment provider is unavailable; try again later")
	}
	return providerError(err, "deletion")
}

// InvoiceURL returns the Polar invoice link of a purchase of the billing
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
	link, err := s.polar.InvoiceURL(ctx, transactionID)
	if err != nil {
		s.logger.WarnContext(ctx, "billing_provider_call_failed",
			slog.String("operation", "get_invoice"),
			slog.String("billing_account_id", accountID),
			slog.String("provider_transaction_id", transactionID),
			slog.String("provider_error_code", polar.ErrorCode(err)),
			slog.Any("error", err))
		// A request timeout (408) is a transient provider condition, not a
		// statement that the invoice does not exist. polar.Classify keeps
		// treating it as a rejection because write recovery depends on that,
		// so only this read maps it to unavailable.
		var apiErr *polar.APIError
		if errors.Is(err, polar.ErrInvoicePending) || (errors.As(err, &apiErr) && apiErr.Status == http.StatusRequestTimeout) {
			return "", unavailable("the payment provider is unavailable; try again later")
		}
		switch polar.Classify(err) {
		case polar.OutcomeRejected, polar.OutcomeNotFound:
			return "", failedPrecondition("the transaction has no invoice yet")
		default:
			return "", unavailable("the payment provider is unavailable; try again later")
		}
	}
	return link, nil
}
