// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
)

// AccountClosure contains the subscription ID and credit forfeiture from CloseAccount.
type AccountClosure struct {
	PaddleSubscriptionID string
	ForfeitedUSDMicros   int64
}

// CloseAccount runs the billing part of DeleteBillingAccount in tx, which
// holds the billing account lock. It returns failed_precondition if a
// top-up awaits payment confirmation. It cancels the Paddle subscription
// at once (or cancels the unpaid first checkout transaction), expires due
// credit, forfeits the remaining usable credit with EXPIRY entries, fails queued automatic top-ups
// and turns automatic top-up off. A failed or unconfirmed cancellation
// leaves the billing account unchanged and returns unavailable (or
// failed_precondition when Paddle rejects the cancellation). The caller
// can use the returned details after tx commits.
func (s *Service) CloseAccount(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID string) (AccountClosure, error) {
	now := s.timestamp()
	acct, err := lockAccount(ctx, tx, accountID)
	if err != nil {
		return AccountClosure{}, err
	}
	// A charge runs outside the account lock. Keep the account open while
	// the call is in flight or Paddle may still confirm the payment.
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
	if sub.Status == SubscriptionPending && sub.PaddleSubscriptionID == "" && sub.CheckoutTransactionID != "" {
		if err := s.closePendingCheckout(ctx, accountID, sub.CheckoutTransactionID); err != nil {
			return AccountClosure{}, err
		}
	}
	if sub.PaddleSubscriptionID != "" && sub.Status != SubscriptionCanceled {
		if err := s.cancelSubscriptionNow(ctx, tx, observations, acct, sub, now); err != nil {
			return AccountClosure{}, err
		}
	}
	// The Paddle calls above can take long. Sample the clock again, so that a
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
		PaddleSubscriptionID: sub.PaddleSubscriptionID,
		ForfeitedUSDMicros:   forfeited,
	}, nil
}

