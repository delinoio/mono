// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
)

// Top-up timing.
const (
	// TopUpIdempotencyWindow is how long a manual top-up key returns the
	// first result.
	TopUpIdempotencyWindow = 24 * time.Hour
	// TopUpTimeout is how long a top-up may wait for its verified payment
	// webhook. After it, the top-up fails as timed out; a webhook that
	// arrives later still adds the credit.
	TopUpTimeout = time.Hour
	// providerCallTimeout bounds the Polar calls of one top-up. The calls can
	// continue if the caller disconnects or the worker shuts down. The client
	// must not end the charge earlier, so both use the same limit.
	providerCallTimeout = polar.ChargeTimeout
	// topUpOutcomeTimeout bounds the transaction that records the outcome
	// of one Polar call. It starts after the call returned, so a call that
	// used its whole budget (a timeout) still leaves this time for the
	// billing account lock and the write: the unknown result must not be
	// lost to a deadline that the call already spent.
	topUpOutcomeTimeout = 10 * time.Second
	// ManualTopUpDrainTimeout bounds the shutdown wait for the manual
	// top-ups that were admitted before the drain: the Polar call plus the
	// outcome transaction. The time that the creating transaction still needs
	// is small, because the server cancels its request context first.
	ManualTopUpDrainTimeout = providerCallTimeout + topUpOutcomeTimeout
	// autoTopUpBudget limits new claims in one run. A committed claim can
	// still spend up to providerCallTimeout plus topUpOutcomeTimeout.
	autoTopUpBudget = 30 * time.Second
)

// TopUpIntent tells CreateTopUp whether a request may start a charge.
type TopUpIntent int

const (
	// TopUpNewCharge replays the stored top-up of the key, or records and
	// charges a new one when the replay window holds none.
	TopUpNewCharge TopUpIntent = iota
	// TopUpReplayOnly replays the stored top-up of the key and never records
	// or charges a new one. A retry sends it: the replay window is measured
	// when the request arrives, so a retry that the caller sent in time can
	// arrive after it.
	TopUpReplayOnly
)

// replayNotAvailable is the error of a replay-only request without a stored
// top-up inside the replay window. The detail tells it from a missing billing
// account, which is not_found too. It must not be failed_precondition, which
// tells the caller that the charge of its request was rejected.
func replayNotAvailable() error {
	err := connect.NewError(connect.CodeNotFound,
		errors.New("there is no top-up to replay for this idempotency_key; no charge was started"))
	detail, derr := connect.NewErrorDetail(&accountsv1.TopUpReplayRejection{
		Reason: accountsv1.TopUpReplayRejectionReason_TOP_UP_REPLAY_REJECTION_REASON_NOT_AVAILABLE,
	})
	if derr != nil {
		return derr
	}
	err.AddDetail(detail)
	return err
}

// topUp is a top-up row.
type topUp struct {
	ID                     string
	BillingAccountID       string
	Kind                   TopUpKind
	Amount                 int64
	Status                 TopUpStatus
	ProviderSubscriptionID string
	CreateTime             time.Time
	// FailureReason is the reason of a failed top-up, or empty.
	FailureReason FailureReason
	// ProviderAcceptTime is when Polar accepted the charge, or nil without
	// evidence of acceptance. A timeout keeps it, so it tells an accepted
	// charge that timed out from one whose result stayed unknown.
	ProviderAcceptTime *time.Time
	// OrderID is the Polar order of the charge, or empty before the order
	// exists.
	OrderID string
	// CustomerID is the Polar customer to charge. It comes from the
	// subscription, not from the top-up row.
	CustomerID string
}

const topUpColumns = `top_up_id::text, billing_account_id::text, kind, amount_usd_micros, status,
	COALESCE(paddle_subscription_id, ''), create_time, COALESCE(failure_reason, ''), provider_accept_time, COALESCE(provider_order_id, '')`

func scanTopUp(row pgx.Row) (topUp, error) {
	var t topUp
	err := row.Scan(&t.ID, &t.BillingAccountID, &t.Kind, &t.Amount, &t.Status, &t.ProviderSubscriptionID, &t.CreateTime,
		&t.FailureReason, &t.ProviderAcceptTime, &t.OrderID)
	return t, err
}

// open reports whether the top-up still waits for its result.
func (t topUp) open() bool {
	switch t.Status {
	case TopUpPending, TopUpCharging, TopUpCharged, TopUpUnknown:
		return true
	default:
		return false
	}
}

// ValidateTopUpAmount applies the manual top-up limits: $25 to $10,000 in
// whole cents.
func ValidateTopUpAmount(amount int64) error {
	if amount < MinTopUpUSDMicros || amount > MaxTopUpUSDMicros || !WholeCents(amount) {
		return invalidArgument("amount_usd_micros must be 25,000 to 10,000,000 credits in multiples of 10")
	}
	return nil
}

