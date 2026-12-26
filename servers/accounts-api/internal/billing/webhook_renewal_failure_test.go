// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

// failedRenewal is the subscription entity after the payment of a renewal
// failed at since. Polar sends it with subscription.updated and
// subscription.past_due.
func failedRenewal(subID string, since time.Time) map[string]any {
	return map[string]any{
		"id": subID, "status": "past_due", "past_due_at": since, "modified_at": since,
		"cancel_at_period_end": false,
	}
}

func renewalNoticeKey(subID string, since time.Time) string {
	return subscriptionFailureNotificationPrefix + subID + "/" + since.UTC().Format(time.RFC3339Nano)
}

// renewalNoticeID returns the ID of the queued notice of a failed renewal.
func (f *fixture) renewalNoticeID(subID string, since time.Time) string {
	f.t.Helper()
	var id string
	if err := f.db.Pool.QueryRow(ctx(), `SELECT notification_id::text FROM billing_notifications WHERE dedup_key = $1`,
		renewalNoticeKey(subID, since)).Scan(&id); err != nil {
		f.t.Fatalf("renewal notice: %v", err)
	}
	return id
}

func (f *fixture) startReplacementCheckout(accountID, oldSub string) string {
	f.t.Helper()
	f.clock.Advance(2 * time.Minute)
	if code := f.webhook("subscription.canceled", map[string]any{
		"id": oldSub, "status": "canceled", "modified_at": f.clock.Now(),
	}); code != http.StatusOK {
		f.t.Fatalf("cancel original subscription: HTTP %d", code)
	}
	return f.checkout(accountID)
}

func (f *fixture) completeReplacementCheckout(txnID string) string {
	f.t.Helper()
	subID := f.polar.NewID()
	if code := f.webhook(polar.EventOrderPaid, polartest.Order(polartest.OrderData{
		ID: txnID, SubscriptionID: subID, BillingReason: polar.BillingReasonSubscriptionCreate, ProductID: subscriptionProductID, SubtotalCents: 1000,
	})); code != http.StatusOK {
		f.t.Fatalf("complete replacement checkout: HTTP %d", code)
	}
	return subID
}

func (f *fixture) failureNotices(accountID string) int {
	f.t.Helper()
	return f.count(`SELECT count(*) FROM billing_notifications WHERE billing_account_id = $1 AND kind = 'payment_failed'`, accountID)
}

// Only the current subscription sends a notice, and one failure sends one
// notice to every owner and admin, although Polar sends two events for it and
// an update for each retry of the payment.
func TestWebhookFailedRenewalRequiresCurrentSubscription(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	accountID := f.account()
	oldSub := f.activate(accountID)
	failureTime := f.clock.Now()
	checkoutID := f.startReplacementCheckout(accountID, oldSub)
	f.wantResult(f.webhookResult("subscription.past_due", failedRenewal(oldSub, failureTime)), webhookIgnored)
	currentSub := f.completeReplacementCheckout(checkoutID)
	f.wantResult(f.webhookResult("subscription.past_due", failedRenewal(oldSub, failureTime)), webhookIgnored)
	if n := f.failureNotices(accountID); n != 0 {
		t.Fatalf("notices for the earlier subscription = %d, want 0", n)
	}

	since := f.clock.Now()
	f.wantResult(f.webhookResult("subscription.updated", failedRenewal(currentSub, since)), webhookApplied)
	f.wantResult(f.webhookResult("subscription.past_due", failedRenewal(currentSub, since)), webhookApplied)
	retried := failedRenewal(currentSub, since)
	retried["modified_at"] = since.Add(time.Second)
	f.wantResult(f.webhookResult("subscription.updated", retried), webhookApplied)
	if n := f.failureNotices(accountID); n != 1 {
		t.Fatalf("notices for one failed renewal = %d, want 1", n)
	}
	sub, err := LoadSubscription(ctx(), f.db.Pool, accountID, false)
	if err != nil || sub.ProviderSubscriptionID != currentSub || sub.Status != SubscriptionPastDue {
		t.Fatalf("current subscription = %+v, err = %v", sub, err)
	}

	f.s.email = &hookSender{next: f.email, before: func(_ context.Context, msg email.Message) error {
		if strings.HasPrefix(msg.To, "admin-") {
			return errSendTest
		}
		return nil
	}}
	f.s.RunOnce(ctx())
	f.s.email = f.email
	f.clock.Advance(2 * time.Minute)
	f.s.RunOnce(ctx())
	messages := f.email.Messages()
	if len(messages) != 2 || !strings.HasPrefix(messages[0].To, "owner-") || !strings.HasPrefix(messages[1].To, "admin-") {
		t.Fatalf("want one delivery each to owner and admin, got %+v", messages)
	}
	for _, msg := range messages {
		if msg.Kind != email.KindPaymentFailed || !strings.HasPrefix(msg.IdempotencyKey, renewalNoticeKey(currentSub, since)+"/") {
			t.Errorf("unexpected delivery: kind = %q, key = %q", msg.Kind, msg.IdempotencyKey)
		}
	}
}

