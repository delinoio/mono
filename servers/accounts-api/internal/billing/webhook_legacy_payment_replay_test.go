// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
)

// forgetAppliedPayments deletes the markers of applied payments, which leaves
// the state of a payment that an earlier release applied: the credit grant
// exists and nothing records the activation.
func (f *fixture) forgetAppliedPayments() {
	f.t.Helper()
	if _, err := f.db.Pool.Exec(ctx(), `DELETE FROM applied_subscription_payments`); err != nil {
		f.t.Fatal(err)
	}
}

// TestLegacyAppliedPaymentReplayKeepsPastDue checks that a redelivery of a
// renewal that an earlier release applied, whose grant exists and whose marker
// row does not, does not recover a later PAST_DUE subscription and adds no
// second grant, and that a new transaction or a later billing period still
// recovers it.
func TestLegacyAppliedPaymentReplayKeepsPastDue(t *testing.T) {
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
			if got := f.webhookResult(paddle.EventTransactionCompleted, renewal("txn_legacy", subID, currentEnd)); got != webhookApplied {
				t.Fatalf("first completion result = %q, want applied", got)
			}
			f.forgetAppliedPayments()
			f.pastDueAtPeriod(subID, currentEnd)
			before, sinceBefore := f.subscriptionState(acct)
			if before.Status != SubscriptionPastDue {
				t.Fatalf("subscription before the replay: %+v, want PAST_DUE", before)
			}

			if got := f.webhookResult(paddle.EventTransactionCompleted, renewal("txn_legacy", subID, replayEnd)); got != webhookApplied {
				t.Fatalf("replay result = %q, want applied", got)
			}
			after, sinceAfter := f.subscriptionState(acct)
			if after.Status != SubscriptionPastDue || !equalTimePtr(after.CurrentPeriodEnd, before.CurrentPeriodEnd) ||
				!equalTimePtr(sinceAfter, sinceBefore) {
				t.Fatalf("replay changed the subscription: %+v since %v, want %+v since %v",
					after, sinceAfter, before, sinceBefore)
			}
			f.wantLedger(acct, wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd})
			if n := f.count(`SELECT count(*) FROM applied_subscription_payments`); n != 0 {
				t.Fatalf("applied payment rows = %d, want 0", n)
			}

			// Another transaction of the same period still recovers the subscription.
			if got := f.webhookResult(paddle.EventTransactionCompleted, renewal("txn_new", subID, replayEnd)); got != webhookApplied {
				t.Fatalf("recovery result = %q, want applied", got)
			}
			if sub, _ := f.subscriptionState(acct); sub.Status != SubscriptionActive {
				t.Fatalf("subscription after another transaction: %+v, want ACTIVE", sub)
			}
			f.wantLedger(acct,
				wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd},
				wantEntry{LedgerSubscriptionCredit, 10 * usd, 20 * usd})
		})
	}
}

// TestLegacyAppliedPaymentOfLaterPeriodRecovers checks that the redelivery of
// a pre-marker payment whose billing period ends after the current period is
// a genuinely new renewal for the subscription and recovers it once.
func TestLegacyAppliedPaymentOfLaterPeriodRecovers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	subID := f.activate(acct)
	currentEnd := time.Date(2030, time.March, 1, 0, 0, 0, 0, time.UTC)
	laterEnd := currentEnd.AddDate(0, 1, 0)
	if got := f.webhookResult(paddle.EventTransactionCompleted, renewal("txn_legacy_later", subID, laterEnd)); got != webhookApplied {
		t.Fatalf("first completion result = %q, want applied", got)
	}
	f.forgetAppliedPayments()
	f.pastDueAtPeriod(subID, currentEnd)

	if got := f.webhookResult(paddle.EventTransactionCompleted, renewal("txn_legacy_later", subID, laterEnd)); got != webhookApplied {
		t.Fatalf("replay result = %q, want applied", got)
	}
	if sub, _ := f.subscriptionState(acct); sub.Status != SubscriptionActive {
		t.Fatalf("subscription after the later period payment: %+v, want ACTIVE", sub)
	}
	f.wantLedger(acct, wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd})
}
