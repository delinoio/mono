// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
)

// WebhookPath is the route of the Paddle webhook.
const WebhookPath = "POST /webhooks/paddle"

// maxWebhookBytes bounds a webhook body. Paddle notifications are far
// smaller.
const maxWebhookBytes = 1 << 20

// Webhook results, which are also metric label values.
const (
	webhookApplied          = "applied"
	webhookDuplicate        = "duplicate"
	webhookPending          = "pending"
	webhookIgnored          = "ignored"
	webhookUnmatched        = "unmatched"
	webhookInvalidSignature = "invalid_signature"
	webhookInvalidPayload   = "invalid_payload"
	webhookError            = "error"
)

// metricEventType bounds the event type label to the types that the server
// handles.
func metricEventType(eventType string) string {
	switch {
	case eventType == paddle.EventTransactionCompleted, eventType == paddle.EventTransactionPaymentFailed,
		eventType == paddle.EventAdjustmentCreated, eventType == paddle.EventAdjustmentUpdated:
		return eventType
	case paddle.IsSubscriptionEvent(eventType):
		return "subscription"
	case eventType == "":
		return "unknown"
	default:
		return "other"
	}
}

// eventOutcome is what applying one event did.
type eventOutcome struct {
	Result           string
	BillingAccountID string
	TransactionID    string
	Grant            *grantTelemetry
}

// WebhookHandler serves `POST /webhooks/paddle`. It verifies the
// `Paddle-Signature` header before it parses the body: a missing or invalid
// signature, or a timestamp more than 5 minutes off, gets 401 and changes
// nothing. A verified event is applied in the transaction that records its
// event ID, so a replayed event changes nothing; an error rolls everything
// back and answers 500, so Paddle retries.
func (s *Service) WebhookHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBytes))
		if err != nil {
			// Only *http.MaxBytesError means that the body exceeds the limit.
			// Any other error is a failed read (a reset connection, a
			// truncated body or a timeout) of a body that may be within the
			// limit, so it gets 400 and a distinct reason.
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				s.webhookRejected(ctx, w, http.StatusRequestEntityTooLarge, webhookInvalidPayload, "body_too_large")
				return
			}
			s.webhookRejected(ctx, w, http.StatusBadRequest, webhookInvalidPayload, "body_read_failed")
			return
		}
		if err := paddle.VerifySignature(r.Header.Get(paddle.SignatureHeader), body, s.webhookSecret, s.now(), paddle.SignatureTolerance); err != nil {
			reason := "signature_mismatch"
			switch {
			case errors.Is(err, paddle.ErrSignatureMissing):
				reason = "signature_missing"
			case errors.Is(err, paddle.ErrSignatureMalformed):
				reason = "signature_malformed"
			case errors.Is(err, paddle.ErrSignatureStale):
				reason = "signature_stale"
			}
			s.webhookRejected(ctx, w, http.StatusUnauthorized, webhookInvalidSignature, reason)
			return
		}
		ev, err := paddle.ParseEvent(body)
		if err != nil {
			s.webhookRejected(ctx, w, http.StatusBadRequest, webhookInvalidPayload, "invalid_event")
			return
		}
		start := time.Now()
		out, err := s.applyEvent(ctx, ev)
		attrs := []slog.Attr{
			slog.String("paddle_event_id", ev.EventID),
			slog.String("event_type", ev.EventType),
			slog.String("billing_account_id", out.BillingAccountID),
			slog.String("paddle_transaction_id", out.TransactionID),
			slog.Int64("duration_ms", time.Since(start).Milliseconds()),
		}
		if err != nil {
			s.metrics.Webhook(metricEventType(ev.EventType), webhookError)
			s.logger.LogAttrs(ctx, slog.LevelError, "billing_paddle_webhook_failed", append(attrs, slog.Any("error", err))...)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		s.metrics.Webhook(metricEventType(ev.EventType), out.Result)
		s.logger.LogAttrs(ctx, slog.LevelInfo, "billing_paddle_webhook", append(attrs, slog.String("result", out.Result))...)
		w.WriteHeader(http.StatusOK)
	})
}

func (s *Service) webhookRejected(ctx context.Context, w http.ResponseWriter, status int, result, reason string) {
	s.metrics.Webhook("unknown", result)
	s.logger.WarnContext(ctx, "billing_paddle_webhook_rejected",
		slog.Int("status", status),
		slog.String("reason", reason))
	http.Error(w, http.StatusText(status), status)
}

