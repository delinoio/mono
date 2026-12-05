// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"fmt"
	"net/http"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

// unconfirmedNotFoundCases are 404 answers to a one-time charge that do not
// carry the Paddle code not_found, so they do not confirm that the
// subscription is missing (for example a proxy page or a route error).
var unconfirmedNotFoundCases = []struct {
	name string
	set  func(f *fixture)
}{
	{"undecoded body", func(f *fixture) {
		f.paddle.Respond("POST /subscriptions/", http.StatusNotFound, "Not Found")
	}},
	{"other error code", func(f *fixture) {
		f.paddle.Respond("POST /subscriptions/", http.StatusNotFound, `{"error":{"code":"route_not_found"}}`)
	}},
	{"empty error code", func(f *fixture) {
		f.paddle.FailCharges(&paddletest.Failure{Status: http.StatusNotFound})
	}},
	{"truncated body", func(f *fixture) {
		f.paddle.FailCharges(&paddletest.Failure{Status: http.StatusNotFound, Truncate: true})
	}},
}

func countPaymentFailedEmails(t *testing.T, f *fixture) int {
	t.Helper()
	if err := f.s.DeliverNotifications(ctx()); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range f.email.Messages() {
		if m.Kind == email.KindPaymentFailed {
			n++
		}
	}
	return n
}

// wantChargeCount fails the test unless the fake Paddle server recorded
// exactly want one-time charge requests. The fake records a charge request
// before it returns a configured failure, so the count includes failed
// attempts and catches both a skipped and a repeated attempt.
func wantChargeCount(t *testing.T, f *fixture, when string, want int) {
	t.Helper()
	if n := len(f.paddle.Charges()); n != want {
		t.Fatalf("charge requests %s = %d, want %d", when, n, want)
	}
}

// An unconfirmed 404 leaves the manual top-up unknown, so the replay of the
// same idempotency key reuses the pending charge instead of failing for good.
func TestManualTopUpUnconfirmedNotFoundStaysPending(t *testing.T) {
	t.Parallel()
	for _, tc := range unconfirmedNotFoundCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			f.activate(acct)
			tc.set(f)

			wantConnectCode(t, "first CreateTopUp", f.manualTopUp(acct, topUpKey), connect.CodeUnavailable)
			wantStatuses(t, "after the 404", f.topUpStatuses(acct), "unknown")
			wantChargeCount(t, f, "after the first CreateTopUp", 1)
			wantConnectCode(t, "replay", f.manualTopUp(acct, topUpKey), connect.CodeUnavailable)
			wantStatuses(t, "after the replay", f.topUpStatuses(acct), "unknown")
			wantChargeCount(t, f, "after the replay", 1)
		})
	}
}

// An unconfirmed 404 on an automatic top-up keeps it pending: no counted
// failure and no email to the owners, and the worker does not charge again.
func TestAutoTopUpUnconfirmedNotFoundStaysPending(t *testing.T) {
	t.Parallel()
	for _, tc := range unconfirmedNotFoundCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			f.activate(acct)
			f.grant(acct, LedgerManualTopUp, 30*usd)
			f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)
			if res := f.deduct(acct, 25*usd); !res.AutoTopUpQueued {
				t.Fatal("a deduction below the threshold queued no top-up")
			}
			tc.set(f)

			for run := 1; run <= 2; run++ {
				if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
					t.Fatalf("ProcessAutoTopUps run %d: %v", run, err)
				}
				wantStatuses(t, "after the 404", f.topUpStatuses(acct), "unknown")
				wantChargeCount(t, f, fmt.Sprintf("after ProcessAutoTopUps run %d", run), 1)
			}
			if st, _ := loadSettings(ctx(), f.db.Pool, acct); st.ConsecutiveFailures != 0 || !st.AutoEnabled {
				t.Fatalf("settings = %+v, want no counted failure and automatic top-up still enabled", st)
			}
			if n := countPaymentFailedEmails(t, f); n != 0 {
				t.Fatalf("payment failure emails = %d, want none", n)
			}
		})
	}
}

// A 404 with the Paddle code not_found confirms that the subscription is
// missing, which keeps its definitive manual and automatic behavior.
func TestConfirmedNotFoundChargeKeepsDefinitiveFailure(t *testing.T) {
	t.Parallel()
	confirmed := &paddletest.Failure{Status: http.StatusNotFound, Code: paddle.CodeNotFound}

	t.Run("manual", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.activate(acct)
		f.paddle.FailCharges(confirmed)

		wantConnectCode(t, "first CreateTopUp", f.manualTopUp(acct, topUpKey), connect.CodeFailedPrecondition)
		wantStatuses(t, "after the 404", f.topUpStatuses(acct), "failed:no_subscription")
		wantConnectCode(t, "replay", f.manualTopUp(acct, topUpKey), connect.CodeFailedPrecondition)
	})

	t.Run("automatic", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.activate(acct)
		f.grant(acct, LedgerManualTopUp, 30*usd)
		f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)
		if res := f.deduct(acct, 25*usd); !res.AutoTopUpQueued {
			t.Fatal("a deduction below the threshold queued no top-up")
		}
		f.paddle.FailCharges(confirmed)

		if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
			t.Fatal(err)
		}
		wantStatuses(t, "after the 404", f.topUpStatuses(acct), "failed:no_subscription")
		if st, _ := loadSettings(ctx(), f.db.Pool, acct); st.ConsecutiveFailures != 1 {
			t.Fatalf("settings = %+v, want one counted failure", st)
		}
		if n := countPaymentFailedEmails(t, f); n == 0 {
			t.Fatal("no payment failure email for the confirmed missing subscription")
		}
	})
}

func TestClassifyChargeRequiresConfirmedNotFound(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want paddle.Outcome
	}{
		{"confirmed", &paddle.APIError{Status: http.StatusNotFound, Code: paddle.CodeNotFound}, paddle.OutcomeNotFound},
		{"undecoded", &paddle.APIError{Status: http.StatusNotFound}, paddle.OutcomeUnknown},
		{"other code", &paddle.APIError{Status: http.StatusNotFound, Code: "route_not_found"}, paddle.OutcomeUnknown},
		{"rejected", &paddle.APIError{Status: http.StatusBadRequest, Code: paddle.CodePaymentDeclined}, paddle.OutcomeRejected},
		{"gateway", &paddle.APIError{Status: http.StatusBadGateway}, paddle.OutcomeUnknown},
		{"accepted", nil, paddle.OutcomeOK},
	} {
		if got := classifyCharge(tc.err); got != tc.want {
			t.Errorf("%s: classifyCharge = %v, want %v", tc.name, got, tc.want)
		}
	}
}
