// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

func (f *fixture) completeRenewal(accountID, subID, txnID string) {
	f.t.Helper()
	data := paddletest.Transaction(paddletest.TransactionData{
		ID: txnID, SubscriptionID: subID, Origin: paddle.OriginSubscriptionRecurring,
		PriceID: priceID, SubtotalCents: 1000,
	})
	if got := f.webhookResult(paddle.EventTransactionCompleted, data); got != webhookApplied {
		f.t.Fatalf("renewal completion result = %q, want applied", got)
	}
	var count int
	var amount int64
	if err := f.db.Pool.QueryRow(ctx(), `SELECT count(*), COALESCE(sum(original_usd_micros), 0)
		FROM credit_grants WHERE billing_account_id = $1 AND paddle_transaction_id = $2 AND source = $3`,
		accountID, txnID, LedgerSubscriptionCredit).Scan(&count, &amount); err != nil || count != 1 || amount != 10*usd {
		f.t.Fatalf("renewal grants = %d, amount = %d, err = %v, want one $10 grant", count, amount, err)
	}
}

func TestWebhookIgnoresPaidRenewalFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	accountID := f.account()
	subID := f.activate(accountID)
	const paidTxn = "txn_recovered_renewal"
	const unpaidTxn = "txn_unpaid_renewal"

	failureTime := f.clock.Now()
	f.clock.Advance(time.Minute)
	f.completeRenewal(accountID, subID, paidTxn)
	const paidFailureEvent = "evt_paid_renewal_failure"
	postFailure := func(eventID, txnID string) {
		t.Helper()
		body := paddletest.Event(eventID, paddle.EventTransactionPaymentFailed, failureTime, failedRenewal(txnID, subID))
		if code := f.deliver(body, paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body)); code != http.StatusOK {
			t.Fatalf("renewal failure: HTTP %d", code)
		}
	}
	postFailure(paidFailureEvent, paidTxn)
	postFailure(paidFailureEvent, paidTxn)
	var result string
	if err := f.db.Pool.QueryRow(ctx(), `SELECT result FROM paddle_events WHERE paddle_event_id = $1`,
		paidFailureEvent).Scan(&result); err != nil || result != webhookIgnored {
		t.Fatalf("paid renewal failure result = %q, err = %v, want ignored", result, err)
	}
	var count int
	if err := f.db.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_notifications WHERE dedup_key = $1`,
		"payment_failed/subscription/"+paidTxn).Scan(&count); err != nil || count != 0 {
		t.Fatalf("paid renewal notices = %d, err = %v, want 0", count, err)
	}

	postFailure("evt_unpaid_renewal_failure", unpaidTxn)
	postFailure("evt_unpaid_renewal_failure", unpaidTxn)
	postFailure("evt_unpaid_renewal_retry", unpaidTxn)
	if err := f.db.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_notifications WHERE dedup_key = $1`,
		"payment_failed/subscription/"+unpaidTxn).Scan(&count); err != nil || count != 1 {
		t.Fatalf("unpaid renewal notices = %d, err = %v, want 1", count, err)
	}
	for range 2 {
		if err := f.s.DeliverNotifications(ctx()); err != nil {
			t.Fatal(err)
		}
	}
	messages := f.email.Messages()
	if len(messages) != 2 || !strings.HasPrefix(messages[0].To, "admin-") || !strings.HasPrefix(messages[1].To, "owner-") {
		t.Fatalf("unpaid renewal should reach the admin and owner once each, got %+v", messages)
	}
	for _, msg := range messages {
		if msg.Kind != email.KindPaymentFailed || !strings.HasPrefix(msg.IdempotencyKey, "payment_failed/subscription/"+unpaidTxn+"/") {
			t.Errorf("unexpected renewal notice: kind = %q, key = %q", msg.Kind, msg.IdempotencyKey)
		}
	}
}