// cancelSubscriptionNow cancels the Paddle subscription of sub at once and
// returns only when the cancellation is confirmed, or when Paddle does not know
// the subscription any more, which counts as canceled. tx holds the billing
// account lock.
//
// The cancellation cannot be rolled back, but the transaction around it can:
// a later local write of the deletion may fail after Paddle confirmed. The
// local row then still shows the subscription as active, so the retry sends
// the cancellation again. Paddle can answer that with a rejection, so a
// rejection is checked against the subscription itself (`GET
// /subscriptions/{id}`): a subscription that Paddle already shows as canceled
// is the confirmation of the earlier attempt, and the retry completes the
// local deletion once, without a second cancellation and without a second
// forfeiture (the credit is forfeited in the same transaction that finally
// commits). Paddle itself is the durable record of the earlier attempt; no
// local marker is needed.
//
// A successful cancellation response must carry the stored subscription ID
// and status `canceled`. A lookup after rejection must carry the same ID and
// a known status. An inconclusive response returns unavailable before local
// changes. A lookup that confirms a non-canceled status preserves the rejection.
func (s *Service) cancelSubscriptionNow(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, sub Subscription, now time.Time) error {
	entity, err := s.paddle.CancelSubscription(ctx, sub.PaddleSubscriptionID, paddle.EffectiveImmediately)
	switch outcome := paddle.Classify(err); outcome {
	case paddle.OutcomeOK:
		return s.confirmSubscriptionCanceled(ctx, tx, observations, acct, sub, entity, now, "cancel_subscription_immediately")
	case paddle.OutcomeNotFound:
		// Only a 404 that carries Paddle's not_found error code confirms that
		// Paddle no longer knows the subscription. An empty, plain-text,
		// unreadable or differently coded 404 can come from a proxy or a wrong
		// route, so it is inconclusive: the deletion fails with unavailable and
		// the owner can retry.
		if code := paddle.ErrorCode(err); code != paddle.CodeNotFound {
			s.logger.WarnContext(ctx, "billing_paddle_call_failed",
				slog.String("operation", "cancel_subscription_immediately"),
				slog.String("billing_account_id", acct.ID),
				slog.String("paddle_subscription_id", sub.PaddleSubscriptionID),
				slog.String("paddle_error_code", code))
			return unavailable("the payment provider is unavailable; try again later")
		}
		s.logger.WarnContext(ctx, "billing_subscription_missing_at_paddle",
			slog.String("billing_account_id", acct.ID),
			slog.String("paddle_subscription_id", sub.PaddleSubscriptionID))
		return nil
	default:
		// A 2xx answer without a usable subscription (null or absent data, an
		// empty or undecodable body) is an unconfirmed cancellation, as is a
		// decoded answer that does not confirm it. Paddle may have applied the
		// request, so the deletion fails with unavailable before any local
		// write. The log carries neither the error text nor the answer body.
		if outcome == paddle.OutcomeUnknown && errors.Is(err, paddle.ErrInvalidResponse) {
			s.logger.WarnContext(ctx, "billing_paddle_cancel_unconfirmed",
				slog.String("operation", "cancel_subscription_immediately"),
				slog.String("billing_account_id", acct.ID),
				slog.String("paddle_subscription_id", sub.PaddleSubscriptionID))
			return unavailable("the payment provider is unavailable; try again later")
		}
		if outcome == paddle.OutcomeRejected {
			current, getErr := s.paddle.GetSubscription(ctx, sub.PaddleSubscriptionID)
			if getErr != nil {
				s.logger.WarnContext(ctx, "billing_paddle_call_failed",
					slog.String("operation", "get_subscription"),
					slog.String("billing_account_id", acct.ID),
					slog.String("paddle_subscription_id", sub.PaddleSubscriptionID),
					slog.String("paddle_error_code", paddle.ErrorCode(getErr)))
				return unavailable("the payment provider is unavailable; try again later")
			}
			status, known := mapPaddleStatus(current.Status)
			if current.ID != sub.PaddleSubscriptionID || !known {
				s.logger.WarnContext(ctx, "billing_paddle_cancel_unconfirmed",
					slog.String("operation", "get_subscription"),
					slog.String("billing_account_id", acct.ID),
					slog.String("paddle_subscription_id", sub.PaddleSubscriptionID))
				return unavailable("the payment provider is unavailable; try again later")
			}
			if status == SubscriptionCanceled {
				if err := s.confirmSubscriptionCanceled(ctx, tx, observations, acct, sub, current, now, "get_subscription"); err != nil {
					return err
				}
				observations.pending = append(observations.pending, func() {
					s.logger.InfoContext(ctx, "billing_subscription_cancellation_reconciled",
						slog.String("billing_account_id", acct.ID),
						slog.String("paddle_subscription_id", sub.PaddleSubscriptionID),
						slog.String("paddle_error_code", paddle.ErrorCode(err)))
				})
				return nil
			}
		}
		s.logger.WarnContext(ctx, "billing_paddle_call_failed",
			slog.String("operation", "cancel_subscription_immediately"),
			slog.String("billing_account_id", acct.ID),
			slog.String("paddle_subscription_id", sub.PaddleSubscriptionID),
			slog.String("paddle_error_code", paddle.ErrorCode(err)),
			slog.Any("error", err))
		return paddleError(err, "cancellation")
	}
}

// confirmSubscriptionCanceled checks that entity confirms the cancellation of
// sub and stores it. An unconfirmed answer fails with unavailable.
func (s *Service) confirmSubscriptionCanceled(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, sub Subscription, entity paddle.Subscription, now time.Time, operation string) error {
	if status, ok := mapPaddleStatus(entity.Status); entity.ID != sub.PaddleSubscriptionID || !ok || status != SubscriptionCanceled {
		s.logger.WarnContext(ctx, "billing_paddle_cancel_unconfirmed",
			slog.String("operation", operation),
			slog.String("billing_account_id", acct.ID),
			slog.String("paddle_subscription_id", sub.PaddleSubscriptionID))
		return unavailable("the payment provider is unavailable; try again later")
	}
	_, err := s.applyPaddleSubscription(ctx, tx, observations, acct, entity, now)
	return err
}