// applyEvent records the event ID and applies the event in one transaction.
func (s *Service) applyEvent(ctx context.Context, ev paddle.Event) (eventOutcome, error) {
	var out eventOutcome
	err := s.InObservedTx(ctx, func(tx pgx.Tx, observations *TxObservations) error {
		now := s.timestamp()
		out = eventOutcome{}
		tag, err := tx.Exec(ctx, `INSERT INTO paddle_events (paddle_event_id, event_type, occurred_at, result, process_time)
			VALUES ($1, $2, $3, 'processing', $4) ON CONFLICT (paddle_event_id) DO NOTHING`,
			ev.EventID, ev.EventType, nullTime(ev.OccurredAt), now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			// A redelivery changes nothing, but its record keeps the
			// identifiers of the first delivery so that an operator can
			// correlate the two.
			out.Result = webhookDuplicate
			out.TransactionID = eventTransactionID(ev)
			return tx.QueryRow(ctx, `SELECT COALESCE(billing_account_id::text, '') FROM paddle_events
				WHERE paddle_event_id = $1`, ev.EventID).Scan(&out.BillingAccountID)
		}
		switch {
		case ev.EventType == paddle.EventTransactionCompleted:
			out, err = s.onTransactionCompleted(ctx, tx, observations, ev, now)
		case ev.EventType == paddle.EventTransactionPaymentFailed:
			out, err = s.onPaymentFailed(ctx, tx, observations, ev, now)
		case paddle.IsSubscriptionEvent(ev.EventType):
			out, err = s.onSubscription(ctx, tx, observations, ev, now)
		case ev.EventType == paddle.EventAdjustmentCreated, ev.EventType == paddle.EventAdjustmentUpdated:
			out, err = s.onAdjustment(ctx, tx, observations, ev, now)
		default:
			out.Result = webhookIgnored
		}
		if err != nil {
			return err
		}
		if out.BillingAccountID != "" {
			// Read the clock again with the account lock held, since a
			// suspension can become due while the webhook waits for it.
			if err := s.SyncStatuses(ctx, tx, observations, out.BillingAccountID); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE paddle_events SET result = $2, billing_account_id = NULLIF($3, '')::uuid
			WHERE paddle_event_id = $1`, ev.EventID, out.Result, out.BillingAccountID)
		return err
	})
	if grant := out.Grant; err == nil && grant != nil {
		s.metrics.CreditGrant(string(grant.Kind))
		s.logger.InfoContext(ctx, "billing_credit_granted",
			slog.String("billing_account_id", out.BillingAccountID),
			slog.String("credit_grant_id", grant.ID),
			slog.String("source", string(grant.Kind)),
			slog.String("paddle_transaction_id", out.TransactionID),
			slog.Int64("amount_usd_micros", grant.Amount),
			slog.Int64("debt_paid_usd_micros", grant.DebtPaid),
			slog.Int64("balance_after_usd_micros", grant.Balance))
	}
	return out, err
}

// eventTransactionID returns the Paddle transaction ID that the event data
// names, or "" when the event type has none or the data does not parse. It
// mirrors the handlers, which report the same ID in their outcome. A
// duplicate delivery uses it because it skips the handlers.
func eventTransactionID(ev paddle.Event) string {
	switch {
	case ev.EventType == paddle.EventTransactionCompleted, ev.EventType == paddle.EventTransactionPaymentFailed:
		var txn paddle.Transaction
		if json.Unmarshal(ev.Data, &txn) != nil {
			return ""
		}
		return txn.ID
	case paddle.IsSubscriptionEvent(ev.EventType):
		var entity paddle.Subscription
		if json.Unmarshal(ev.Data, &entity) != nil {
			return ""
		}
		return entity.TransactionID
	case ev.EventType == paddle.EventAdjustmentCreated, ev.EventType == paddle.EventAdjustmentUpdated:
		var adj paddle.Adjustment
		if json.Unmarshal(ev.Data, &adj) != nil {
			return ""
		}
		return adj.TransactionID
	}
	return ""
}

func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// accountSource names the lookup that matched the billing account of a Paddle
// entity.
type accountSource int

const (
	// accountSourceNone means that no lookup matched.
	accountSourceNone accountSource = iota
	// accountSourceCheckout is a checkout transaction that accounts-api
	// recorded in paddle_checkouts.
	accountSourceCheckout
	// accountSourceSubscription is a subscription that accounts-api recorded
	// in paddle_subscriptions.
	accountSourceSubscription
	// accountSourceTopUp is a top-up that accounts-api recorded.
	accountSourceTopUp
	// accountSourceCustomData is the `billing_account_id` custom data, which
	// a checkout that anyone opens in the browser can set to any value.
	accountSourceCustomData
)

// resolveAccount finds the billing account of a Paddle entity and the lookup
// that matched: first through the checkout transactions and subscriptions
// that accounts-api recorded, then through a top-up ID of a one-time charge,
// and last through the `billing_account_id` custom data. The custom data is
// only a fallback, because a checkout opened in the browser can carry any
// custom data; it still names a billing account that exists. Only the
// recorded lookups may bind a subscription to a billing account, so callers
// must not change subscription state when the source is
// accountSourceCustomData.
func resolveAccount(ctx context.Context, tx pgx.Tx, transactionID, subscriptionID, topUpID string, custom map[string]any) (string, accountSource, error) {
	lookup := func(query, key string) (string, error) {
		if key == "" {
			return "", nil
		}
		var id string
		err := tx.QueryRow(ctx, query, key).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return id, err
	}
	type candidate struct {
		query, key string
		source     accountSource
	}
	candidates := []candidate{
		{`SELECT billing_account_id::text FROM paddle_checkouts WHERE paddle_transaction_id = $1`, transactionID, accountSourceCheckout},
		{`SELECT billing_account_id::text FROM paddle_subscriptions WHERE paddle_subscription_id = $1`, subscriptionID, accountSourceSubscription},
	}
	if uuidv7.Valid(topUpID) {
		candidates = append(candidates, candidate{
			`SELECT billing_account_id::text FROM top_ups WHERE top_up_id = $1::uuid`, strings.ToLower(topUpID), accountSourceTopUp})
	}
	if id := paddle.CustomString(custom, paddle.CustomDataBillingAccountID); uuidv7.Valid(id) {
		candidates = append(candidates, candidate{
			`SELECT billing_account_id::text FROM billing_accounts WHERE billing_account_id = $1::uuid`, strings.ToLower(id), accountSourceCustomData})
	}
	for _, c := range candidates {
		id, err := lookup(c.query, c.key)
		if err != nil {
			return "", accountSourceNone, err
		}
		if id != "" {
			return id, c.source, nil
		}
	}
	return "", accountSourceNone, nil
}

// chargeTopUpID returns the `top_up_id` custom data of the first item price
// that has one.
func chargeTopUpID(txn paddle.Transaction) string {
	for _, item := range txn.Items {
		if id := paddle.CustomString(item.Price.CustomData, paddle.CustomDataTopUpID); id != "" {
			return id
		}
	}
	return ""
}

// hasPrice reports whether the transaction has an item of priceID.
func hasPrice(txn paddle.Transaction, priceID string) bool {
	for _, item := range txn.Items {
		if item.Price.ID == priceID {
			return true
		}
	}
	return false
}

// creditOf returns the tax-exclusive credit amount of a transaction: the
// subtotal after discounts, in cents converted to micro-USD.
func creditOf(txn paddle.Transaction) (int64, error) {
	subtotal, err := paddle.ParseCents(txn.Details.Totals.Subtotal)
	if err != nil {
		return 0, err
	}
	discount, err := paddle.ParseCents(txn.Details.Totals.Discount)
	if err != nil {
		return 0, err
	}
	if subtotal < 0 || discount < 0 {
		return 0, errors.New("paddle subtotal and discount must be nonnegative")
	}
	return CentsToMicros(subtotal - discount)
}

// loadTopUpForCharge returns the top-up of a one-time charge transaction in
// the billing account, locked, or ok false.
func loadTopUpForCharge(ctx context.Context, tx pgx.Tx, accountID, topUpID string) (topUp, bool, error) {
	if !uuidv7.Valid(topUpID) {
		return topUp{}, false, nil
	}
	t, err := scanTopUp(tx.QueryRow(ctx, `SELECT `+topUpColumns+` FROM top_ups
		WHERE top_up_id = $1::uuid AND billing_account_id = $2 FOR UPDATE`, strings.ToLower(topUpID), accountID))
	if errors.Is(err, pgx.ErrNoRows) {
		return topUp{}, false, nil
	}
	return t, err == nil, err
}

// onTransactionCompleted adds the tax-exclusive credit of a completed
// purchase. A subscription payment grants at most $10.
func (s *Service) onTransactionCompleted(ctx context.Context, tx pgx.Tx, observations *TxObservations, ev paddle.Event, now time.Time) (eventOutcome, error) {
	var txn paddle.Transaction
	if err := json.Unmarshal(ev.Data, &txn); err != nil || txn.ID == "" {
		return eventOutcome{Result: webhookInvalidPayload}, nil
	}
	out := eventOutcome{TransactionID: txn.ID}
	// Serialize with the adjustments of this purchase before any other lock,
	// so a refund that arrives together with the payment either finds the
	// grant or is found as pending by the grant.
	if err := lockPurchase(ctx, tx, txn.ID); err != nil {
		return out, err
	}
	topUpID := chargeTopUpID(txn)
	topUpPayment := txn.Origin == paddle.OriginSubscriptionCharge || topUpID != ""
	subscriptionPayment := !topUpPayment && hasPrice(txn, s.priceID)
	if subscriptionPayment && txn.SubscriptionID != "" {
		if err := lockPaddleSubscription(ctx, tx, txn.SubscriptionID); err != nil {
			return out, err
		}
	}
	accountID, source, err := resolveAccount(ctx, tx, txn.ID, txn.SubscriptionID, topUpID, txn.CustomData)
	if err != nil {
		return out, err
	}
	if accountID == "" {
		s.logger.WarnContext(ctx, "billing_paddle_event_unmatched",
			slog.String("paddle_event_id", ev.EventID), slog.String("paddle_transaction_id", txn.ID))
		out.Result = webhookUnmatched
		return out, nil
	}
	out.BillingAccountID = accountID
	acct, err := lockAccount(ctx, tx, accountID)
	if err != nil {
		return out, err
	}
	if acct.Deleted {
		s.logger.WarnContext(ctx, "billing_paddle_event_for_deleted_account",
			slog.String("paddle_event_id", ev.EventID), slog.String("billing_account_id", accountID),
			slog.String("paddle_transaction_id", txn.ID))
		out.Result = webhookIgnored
		return out, nil
	}
	if !strings.EqualFold(txn.CurrencyCode, "USD") {
		s.logger.ErrorContext(ctx, "billing_paddle_currency_not_usd",
			slog.String("paddle_event_id", ev.EventID), slog.String("billing_account_id", accountID),
			slog.String("paddle_transaction_id", txn.ID), slog.String("currency_code", txn.CurrencyCode))
		out.Result = webhookIgnored
		return out, nil
	}
	expireTime := GrantExpireTime(now)
	if captureTime := txn.SingleCaptureTime(); !captureTime.IsZero() {
		expireTime = GrantExpireTime(captureTime).Truncate(time.Microsecond)
	}
	switch {
	case topUpPayment:
		amount, err := creditOf(txn)
		if err != nil || amount <= 0 {
			s.logger.ErrorContext(ctx, "billing_paddle_amount_invalid",
				slog.String("paddle_event_id", ev.EventID), slog.String("paddle_transaction_id", txn.ID))
			out.Result = webhookIgnored
			return out, nil
		}
		t, found, err := loadTopUpForCharge(ctx, tx, accountID, topUpID)
		if err != nil {
			return out, err
		}
		kind := TopUpManual
		if found {
			kind = t.Kind
			if t.Amount != amount {
				s.logger.WarnContext(ctx, "billing_top_up_amount_mismatch",
					slog.String("billing_account_id", accountID), slog.String("top_up_id", t.ID),
					slog.String("paddle_transaction_id", txn.ID),
					slog.Int64("requested_usd_micros", t.Amount), slog.Int64("paid_usd_micros", amount))
			}
		} else {
			// A one-time charge that accounts-api did not create, for
			// example from the Paddle dashboard. It is a purchase of credit,
			// so it becomes a manual top-up grant.
			s.logger.WarnContext(ctx, "billing_charge_without_top_up",
				slog.String("billing_account_id", accountID), slog.String("paddle_transaction_id", txn.ID))
		}
		if _, out.Grant, err = s.addGrant(ctx, tx, observations, acct, grantInput{
			Kind: kind.LedgerKind(), Amount: amount, PaddleTransactionID: txn.ID, ExpireTime: expireTime,
		}, now); err != nil {
			return out, err
		}
		if found {
			if err := s.completeTopUp(ctx, tx, observations, t, txn.ID, now); err != nil {
				return out, err
			}
		}
	case subscriptionPayment:
		paid, amountErr := creditOf(txn)
		var granted int64
		if amountErr == nil && paid > 0 {
			granted = min(paid, SubscriptionCreditUSDMicros)
		}
		var grantID string
		if grantID, out.Grant, err = s.addGrant(ctx, tx, observations, acct, grantInput{
			Kind: LedgerSubscriptionCredit, Amount: granted, PaddleTransactionID: txn.ID, ExpireTime: expireTime,
		}, now); err != nil {
			return out, err
		}
		// addGrant reports telemetry only for a grant that this event added,
		// so a grant ID without telemetry names a grant of an earlier event.
		grantExisted := grantID != "" && out.Grant == nil
		if amountErr == nil && txn.Details.Totals.Subtotal != "" && paid == 0 && grantID == "" &&
			(source == accountSourceCheckout || source == accountSourceSubscription) {
			invoiceID, err := newID()
			if err != nil {
				return out, err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO zero_credit_subscription_invoices
				(invoice_id, billing_account_id, paddle_transaction_id, create_time)
				VALUES ($1, $2, $3, $4) ON CONFLICT (paddle_transaction_id) DO NOTHING`,
				invoiceID, accountID, txn.ID, now); err != nil {
				return out, fmt.Errorf("record zero-credit subscription invoice: %w", err)
			}
		}
		attrs := []slog.Attr{
			slog.String("paddle_event_id", ev.EventID),
			slog.String("billing_account_id", accountID),
			slog.String("paddle_transaction_id", txn.ID),
			slog.Int64("paid_usd_micros", paid),
		}
		if granted == 0 {
			s.logger.LogAttrs(ctx, slog.LevelError, "billing_subscription_credit_skipped", attrs...)
		} else if granted < SubscriptionCreditUSDMicros && out.Grant != nil {
			attrs = append(attrs, slog.Int64("granted_usd_micros", out.Grant.Amount))
			observations.pending = append(observations.pending, func() {
				s.logger.LogAttrs(ctx, slog.LevelWarn, "billing_subscription_credit_reduced", attrs...)
			})
		}
		if source == accountSourceCustomData {
			// The custom data of a checkout that the browser opened can name
			// any billing account, so it may add credit but never binds or
			// activates a subscription.
			if granted == 0 {
				out.Result = webhookIgnored
				return out, nil
			}
			s.logger.WarnContext(ctx, "billing_subscription_payment_unbound",
				slog.String("paddle_event_id", ev.EventID), slog.String("billing_account_id", accountID),
				slog.String("paddle_subscription_id", txn.SubscriptionID),
				slog.String("paddle_transaction_id", txn.ID))
		} else if err := s.activateFromPayment(ctx, tx, observations, acct, ev.EventID, txn, grantExisted, now); err != nil {
			return out, err
		}
	default:
		s.logger.WarnContext(ctx, "billing_transaction_not_credit",
			slog.String("billing_account_id", accountID), slog.String("paddle_transaction_id", txn.ID),
			slog.String("origin", txn.Origin))
		out.Result = webhookIgnored
		return out, nil
	}
	out.Result = webhookApplied
	return out, nil
}

