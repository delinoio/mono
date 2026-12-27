// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
)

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
