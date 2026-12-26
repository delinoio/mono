// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
)

// WebhookPath is the route of the Polar webhook.
const WebhookPath = "POST /webhooks/polar"

// maxWebhookBytes bounds a webhook body. Polar notifications are far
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
	case eventType == polar.EventOrderPaid,
		eventType == polar.EventRefundCreated, eventType == polar.EventRefundUpdated,
		eventType == polar.EventDisputeCreated, eventType == polar.EventDisputeUpdated:
		return eventType
	case polar.IsSubscriptionEvent(eventType):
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

// WebhookHandler serves `POST /webhooks/polar`. It verifies the Standard
// Webhooks headers before it parses the body: a missing or invalid signature, or a timestamp more than 5 minutes off, gets 401 and changes
// nothing. A verified event is applied in the transaction that records its
// event ID, so a replayed event changes nothing; an error rolls everything
// back and answers 500, so Polar retries.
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
		if err := polar.VerifySignature(r.Header, body, s.webhookSecret, s.now(), polar.SignatureTolerance); err != nil {
			reason := "signature_mismatch"
			switch {
			case errors.Is(err, polar.ErrSignatureMissing):
				reason = "signature_missing"
			case errors.Is(err, polar.ErrSignatureMalformed):
				reason = "signature_malformed"
			case errors.Is(err, polar.ErrSignatureStale):
				reason = "signature_stale"
			}
			s.webhookRejected(ctx, w, http.StatusUnauthorized, webhookInvalidSignature, reason)
			return
		}
		ev, err := polar.ParseEvent(r.Header.Get(polar.HeaderWebhookID), body)
		if err != nil {
			s.webhookRejected(ctx, w, http.StatusBadRequest, webhookInvalidPayload, "invalid_event")
			return
		}
		start := time.Now()
		out, err := s.applyEvent(ctx, ev)
		attrs := []slog.Attr{
			slog.String("provider_event_id", ev.ID),
			slog.String("event_type", ev.Type),
			slog.String("billing_account_id", out.BillingAccountID),
			slog.String("provider_transaction_id", out.TransactionID),
			slog.Int64("duration_ms", time.Since(start).Milliseconds()),
		}
		if err != nil {
			s.metrics.Webhook(metricEventType(ev.Type), webhookError)
			s.logger.LogAttrs(ctx, slog.LevelError, "billing_provider_webhook_failed", append(attrs, slog.Any("error", err))...)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		s.metrics.Webhook(metricEventType(ev.Type), out.Result)
		s.logger.LogAttrs(ctx, slog.LevelInfo, "billing_provider_webhook", append(attrs, slog.String("result", out.Result))...)
		w.WriteHeader(http.StatusOK)
	})
}

func (s *Service) webhookRejected(ctx context.Context, w http.ResponseWriter, status int, result, reason string) {
	s.metrics.Webhook("unknown", result)
	s.logger.WarnContext(ctx, "billing_provider_webhook_rejected",
		slog.Int("status", status),
		slog.String("reason", reason))
	http.Error(w, http.StatusText(status), status)
}

// applyEvent records the event ID and applies the event in one transaction.
func (s *Service) applyEvent(ctx context.Context, ev polar.Event) (eventOutcome, error) {
	var out eventOutcome
	err := s.InObservedTx(ctx, func(tx pgx.Tx, observations *TxObservations) error {
		now := s.timestamp()
		out = eventOutcome{}
		tag, err := tx.Exec(ctx, `INSERT INTO paddle_events (paddle_event_id, event_type, occurred_at, result, process_time)
			VALUES ($1, $2, $3, 'processing', $4) ON CONFLICT (paddle_event_id) DO NOTHING`,
			ev.ID, ev.Type, nullTime(ev.Timestamp), now)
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
				WHERE paddle_event_id = $1`, ev.ID).Scan(&out.BillingAccountID)
		}
		switch {
		case ev.Type == polar.EventOrderPaid:
			out, err = s.onOrderPaid(ctx, tx, observations, ev, now)
		case polar.IsSubscriptionEvent(ev.Type):
			out, err = s.onSubscription(ctx, tx, observations, ev, now)
		case ev.Type == polar.EventRefundCreated, ev.Type == polar.EventRefundUpdated:
			out, err = s.onRefund(ctx, tx, observations, ev, now)
		case ev.Type == polar.EventDisputeCreated, ev.Type == polar.EventDisputeUpdated:
			out, err = s.onDispute(ctx, tx, observations, ev, now)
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
			WHERE paddle_event_id = $1`, ev.ID, out.Result, out.BillingAccountID)
		return err
	})
	if grant := out.Grant; err == nil && grant != nil {
		s.metrics.CreditGrant(string(grant.Kind))
		s.logger.InfoContext(ctx, "billing_credit_granted",
			slog.String("billing_account_id", out.BillingAccountID),
			slog.String("credit_grant_id", grant.ID),
			slog.String("source", string(grant.Kind)),
			slog.String("provider_transaction_id", out.TransactionID),
			slog.Int64("amount_usd_micros", grant.Amount),
			slog.Int64("debt_paid_usd_micros", grant.DebtPaid),
			slog.Int64("balance_after_usd_micros", grant.Balance))
	}
	return out, err
}