// A later failed renewal of the same subscription sends its own notice.
func TestWebhookEachFailedRenewalSendsANotice(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	accountID := f.account()
	subID := f.activate(accountID)
	first := f.clock.Now()
	f.webhookResult("subscription.past_due", failedRenewal(subID, first))
	f.webhookResult("subscription.active", map[string]any{"id": subID, "status": "active", "modified_at": first.Add(time.Hour)})
	f.webhookResult("subscription.past_due", failedRenewal(subID, first.AddDate(0, 1, 0)))
	if n := f.failureNotices(accountID); n != 2 {
		t.Fatalf("notices = %d, want 2", n)
	}
	// A paused subscription is not a failed payment.
	f.webhookResult("subscription.paused", map[string]any{"id": subID, "status": "paused", "modified_at": first.AddDate(0, 2, 0)})
	if n := f.failureNotices(accountID); n != 2 {
		t.Fatalf("notices after the pause = %d, want 2", n)
	}
}

// The order of a renewal that succeeds before the delivery of the notice
// suppresses it, also when no other subscription event arrived.
func TestPaidRenewalSuppressesTheQueuedNotice(t *testing.T) {
	t.Parallel()
	for _, discount := range []int64{0, 1000} {
		f := newFixture(t)
		accountID := f.account()
		subID := f.activate(accountID)
		since := f.clock.Now()
		f.webhookResult("subscription.past_due", failedRenewal(subID, since))
		id := f.renewalNoticeID(subID, since)
		f.wantResult(f.webhookResult(polar.EventOrderPaid, polartest.Order(polartest.OrderData{
			ID: f.polar.NewID(), SubscriptionID: subID, BillingReason: polar.BillingReasonSubscriptionCycle,
			ProductID: subscriptionProductID, SubtotalCents: 1000, DiscountCents: discount, PeriodEnd: since.AddDate(0, 1, 0),
		})), webhookApplied)
		if err := f.s.DeliverNotifications(ctx()); err != nil {
			t.Fatal(err)
		}
		if state := f.noticeState(id); !state.Abandoned || state.Sent || len(f.email.Messages()) != 0 {
			t.Fatalf("notice after the payment = %+v with %d emails, want none", state, len(f.email.Messages()))
		}
	}
}

func TestFailedRenewalDeliveryRechecksSubscription(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"before attempt", "during lookup", "between attempts", "legacy"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			accountID := f.account()
			oldSub := f.activate(accountID)
			since := f.clock.Now()
			f.wantResult(f.webhookResult("subscription.past_due", failedRenewal(oldSub, since)), webhookApplied)
			id := f.renewalNoticeID(oldSub, since)
			replace := func() {
				f.completeReplacementCheckout(f.startReplacementCheckout(accountID, oldSub))
			}
			var prior noticeState
			lookups := 0
			switch name {
			case "during lookup":
				f.s.directory = notificationDirectoryFunc(func(ctx context.Context, userID string) (directory.User, error) {
					lookups++
					if lookups == 1 {
						replace()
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
				f.s.RunOnce(ctx())
				prior = f.noticeState(id)
				if prior.Attempts != 1 || prior.Sent || prior.Abandoned || len(prior.Recipients) != 1 || len(f.email.Messages()) != 1 {
					t.Fatalf("expected one recorded delivery after the first attempt, got %+v", prior)
				}
				f.s.email = f.email
				replace()
			case "legacy":
				if _, err := f.db.Pool.Exec(ctx(), `UPDATE billing_notifications
					SET details = details - 'paddle_subscription_id' WHERE notification_id = $1`, id); err != nil {
					t.Fatal(err)
				}
				replace()
			default:
				replace()
			}
			f.s.RunOnce(ctx())
			after := f.noticeState(id)
			sends := len(f.email.Messages())
			if name == "legacy" {
				if !after.Sent || after.Abandoned || len(after.Recipients) != 2 || sends != 2 {
					t.Fatalf("legacy notice: state %+v, sends %d", after, sends)
				}
				return
			}
			if !after.Abandoned || after.Sent || after.Attempts != prior.Attempts ||
				!slices.Equal(after.Recipients, prior.Recipients) || sends != len(prior.Recipients) {
				t.Fatalf("stale notice: state %+v, sends %d, prior state %+v", after, sends, prior)
			}
			if name == "during lookup" && lookups != 1 {
				t.Fatalf("recipient lookups = %d, want 1", lookups)
			}
		})
	}
}
