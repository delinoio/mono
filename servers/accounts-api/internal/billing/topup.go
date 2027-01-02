// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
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
	// paddleCallTimeout bounds one Paddle call of a top-up. The call can
	// continue if the caller disconnects or the worker shuts down.
	paddleCallTimeout = paddle.ChargeTimeout
	// topUpOutcomeTimeout bounds the transaction that records the outcome
	// of one Paddle call. It starts after the call returned, so a call that
	// used its whole budget (a timeout) still leaves this time for the
	// billing account lock and the write: the unknown result must not be
	// lost to a deadline that the call already spent.
	topUpOutcomeTimeout = 10 * time.Second
	// ManualTopUpDrainTimeout bounds the shutdown wait for the manual
	// top-ups that were admitted before the drain: the Paddle call plus the
	// outcome transaction. The time that the creating transaction still needs
	// is small, because the server cancels its request context first.
	ManualTopUpDrainTimeout = paddleCallTimeout + topUpOutcomeTimeout
	// autoTopUpBudget limits new claims in one run. A committed claim can
	// still spend up to paddleCallTimeout plus topUpOutcomeTimeout.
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
	ID                   string
	BillingAccountID     string
	Kind                 TopUpKind
	Amount               int64
	Status               TopUpStatus
	PaddleSubscriptionID string
	CreateTime           time.Time
	// FailureReason is the reason of a failed top-up, or empty.
	FailureReason FailureReason
	// ProviderAcceptTime is when Paddle accepted the charge, or nil without
	// evidence of acceptance. A timeout keeps it, so it tells an accepted
	// charge that timed out from one whose result stayed unknown.
	ProviderAcceptTime *time.Time
	RetryAfter         *time.Time
}

const topUpColumns = `top_up_id::text, billing_account_id::text, kind, amount_usd_micros, status,
	COALESCE(paddle_subscription_id, ''), create_time, COALESCE(failure_reason, ''), provider_accept_time, retry_after`

func scanTopUp(row pgx.Row) (topUp, error) {
	var t topUp
	err := row.Scan(&t.ID, &t.BillingAccountID, &t.Kind, &t.Amount, &t.Status, &t.PaddleSubscriptionID, &t.CreateTime,
		&t.FailureReason, &t.ProviderAcceptTime, &t.RetryAfter)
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

// topUpLimits are the single-charge and combined monthly top-up limits that
// apply to a billing account at a point in time. MonthlyTotalCap is 0 for a
// mature account, which has no new-account combined monthly cap.
type topUpLimits struct {
	Mature          bool
	MaxSingle       int64
	MonthlyTotalCap int64
}

// accountTopUpLimits reports whether accountID has graduated past the
// new-account top-up limits at now and returns the applicable limits. A
// billing account is mature only when it has a recorded credit grant created
// at least NewAccountMaturityAge ago, no open dispute on a recorded grant,
// and no unreversed chargeback exposure on a recorded grant.
func accountTopUpLimits(ctx context.Context, q db.Querier, accountID string, now time.Time) (topUpLimits, error) {
	immature := topUpLimits{
		Mature:          false,
		MaxSingle:       NewAccountMaxTopUpUSDMicros,
		MonthlyTotalCap: NewAccountMonthlyTopUpCapUSDMicros,
	}
	var hasMatureGrant bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM credit_grants
		WHERE billing_account_id = $1 AND account_match = $2 AND create_time <= $3)`,
		accountID, grantMatchRecorded, now.Add(-NewAccountMaturityAge)).Scan(&hasMatureGrant)
	if err != nil {
		return topUpLimits{}, fmt.Errorf("check account maturity: %w", err)
	}
	if !hasMatureGrant {
		return immature, nil
	}
	disputed, err := hasOpenDispute(ctx, q, accountID)
	if err != nil {
		return topUpLimits{}, err
	}
	if disputed {
		return immature, nil
	}
	var hasUnreversedChargeback bool
	err = q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM credit_grants g
		WHERE g.billing_account_id = $1 AND g.account_match = $2
			AND `+chargebackExposureSQL("g.credit_grant_id")+` > 0)`,
		accountID, grantMatchRecorded).Scan(&hasUnreversedChargeback)
	if err != nil {
		return topUpLimits{}, fmt.Errorf("check unreversed chargebacks: %w", err)
	}
	if hasUnreversedChargeback {
		return immature, nil
	}
	return topUpLimits{
		Mature:          true,
		MaxSingle:       MaxTopUpUSDMicros,
		MonthlyTotalCap: 0,
	}, nil
}