// closePendingCheckout makes the open checkout transaction of a first
// subscription unable to collect payment. A pending checkout has no Paddle
// subscription, so the subscription cancellation never reaches it, and a
// payment after the deletion would charge the payer for a subscription that
// accounts-api ignores (see billing_subscription_of_deleted_account).
//
// Paddle cancels a transaction that is not completed. A transaction that
// Paddle no longer knows counts as closed, like a missing subscription. A
// rejection prompts a lookup. A 404 with Paddle's not_found code or a matching
// canceled transaction confirms closure. An ambiguous 404 returns unavailable.
// A matching transaction with a known non-canceled status preserves the
// rejection. If the payment completed meanwhile, a retry cancels the
// subscription once the webhook arrives. Other lookup errors and inconclusive
// responses return unavailable. The caller changes local rows only after
// closure succeeds.
func (s *Service) closePendingCheckout(ctx context.Context, accountID, transactionID string) error {
	entity, err := s.paddle.CancelTransaction(ctx, transactionID)
	outcome := paddle.Classify(err)
	if code := paddle.ErrorCode(err); outcome == paddle.OutcomeNotFound && code != paddle.CodeNotFound {
		s.logger.WarnContext(ctx, "billing_paddle_call_failed",
			slog.String("operation", "cancel_checkout_transaction"),
			slog.String("billing_account_id", accountID),
			slog.String("paddle_transaction_id", transactionID),
			slog.String("paddle_error_code", code))
		return unavailable("the payment provider is unavailable; try again later")
	}
	if outcome == paddle.OutcomeRejected {
		current, getErr := s.paddle.GetTransaction(ctx, transactionID)
		switch {
		case paddle.Classify(getErr) == paddle.OutcomeNotFound && paddle.ErrorCode(getErr) == paddle.CodeNotFound:
			outcome = paddle.OutcomeNotFound
		case getErr != nil:
			s.logger.WarnContext(ctx, "billing_paddle_call_failed",
				slog.String("operation", "get_checkout_transaction"),
				slog.String("billing_account_id", accountID),
				slog.String("paddle_transaction_id", transactionID),
				slog.String("paddle_error_code", paddle.ErrorCode(getErr)))
			return unavailable("the payment provider is unavailable; try again later")
		case current.ID != transactionID || !isKnownCheckoutStatus(current.Status):
			s.logger.WarnContext(ctx, "billing_paddle_cancel_unconfirmed",
				slog.String("operation", "get_checkout_transaction"),
				slog.String("billing_account_id", accountID),
				slog.String("paddle_transaction_id", transactionID))
			return unavailable("the payment provider is unavailable; try again later")
		case current.Status == paddle.TransactionStatusCanceled:
			s.logger.InfoContext(ctx, "billing_checkout_transaction_already_canceled",
				slog.String("billing_account_id", accountID),
				slog.String("paddle_transaction_id", transactionID))
			return nil
		}
	}
	switch outcome {
	case paddle.OutcomeOK:
		if entity.ID != transactionID || entity.Status != paddle.TransactionStatusCanceled {
			s.logger.WarnContext(ctx, "billing_paddle_cancel_unconfirmed",
				slog.String("operation", "cancel_checkout_transaction"),
				slog.String("billing_account_id", accountID),
				slog.String("paddle_transaction_id", transactionID))
			return unavailable("the payment provider is unavailable; try again later")
		}
		s.logger.InfoContext(ctx, "billing_checkout_transaction_canceled",
			slog.String("billing_account_id", accountID),
			slog.String("paddle_transaction_id", transactionID))
		return nil
	case paddle.OutcomeNotFound:
		s.logger.WarnContext(ctx, "billing_checkout_transaction_missing_at_paddle",
			slog.String("billing_account_id", accountID),
			slog.String("paddle_transaction_id", transactionID))
		return nil
	default:
		s.logger.WarnContext(ctx, "billing_paddle_call_failed",
			slog.String("operation", "cancel_checkout_transaction"),
			slog.String("billing_account_id", accountID),
			slog.String("paddle_transaction_id", transactionID),
			slog.String("paddle_error_code", paddle.ErrorCode(err)),
			slog.Any("error", err))
		return paddleError(err, "cancellation")
	}
}

func isKnownCheckoutStatus(status string) bool {
	switch status {
	case paddle.TransactionStatusDraft, paddle.TransactionStatusReady, paddle.TransactionStatusBilled,
		paddle.TransactionStatusPaid, paddle.TransactionStatusCompleted, paddle.TransactionStatusCanceled,
		paddle.TransactionStatusPastDue:
		return true
	default:
		return false
	}
}