func (f *fixture) queueRenewalFailure(subID, txnID string) string {
	f.t.Helper()
	if got := f.webhookResult(paddle.EventTransactionPaymentFailed, failedRenewal(txnID, subID)); got != webhookApplied {
		f.t.Fatalf("failed renewal result = %q, want applied", got)
	}
	var id string
	if err := f.db.Pool.QueryRow(ctx(), `SELECT notification_id::text FROM billing_notifications WHERE dedup_key = $1`,
		"payment_failed/subscription/"+txnID).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func TestPaidRenewalNotificationSuppression(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"before attempt", "during second lookup", "between attempts", "legacy notice"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			accountID := f.account()
			subID := f.activate(accountID)
			const txnID = "txn_failed_then_recovered"
			id := f.queueRenewalFailure(subID, txnID)
			var logs bytes.Buffer
			f.s.logger = slog.New(slog.NewJSONHandler(&logs, nil))
			pay := func() { f.completeRenewal(accountID, subID, txnID) }
			var prior noticeState
			switch name {
			case "during second lookup":
				lookups := 0
				f.s.directory = notificationDirectoryFunc(func(ctx context.Context, userID string) (directory.User, error) {
					lookups++
					if lookups == 2 {
						prior = f.noticeState(id)
						if len(prior.Recipients) != 1 {
							t.Fatalf("one recipient should be recorded before the second lookup, got %+v", prior)
						}
						pay()
					}
					return f.dir.User(ctx, userID)
				})
			case "between attempts":
				f.s.email = &hookSender{next: f.email, before: func(_ context.Context, msg email.Message) error {
					if strings.HasPrefix(msg.To, "owner-") {
						return errSendTest
					}
					return nil
				}}
				if err := f.s.DeliverNotifications(ctx()); err != nil {
					t.Fatal(err)
				}
				prior = f.noticeState(id)
				if prior.Attempts != 1 || prior.Sent || prior.Abandoned || len(prior.Recipients) != 1 {
					t.Fatalf("want one recorded recipient after failed attempt, got %+v", prior)
				}
				f.s.email = f.email
				f.clock.Advance(2 * time.Minute)
				pay()
			case "legacy notice":
				if _, err := f.db.Pool.Exec(ctx(), `UPDATE billing_notifications
					SET details = details - 'paddle_subscription_id' WHERE notification_id = $1`, id); err != nil {
					t.Fatal(err)
				}
				pay()
			default:
				pay()
			}
			if err := f.s.DeliverNotifications(ctx()); err != nil {
				t.Fatal(err)
			}
			f.clock.Advance(10 * time.Minute)
			if err := f.s.DeliverNotifications(ctx()); err != nil {
				t.Fatal(err)
			}
			after := f.noticeState(id)
			if !after.Abandoned || after.Sent || after.Attempts != prior.Attempts ||
				!slices.Equal(after.Recipients, prior.Recipients) || len(f.email.Messages()) != len(prior.Recipients) {
				t.Fatalf("want an abandoned notice with prior deliveries intact, got %+v, prior %+v, emails %d",
					after, prior, len(f.email.Messages()))
			}
			if !strings.Contains(logs.String(), `"msg":"billing_notification_suppressed"`) ||
				strings.Count(logs.String(), `"reason":"subscription_payment_completed"`) != 1 {
				t.Fatalf("expected one suppression log, got %s", &logs)
			}
		})
	}
}

func TestRenewalNotificationGrantReadFailureBeforeSend(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	accountID := f.account()
	subID := f.activate(accountID)
	const txnID = "txn_read_failure"
	id := f.queueRenewalFailure(subID, txnID)
	f.s.directory = notificationDirectoryFunc(func(ctx context.Context, userID string) (directory.User, error) {
		if _, err := f.db.Pool.Exec(ctx, `ALTER TABLE credit_grants RENAME COLUMN source TO unavailable_source`); err != nil {
			t.Fatal(err)
		}
		return f.dir.User(ctx, userID)
	})
	if err := f.s.DeliverNotifications(ctx()); err == nil || !strings.Contains(err.Error(), "read subscription credit grant") {
		t.Fatalf("delivery error = %v, want the grant read error", err)
	}
	after := f.noticeState(id)
	if after.Sent || after.Abandoned || after.Attempts != 0 || len(after.Recipients) != 0 || len(f.email.Messages()) != 0 {
		t.Fatalf("grant read error should leave the notice pending, got %+v and %d emails", after, len(f.email.Messages()))
	}

	const eventID = "evt_grant_read_failure"
	body := paddletest.Event(eventID, paddle.EventTransactionPaymentFailed, f.clock.Now(), failedRenewal(txnID, subID))
	signature := paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body)
	if code := f.deliver(body, signature); code != http.StatusInternalServerError {
		t.Fatalf("grant read error: HTTP %d, want 500", code)
	}
	var count int
	if err := f.db.Pool.QueryRow(ctx(), `SELECT count(*) FROM paddle_events WHERE paddle_event_id = $1`,
		eventID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("events after rollback = %d, err = %v, want 0", count, err)
	}
	if _, err := f.db.Pool.Exec(ctx(), `ALTER TABLE credit_grants RENAME COLUMN unavailable_source TO source`); err != nil {
		t.Fatal(err)
	}
	f.completeRenewal(accountID, subID, txnID)
	if code := f.deliver(body, signature); code != http.StatusOK {
		t.Fatalf("grant read retry: HTTP %d, want 200", code)
	}
	var result string
	if err := f.db.Pool.QueryRow(ctx(), `SELECT result FROM paddle_events WHERE paddle_event_id = $1`,
		eventID).Scan(&result); err != nil || result != webhookIgnored {
		t.Fatalf("grant read retry result = %q, err = %v, want ignored", result, err)
	}
}
