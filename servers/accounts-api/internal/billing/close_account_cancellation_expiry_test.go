// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

// clockAdvancingTransport sets the fixture clock when the Paddle cancellation
// request of a subscription arrives, which stands for a cancellation that
// takes long enough for credit to become due.
type clockAdvancingTransport struct {
	next  http.RoundTripper
	clock *testClock
	to    time.Time
}

func (c clockAdvancingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/subscriptions/") && strings.HasSuffix(r.URL.Path, "/cancel") {
		c.clock.Set(c.to)
	}
	return c.next.RoundTrip(r)
}

// closeAccountResult is closeAccount that also returns the closure.
func (f *fixture) closeAccountResult(acct string) (AccountClosure, error) {
	f.t.Helper()
	var closure AccountClosure
	err := f.s.InObservedTx(ctx(), func(tx pgx.Tx, observations *TxObservations) error {
		var err error
		closure, err = f.s.CloseAccount(ctx(), tx, observations, acct)
		return err
	})
	return closure, err
}

// advanceDuringCancellation makes the service call Paddle through a client
// that sets the clock to to when the cancellation request is sent.
func (f *fixture) advanceDuringCancellation(to time.Time) {
	f.t.Helper()
	f.s.paddle = paddle.New(paddle.Config{
		BaseURL: f.paddle.URL,
		APIKey:  paddletest.APIKey,
		Client:  &http.Client{Transport: clockAdvancingTransport{next: http.DefaultTransport, clock: f.clock, to: to}},
	})
}

// closeWithGrantsDueAround creates an account with an active subscription, a
// grant of 10 USD that expires at the returned time and a grant of 25 USD that
// expires an hour later. The clock stands a minute before the first expiry.
func closeWithGrantsDueAround(f *fixture) (acct, first, second string, firstExpire time.Time) {
	acct = f.account()
	f.activate(acct)
	first = f.grant(acct, LedgerSubscriptionCredit, 10*usd)
	firstExpire = GrantExpireTime(f.clock.Now())
	f.clock.Advance(time.Hour)
	second = f.grant(acct, LedgerManualTopUp, 25*usd)
	f.clock.Set(firstExpire.Add(-time.Minute))
	return acct, first, second, firstExpire
}

// A grant that becomes due while the cancellation is in flight expires
// naturally: one EXPIRY entry and one billing_credit_expired log for it, and
// only the credit that is still usable counts as forfeited.
func TestCloseAccountExpiresCreditDueDuringCancellation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct, first, second, firstExpire := closeWithGrantsDueAround(f)
	f.advanceDuringCancellation(firstExpire.Add(time.Second))
	logs := f.captureLogs()

	closure, err := f.closeAccountResult(acct)
	if err != nil {
		t.Fatal(err)
	}
	if closure.ForfeitedUSDMicros != 25*usd {
		t.Fatalf("forfeited %d, want %d (the grant that expired during the cancellation is not forfeited)",
			closure.ForfeitedUSDMicros, 25*usd)
	}
	if f.cancelRequests() != 1 {
		t.Fatalf("%d immediate cancellations, want 1", f.cancelRequests())
	}
	f.wantLedger(acct,
		wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd},
		wantEntry{LedgerManualTopUp, 25 * usd, 35 * usd},
		wantEntry{LedgerExpiry, -10 * usd, 25 * usd},
		wantEntry{LedgerExpiry, -25 * usd, 0},
	)
	if f.remaining(first) != 0 || f.remaining(second) != 0 {
		t.Fatal("the closure left grant remainders")
	}
	got := expiredLogs(t, logs)
	if len(got) != 1 || got[0].GrantID != first || got[0].Amount != 10*usd || got[0].Balance != 25*usd {
		t.Fatalf("billing_credit_expired events = %+v, want one for the grant that expired during the cancellation", got)
	}
	// The worker finds nothing left to expire.
	f.s.RunOnce(ctx())
	if n := len(f.ledger(acct)); n != 4 {
		t.Fatalf("ledger has %d entries after the worker run, want 4", n)
	}
}

// Control: credit that is still usable when the cancellation finishes is
// forfeited, with no expiry log.
func TestCloseAccountForfeitsCreditStillUsableAfterCancellation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct, _, _, firstExpire := closeWithGrantsDueAround(f)
	f.advanceDuringCancellation(firstExpire.Add(-time.Second))
	logs := f.captureLogs()

	closure, err := f.closeAccountResult(acct)
	if err != nil {
		t.Fatal(err)
	}
	if closure.ForfeitedUSDMicros != 35*usd {
		t.Fatalf("forfeited %d, want %d", closure.ForfeitedUSDMicros, 35*usd)
	}
	f.wantLedger(acct,
		wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd},
		wantEntry{LedgerManualTopUp, 25 * usd, 35 * usd},
		wantEntry{LedgerExpiry, -10 * usd, 25 * usd},
		wantEntry{LedgerExpiry, -25 * usd, 0},
	)
	if got := expiredLogs(t, logs); len(got) != 0 {
		t.Fatalf("billing_credit_expired events = %+v, want none for forfeited credit", got)
	}
}

// A cancellation that fails after the credit became due leaves the billing
// account unchanged: no EXPIRY entry, no expiry log and no change of the
// grants or the subscription.
func TestCloseAccountCancellationFailureAfterCreditDueChangesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct, first, second, firstExpire := closeWithGrantsDueAround(f)
	f.advanceDuringCancellation(firstExpire.Add(time.Second))
	f.paddle.Fail("POST /subscriptions/", &paddletest.Failure{Status: http.StatusServiceUnavailable, Code: "unavailable"})
	logs := f.captureLogs()

	if err := f.closeAccount(acct); err == nil {
		t.Fatal("the closure succeeded although Paddle failed")
	}
	f.wantLedger(acct,
		wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd},
		wantEntry{LedgerManualTopUp, 25 * usd, 35 * usd},
	)
	if f.remaining(first) != 10*usd || f.remaining(second) != 25*usd {
		t.Fatal("the failed closure changed a grant")
	}
	stored, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
	if err != nil || stored.Status != SubscriptionActive {
		t.Fatalf("stored subscription = %+v, %v, want active", stored, err)
	}
	if got := expiredLogs(t, logs); len(got) != 0 {
		t.Fatalf("billing_credit_expired events after a failed closure = %+v", got)
	}
}