// onPaymentFailed handles a failed payment: a failed one-time charge fails
// its top-up, and a failed renewal of the subscription emails the owners and
// admins. Failed attempts inside the checkout are ignored; the user sees
// them there.
func (s *Service) onPaymentFailed(ctx context.Context, tx pgx.Tx, observations *TxObservations, ev paddle.Event, now time.Time) (eventOutcome, error) {
	var txn paddle.Transaction
	if err := json.Unmarshal(ev.Data, &txn); err != nil || txn.ID == "" {
		return eventOutcome{Result: webhookInvalidPayload}, nil
	}
	out := eventOutcome{TransactionID: txn.ID}
	topUpID := chargeTopUpID(txn)
	accountID, source, err := resolveAccount(ctx, tx, txn.ID, txn.SubscriptionID, topUpID, txn.CustomData)
	if err != nil || accountID == "" {
		out.Result = webhookUnmatched
		return out, err
	}
	out.BillingAccountID = accountID
	acct, err := lockAccount(ctx, tx, accountID)
	if err != nil {
		return out, err
	}
	switch {
	case txn.Origin == paddle.OriginSubscriptionCharge || topUpID != "":
		t, found, err := loadTopUpForCharge(ctx, tx, accountID, topUpID)
		if err != nil {
			return out, err
		}
		if !found {
			out.Result = webhookIgnored
			return out, nil
		}
		if t.Status == TopUpFailed && t.FailureReason == FailureTimedOut {
			// Record the verified outcome for manual replay and release the
			// cap reservation for automatic top-ups. The timeout counted
			// the failure and queued a notice for automatic top-ups.
			if _, err := tx.Exec(ctx, `UPDATE top_ups SET failure_reason = $2, update_time = $3
				WHERE top_up_id = $1`, t.ID, FailurePaymentFailed, now); err != nil {
				return out, err
			}
			if t.Kind == TopUpManual {
				if err := s.notifyVerifiedTopUpFailure(ctx, tx, observations, t, now); err != nil {
					return out, err
				}
			}
		} else if err := s.failTopUp(ctx, tx, observations, acct, t.ID, FailurePaymentFailed, now); err != nil {
			return out, err
		}
	case txn.Origin == paddle.OriginWeb || txn.Origin == paddle.OriginAPI || acct.Deleted:
		out.Result = webhookIgnored
		return out, nil
	case txn.SubscriptionID != "" && source == accountSourceSubscription && txn.Origin == paddle.OriginSubscriptionRecurring:
		// The historical mapping finds the account. Only a renewal payment
		// can send the failed-renewal notice, so a failed immediate change
		// (subscription_update) falls through to the ignored result. The
		// current subscription determines eligibility.
		sub, err := LoadSubscription(ctx, tx, accountID, false)
		if err != nil {
			return out, err
		}
		if sub.PaddleSubscriptionID != txn.SubscriptionID {
			out.Result = webhookIgnored
			return out, nil
		}
		completed, err := hasSubscriptionPaymentCompleted(ctx, tx, accountID, txn.ID)
		if err != nil {
			return out, fmt.Errorf("read subscription payment completion: %w", err)
		}
		if completed {
			out.Result = webhookIgnored
			return out, nil
		}
		s.logger.WarnContext(ctx, "billing_subscription_payment_failed",
			slog.String("billing_account_id", accountID),
			slog.String("paddle_subscription_id", txn.SubscriptionID),
			slog.String("paddle_transaction_id", txn.ID))
		if err := s.enqueue(ctx, tx, observations, accountID, NotifyPaymentFailed, subscriptionFailureNotificationPrefix+txn.ID,
			map[string]string{
				notifyDetailPaymentScope:   notifyScopeSubscription,
				notifyDetailSubscriptionID: txn.SubscriptionID,
			}, now); err != nil {
			return out, err
		}
	default:
		out.Result = webhookIgnored
		return out, nil
	}
	out.Result = webhookApplied
	return out, nil
}