// eventTransactionID returns the ID of the order that the event data names (of
// the checkout for a subscription event), or "" when the event type has none
// or the data does not parse. It mirrors the handlers, which report the same
// ID in their outcome. A duplicate delivery uses it because it skips the
// handlers.
func eventTransactionID(ev polar.Event) string {
	var data struct {
		ID         string `json:"id"`
		OrderID    string `json:"order_id"`
		CheckoutID string `json:"checkout_id"`
	}
	if json.Unmarshal(ev.Data, &data) != nil {
		return ""
	}
	switch {
	case ev.Type == polar.EventOrderPaid:
		return data.ID
	case polar.IsSubscriptionEvent(ev.Type):
		return data.CheckoutID
	case ev.Type == polar.EventRefundCreated, ev.Type == polar.EventRefundUpdated,
		ev.Type == polar.EventDisputeCreated, ev.Type == polar.EventDisputeUpdated:
		return data.OrderID
	}
	return ""
}

func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// accountSource names the lookup that matched the billing account of a Polar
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
	// accountSourceMetadata is the `billing_account_id` metadata of an entity
	// that accounts-api did not record.
	accountSourceMetadata
)

// grantMatch returns what a grant stores about the lookup that matched its
// billing account. The caller has a matched account.
func (s accountSource) grantMatch() grantMatch {
	if s == accountSourceMetadata {
		return grantMatchMetadata
	}
	return grantMatchRecorded
}