// queuedAutoTopUp contains the queue-time fields of the inserted top-up.
type queuedAutoTopUp struct {
	accountID   string
	id          string
	amount      int64
	balance     int64
	monthToDate int64
}

// queueAutoTopUp queues an automatic top-up after a usage deduction left the
// balance below the threshold, unless one is in flight, the subscription
// cannot be charged or the monthly cap does not allow it.
func (s *Service) queueAutoTopUp(ctx context.Context, tx pgx.Tx, acct *accountState, st Settings, now time.Time) (*queuedAutoTopUp, error) {
	skip := func(reason string) (*queuedAutoTopUp, error) {
		s.logger.InfoContext(ctx, "billing_auto_top_up_skipped",
			slog.String("billing_account_id", acct.ID),
			slog.String("reason", reason),
			slog.Int64("balance_usd_micros", acct.Balance))
		return nil, nil
	}
	sub, err := LoadSubscription(ctx, tx, acct.ID, false)
	if err != nil {
		return nil, err
	}
	if sub.ProviderSubscriptionID == "" || !sub.Manageable() {
		return skip("no_subscription")
	}
	if disputed, err := hasOpenDispute(ctx, tx, acct.ID); err != nil {
		return nil, err
	} else if disputed {
		return skip("open_dispute")
	}
	var inFlight bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM top_ups WHERE billing_account_id = $1 AND kind = 'auto'
		AND status IN ('pending', 'charging', 'charged', 'unknown'))`, acct.ID).Scan(&inFlight); err != nil {
		return nil, err
	}
	if inFlight {
		return skip("in_flight")
	}
	mtd, err := MonthToDate(ctx, tx, acct.ID, now)
	if err != nil {
		return nil, err
	}
	if !capAllows(mtd, st.AutoAmount, st.AutoCap) {
		return skip("monthly_cap")
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	// cap_time starts at the queue time; the claim moves it to the claim time.
	if _, err := tx.Exec(ctx, `INSERT INTO top_ups (top_up_id, billing_account_id, kind, amount_usd_micros, status,
			paddle_subscription_id, create_time, update_time, cap_time)
		VALUES ($1, $2, 'auto', $3, 'pending', $4, $5, $5, $5)`, id, acct.ID, st.AutoAmount, sub.ProviderSubscriptionID, now); err != nil {
		return nil, err
	}
	return &queuedAutoTopUp{
		accountID: acct.ID, id: id, amount: st.AutoAmount, balance: acct.Balance, monthToDate: mtd,
	}, nil
}

// CreateTopUp runs a manual top-up. authorize runs first in the transaction
// that records the top-up; it checks the caller's role and locks the billing
// account. created runs in the same transaction when a new top-up is
// recorded (not for a repeated key). committed, when set, runs once that
// transaction has committed, before the Polar charge, so a caller logs the
// events of created only for a recorded top-up. The Polar charge runs after
// that transaction commits, so a concurrent retry with the same key finds the
// recorded top-up and charges nothing again. CreateTopUp registers with
// DrainManualTopUps first and returns an unavailable error once that drain
// has started.
//
// With TopUpReplayOnly, a request without a stored top-up in the window fails
// with not_found and a TopUpReplayRejection detail. It records and charges
// nothing.
//
// paymentURL is set when the bank wants the customer to authenticate the
// payment. The top-up then has no charge yet, and the customer pays it on that
// page; the payment webhook adds the credit. The link signs the customer in to
// the Polar customer portal, so only an authorized caller may get it, and it
// must never be logged. A repeated key returns a new link.
func (s *Service) CreateTopUp(ctx context.Context, accountID, actorUserID, key string, amount int64, intent TopUpIntent, authorize func(pgx.Tx) error, created func(pgx.Tx, string) error, committed func()) (paymentURL string, err error) {
	if err := ValidateTopUpAmount(amount); err != nil {
		return "", err
	}
	// Register before the creating transaction can commit, so that a drain
	// that starts afterwards waits for the charge of a committed row. The
	// HTTP server does not join its handlers when its drain deadline expires.
	release, err := s.admitManualTopUp()
	if err != nil {
		return "", err
	}
	defer release()
	// A retry that starts inside the replay window stays eligible during the lock wait.
	requestTime := s.timestamp()
	var t topUp
	var existing, replayMissed bool
	err = s.db.InTx(ctx, func(tx pgx.Tx) error {
		if err := authorize(tx); err != nil {
			return err
		}
		if _, err := lockAccount(ctx, tx, accountID); err != nil {
			return err
		}
		// Select the earliest eligible row: a request that waited for the lock
		// must not bind to a later reuse of the key committed after its window.
		row := tx.QueryRow(ctx, `SELECT `+topUpColumns+` FROM top_ups
			WHERE billing_account_id = $1 AND idempotency_key = $2 AND create_time > $3
			ORDER BY create_time ASC LIMIT 1`, accountID, key, requestTime.Add(-TopUpIdempotencyWindow))
		var err error
		t, err = scanTopUp(row)
		if err == nil {
			existing = true
			if t.Amount != amount {
				return invalidArgument("idempotency_key was used with another amount")
			}
			if t.FailureReason != FailureActionRequired {
				return nil
			}
			sub, err := LoadSubscription(ctx, tx, accountID, false)
			t.CustomerID = sub.CustomerID
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		// Decide before the checks of a new charge: a replay that finds
		// nothing answers the same whatever the subscription status.
		if intent == TopUpReplayOnly {
			replayMissed = true
			return replayNotAvailable()
		}
		sub, err := LoadSubscription(ctx, tx, accountID, false)
		if err != nil {
			return err
		}
		if sub.Status != SubscriptionActive || sub.ProviderSubscriptionID == "" {
			return failedPrecondition("the subscription is not active")
		}
		if disputed, err := hasOpenDispute(ctx, tx, accountID); err != nil {
			return err
		} else if disputed {
			return failedPrecondition("a payment on the billing account is disputed; you can top up after the dispute is decided")
		}
		id, err := newID()
		if err != nil {
			return err
		}
		recordedAt := s.timestamp()
		t = topUp{ID: id, BillingAccountID: accountID, Kind: TopUpManual, Amount: amount, Status: TopUpCharging,
			ProviderSubscriptionID: sub.ProviderSubscriptionID, CreateTime: recordedAt, CustomerID: sub.CustomerID}
		if _, err := tx.Exec(ctx, `INSERT INTO top_ups (top_up_id, billing_account_id, kind, idempotency_key, actor_user_id,
				amount_usd_micros, status, paddle_subscription_id, create_time, update_time)
			VALUES ($1, $2, 'manual', $3, $4, $5, 'charging', $6, $7, $7)`,
			id, accountID, key, actorUserID, amount, sub.ProviderSubscriptionID, recordedAt); err != nil {
			return err
		}
		if created != nil {
			return created(tx, id)
		}
		return nil
	})
	if err != nil {
		if replayMissed {
			s.logger.InfoContext(ctx, "billing_top_up_replay_unavailable",
				slog.String("billing_account_id", accountID),
				slog.Int64("amount_usd_micros", amount))
		}
		return "", err
	}
	if committed != nil {
		committed()
	}
	if existing {
		s.logger.InfoContext(ctx, "billing_top_up_repeated",
			slog.String("billing_account_id", accountID),
			slog.String("top_up_id", t.ID),
			slog.String("status", string(t.Status)))
		switch t.Status {
		case TopUpCharged, TopUpCompleted:
			return "", nil
		case TopUpFailed:
			switch t.FailureReason {
			case FailureActionRequired:
				return s.topUpPaymentURL(ctx, t)
			case FailureTimedOut:
				// A timeout also fails a top-up that Polar accepted; the
				// payment webhook may still add its credit. The recorded
				// acceptance tells it from a charge whose result stayed
				// unknown (or a legacy row without that evidence), which keeps
				// the caller waiting. Every other reason is a provider
				// rejection or a failed payment.
				if t.ProviderAcceptTime != nil {
					return "", nil
				}
				return "", unavailable("the result of the first request with this idempotency_key is not known yet; try again later")
			}
			return "", failedPrecondition("the payment provider rejected the top-up")
		default:
			return "", unavailable("the result of the first request with this idempotency_key is not known yet; try again later")
		}
	}
	result, err := s.charge(ctx, t)
	switch {
	case err != nil:
		return "", err
	case result.Outcome == polar.OutcomeOK:
		return "", nil
	case result.Code == polar.CodePaymentActionRequired:
		t.OrderID, t.CustomerID = result.OrderID, result.CustomerID
		return s.topUpPaymentURL(ctx, t)
	case result.Outcome == polar.OutcomeRejected, result.Outcome == polar.OutcomeNotFound:
		return "", failedPrecondition("the payment provider rejected the top-up")
	default:
		return "", unavailable("the payment provider is unavailable; try again later")
	}
}

// topUpPaymentURL returns the page where the customer authenticates the
// payment of a manual top-up. A failure returns unavailable: a retry with the
// same idempotency key asks for the link again and charges nothing.
func (s *Service) topUpPaymentURL(ctx context.Context, t topUp) (string, error) {
	link, err := s.polar.OrderPaymentURL(ctx, t.CustomerID, t.OrderID)
	if err != nil {
		s.logger.WarnContext(ctx, "billing_provider_call_failed",
			slog.String("operation", "create_customer_session"),
			slog.String("billing_account_id", t.BillingAccountID),
			slog.String("top_up_id", t.ID),
			slog.String("provider_error_code", polar.ErrorCode(err)),
			slog.Any("error", err))
		return "", unavailable("the payment provider is unavailable; try again later")
	}
	return link, nil
}

// failureReason maps a rejected charge to its reason.
func failureReason(outcome polar.Outcome, code string) FailureReason {
	switch {
	case outcome == polar.OutcomeNotFound:
		return FailureNoSubscription
	case code == polar.CodePaymentActionRequired:
		return FailureActionRequired
	case code == polar.CodePaymentFailed:
		return FailureDeclined
	default:
		return FailureRejected
	}
}

// outcomeLabel is the metric label of a Polar outcome.
func outcomeLabel(o polar.Outcome) string {
	switch o {
	case polar.OutcomeOK:
		return "accepted"
	case polar.OutcomeRejected:
		return "rejected"
	case polar.OutcomeNotFound:
		return "not_found"
	case polar.OutcomeNotApplied:
		return "not_applied"
	default:
		return "unknown"
	}
}

// classifyCharge returns the outcome of the call that charges an order. Only
// an answer that proves that nothing was charged is a rejection. These answers
// leave the result unknown, so the top-up waits for the webhook or the timeout:
//
//   - CodeOrderNotDraft: an earlier attempt charges or charged the order.
//   - A request timeout (408), which can follow a charge.
//   - A 404 without the error name of Polar (an undecodable body, a gateway or
//     proxy answer, another route error).
func classifyCharge(err error) polar.Outcome {
	outcome := polar.Classify(err)
	var apiErr *polar.APIError
	switch {
	case polar.ErrorCode(err) == polar.CodeOrderNotDraft,
		errors.As(err, &apiErr) && apiErr.Status == http.StatusRequestTimeout,
		outcome == polar.OutcomeNotFound && !polar.IsNotFound(err):
		return polar.OutcomeUnknown
	}
	return outcome
}

// chargeResult is the result of charge.
type chargeResult struct {
	Outcome    polar.Outcome
	Code       string
	OrderID    string
	CustomerID string
}

// chargeOrder creates the draft order of a top-up, records its ID and charges
// it. A draft order charges nothing, so a failure before the last call leaves
// the top-up not applied, also when an answer was lost.
func (s *Service) chargeOrder(ctx context.Context, t topUp, cents int64) (chargeResult, error) {
	result := chargeResult{CustomerID: t.CustomerID}
	notCharged := func(err error) (chargeResult, error) {
		result.Outcome, result.Code = polar.Classify(err), polar.ErrorCode(err)
		if result.Outcome != polar.OutcomeRejected && !polar.IsNotFound(err) {
			result.Outcome = polar.OutcomeNotApplied
		}
		return result, err
	}
	if result.CustomerID == "" {
		customer, err := s.polar.GetCustomer(ctx, t.BillingAccountID)
		if err != nil {
			return notCharged(err)
		}
		result.CustomerID = customer.ID
	}
	order, err := s.polar.CreateDraftOrder(ctx, polar.Charge{
		CustomerID:  result.CustomerID,
		ProductID:   s.topUpProductID,
		AmountCents: cents,
		Description: "Delino prepaid credit top-up",
		Metadata: polar.Metadata{
			polar.MetadataTopUpID:          t.ID,
			polar.MetadataBillingAccountID: t.BillingAccountID,
		},
	})
	if err != nil {
		return notCharged(err)
	}
	result.OrderID = order.ID
	// Record the order before the charge, so that a charge whose answer is lost
	// can be checked later.
	if _, err := s.db.Pool.Exec(ctx, `UPDATE top_ups SET provider_order_id = $2 WHERE top_up_id = $1`, t.ID, order.ID); err != nil {
		return notCharged(fmt.Errorf("record top-up order: %w", err))
	}
	_, err = s.polar.FinalizeOrder(ctx, order.ID)
	result.Outcome, result.Code = classifyCharge(err), polar.ErrorCode(err)
	return result, err
}

// charge charges a top-up in status charging at Polar and attempts to record
// the outcome: accepted (charged; the credit follows with the webhook),
// rejected (failed), not applied (a manual top-up is removed so the key can
// be retried; an automatic one fails without counting) or unknown (the
// webhook or the timeout decides).
func (s *Service) charge(ctx context.Context, t topUp) (chargeResult, error) {
	// Two independent deadlines, both without the caller's cancellation:
	// one for the Polar calls and a fresh one for the outcome transaction.
	callCtx, cancelCall := context.WithTimeout(context.WithoutCancel(ctx), s.providerCallTimeout)
	defer cancelCall()
	cents, ok := MicrosToCents(t.Amount)
	if !ok {
		return chargeResult{Outcome: polar.OutcomeNotApplied}, fmt.Errorf("top-up %s amount is not whole cents", t.ID)
	}
	start := time.Now()
	result, callErr := s.chargeOrder(callCtx, t, cents)
	outcome, code := result.Outcome, result.Code
	s.metrics.TopUpAttempt(string(t.Kind), outcomeLabel(outcome))
	attrs := []slog.Attr{
		slog.String("billing_account_id", t.BillingAccountID),
		slog.String("top_up_id", t.ID),
		slog.String("kind", string(t.Kind)),
		slog.Int64("amount_usd_micros", t.Amount),
		slog.String("provider_subscription_id", t.ProviderSubscriptionID),
		slog.String("provider_transaction_id", result.OrderID),
		slog.String("outcome", outcomeLabel(outcome)),
		slog.String("provider_error_code", code),
		slog.Int64("duration_ms", time.Since(start).Milliseconds()),
	}
	if callErr != nil {
		attrs = append(attrs, slog.Any("error", callErr))
	}
	s.logger.LogAttrs(callCtx, slog.LevelInfo, "billing_top_up_charge", attrs...)

	// The outcome deadline starts here, after the call returned, so a call
	// that used its whole budget leaves the full outcome time.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.outcomeTimeout)
	defer cancel()
	err := s.InObservedTx(ctx, func(tx pgx.Tx, observations *TxObservations) error {
		now := s.timestamp()
		acct, err := lockAccount(ctx, tx, t.BillingAccountID)
		if err != nil {
			return err
		}
		switch outcome {
		case polar.OutcomeOK:
			// provider_accept_time records that Polar accepted the charge. A
			// later timeout fails the top-up but keeps it, so a repeated
			// manual top-up key still knows the charge was accepted.
			_, err = tx.Exec(ctx, `UPDATE top_ups SET status = 'charged', provider_accept_time = $2, update_time = $2
				WHERE top_up_id = $1 AND status = 'charging'`, t.ID, now)
			return err
		case polar.OutcomeUnknown:
			_, err = tx.Exec(ctx, `UPDATE top_ups SET status = 'unknown', update_time = $2
				WHERE top_up_id = $1 AND status = 'charging'`, t.ID, now)
			return err
		case polar.OutcomeNotApplied:
			if t.Kind == TopUpManual {
				_, err = tx.Exec(ctx, `DELETE FROM top_ups WHERE top_up_id = $1 AND status = 'charging'`, t.ID)
				return err
			}
			return s.failTopUp(ctx, tx, observations, acct, t.ID, FailureNotApplied, now)
		default:
			return s.failTopUp(ctx, tx, observations, acct, t.ID, failureReason(outcome, code), now)
		}
	})
	return result, err
}

// failTopUp marks an open top-up failed in tx, which holds the billing
// account lock. A top-up that already finished stays unchanged, so the
// synchronous result of the charge and a payment webhook never count one
// failure twice. A failed automatic top-up emails the owners and admins,
// counts toward the shutoff unless nothing was charged, and turns automatic
// top-up off after the second failure in a row. A manual top-up emails them
// after a verified payment failure. A rejection in the response reaches the
// caller, and a timeout leaves the payment outcome unresolved.
func (s *Service) failTopUp(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, topUpID string, reason FailureReason, now time.Time) error {
	row := tx.QueryRow(ctx, `SELECT `+topUpColumns+` FROM top_ups WHERE top_up_id = $1 FOR UPDATE`, topUpID)
	t, err := scanTopUp(row)
	if err != nil {
		return err
	}
	if !t.open() {
		return nil
	}
	// Older releases recorded acceptance of a charged top-up in
	// update_time. Preserve that evidence before writing the timeout.
	if _, err := tx.Exec(ctx, `UPDATE top_ups SET status = 'failed', failure_reason = $2, update_time = $3,
			provider_accept_time = CASE WHEN $2 = 'timed_out' AND status = 'charged'
				THEN COALESCE(provider_accept_time, update_time) ELSE provider_accept_time END
		WHERE top_up_id = $1`, topUpID, string(reason), now); err != nil {
		return err
	}
	result := "failed"
	if reason == FailureTimedOut {
		result = "timed_out"
	}
	observations.pending = append(observations.pending, func() {
		s.metrics.TopUpResult(string(t.Kind), result)
		s.logger.WarnContext(ctx, "billing_top_up_failed",
			slog.String("billing_account_id", acct.ID),
			slog.String("top_up_id", t.ID),
			slog.String("kind", string(t.Kind)),
			slog.String("reason", string(reason)),
			slog.String("previous_status", string(t.Status)),
			slog.Int64("amount_usd_micros", t.Amount))
	})

	if t.Kind == TopUpManual {
		if reason != FailurePaymentFailed {
			return nil
		}
		return s.enqueueTopUpFailure(ctx, tx, observations, t, reason, now)
	}
	if !reason.CountsAsFailure() {
		return nil
	}
	if err := ensureSettings(ctx, tx, acct.ID, now); err != nil {
		return err
	}
	st, err := loadSettings(ctx, tx, acct.ID)
	if err != nil {
		return err
	}
	count, turnOff := nextFailureState(st.ConsecutiveFailures, st.AutoEnabled)
	if _, err := tx.Exec(ctx, `UPDATE credit_settings SET auto_top_up_consecutive_failures = $2,
			auto_top_up_enabled = auto_top_up_enabled AND NOT $3, update_time = $4
		WHERE billing_account_id = $1`, acct.ID, count, turnOff, now); err != nil {
		return err
	}
	if err := s.enqueueTopUpFailure(ctx, tx, observations, t, reason, now); err != nil {
		return err
	}
	if !turnOff {
		return nil
	}
	observations.pending = append(observations.pending, func() {
		s.metrics.AutoTopUpDisabled()
		s.logger.WarnContext(ctx, "billing_auto_top_up_disabled",
			slog.String("billing_account_id", acct.ID),
			slog.String("top_up_id", t.ID),
			slog.Int("consecutive_failures", int(count)))
	})
	return s.enqueue(ctx, tx, observations, acct.ID, NotifyAutoTopUpDisabled, "auto_top_up_disabled/"+t.ID, map[string]string{
		notifyDetailAmount: fmt.Sprint(t.Amount),
	}, now)
}

// completeTopUp marks a top-up completed after its verified payment webhook
// added the credit. A successful automatic top-up resets the failure count,
// also when it had failed by timeout before the webhook arrived.
func (s *Service) completeTopUp(ctx context.Context, tx pgx.Tx, observations *TxObservations, t topUp, transactionID string, now time.Time) error {
	if t.Status == TopUpCompleted {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE top_ups SET status = 'completed', failure_reason = NULL, paddle_transaction_id = $2, update_time = $3
		WHERE top_up_id = $1`, t.ID, transactionID, now); err != nil {
		return err
	}
	if t.Kind == TopUpAuto {
		if _, err := tx.Exec(ctx, `UPDATE credit_settings SET auto_top_up_consecutive_failures = 0, update_time = $2
			WHERE billing_account_id = $1`, t.BillingAccountID, now); err != nil {
			return err
		}
	}
	observations.pending = append(observations.pending, func() {
		s.metrics.TopUpResult(string(t.Kind), "completed")
		s.logger.InfoContext(ctx, "billing_top_up_completed",
			slog.String("billing_account_id", t.BillingAccountID),
			slog.String("top_up_id", t.ID),
			slog.String("kind", string(t.Kind)),
			slog.String("provider_transaction_id", transactionID),
			slog.String("previous_status", string(t.Status)))
	})
	return nil
}