// onSubscription stores the subscription entity of a subscription event.
func (s *Service) onSubscription(ctx context.Context, tx pgx.Tx, observations *TxObservations, ev paddle.Event, now time.Time) (eventOutcome, error) {
	var entity paddle.Subscription
	if err := json.Unmarshal(ev.Data, &entity); err != nil || entity.ID == "" {
		return eventOutcome{Result: webhookInvalidPayload}, nil
	}
	if err := lockPaddleSubscription(ctx, tx, entity.ID); err != nil {
		return eventOutcome{}, err
	}
	// Compare provider timestamps at the precision of the stored state.
	if entity.UpdatedAt.IsZero() && entity.Status == paddle.SubscriptionStatusCanceled && entity.CanceledAt != nil {
		entity.UpdatedAt = *entity.CanceledAt
	}
	if entity.UpdatedAt.IsZero() {
		entity.UpdatedAt = ev.OccurredAt
	}
	entity.UpdatedAt = entity.UpdatedAt.Truncate(time.Microsecond)

	accountID, source, err := resolveAccount(ctx, tx, entity.TransactionID, entity.ID, "", entity.CustomData)
	if err != nil {
		return eventOutcome{}, err
	}
	if accountID == "" || source == accountSourceCustomData {
		// Browser custom data cannot bind a subscription. Keep only the
		// cancellation observation so a trusted checkout can resolve it.
		if entity.Status == paddle.SubscriptionStatusCanceled {
			err := storePendingSubscriptionCancellation(ctx, tx, entity.ID, ev.EventID, entity.UpdatedAt)
			return eventOutcome{Result: webhookPending}, err
		}
		if accountID == "" {
			s.logger.WarnContext(ctx, "billing_paddle_event_unmatched",
				slog.String("paddle_event_id", ev.EventID), slog.String("paddle_subscription_id", entity.ID))
		} else {
			s.logger.WarnContext(ctx, "billing_subscription_unbound",
				slog.String("paddle_event_id", ev.EventID), slog.String("billing_account_id", accountID),
				slog.String("paddle_subscription_id", entity.ID),
				slog.String("paddle_transaction_id", entity.TransactionID))
		}
		return eventOutcome{Result: webhookUnmatched}, nil
	}
	out := eventOutcome{BillingAccountID: accountID, TransactionID: entity.TransactionID}
	acct, err := lockAccount(ctx, tx, accountID)
	if err != nil {
		return out, err
	}
	applied, err := s.applyPaddleSubscription(ctx, tx, observations, acct, entity, now)
	if err != nil {
		return out, err
	}
	out.Result = webhookIgnored
	if applied {
		out.Result = webhookApplied
	}
	return out, nil
}

