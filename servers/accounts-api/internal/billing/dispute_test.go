// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

func dispute(status polar.DisputeStatus) map[string]any {
	return map[string]any{"id": "dis_1", "status": status, "order_id": "txn_buy", "amount": 1000, "tax_amount": 100, "currency": "usd"}
}

// An open dispute removes the credit of its purchase once and stops new
// charges. The decision permits charges again: a won dispute restores the
// credit, and a lost one keeps it removed.
func TestDisputeStopsChargesUntilItsDecision(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		decision polar.DisputeStatus
		balance  int64
	}{
		{polar.DisputeStatusWon, 10 * usd},
		{polar.DisputeStatusLost, 0},
	} {
		t.Run(string(tc.decision), func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			f.activate(acct)
			f.buyRecorded(acct, "txn_buy", 1000)

			f.wantResult(f.webhookResult(polar.EventDisputeCreated, dispute(polar.DisputeStatusEarlyWarning)), webhookIgnored)
			if f.balance(acct) != 10*usd {
				t.Fatalf("balance after the early warning = %d", f.balance(acct))
			}
			f.wantResult(f.webhookResult(polar.EventDisputeCreated, dispute(polar.DisputeStatusNeedsResponse)), webhookApplied)
			f.wantResult(f.webhookResult(polar.EventDisputeUpdated, dispute(polar.DisputeStatusUnderReview)), webhookIgnored)
			if f.balance(acct) != 0 {
				t.Fatalf("balance of the open dispute = %d, want 0", f.balance(acct))
			}
			wantConnectCode(t, "top-up during the dispute", f.manualTopUp(acct, topUpKey), connect.CodeFailedPrecondition)
			f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)
			if res := f.deduct(acct, 0); res.AutoTopUpQueued {
				t.Fatal("an automatic top-up was queued during the dispute")
			}
			if n := len(f.polar.Charges()); n != 0 {
				t.Fatalf("charges during the dispute = %d, want 0", n)
			}

			f.webhookResult(polar.EventDisputeUpdated, dispute(tc.decision))
			// A late event of the open dispute does not open it again.
			f.webhookResult(polar.EventDisputeUpdated, dispute(polar.DisputeStatusNeedsResponse))
			if f.balance(acct) != tc.balance {
				t.Fatalf("balance after the decision = %d, want %d", f.balance(acct), tc.balance)
			}
			if err := f.manualTopUp(acct, topUpKey); err != nil {
				t.Fatalf("top-up after the decision = %v", err)
			}
			f.checkInvariant(acct)
		})
	}
}

// A top-up that was queued before the dispute is not charged and does not
// count as a failure.
func TestDisputeStopsAQueuedAutoTopUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.buyRecorded(acct, "txn_buy", 1000)
	f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)
	if res := f.deduct(acct, usd); !res.AutoTopUpQueued {
		t.Fatal("no top-up queued")
	}
	f.webhookResult(polar.EventDisputeCreated, dispute(polar.DisputeStatusNeedsResponse))
	if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
		t.Fatal(err)
	}
	wantStatuses(t, "after the claim", f.topUpStatuses(acct), "failed:open_dispute")
	st, err := loadSettings(ctx(), f.db.Pool, acct)
	if err != nil || !st.AutoEnabled || st.ConsecutiveFailures != 0 || len(f.polar.Charges()) != 0 {
		t.Fatalf("settings = %+v, %v with %d charges", st, err, len(f.polar.Charges()))
	}
}

func TestDisputeOfMetadataOnlyPurchaseAllowsCharges(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.buy(acct, "txn_buy", 1000)
	f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)

	f.wantResult(f.webhookResult(polar.EventDisputeCreated, dispute(polar.DisputeStatusNeedsResponse)), webhookApplied)
	var open bool
	if err := f.db.Pool.QueryRow(ctx(), `SELECT open FROM payment_disputes WHERE dispute_id = 'dis_1'`).Scan(&open); err != nil || !open {
		t.Fatalf("stored dispute open = %t, error = %v", open, err)
	}
	if balance := f.balance(acct); balance != 0 {
		t.Fatalf("balance during the dispute = %d, want 0", balance)
	}

	if err := f.manualTopUp(acct, topUpKey); err != nil {
		t.Fatalf("manual top-up during the dispute: %v", err)
	}
	wantStatuses(t, "after the manual charge", f.topUpStatuses(acct), "charged")
	if res := f.deduct(acct, usd); !res.AutoTopUpQueued {
		t.Fatal("no automatic top-up queued during the dispute")
	}

	if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
		t.Fatal(err)
	}
	wantStatuses(t, "after the claim", f.topUpStatuses(acct), "charged", "charged")
	if n := len(f.polar.Charges()); n != 2 {
		t.Fatalf("charges during the dispute = %d, want 2", n)
	}
	f.checkInvariant(acct)
}

// When the bank wants the customer to authenticate the payment, the top-up
// returns a page where the customer pays. A replay returns a page for the
// same order and charges nothing, and the paid order adds the credit.
func TestManualTopUpReturnsThePaymentPage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	logs := f.captureLogs()
	f.polar.FailCharges(&polartest.Failure{Status: http.StatusPaymentRequired, Code: polar.CodePaymentActionRequired})

	create := func() string {
		t.Helper()
		link, err := f.s.CreateTopUp(ctx(), acct, "admin-user", topUpKey, 25*usd, TopUpNewCharge, noAuthorization, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return link
	}
	link := create()
	charge := f.polar.Charges()[0]
	orderID := strings.TrimSuffix(strings.TrimPrefix(charge.Path, "/v1/orders/"), "/finalize")
	if want := "https://polar.example.test/delino/portal/orders/" + orderID + "/pay?customer_session_token=polar_cst_secret"; link != want {
		t.Fatalf("payment page = %q, want %q", link, want)
	}
	wantStatuses(t, "after the charge", f.topUpStatuses(acct), "failed:payment_action_required")
	if again := create(); again != link || len(f.polar.Charges()) != 1 {
		t.Fatalf("replay = %q with %d charges", again, len(f.polar.Charges()))
	}

	// A failed session is retryable with the same key.
	f.polar.Fail("POST /v1/customer-sessions/", &polartest.Failure{Status: http.StatusServiceUnavailable, Code: "unavailable"})
	wantConnectCode(t, "replay without a session", f.manualTopUp(acct, topUpKey), connect.CodeUnavailable)

	f.completeCharge(charge, 2500)
	wantStatuses(t, "after the payment", f.topUpStatuses(acct), "completed")
	f.wantCredit(acct, 1, 1)
	if strings.Contains(logs.String(), "polar_cst_secret") {
		t.Fatalf("the logs hold the session token: %s", logs)
	}
}
