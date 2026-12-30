// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

// paddleTransactionForCheckout returns the completed first payment of a
// subscription checkout. A non-empty customAccountID puts a billing account
// into its custom data, as a payment that the browser opened has it.
func paddleTransactionForCheckout(txnID, subID, customAccountID string, periodEnd time.Time) map[string]any {
	return paddletest.Transaction(paddletest.TransactionData{
		ID: txnID, SubscriptionID: subID, Origin: paddle.OriginWeb, BillingAccountID: customAccountID,
		PriceID: priceID, SubtotalCents: 1000, PeriodEnd: periodEnd,
	})
}

// subscriptionState returns the stored subscription and the nonpayment_since
// time of the billing account.
func (f *fixture) subscriptionState(acct string) (Subscription, *time.Time) {
	f.t.Helper()
	sub, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
	if err != nil {
		f.t.Fatal(err)
	}
	var since *time.Time
	if err := f.db.Pool.QueryRow(ctx(), `SELECT nonpayment_since FROM billing_accounts WHERE billing_account_id = $1`,
		acct).Scan(&since); err != nil {
		f.t.Fatal(err)
	}
	return sub, since
}

// TestSubscriptionPaymentReplayKeepsPastDue checks that a repeated completion
// of an applied payment, in a new event with the same or no billing period,
// does not recover a subscription that a later failed renewal made PAST_DUE.
// It adds no second grant, and the payment of another transaction still
// recovers the subscription.
func TestSubscriptionPaymentReplayKeepsPastDue(t *testing.T) {
	t.Parallel()
	currentEnd := time.Date(2030, time.March, 1, 0, 0, 0, 0, time.UTC)
	for name, replayEnd := range map[string]time.Time{
		"same period end":   currentEnd,
		"no billing period": {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			subID := f.activate(acct)
			if got := f.webhookResult(paddle.EventTransactionCompleted, renewal("txn_applied", subID, currentEnd)); got != webhookApplied {
				t.Fatalf("first completion result = %q, want applied", got)
			}
			f.pastDueAtPeriod(subID, currentEnd)
			before, sinceBefore := f.subscriptionState(acct)
			if before.Status != SubscriptionPastDue {
				t.Fatalf("subscription before the replay: %+v, want PAST_DUE", before)
			}

			if got := f.webhookResult(paddle.EventTransactionCompleted, renewal("txn_applied", subID, replayEnd)); got != webhookApplied {
				t.Fatalf("replay result = %q, want applied", got)
			}
			after, sinceAfter := f.subscriptionState(acct)
			if after.Status != SubscriptionPastDue || !equalTimePtr(after.CurrentPeriodEnd, before.CurrentPeriodEnd) ||
				!equalTimePtr(sinceAfter, sinceBefore) {
				t.Fatalf("replay changed the subscription: %+v since %v, want %+v since %v",
					after, sinceAfter, before, sinceBefore)
			}
			f.wantLedger(acct, wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd})
			if n := f.count(`SELECT count(*) FROM applied_subscription_payments WHERE paddle_transaction_id = 'txn_applied'`); n != 1 {
				t.Fatalf("applied payment rows = %d, want 1", n)
			}

			// The payment of another transaction still recovers the subscription.
			if got := f.webhookResult(paddle.EventTransactionCompleted, renewal("txn_recovery", subID, replayEnd)); got != webhookApplied {
				t.Fatalf("recovery result = %q, want applied", got)
			}
			recovered, _ := f.subscriptionState(acct)
			if recovered.Status != SubscriptionActive {
				t.Fatalf("subscription after another transaction: %+v, want ACTIVE", recovered)
			}
			f.wantLedger(acct,
				wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd},
				wantEntry{LedgerSubscriptionCredit, 10 * usd, 20 * usd})
		})
	}
}

func equalTimePtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// TestCustomDataGrantThenTrustedConfirmationActivates checks that a custom
// data payment, which adds a grant and never activates, does not stop the
// first trusted confirmation of the matching checkout from activating the
// subscription, and that a replay of the confirmation changes nothing.
func TestCustomDataGrantThenTrustedConfirmationActivates(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	subID := f.paddle.NewID("sub")
	periodEnd := f.clock.Now().AddDate(0, 1, 0).Truncate(time.Second)
	payment := paddleTransactionForCheckout("txn_checkout_grant", subID, acct, periodEnd)
	if got := f.webhookResult(paddle.EventTransactionCompleted, payment); got != webhookApplied {
		t.Fatalf("custom data payment result = %q, want applied", got)
	}
	f.wantLedger(acct, wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd})
	if sub, _ := f.subscriptionState(acct); sub.Status == SubscriptionActive {
		t.Fatalf("custom data payment activated the subscription: %+v", sub)
	}
	if n := f.count(`SELECT count(*) FROM applied_subscription_payments`); n != 0 {
		t.Fatalf("custom data payment recorded %d applied payments, want 0", n)
	}

	// The checkout of the same transaction is opened and confirmed later.
	txnID := f.checkout(acct)
	if _, err := f.db.Pool.Exec(ctx(), `UPDATE paddle_checkouts SET paddle_transaction_id = 'txn_checkout_grant' WHERE paddle_transaction_id = $1`, txnID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Pool.Exec(ctx(), `UPDATE subscriptions SET checkout_transaction_id = 'txn_checkout_grant' WHERE billing_account_id = $1`, acct); err != nil {
		t.Fatal(err)
	}
	trusted := paddleTransactionForCheckout("txn_checkout_grant", subID, "", periodEnd)
	if got := f.webhookResult(paddle.EventTransactionCompleted, trusted); got != webhookApplied {
		t.Fatalf("trusted confirmation result = %q, want applied", got)
	}
	sub, _ := f.subscriptionState(acct)
	if sub.Status != SubscriptionActive || sub.PaddleSubscriptionID != subID {
		t.Fatalf("subscription after the trusted confirmation: %+v, want ACTIVE of %s", sub, subID)
	}
	f.wantLedger(acct, wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd})

	f.pastDueAtPeriod(subID, periodEnd)
	if got := f.webhookResult(paddle.EventTransactionCompleted, trusted); got != webhookApplied {
		t.Fatalf("replay result = %q, want applied", got)
	}
	if sub, _ := f.subscriptionState(acct); sub.Status != SubscriptionPastDue {
		t.Fatalf("replay of the confirmation changed the subscription: %+v, want PAST_DUE", sub)
	}
}

func TestTrustedRenewalAfterMetadataGrantRecoversOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	periodEnd := f.clock.Now().AddDate(0, 1, 0).Truncate(time.Second)
	const txnID = "txn_metadata_then_renewal"
	payment := paddleTransactionForCheckout(txnID, "", acct, periodEnd)
	if got := f.webhookResult(paddle.EventTransactionCompleted, payment); got != webhookApplied {
		t.Fatalf("metadata payment = %q, want applied", got)
	}
	subID := f.activate(acct)
	for _, want := range []SubscriptionStatus{SubscriptionActive, SubscriptionPastDue} {
		f.pastDueAtPeriod(subID, periodEnd)
		if got := f.webhookResult(paddle.EventTransactionCompleted, renewal(txnID, subID, periodEnd)); got != webhookApplied {
			t.Fatalf("renewal result = %q, want applied", got)
		}
		if sub, _ := f.subscriptionState(acct); sub.Status != want {
			t.Fatalf("subscription status = %s, want %s", sub.Status, want)
		}
		f.wantLedger(acct, wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd})
	}
}