// lockPurchase takes a transaction-scoped advisory lock on a Paddle
// transaction. The grant of a purchase and the approved adjustments of the
// purchase run one after another, in either delivery order, because both
// webhook paths take this lock first and the billing account lock second.
// Without it, an adjustment that finds no grant and a grant that finds no
// pending adjustment could commit at the same time and lose the reversal.
func lockPurchase(ctx context.Context, tx pgx.Tx, transactionID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('paddle_credit_txn:' || $1::text, 0))`, transactionID)
	return err
}

// onAdjustment removes credit for an approved refund or chargeback of a
// purchase. Each adjustment applies once, also when Paddle sends it as
// created and again as updated. The amount is the tax-exclusive subtotal of
// the adjustment, at most the credit of the purchase that is not refunded
// yet; the balance can become negative. Paddle does not order its
// notifications, so an adjustment whose purchase has no credit grant yet is
// stored as pending, and the webhook that creates the grant applies it. The
// removal first expires the credit that is due when the purchase and account
// locks are held, so a grant that expired while the adjustment waited for
// them is not consumed: its expiry is an EXPIRY entry before the REFUND entry.
func (s *Service) onAdjustment(ctx context.Context, tx pgx.Tx, observations *TxObservations, ev paddle.Event, now time.Time) (eventOutcome, error) {
	var adj paddle.Adjustment
	if err := json.Unmarshal(ev.Data, &adj); err != nil || adj.ID == "" {
		return eventOutcome{Result: webhookInvalidPayload}, nil
	}
	out := eventOutcome{TransactionID: adj.TransactionID}
	switch adj.Action {
	case paddle.AdjustmentActionRefund, paddle.AdjustmentActionChargeback, paddle.AdjustmentActionChargebackReverse:
	default:
		out.Result = webhookIgnored
		return out, nil
	}
	if adj.Status != paddle.AdjustmentStatusApproved {
		out.Result = webhookIgnored
		return out, nil
	}
	reversal := adj.Action == paddle.AdjustmentActionChargebackReverse
	cents, err := paddle.ParseCents(adj.Totals.Subtotal)
	if err != nil {
		out.Result = webhookInvalidPayload
		return out, nil
	}
	if reversal {
		// Paddle does not document the sign of the totals of a reversal, so
		// the magnitude is the amount. math.MinInt64 has no magnitude.
		if cents == math.MinInt64 {
			out.Result = webhookInvalidPayload
			return out, nil
		}
		cents = max(cents, -cents)
	} else if cents < 0 {
		out.Result = webhookInvalidPayload
		return out, nil
	}
	amount, err := CentsToMicros(cents)
	if err != nil {
		return out, err
	}
	if adj.TransactionID == "" {
		s.logger.WarnContext(ctx, "billing_refund_without_grant",
			slog.String("paddle_event_id", ev.EventID), slog.String("paddle_adjustment_id", adj.ID))
		out.Result = webhookUnmatched
		return out, nil
	}
	if err := lockPurchase(ctx, tx, adj.TransactionID); err != nil {
		return out, err
	}
	var grantID, accountID string
	err = tx.QueryRow(ctx, `SELECT credit_grant_id::text, billing_account_id::text FROM credit_grants
		WHERE paddle_transaction_id = $1`, adj.TransactionID).Scan(&grantID, &accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := s.storePendingAdjustment(ctx, tx, observations, ev.EventID, pendingAdjustment{
			ID: adj.ID, TransactionID: adj.TransactionID, Action: adj.Action, Amount: amount,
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
	if _, err := s.applyPendingAdjustments(ctx, tx, observations, acct, grantID, adj.TransactionID, now); err != nil {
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
	pendingAdj := pendingAdjustment{ID: adj.ID, TransactionID: adj.TransactionID, Action: adj.Action, Amount: amount}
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
			if err := s.storePendingAdjustment(ctx, tx, observations, ev.EventID, pendingAdj, now); err != nil {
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

// storePendingAdjustment stores an approved adjustment that cannot apply yet:
// its purchase has no credit grant, or a reversal finds no chargeback to reverse.
// The adjustment ID keeps the row unique, so a repeated delivery stores one
// row.
func (s *Service) storePendingAdjustment(ctx context.Context, tx pgx.Tx, observations *TxObservations, eventID string, adj pendingAdjustment, now time.Time) error {
	var tag pgconn.CommandTag
	var err error
	if adj.Action == paddle.AdjustmentActionChargebackReverse {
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
		slog.String("paddle_event_id", eventID),
		slog.String("paddle_transaction_id", adj.TransactionID),
		slog.String("paddle_adjustment_id", adj.ID),
		slog.String("action", adj.Action),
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

// applyReversal restores the credit of one approved chargeback_reverse to the
// grant of its purchase. A reversal consumes at most the chargeback exposure
// of the grant: min(amount, chargebacks not reversed yet). Of the consumed
// amount it restores the credit that chargebacks removed and it cancels the
// rest, which a chargeback could not remove because the cap of the grant
// held it back. A refund of the purchase is not chargeback credit, so a
// reversal never restores it. Afterwards, the shortfall of a later chargeback
// that the restored credit now allows is removed (see
// reapplyChargebackShortfalls).
//
// It records the adjustment ID in credit_reversals, so a repeated delivery
// restores nothing. It restores nothing and records nothing while the grant
// has no chargeback exposure (reversalDeferred), because the chargeback that
// it reverses can still arrive, also when the grant lost credit to a refund.
// The caller holds the purchase lock and the lock of acct, owns tx and passes
// the clock read after both locks.
func (s *Service) applyReversal(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, grantID string, adj pendingAdjustment, fromPending bool, now time.Time) (reversalOutcome, error) {
	var refunded int64
	if err := tx.QueryRow(ctx, `SELECT refunded_usd_micros FROM credit_grants
		WHERE credit_grant_id = $1 FOR UPDATE`, grantID).Scan(&refunded); err != nil {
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
	consumed := min(adj.Amount, exposure)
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
		slog.String("paddle_transaction_id", adj.TransactionID),
		slog.String("paddle_adjustment_id", adj.ID),
		slog.Int64("amount_usd_micros", amount),
		slog.Int64("consumed_usd_micros", consumed),
		slog.Int64("balance_after_usd_micros", acct.Balance),
		slog.Bool("from_pending", fromPending),
	}
	observations.pending = append(observations.pending, func() {
		s.logger.LogAttrs(ctx, slog.LevelInfo, "billing_credit_restored", attrs...)
	})
	if err := s.reapplyChargebackShortfalls(ctx, tx, observations, acct, grantID, adj.TransactionID, fromPending, now); err != nil {
		return reversalDuplicate, err
	}
	return reversalApplied, nil
}

// reapplyChargebackShortfalls removes the credit that earlier chargebacks of
// the grant asked for and that the cap of the grant held back, as far as the
// credit that a reversal restored allows. Without it, a chargeback that
// arrives while the grant has already lost its credit to an earlier chargeback
// would record zero removed credit for good, and the reversal of the earlier
// chargeback would then leave the grant whole, although the later chargeback
// stands. The budget is the shortfall that no reversal cancelled, and at most
// the credit that the grant still has, so a refund keeps the credit it removed
// and the chargebacks that a reversal reversed stay reversed: the final state
// is the one that the chronological order gives. The shortfalls apply oldest
// first and add to the amount of their credit_refunds rows. The caller holds
// the purchase lock, the grant row lock and the lock of acct.
func (s *Service) reapplyChargebackShortfalls(ctx context.Context, tx pgx.Tx, observations *TxObservations, acct *accountState, grantID, transactionID string, fromPending bool, now time.Time) error {
	var original, refunded int64
	if err := tx.QueryRow(ctx, `SELECT original_usd_micros, refunded_usd_micros FROM credit_grants
		WHERE credit_grant_id = $1 FOR UPDATE`, grantID).Scan(&original, &refunded); err != nil {
		return err
	}
	exposure, outstanding, err := chargebackBalances(ctx, tx, grantID)
	if err != nil {
		return err
	}
	budget := min(exposure-outstanding, original-refunded)
	if budget <= 0 {
		return nil
	}
	type shortfall struct {
		AdjustmentID string
		Amount       int64
	}
	rows, err := tx.Query(ctx, `SELECT paddle_adjustment_id, requested_usd_micros - amount_usd_micros FROM credit_refunds
		WHERE credit_grant_id = $1 AND action = 'chargeback' AND requested_usd_micros > amount_usd_micros
		ORDER BY create_time, paddle_adjustment_id FOR UPDATE`, grantID)
	if err != nil {
		return err
	}
	shortfalls, err := pgx.CollectRows(rows, pgx.RowToStructByPos[shortfall])
	if err != nil {
		return err
	}
	for _, sf := range shortfalls {
		if budget <= 0 {
			break
		}
		take := min(budget, sf.Amount)
		entryID, err := s.removeCredit(ctx, tx, observations, acct, grantID, transactionID, take, now)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE credit_refunds SET amount_usd_micros = amount_usd_micros + $2,
				ledger_entry_id = COALESCE(ledger_entry_id, $3) WHERE paddle_adjustment_id = $1`,
			sf.AdjustmentID, take, entryID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE credit_grants SET refunded_usd_micros = refunded_usd_micros + $2
			WHERE credit_grant_id = $1`, grantID, take); err != nil {
			return err
		}
		budget -= take
		attrs := []slog.Attr{
			slog.String("billing_account_id", acct.ID),
			slog.String("credit_grant_id", grantID),
			slog.String("paddle_transaction_id", transactionID),
			slog.String("paddle_adjustment_id", sf.AdjustmentID),
			slog.String("action", paddle.AdjustmentActionChargeback),
			slog.Int64("amount_usd_micros", take),
			slog.Bool("from_pending", fromPending),
			slog.Bool("shortfall_reapplied", true),
			slog.Int64("balance_after_usd_micros", acct.Balance),
		}
		observations.pending = append(observations.pending, func() {
			s.logger.LogAttrs(ctx, slog.LevelInfo, "billing_credit_refunded", attrs...)
		})
	}
	return nil
}

// pendingAdjustment is an approved adjustment of a purchase: the Paddle
// adjustment ID, the purchase, the action and the tax-exclusive amount.
type pendingAdjustment struct {
	ID            string
	TransactionID string
	Action        string
	Amount        int64
}

// applyAdjustment removes the credit of one approved adjustment from the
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
		id, err := s.removeCredit(ctx, tx, observations, acct, grantID, adj.TransactionID, amount, now)
		if err != nil {
			return false, err
		}
		entryID = &id
	}
	// The row keeps the action and the requested amount: a chargeback
	// reversal restores only chargeback credit, and a chargeback that the cap
	// held back stays eligible until a reversal frees the credit.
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
		slog.String("paddle_transaction_id", adj.TransactionID),
		slog.String("paddle_adjustment_id", adj.ID),
		slog.String("action", adj.Action),
		slog.Int64("amount_usd_micros", amount),
		slog.Bool("from_pending", fromPending),
		slog.Int64("balance_after_usd_micros", acct.Balance),
	}
	observations.pending = append(observations.pending, func() {
		s.logger.LogAttrs(ctx, slog.LevelInfo, "billing_credit_refunded", attrs...)
	})
	return true, nil
}

// applyPendingAdjustments applies the approved adjustments that arrived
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
		if adj.Action == paddle.AdjustmentActionChargebackReverse {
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
		if adj.Action == paddle.AdjustmentActionChargebackReverse {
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
		AND (NOT p.reversal OR ` + chargebackExposureSQL("g.credit_grant_id") + ` > 0)`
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
			AND (NOT p.reversal OR `+chargebackExposureSQL("$2::uuid")+` > 0))`,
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
			slog.String("paddle_transaction_id", transactionID),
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
