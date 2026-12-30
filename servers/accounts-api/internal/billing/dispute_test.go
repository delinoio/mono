// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

func dispute(action string) map[string]any {
	return paddletest.Adjustment("adj_"+action, action, "approved", "txn_buy", 1000)
}

// A warning holds new charges. Only a chargeback removes the credit.
func TestDisputeStopsChargesUntilItsDecision(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		decision string
		balance  int64
	}{
		{"chargeback_warning_reverse", 10 * usd},
		{"chargeback", 0},
	} {
		t.Run(string(tc.decision), func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			f.activate(acct)
			f.buyRecorded(acct, "txn_buy", 1000)

			f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated, dispute("chargeback_warning")), webhookIgnored)
			f.wantResult(f.webhookResult(paddle.EventAdjustmentUpdated, dispute("chargeback_warning")), webhookIgnored)
			if f.balance(acct) != 10*usd {
				t.Fatalf("balance of the open dispute = %d, want 10 USD", f.balance(acct))
			}
			wantConnectCode(t, "top-up during the dispute", f.manualTopUp(acct, topUpKey), connect.CodeFailedPrecondition)
			f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)
			if res := f.deduct(acct, 0); res.AutoTopUpQueued {
				t.Fatal("an automatic top-up was queued during the dispute")
			}
			if n := len(f.paddle.Charges()); n != 0 {
				t.Fatalf("charges during the dispute = %d, want 0", n)
			}

			f.webhookResult(paddle.EventAdjustmentUpdated, dispute(tc.decision))
			// A late event of the open dispute does not open it again.
			f.webhookResult(paddle.EventAdjustmentUpdated, dispute("chargeback_warning"))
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
	f.webhookResult(paddle.EventAdjustmentCreated, dispute("chargeback_warning"))
	if err := f.s.ProcessAutoTopUps(ctx()); err != nil {
		t.Fatal(err)
	}
	wantStatuses(t, "after the claim", f.topUpStatuses(acct), "failed:open_dispute")
	st, err := loadSettings(ctx(), f.db.Pool, acct)
	if err != nil || !st.AutoEnabled || st.ConsecutiveFailures != 0 || len(f.paddle.Charges()) != 0 {
		t.Fatalf("settings = %+v, %v with %d charges", st, err, len(f.paddle.Charges()))
	}
}

func TestDisputeOfMetadataOnlyPurchaseAllowsCharges(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.buy(acct, "txn_buy", 1000)
	f.enableAutoTopUp(acct, 10*usd, 25*usd, 100*usd)

	f.wantResult(f.webhookResult(paddle.EventAdjustmentCreated, dispute("chargeback_warning")), webhookIgnored)
	var open bool
	if err := f.db.Pool.QueryRow(ctx(), `SELECT open FROM payment_disputes WHERE order_id = 'txn_buy'`).Scan(&open); err != nil || !open {
		t.Fatalf("stored dispute open = %t, error = %v", open, err)
	}
	if balance := f.balance(acct); balance != 10*usd {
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
	if n := len(f.paddle.Charges()); n != 2 {
		t.Fatalf("charges during the dispute = %d, want 2", n)
	}
	f.checkInvariant(acct)
}