// totalMonthlyTopUps returns the combined manual and automatic top-up total
// reserved or completed for accountID in the UTC calendar month of now.
// Failed top-ups do not count unless they failed by timeout, because Paddle
// can still complete a timed-out charge. Automatic top-ups use
// COALESCE(cap_time, create_time); manual top-ups use create_time. An empty
// exceptID excludes nothing.
func totalMonthlyTopUps(ctx context.Context, q db.Querier, accountID string, now time.Time, exceptID string) (int64, error) {
	start := MonthStart(now)
	end := start.AddDate(0, 1, 0)
	var sum int64
	err := q.QueryRow(ctx, `SELECT COALESCE(SUM(amount_usd_micros), 0)::bigint FROM top_ups
		WHERE billing_account_id = $1
			AND (status <> 'failed' OR failure_reason = 'timed_out')
			AND (
				(kind = 'auto' AND COALESCE(cap_time, create_time) >= $2 AND COALESCE(cap_time, create_time) < $3)
				OR (kind = 'manual' AND create_time >= $2 AND create_time < $3)
			)
			AND ($4::text = '' OR top_up_id::text <> $4::text)`,
		accountID, start, end, exceptID).Scan(&sum)
	if err != nil {
		return 0, fmt.Errorf("sum monthly top-ups: %w", err)
	}
	return sum, nil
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
	if sub.PaddleSubscriptionID == "" || !sub.Manageable() {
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
	if errors.Is(err, errMissingCapTime) {
		return skip("missing_cap_time")
	}
	if err != nil {
		return nil, err
	}
	if !capAllows(mtd, st.AutoAmount, st.AutoCap) {
		return skip("monthly_cap")
	}
	limits, err := accountTopUpLimits(ctx, tx, acct.ID, now)
	if err != nil {
		return nil, err
	}
	if !limits.Mature {
		if st.AutoAmount > limits.MaxSingle {
			return skip("new_account_limit")
		}
		monthlyTotal, err := totalMonthlyTopUps(ctx, tx, acct.ID, now, "")
		if err != nil {
			return nil, err
		}
		if !capAllows(monthlyTotal, st.AutoAmount, limits.MonthlyTotalCap) {
			return skip("new_account_limit")
		}
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	// cap_time starts at the queue time; the claim moves it to the claim time.
	if _, err := tx.Exec(ctx, `INSERT INTO top_ups (top_up_id, billing_account_id, kind, amount_usd_micros, status,
			paddle_subscription_id, create_time, update_time, cap_time)
		VALUES ($1, $2, 'auto', $3, 'pending', $4, $5, $5, $5)`, id, acct.ID, st.AutoAmount, sub.PaddleSubscriptionID, now); err != nil {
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
// transaction has committed, before the Paddle charge, so a caller logs the
// events of created only for a recorded top-up. The Paddle charge runs after
// that transaction commits, so a concurrent retry with the same key finds the
// recorded top-up and charges nothing again. CreateTopUp registers with
// DrainManualTopUps first and returns an unavailable error once that drain
// has started.
//
// With TopUpReplayOnly, a request without a stored top-up in the window fails
// with not_found and a TopUpReplayRejection detail. It records and charges
// nothing.
func (s *Service) CreateTopUp(ctx context.Context, accountID, actorUserID, key string, amount int64, intent TopUpIntent, authorize func(pgx.Tx) error, created func(pgx.Tx, string) error, committed func()) error {
	if err := ValidateTopUpAmount(amount); err != nil {
		return err
	}
	// Register before the creating transaction can commit, so that a drain
	// that starts afterwards waits for the charge of a committed row. The
	// HTTP server does not join its handlers when its drain deadline expires.
	release, err := s.admitManualTopUp()
	if err != nil {
		return err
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
			return nil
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
		if sub.Status != SubscriptionActive || sub.PaddleSubscriptionID == "" {
			return failedPrecondition("the subscription is not active")
		}
		if disputed, err := hasOpenDispute(ctx, tx, accountID); err != nil {
			return err
		} else if disputed {
			return failedPrecondition("a payment on the billing account is disputed; you can top up after the dispute is decided")
		}
		recordedAt := s.timestamp()
		limits, err := accountTopUpLimits(ctx, tx, accountID, recordedAt)
		if err != nil {
			return err
		}
		if !limits.Mature {
			if amount > limits.MaxSingle {
				return failedPrecondition("new billing accounts are limited to 100,000 credits per top-up until 14 days after their first paid charge")
			}
			monthlyTotal, err := totalMonthlyTopUps(ctx, tx, accountID, recordedAt, "")
			if err != nil {
				return err
			}
			if !capAllows(monthlyTotal, amount, limits.MonthlyTotalCap) {
				return failedPrecondition("new billing accounts are limited to 200,000 credits in monthly top-ups until 14 days after their first paid charge")
			}
		}
		id, err := newID()
		if err != nil {
			return err
		}
		t = topUp{ID: id, BillingAccountID: accountID, Kind: TopUpManual, Amount: amount, Status: TopUpCharging,
			PaddleSubscriptionID: sub.PaddleSubscriptionID, CreateTime: recordedAt}
		if _, err := tx.Exec(ctx, `INSERT INTO top_ups (top_up_id, billing_account_id, kind, idempotency_key, actor_user_id,
				amount_usd_micros, status, paddle_subscription_id, create_time, update_time)
			VALUES ($1, $2, 'manual', $3, $4, $5, 'charging', $6, $7, $7)`,
			id, accountID, key, actorUserID, amount, sub.PaddleSubscriptionID, recordedAt); err != nil {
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
		return err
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
			return nil
		case TopUpFailed:
			// A timeout also fails a top-up that Paddle accepted; the
			// payment webhook may still add its credit. The recorded
			// acceptance distinguishes it from a charge with an unknown result.
			if t.FailureReason == FailureTimedOut {
				if t.ProviderAcceptTime != nil {
					return nil
				}
				return unavailable("the result of the first request with this idempotency_key is not known yet; try again later")
			}
			return failedPrecondition("the payment provider rejected the top-up")
		default:
			return unavailable("the result of the first request with this idempotency_key is not known yet; try again later")
		}
	}
	switch outcome, err := s.charge(ctx, t); {
	case err != nil:
		return err
	case outcome == paddle.OutcomeOK:
		return nil
	case outcome == paddle.OutcomeRejected, outcome == paddle.OutcomeNotFound:
		return failedPrecondition("the payment provider rejected the top-up")
	default:
		return unavailable("the payment provider is unavailable; try again later")
	}
}

// failureReason maps a rejected charge to its reason.
func failureReason(outcome paddle.Outcome, code string) FailureReason {
	switch {
	case outcome == paddle.OutcomeNotFound:
		return FailureNoSubscription
	case code == paddle.CodePaymentDeclined:
		return FailureDeclined
	case code == paddle.CodeUpdateWhenPastDue:
		return FailurePastDue
	case code == paddle.CodeNextBilledAtTooSoon:
		return FailureTooSoon
	default:
		return FailureRejected
	}
}

// outcomeLabel is the metric label of a Paddle outcome.
func outcomeLabel(o paddle.Outcome) string {
	switch o {
	case paddle.OutcomeOK:
		return "accepted"
	case paddle.OutcomeRejected:
		return "rejected"
	case paddle.OutcomeNotFound:
		return "not_found"
	case paddle.OutcomeNotApplied:
		return "not_applied"
	default:
		return "unknown"
	}
}

// classifyCharge returns the outcome of a one-time charge call. Only a 404
// that carries the Paddle code not_found confirms that the subscription does
// not exist. A 404 without that code (an undecodable body, a gateway or
// proxy answer, another route error) does not come from the subscription
// lookup, so the result of the charge stays unknown and the top-up waits for
// the webhook or the timeout instead of failing as no_subscription.
func classifyCharge(err error) paddle.Outcome {
	outcome := paddle.Classify(err)
	if outcome == paddle.OutcomeNotFound && paddle.ErrorCode(err) != paddle.CodeNotFound {
		return paddle.OutcomeUnknown
	}
	return outcome
}

// charge calls Paddle for a top-up in status charging and attempts to record
// the outcome: accepted (charged; the credit follows with the webhook),
// rejected (failed), not applied (a manual top-up is removed so the key can
// be retried; an automatic one fails without counting) or unknown (the
// webhook or the timeout decides).
func (s *Service) charge(ctx context.Context, t topUp) (paddle.Outcome, error) {
	// Two independent deadlines, both without the caller's cancellation:
	// one for the Paddle call and a fresh one for the outcome transaction.
	callCtx, cancelCall := context.WithTimeout(context.WithoutCancel(ctx), s.paddleCallTimeout)
	defer cancelCall()
	cents, ok := MicrosToCents(t.Amount)
	if !ok {
		return paddle.OutcomeNotApplied, fmt.Errorf("top-up %s amount is not whole cents", t.ID)
	}
	start := time.Now()
	_, callErr := s.paddle.CreateOneTimeCharge(callCtx, t.PaddleSubscriptionID, paddle.Charge{
		ProductID:   s.productID,
		AmountCents: cents,
		Name:        "Delino credit",
		Description: "Delino prepaid credit top-up",
		CustomData: paddle.CustomData{
			paddle.CustomDataTopUpID:          t.ID,
			paddle.CustomDataBillingAccountID: t.BillingAccountID,
		},
	})
	outcome := classifyCharge(callErr)
	code := paddle.ErrorCode(callErr)
	s.metrics.TopUpAttempt(string(t.Kind), outcomeLabel(outcome))
	attrs := []slog.Attr{
		slog.String("billing_account_id", t.BillingAccountID),
		slog.String("top_up_id", t.ID),
		slog.String("kind", string(t.Kind)),
		slog.Int64("amount_usd_micros", t.Amount),
		slog.String("paddle_subscription_id", t.PaddleSubscriptionID),
		slog.String("outcome", outcomeLabel(outcome)),
		slog.String("paddle_error_code", code),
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
		case paddle.OutcomeOK:
			// provider_accept_time records that Paddle accepted the charge. A
			// later timeout fails the top-up but keeps it, so a repeated
			// manual top-up key still knows the charge was accepted.
			_, err = tx.Exec(ctx, `UPDATE top_ups SET status = 'charged', provider_accept_time = $2, update_time = $2
				WHERE top_up_id = $1 AND status = 'charging'`, t.ID, now)
			return err
		case paddle.OutcomeUnknown:
			_, err = tx.Exec(ctx, `UPDATE top_ups SET status = 'unknown', update_time = $2
				WHERE top_up_id = $1 AND status = 'charging'`, t.ID, now)
			return err
		case paddle.OutcomeNotApplied:
			if t.Kind == TopUpManual {
				_, err = tx.Exec(ctx, `DELETE FROM top_ups WHERE top_up_id = $1 AND status = 'charging'`, t.ID)
				return err
			}
			return s.failTopUp(ctx, tx, observations, acct, t.ID, FailureNotApplied, now)
		default:
			if t.Kind == TopUpAuto && outcome == paddle.OutcomeRejected &&
				(code == paddle.CodeLockedRenewal || code == paddle.CodeNextBilledAtTooSoon) {
				// The lock can start after the claim or persist past the local
				// period end while Paddle processes the renewal.
				_, err = tx.Exec(ctx, `UPDATE top_ups SET status = 'pending', retry_after = $2, update_time = $3 WHERE top_up_id = $1 AND status = 'charging'`, t.ID, now.Add(30*time.Minute), now)
				return err
			}
			return s.failTopUp(ctx, tx, observations, acct, t.ID, failureReason(outcome, code), now)
		}
	})
	return outcome, err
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
	if _, err := tx.Exec(ctx, `UPDATE top_ups SET status = 'failed', failure_reason = $2, update_time = $3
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
			slog.String("paddle_transaction_id", transactionID),
			slog.String("previous_status", string(t.Status)))
	})
	return nil
}

// ProcessAutoTopUps charges the queued automatic top-ups. Each top-up moves
// to charging in its own transaction under the billing account lock before
// the Paddle call, so two workers never charge one top-up twice. The same
// transaction revalidates the current settings, because an owner or admin
// may have changed them after the top-up was queued: a pending top-up that
// the current settings no longer allow fails as settings_changed without a
// Paddle call and without counting as a failed automatic top-up. The claim
// also moves the cap time of the top-up to the claim time, so the top-up
// counts toward the monthly cap of the UTC month of the claim and not of the
// month in which it was queued. Top-ups that already left pending (charging,
// charged or unknown) are not touched. Queue reads and pre-claim database
// work use the remaining run budget. A committed claim gets its own Paddle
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
		AND (retry_after IS NULL OR retry_after <= $1) ORDER BY create_time LIMIT 1`, s.timestamp()))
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
	if claimed.Status != TopUpPending || (claimed.RetryAfter != nil && claimed.RetryAfter.After(s.timestamp())) {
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
	if sub.PaddleSubscriptionID == "" || !sub.Manageable() {
		return nil, s.failTopUp(ctx, tx, observations, acct, claimed.ID, FailureNoSubscription, now)
	}
	if disputed, err := hasOpenDispute(ctx, tx, acct.ID); err != nil {
		return nil, err
	} else if disputed {
		return nil, s.failTopUp(ctx, tx, observations, acct, claimed.ID, FailureOpenDispute, now)
	}
	if limits, err := accountTopUpLimits(ctx, tx, acct.ID, now); err != nil {
		return nil, err
	} else if !limits.Mature {
		exceeded := claimed.Amount > limits.MaxSingle
		if !exceeded {
			monthlyTotal, err := totalMonthlyTopUps(ctx, tx, acct.ID, now, claimed.ID)
			if err != nil {
				return nil, err
			}
			exceeded = !capAllows(monthlyTotal, claimed.Amount, limits.MonthlyTotalCap)
		}
		if exceeded {
			return nil, s.failTopUp(ctx, tx, observations, acct, claimed.ID, FailureNewAccountLimit, now)
		}
	}
	// Paddle locks subscription changes in the last 30 minutes before renewal.
	// Keep the same queue entry and revalidate settings and the cap after renewal.
	if sub.CurrentPeriodEnd != nil && sub.CurrentPeriodEnd.After(now) && !sub.CurrentPeriodEnd.After(now.Add(30*time.Minute)) {
		_, err = tx.Exec(ctx, `UPDATE top_ups SET retry_after = $2 WHERE top_up_id = $1`, claimed.ID, *sub.CurrentPeriodEnd)
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	claimed.PaddleSubscriptionID = sub.PaddleSubscriptionID
	claimed.Status = TopUpCharging
	_, err = tx.Exec(ctx, `UPDATE top_ups SET status = 'charging', paddle_subscription_id = $2, update_time = $3,
			cap_time = $3
		WHERE top_up_id = $1`, claimed.ID, claimed.PaddleSubscriptionID, now)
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
	if errors.Is(err, errMissingCapTime) {
		return "missing_cap_time", nil
	}
	if err != nil {
		return "", err
	}
	if !capAllows(mtd, t.Amount, st.AutoCap) {
		return "monthly_cap", nil
	}
	return "", nil
}

// TimeOutTopUps fails the top-ups that waited longer than TopUpTimeout for
// their result.
func (s *Service) TimeOutTopUps(ctx context.Context) error {
	cutoff := s.timestamp().Add(-TopUpTimeout)
	rows, err := s.db.Pool.Query(ctx, `SELECT top_up_id::text, billing_account_id::text FROM top_ups
		WHERE status IN ('charging', 'charged', 'unknown') AND update_time < $1 ORDER BY update_time LIMIT 100`, cutoff)
	if err != nil {
		return err
	}
	type ref struct{ ID, AccountID string }
	refs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ref])
	if err != nil {
		return err
	}
	for _, r := range refs {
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
			return s.failTopUp(ctx, tx, observations, acct, r.ID, FailureTimedOut, now)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