// ProcessAutoTopUps charges the queued automatic top-ups. Each top-up moves
// to charging in its own transaction under the billing account lock before
// the Polar call, so two workers never charge one top-up twice. The same
// transaction revalidates the current settings, because an owner or admin
// may have changed them after the top-up was queued: a pending top-up that
// the current settings no longer allow fails as settings_changed without a
// Polar call and without counting as a failed automatic top-up. The claim
// also moves the cap time of the top-up to the claim time, so the top-up
// counts toward the monthly cap of the UTC month of the claim and not of the
// month in which it was queued. Top-ups that already left pending (charging,
// charged or unknown) are not touched. Queue reads and pre-claim database
// work use the remaining run budget. A committed claim gets its own Polar
// request and outcome deadlines.
func (s *Service) ProcessAutoTopUps(ctx context.Context) error {
	start := s.elapsed()
	for range 100 {
		if err := ctx.Err(); err != nil {
			return err
		}
		remaining := s.autoTopUpBudget - s.elapsed().Sub(start)
		if remaining <= 0 {
			s.logAutoTopUpBudgetSpent(ctx, start)
			return nil
		}
		claimCtx, cancel := context.WithTimeoutCause(ctx, remaining, errAutoTopUpBudgetSpent)
		claimed, err := s.claimAutoTopUp(claimCtx)
		cancel()
		switch {
		case errors.Is(err, errAutoTopUpBudgetSpent):
			if err := ctx.Err(); err != nil {
				return err
			}
			s.logAutoTopUpBudgetSpent(ctx, start)
			return nil
		case err == pgx.ErrNoRows:
			return nil
		case err != nil:
			return err
		case claimed != nil:
			if _, err := s.charge(ctx, *claimed); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

var errAutoTopUpBudgetSpent = errors.New("automatic top-up claim budget spent")

func (s *Service) logAutoTopUpBudgetSpent(ctx context.Context, start time.Time) {
	s.logger.InfoContext(ctx, "billing_auto_top_up_budget_spent",
		slog.Int64("elapsed_ms", s.elapsed().Sub(start).Milliseconds()),
		slog.Int64("budget_ms", s.autoTopUpBudget.Milliseconds()))
}

// claimAutoTopUp returns pgx.ErrNoRows for an empty queue and a nil top-up
// when the candidate needs no charge.
func (s *Service) claimAutoTopUp(ctx context.Context) (claimed *topUp, err error) {
	committing := false
	defer func() {
		// A failed COMMIT can leave the claim outcome uncertain. Preserve
		// that error, even if COMMIT used up the remaining budget.
		if !committing && errors.Is(err, context.DeadlineExceeded) &&
			context.Cause(ctx) == errAutoTopUpBudgetSpent {
			err = errAutoTopUpBudgetSpent
		}
	}()

	candidate, err := scanTopUp(s.db.Pool.QueryRow(ctx, `SELECT `+topUpColumns+` FROM top_ups WHERE status = 'pending'
		ORDER BY create_time LIMIT 1`))
	if err != nil {
		return nil, err
	}
	// Use READ COMMITTED explicitly. A lock wait must not leave the claim on
	// a snapshot from before the wait, because a database default of
	// REPEATABLE READ would hide settings that the lock holder committed.
	tx, err := s.db.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var observations TxObservations
	claimed, err = s.claimPendingAutoTopUp(ctx, tx, &observations, candidate)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	committing = true
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit automatic top-up claim: %w", err)
	}
	// Report the transitions only after the claim commits.
	observations.Flush()
	return claimed, nil
}

func (s *Service) claimPendingAutoTopUp(ctx context.Context, tx pgx.Tx, observations *TxObservations, candidate topUp) (*topUp, error) {
	acct, err := lockAccount(ctx, tx, candidate.BillingAccountID)
	if err != nil {
		return nil, err
	}
	claimed, err := scanTopUp(tx.QueryRow(ctx, `SELECT `+topUpColumns+` FROM top_ups WHERE top_up_id = $1 FOR UPDATE`, candidate.ID))
	if err != nil {
		// Keep a missing candidate distinct from an empty queue. This read
		// follows a successful lookup and should find the same top-up.
		return nil, fmt.Errorf("lock pending automatic top-up: %w", err)
	}
	if claimed.Status != TopUpPending {
		return nil, nil
	}
	// A lock wait can cross a UTC month boundary. Use one timestamp for
	// the cap check and the charging update.
	now := s.timestamp()
	// Charge the current subscription. It may have changed since the deduction.
	sub, err := LoadSubscription(ctx, tx, acct.ID, false)
	if err != nil {
		return nil, err
	}
	if acct.Deleted {
		return nil, s.failTopUp(ctx, tx, observations, acct, claimed.ID, FailureNoSubscription, now)
	}
	// Revalidate the settings before the subscription. A top-up that the
	// settings no longer allow must not count as a failed charge or send
	// a failure email, even if the subscription was canceled too.
	if reason, err := s.obsoleteReason(ctx, tx, acct.ID, claimed, now); err != nil {
		return nil, err
	} else if reason != "" {
		observations.pending = append(observations.pending, func() {
			s.logger.InfoContext(ctx, "billing_auto_top_up_obsolete",
				slog.String("billing_account_id", acct.ID),
				slog.String("top_up_id", claimed.ID),
				slog.String("reason", reason),
				slog.Int64("amount_usd_micros", claimed.Amount))
		})
		return nil, s.failTopUp(ctx, tx, observations, acct, claimed.ID, FailureSettingsChanged, now)
	}
	if sub.ProviderSubscriptionID == "" || !sub.Manageable() {
		return nil, s.failTopUp(ctx, tx, observations, acct, claimed.ID, FailureNoSubscription, now)
	}
	if sub.Status == SubscriptionPastDue {
		// Polar would charge the saved payment method also while the renewal is
		// unpaid, and the credit could not be used.
		return nil, s.failTopUp(ctx, tx, observations, acct, claimed.ID, FailurePastDue, now)
	}
	if disputed, err := hasOpenDispute(ctx, tx, acct.ID); err != nil {
		return nil, err
	} else if disputed {
		return nil, s.failTopUp(ctx, tx, observations, acct, claimed.ID, FailureOpenDispute, now)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	claimed.ProviderSubscriptionID = sub.ProviderSubscriptionID
	claimed.CustomerID = sub.CustomerID
	claimed.Status = TopUpCharging
	_, err = tx.Exec(ctx, `UPDATE top_ups SET status = 'charging', paddle_subscription_id = $2, update_time = $3,
			cap_time = $3
		WHERE top_up_id = $1`, claimed.ID, claimed.ProviderSubscriptionID, now)
	return &claimed, err
}

// obsoleteReason reports why the current automatic top-up settings no longer
// allow the pending automatic top-up t, or "" when they allow it. tx holds
// the billing account lock. The month-to-date total leaves t out, because the
// pending top-up counts toward the cap itself.
func (s *Service) obsoleteReason(ctx context.Context, tx pgx.Tx, accountID string, t topUp, now time.Time) (string, error) {
	st, err := loadSettings(ctx, tx, accountID)
	if err != nil {
		return "", err
	}
	if !st.AutoEnabled {
		return "disabled", nil
	}
	if t.Amount > st.AutoAmount {
		return "amount_above_current", nil
	}
	mtd, err := monthToDateExcept(ctx, tx, accountID, now, t.ID)
	if err != nil {
		return "", err
	}
	if !capAllows(mtd, t.Amount, st.AutoCap) {
		return "monthly_cap", nil
	}
	return "", nil
}

// orderResult is what Polar says about the order of a top-up whose charge has
// an unknown result.
type orderResult int

const (
	orderUnknown orderResult = iota
	orderUnpaid
	orderPaid
)

// lookUpOrder asks Polar for the result of a charge. A failed lookup leaves the
// result unknown.
func (s *Service) lookUpOrder(ctx context.Context, topUpID, orderID string) orderResult {
	order, err := s.polar.GetOrder(ctx, orderID)
	if err != nil || order.ID != orderID {
		s.logger.WarnContext(ctx, "billing_provider_call_failed",
			slog.String("operation", "get_order"),
			slog.String("top_up_id", topUpID),
			slog.String("provider_transaction_id", orderID),
			slog.String("provider_error_code", polar.ErrorCode(err)),
			slog.Any("error", err))
		return orderUnknown
	}
	switch order.Status {
	case polar.OrderStatusDraft, polar.OrderStatusVoid:
		return orderUnpaid
	case polar.OrderStatusPaid, polar.OrderStatusRefunded, polar.OrderStatusPartiallyRefunded:
		return orderPaid
	default:
		return orderUnknown
	}
}

// TimeOutTopUps fails the top-ups that waited longer than TopUpTimeout for
// their result. When the result of the charge is unknown, it asks Polar
// first: an order that is still a draft was not charged, and a paid order
// counts as accepted, so its late webhook still adds the credit.
func (s *Service) TimeOutTopUps(ctx context.Context) error {
	cutoff := s.timestamp().Add(-TopUpTimeout)
	rows, err := s.db.Pool.Query(ctx, `SELECT top_up_id::text, billing_account_id::text,
			CASE WHEN status = 'charged' THEN '' ELSE COALESCE(provider_order_id, '') END FROM top_ups
		WHERE status IN ('charging', 'charged', 'unknown') AND update_time < $1 ORDER BY update_time LIMIT 100`, cutoff)
	if err != nil {
		return err
	}
	type ref struct{ ID, AccountID, OrderID string }
	refs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ref])
	if err != nil {
		return err
	}
	for _, r := range refs {
		result := orderUnknown
		if r.OrderID != "" {
			result = s.lookUpOrder(ctx, r.ID, r.OrderID)
		}
		err := s.InObservedTx(ctx, func(tx pgx.Tx, observations *TxObservations) error {
			now := s.timestamp()
			acct, err := lockAccount(ctx, tx, r.AccountID)
			if err != nil {
				return err
			}
			var stale bool
			if err := tx.QueryRow(ctx, `SELECT status IN ('charging', 'charged', 'unknown') AND update_time < $2
				FROM top_ups WHERE top_up_id = $1`, r.ID, now.Add(-TopUpTimeout)).Scan(&stale); err != nil {
				return err
			}
			if !stale {
				return nil
			}
			switch result {
			case orderUnpaid:
				return s.failTopUp(ctx, tx, observations, acct, r.ID, FailurePaymentFailed, now)
			case orderPaid:
				if _, err := tx.Exec(ctx, `UPDATE top_ups SET provider_accept_time = COALESCE(provider_accept_time, $2)
					WHERE top_up_id = $1`, r.ID, now); err != nil {
					return err
				}
			}
			return s.failTopUp(ctx, tx, observations, acct, r.ID, FailureTimedOut, now)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