// resolveAccount finds the billing account of a Polar entity and the lookup
// that matched: first through the checkouts and subscriptions that
// accounts-api recorded, then through the top-up ID of a top-up order, and
// last through the `billing_account_id` metadata. The metadata is only a
// fallback: a checkout link or a dashboard user of the Polar organization can
// set any value. It still names a billing account that exists. Only the
// recorded lookups may bind a subscription to a billing account, so callers
// must not change subscription state when the source is
// accountSourceMetadata.
func resolveAccount(ctx context.Context, tx pgx.Tx, checkoutID, subscriptionID, topUpID string, metadata map[string]any) (string, accountSource, error) {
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
		{`SELECT billing_account_id::text FROM paddle_checkouts WHERE paddle_transaction_id = $1`, checkoutID, accountSourceCheckout},
		{`SELECT billing_account_id::text FROM paddle_subscriptions WHERE paddle_subscription_id = $1`, subscriptionID, accountSourceSubscription},
	}
	if uuidv7.Valid(topUpID) {
		candidates = append(candidates, candidate{
			`SELECT billing_account_id::text FROM top_ups WHERE top_up_id = $1::uuid`, strings.ToLower(topUpID), accountSourceTopUp})
	}
	if id := polar.MetadataString(metadata, polar.MetadataBillingAccountID); uuidv7.Valid(id) {
		candidates = append(candidates, candidate{
			`SELECT billing_account_id::text FROM billing_accounts WHERE billing_account_id = $1::uuid`, strings.ToLower(id), accountSourceMetadata})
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

// creditOf returns the credit amount of an order: the amount after discounts
// and before tax, in cents converted to micro-USD.
func creditOf(order polar.Order) (int64, error) {
	if order.NetAmount == nil {
		return 0, errors.New("polar order has no net amount")
	}
	if *order.NetAmount < 0 {
		return 0, errors.New("polar net amount must be nonnegative")
	}
	return CentsToMicros(*order.NetAmount)
}

// loadTopUpForCharge returns the top-up of a top-up order in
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

// onOrderPaid adds the tax-exclusive credit of a paid
// order. A subscription payment grants at most $10.
func (s *Service) onOrderPaid(ctx context.Context, tx pgx.Tx, observations *TxObservations, ev polar.Event, now time.Time) (eventOutcome, error) {
	var order polar.Order
	if err := json.Unmarshal(ev.Data, &order); err != nil || order.ID == "" {
		return eventOutcome{Result: webhookInvalidPayload}, nil
	}
	out := eventOutcome{TransactionID: order.ID}
	// Serialize with the adjustments of this purchase before any other lock,
	// so a refund that arrives together with the payment either finds the
	// grant or is found as pending by the grant.
	if err := lockPurchase(ctx, tx, order.ID); err != nil {
		return out, err
	}
	topUpID := polar.MetadataString(order.Metadata, polar.MetadataTopUpID)
	topUpPayment := order.ProductID == s.topUpProductID || topUpID != ""
	subscriptionPayment := !topUpPayment && order.ProductID == s.subscriptionProductID
	if subscriptionPayment && order.SubscriptionID != "" {
		if err := lockProviderSubscription(ctx, tx, order.SubscriptionID); err != nil {
			return out, err
		}
	}
	accountID, source, err := resolveAccount(ctx, tx, order.CheckoutID, order.SubscriptionID, topUpID, order.Metadata)
	if err != nil {
		return out, err
	}
	if accountID == "" {
		s.logger.WarnContext(ctx, "billing_provider_event_unmatched",
			slog.String("provider_event_id", ev.ID), slog.String("provider_transaction_id", order.ID))
		out.Result = webhookUnmatched
		return out, nil
	}
	out.BillingAccountID = accountID
	acct, err := lockAccount(ctx, tx, accountID)
	if err != nil {
		return out, err
	}
	if acct.Deleted {
		s.logger.WarnContext(ctx, "billing_provider_event_for_deleted_account",
			slog.String("provider_event_id", ev.ID), slog.String("billing_account_id", accountID),
			slog.String("provider_transaction_id", order.ID))
		out.Result = webhookIgnored
		return out, nil
	}
	if !strings.EqualFold(order.Currency, "USD") {
		s.logger.ErrorContext(ctx, "billing_provider_currency_not_usd",
			slog.String("provider_event_id", ev.ID), slog.String("billing_account_id", accountID),
			slog.String("provider_transaction_id", order.ID), slog.String("currency", order.Currency))
		out.Result = webhookIgnored
		return out, nil
	}
	// The credit expires 12 months after the payment, also when the delivery
	// is late. Polar creates the event when the order is paid.
	expireTime := GrantExpireTime(now)
	if !ev.Timestamp.IsZero() {
		expireTime = GrantExpireTime(ev.Timestamp.UTC()).Truncate(time.Microsecond)
	}
	switch {
	case topUpPayment:
		amount, err := creditOf(order)
		if err != nil || amount <= 0 {
			s.logger.ErrorContext(ctx, "billing_provider_amount_invalid",
				slog.String("provider_event_id", ev.ID), slog.String("provider_transaction_id", order.ID))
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
					slog.String("provider_transaction_id", order.ID),
					slog.Int64("requested_usd_micros", t.Amount), slog.Int64("paid_usd_micros", amount))
			}
		} else {
			// A top-up order that accounts-api did not create, for example
			// from the Polar dashboard. It is a purchase of credit,
			// so it becomes a manual top-up grant.
			s.logger.WarnContext(ctx, "billing_charge_without_top_up",
				slog.String("billing_account_id", accountID), slog.String("provider_transaction_id", order.ID))
		}
		if _, out.Grant, err = s.addGrant(ctx, tx, observations, acct, grantInput{
			Kind: kind.LedgerKind(), Amount: amount, ProviderTransactionID: order.ID, ExpireTime: expireTime,
			Match: source.grantMatch(),
		}, now); err != nil {
			return out, err
		}
		if found {
			if err := s.completeTopUp(ctx, tx, observations, t, order.ID, now); err != nil {
				return out, err
			}
		}
	case subscriptionPayment:
		paid, amountErr := creditOf(order)
		var granted int64
		if amountErr == nil && paid > 0 {
			granted = min(paid, SubscriptionCreditUSDMicros)
		}
		var grantID string
		if grantID, out.Grant, err = s.addGrant(ctx, tx, observations, acct, grantInput{
			Kind: LedgerSubscriptionCredit, Amount: granted, ProviderTransactionID: order.ID, ExpireTime: expireTime,
			Match: source.grantMatch(),
		}, now); err != nil {
			return out, err
		}
		// addGrant reports telemetry only for a grant that this event added,
		// so a grant ID without telemetry names a grant of an earlier event.
		grantExisted := grantID != "" && out.Grant == nil
		if amountErr == nil && paid == 0 && grantID == "" &&
			(source == accountSourceCheckout || source == accountSourceSubscription) {
			invoiceID, err := newID()
			if err != nil {
				return out, err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO zero_credit_subscription_invoices
				(invoice_id, billing_account_id, paddle_transaction_id, create_time)
				VALUES ($1, $2, $3, $4) ON CONFLICT (paddle_transaction_id) DO NOTHING`,
				invoiceID, accountID, order.ID, now); err != nil {
				return out, fmt.Errorf("record zero-credit subscription invoice: %w", err)
			}
		}
		attrs := []slog.Attr{
			slog.String("provider_event_id", ev.ID),
			slog.String("billing_account_id", accountID),
			slog.String("provider_transaction_id", order.ID),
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
		if source == accountSourceMetadata {
			// Metadata that accounts-api did not record can name any billing
			// account, so it may add credit but never binds or activates a
			// subscription.
			if granted == 0 {
				out.Result = webhookIgnored
				return out, nil
			}
			s.logger.WarnContext(ctx, "billing_subscription_payment_unbound",
				slog.String("provider_event_id", ev.ID), slog.String("billing_account_id", accountID),
				slog.String("provider_subscription_id", order.SubscriptionID),
				slog.String("provider_transaction_id", order.ID))
		} else if err := s.activateFromPayment(ctx, tx, observations, acct, ev.ID, order, grantExisted, now); err != nil {
			return out, err
		}
	default:
		s.logger.WarnContext(ctx, "billing_transaction_not_credit",
			slog.String("billing_account_id", accountID), slog.String("provider_transaction_id", order.ID),
			slog.String("billing_reason", string(order.BillingReason)))
		out.Result = webhookIgnored
		return out, nil
	}
	out.Result = webhookApplied
	return out, nil
}

// onSubscription stores the subscription entity of a subscription event. A
// failed renewal also queues an email.
func (s *Service) onSubscription(ctx context.Context, tx pgx.Tx, observations *TxObservations, ev polar.Event, now time.Time) (eventOutcome, error) {
	var entity polar.Subscription
	if err := json.Unmarshal(ev.Data, &entity); err != nil || entity.ID == "" {
		return eventOutcome{Result: webhookInvalidPayload}, nil
	}
	if err := lockProviderSubscription(ctx, tx, entity.ID); err != nil {
		return eventOutcome{}, err
	}
	if entity.UpdateTime().IsZero() {
		entity.ModifiedAt = &ev.Timestamp
		if entity.Status == polar.SubscriptionStatusCanceled && entity.EndedAt != nil {
			entity.ModifiedAt = entity.EndedAt
		}
	}
	// Compare provider timestamps at the precision of the stored state.
	updateTime := entity.UpdateTime().UTC().Truncate(time.Microsecond)

	accountID, source, err := resolveAccount(ctx, tx, entity.CheckoutID, entity.ID, "", entity.Metadata)
	if err != nil {
		return eventOutcome{}, err
	}
	if accountID == "" || source == accountSourceMetadata {
		// Metadata that accounts-api did not record cannot bind a
		// subscription. Keep only the cancellation observation so a recorded
		// checkout can resolve it.
		if entity.Status == polar.SubscriptionStatusCanceled {
			err := storePendingSubscriptionCancellation(ctx, tx, entity.ID, ev.ID, updateTime)
			return eventOutcome{Result: webhookPending}, err
		}
		if accountID == "" {
			s.logger.WarnContext(ctx, "billing_provider_event_unmatched",
				slog.String("provider_event_id", ev.ID), slog.String("provider_subscription_id", entity.ID))
		} else {
			s.logger.WarnContext(ctx, "billing_subscription_unbound",
				slog.String("provider_event_id", ev.ID), slog.String("billing_account_id", accountID),
				slog.String("provider_subscription_id", entity.ID),
				slog.String("checkout_id", entity.CheckoutID))
		}
		return eventOutcome{Result: webhookUnmatched}, nil
	}
	out := eventOutcome{BillingAccountID: accountID, TransactionID: entity.CheckoutID}
	acct, err := lockAccount(ctx, tx, accountID)
	if err != nil {
		return out, err
	}
	applied, err := s.applySubscription(ctx, tx, observations, acct, entity, now)
	if err != nil {
		return out, err
	}
	out.Result = webhookIgnored
	if applied {
		out.Result = webhookApplied
		if entity.Status == polar.SubscriptionStatusPastDue && !acct.Deleted {
			if err := s.notifyRenewalFailure(ctx, tx, observations, accountID, entity, now); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

// notifyRenewalFailure emails the owners and admins that the payment of a
// renewal failed. Polar reports the failure only with the status `past_due`: it
// sends no event for the unpaid order. It retries the payment for up to 21
// days, and past_due_at stays the same meanwhile, so one failed renewal sends
// one notice. A caller must have stored the entity as the current subscription.
func (s *Service) notifyRenewalFailure(ctx context.Context, tx pgx.Tx, observations *TxObservations, accountID string, entity polar.Subscription, now time.Time) error {
	since := entity.UpdateTime()
	if entity.PastDueAt != nil {
		since = *entity.PastDueAt
	}
	s.logger.WarnContext(ctx, "billing_subscription_payment_failed",
		slog.String("billing_account_id", accountID),
		slog.String("provider_subscription_id", entity.ID))
	return s.enqueue(ctx, tx, observations, accountID, NotifyPaymentFailed,
		subscriptionFailureNotificationPrefix+entity.ID+"/"+since.UTC().Format(time.RFC3339Nano),
		map[string]string{
			notifyDetailPaymentScope:   notifyScopeSubscription,
			notifyDetailSubscriptionID: entity.ID,
		}, now)
}
