// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"fmt"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

// recorded records the checkout of the order, so that the purchase matches the
// billing account through it. An order of the purchase helper otherwise matches
// only through its metadata.
func (f *fixture) recorded(acct string, order map[string]any) map[string]any {
	f.t.Helper()
	checkoutID, _ := order["checkout_id"].(string)
	if checkoutID == "" {
		checkoutID = fmt.Sprint("co_", order["id"])
		order["checkout_id"] = checkoutID
	}
	if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO paddle_checkouts (paddle_transaction_id, billing_account_id, create_time)
		VALUES ($1, $2, $3) ON CONFLICT (paddle_transaction_id) DO NOTHING`, checkoutID, acct, f.clock.Now()); err != nil {
		f.t.Fatal(err)
	}
	return order
}

// buyRecorded is f.buy with a recorded match.
func (f *fixture) buyRecorded(acct, txnID string, cents int64) {
	f.t.Helper()
	order := f.recorded(acct, purchase(txnID, acct, LedgerManualTopUp, cents))
	f.wantResult(f.webhookResult(polar.EventOrderPaid, order), webhookApplied)
}

func (f *fixture) grantRemaining(txnID string) int64 {
	f.t.Helper()
	var remaining int64
	if err := f.db.Pool.QueryRow(ctx(), `SELECT remaining_usd_micros FROM credit_grants WHERE paddle_transaction_id = $1`,
		txnID).Scan(&remaining); err != nil {
		f.t.Fatal(err)
	}
	return remaining
}

// TestMetadataGrantReversalKeepsUnrelatedCredit checks that a refund or a
// chargeback of a purchase that matched only through metadata removes no
// credit of another grant and creates no debt.
func TestMetadataGrantReversalKeepsUnrelatedCredit(t *testing.T) {
	t.Parallel()
	for _, action := range []polar.AdjustmentAction{polar.AdjustmentRefund, polar.AdjustmentChargeback} {
		t.Run(string(action), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			f.buy(acct, "txn_meta", 1000)
			f.clock.Advance(time.Hour)
			f.buyRecorded(acct, "txn_own", 2000)
			// The usage exhausts the older metadata grant only.
			f.deduct(acct, 10*usd)

			for range 2 {
				f.adjust("adj", action, "approved", "txn_meta", 1000)
			}
			if f.balance(acct) != 20*usd || f.grantRemaining("txn_own") != 20*usd || f.grantRefunded("txn_meta") != 0 {
				t.Fatalf("balance %d, own remaining %d, refunded %d",
					f.balance(acct), f.grantRemaining("txn_own"), f.grantRefunded("txn_meta"))
			}
			f.wantLedger(acct,
				wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
				wantEntry{LedgerManualTopUp, 20 * usd, 30 * usd},
				wantEntry{LedgerUsage, -10 * usd, 20 * usd},
			)
			f.checkInvariant(acct)
		})
	}
}

func TestMetadataGrantReversalRemovesOnlyRemainingCredit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_meta", 1000)
	f.clock.Advance(time.Hour)
	f.buyRecorded(acct, "txn_own", 2000)
	f.deduct(acct, 4*usd)

	f.wantResult(f.adjust("adj_cb", polar.AdjustmentChargeback, "approved", "txn_meta", 1000), webhookApplied)
	f.wantResult(f.adjust("adj_cb", polar.AdjustmentChargeback, "approved", "txn_meta", 1000), webhookIgnored)
	if f.balance(acct) != 20*usd || f.grantRefunded("txn_meta") != 6*usd {
		t.Fatalf("balance %d, refunded %d", f.balance(acct), f.grantRefunded("txn_meta"))
	}
	// A won dispute restores only what the chargeback removed.
	f.wantResult(f.adjust("adj_cb", polar.AdjustmentChargebackReverse, "approved", "txn_meta", 1000), webhookApplied)
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerManualTopUp, 20 * usd, 30 * usd},
		wantEntry{LedgerUsage, -4 * usd, 26 * usd},
		wantEntry{LedgerRefund, -6 * usd, 20 * usd},
		wantEntry{LedgerChargebackReversal, 6 * usd, 26 * usd},
	)
	f.checkInvariant(acct)
}

func TestMetadataGrantReversalKeepsDebt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_meta", 1000)
	f.deduct(acct, 14*usd)
	f.wantResult(f.adjust("adj_ref", polar.AdjustmentRefund, "approved", "txn_meta", 1000), webhookApplied)
	if f.balance(acct) != -4*usd || len(f.ledger(acct)) != 2 {
		t.Fatalf("balance %d, entries %d", f.balance(acct), len(f.ledger(acct)))
	}
	f.checkInvariant(acct)
}

func TestMetadataGrantCappedRefundUsesOnlyRestoredRemainingCredit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_meta", 1000)
	f.clock.Advance(time.Hour)
	f.buyRecorded(acct, "txn_own", 2000)
	f.deduct(acct, 4*usd)

	f.wantResult(f.adjust("adj_cb", polar.AdjustmentChargeback, "approved", "txn_meta", 1000), webhookApplied)
	f.wantResult(f.adjust("adj_refund", polar.AdjustmentRefund, "approved", "txn_meta", 1000), webhookApplied)
	f.wantResult(f.adjust("adj_cb", polar.AdjustmentChargebackReverse, "approved", "txn_meta", 1000), webhookApplied)
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerManualTopUp, 20 * usd, 30 * usd},
		wantEntry{LedgerUsage, -4 * usd, 26 * usd},
		wantEntry{LedgerRefund, -6 * usd, 20 * usd},
		wantEntry{LedgerChargebackReversal, 6 * usd, 26 * usd},
		wantEntry{LedgerRefund, -6 * usd, 20 * usd},
	)
	if own, refunded := f.grantRemaining("txn_own"), f.grantRefunded("txn_meta"); own != 20*usd || refunded != 6*usd {
		t.Fatalf("unrelated credit %d, grant refunded %d, want %d and %d", own, refunded, 20*usd, 6*usd)
	}
	f.checkInvariant(acct)
}

// A refund that arrives before its purchase has the same effect.
func TestMetadataGrantPendingReversalRemovesOnlyRemainingCredit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buyRecorded(acct, "txn_own", 2000)
	f.deduct(acct, 24*usd)
	f.wantResult(f.adjust("adj_ref", polar.AdjustmentRefund, "approved", "txn_meta", 1000), webhookPending)
	f.buy(acct, "txn_meta", 1000)
	// The purchase pays off 4 USD of debt; the refund removes the other 6.
	if f.balance(acct) != 0 || f.grantRefunded("txn_meta") != 6*usd || f.pendingCount() != 0 {
		t.Fatalf("balance %d, refunded %d, pending %d", f.balance(acct), f.grantRefunded("txn_meta"), f.pendingCount())
	}
	f.checkInvariant(acct)
}

// The shortfall that a won dispute frees for a later chargeback also stays
// within the credit of the grant.
func TestMetadataGrantShortfallKeepsUnrelatedBalance(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_meta", 1000)
	f.wantResult(f.adjust("adj_first", polar.AdjustmentChargeback, "approved", "txn_meta", 1000), webhookApplied)
	f.wantResult(f.adjust("adj_second", polar.AdjustmentChargeback, "approved", "txn_meta", 1000), webhookApplied)
	f.deduct(acct, 7*usd)
	// The restored credit pays off the debt first, so the grant keeps 3 USD,
	// and the second chargeback removes only those.
	f.wantResult(f.adjust("adj_first", polar.AdjustmentChargebackReverse, "approved", "txn_meta", 1000), webhookApplied)
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
		wantEntry{LedgerUsage, -7 * usd, -7 * usd},
		wantEntry{LedgerChargebackReversal, 10 * usd, 3 * usd},
		wantEntry{LedgerRefund, -3 * usd, 0},
	)
	f.checkInvariant(acct)
}

// A match that accounts-api recorded keeps the complete reversal.
func TestRecordedGrantReversalUsesOtherCredit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buyRecorded(acct, "txn_first", 1000)
	f.clock.Advance(time.Hour)
	f.buyRecorded(acct, "txn_second", 500)
	f.deduct(acct, 10*usd)
	f.wantResult(f.adjust("adj_cb", polar.AdjustmentChargeback, "approved", "txn_first", 1000), webhookApplied)
	if f.balance(acct) != -5*usd || f.grantRemaining("txn_second") != 0 {
		t.Fatalf("balance %d, other remaining %d", f.balance(acct), f.grantRemaining("txn_second"))
	}
	f.checkInvariant(acct)
}

// wantLowBalanceNotice checks the balance and threshold that the only queued
// low-balance notification reports.
func (f *fixture) wantLowBalanceNotice(accountID string, balance, threshold int64) {
	f.t.Helper()
	f.wantLowBalance(accountID, 1, true)
	var gotBalance, gotThreshold string
	if err := f.db.Pool.QueryRow(ctx(), `SELECT details->>$3, details->>$4 FROM billing_notifications
		WHERE billing_account_id = $1 AND kind = $2`, accountID, string(NotifyLowBalance),
		notifyDetailBalance, notifyDetailThreshold).Scan(&gotBalance, &gotThreshold); err != nil {
		f.t.Fatal(err)
	}
	if gotBalance != fmt.Sprint(balance) || gotThreshold != fmt.Sprint(threshold) {
		f.t.Fatalf("notice balance %s, threshold %s, want %d and %d", gotBalance, gotThreshold, balance, threshold)
	}
}

// expiringPurchase returns a billing account with a 5 USD purchase txn_meta,
// matched through metadata unless recorded is set, and a newer recorded
// purchase of ownCents.
func (f *fixture) expiringPurchase(recorded bool, ownCents int64) string {
	f.t.Helper()
	acct := f.account()
	if recorded {
		f.buyRecorded(acct, "txn_meta", 500)
	} else {
		f.buy(acct, "txn_meta", 500)
	}
	f.clock.Advance(30 * 24 * time.Hour)
	f.buyRecorded(acct, "txn_own", ownCents)
	return acct
}

// expirePurchase sets the clock just after the expiry of txn_meta. No job
// runs, so its credit stays until the next change of the billing account.
func (f *fixture) expirePurchase() {
	f.t.Helper()
	f.clock.Set(f.grantExpireTime("txn_meta").Add(time.Second))
}

// TestMetadataGrantReversalAfterExpiryQueuesLowBalance checks that the expiry
// that a refund or chargeback forfeits inline counts as a decrease, although
// the adjustment itself removes nothing.
func TestMetadataGrantReversalAfterExpiryQueuesLowBalance(t *testing.T) {
	t.Parallel()
	for _, action := range []polar.AdjustmentAction{polar.AdjustmentRefund, polar.AdjustmentChargeback} {
		t.Run(string(action), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.expiringPurchase(false, 800)
			f.expirePurchase()
			f.wantLowBalance(acct, 0, false)

			deliver := func() string {
				return f.webhookResult(polartest.EventAdjustmentCreated, polartest.Adjustment("adj", action, true, "txn_meta", 500))
			}
			f.wantResult(deliver(), webhookApplied)
			f.wantLowBalanceNotice(acct, 8*usd, 10*usd)
			var requested, removed int64
			var entryID *string
			if err := f.db.Pool.QueryRow(ctx(), `SELECT requested_usd_micros, amount_usd_micros, ledger_entry_id::text
				FROM credit_refunds WHERE paddle_adjustment_id = 'adj'`).Scan(&requested, &removed, &entryID); err != nil {
				t.Fatal(err)
			}
			if requested != 5*usd || removed != 0 || entryID != nil {
				t.Fatalf("credit refund requested %d, removed %d, entry %v", requested, removed, entryID)
			}

			// A repeated delivery applies nothing.
			f.wantResult(deliver(), webhookIgnored)
			f.wantLedger(acct,
				wantEntry{LedgerManualTopUp, 5 * usd, 5 * usd},
				wantEntry{LedgerManualTopUp, 8 * usd, 13 * usd},
				wantEntry{LedgerExpiry, -5 * usd, 8 * usd},
			)
			f.checkInvariant(acct)

			// The alert stays armed until the balance reaches the threshold.
			f.deduct(acct, usd)
			f.wantLowBalance(acct, 1, true)
			f.grant(acct, LedgerManualTopUp, 3*usd)
			f.wantLowBalance(acct, 1, false)
			f.deduct(acct, usd)
			f.wantLowBalance(acct, 2, true)
		})
	}
}

func TestMetadataGrantReversalAfterExpiryAboveThresholdQueuesNoLowBalance(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.expiringPurchase(false, 1500)
	f.expirePurchase()
	f.wantResult(f.adjust("adj", polar.AdjustmentRefund, "approved", "txn_meta", 500), webhookApplied)
	if f.balance(acct) != 15*usd {
		t.Fatalf("balance = %d", f.balance(acct))
	}
	f.wantLowBalance(acct, 0, false)
}

// A recorded grant and a metadata grant that did not expire lose credit
// through the refund itself, which queues the notice for the final balance.
func TestGrantReversalRemovingCreditQueuesLowBalance(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		recorded bool
		expired  bool
		balance  int64
	}{
		{"recorded grant after expiry", true, true, 3 * usd},
		{"metadata grant before expiry", false, false, 8 * usd},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.expiringPurchase(tc.recorded, 800)
			if tc.expired {
				f.expirePurchase()
			}
			f.wantResult(f.adjust("adj", polar.AdjustmentRefund, "approved", "txn_meta", 500), webhookApplied)
			want := []wantEntry{
				{LedgerManualTopUp, 5 * usd, 5 * usd},
				{LedgerManualTopUp, 8 * usd, 13 * usd},
			}
			if tc.expired {
				want = append(want, wantEntry{LedgerExpiry, -5 * usd, 8 * usd})
			}
			want = append(want, wantEntry{LedgerRefund, -5 * usd, tc.balance})
			f.wantLedger(acct, want...)
			f.wantLowBalanceNotice(acct, tc.balance, 10*usd)
			f.checkInvariant(acct)
		})
	}
}

// A won dispute that restores nothing still reapplies the shortfall of another
// chargeback, whose removal can be the first step that forfeits due credit.
func TestMetadataGrantShortfallAfterExpiryQueuesLowBalance(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_meta", 1000)
	f.deduct(acct, 10*usd)
	f.wantLowBalance(acct, 1, true)
	f.clock.Advance(time.Hour)
	f.buyRecorded(acct, "txn_due", 500)
	f.clock.Advance(30 * 24 * time.Hour)
	f.buyRecorded(acct, "txn_own", 800)
	f.wantLowBalance(acct, 1, false)
	// Both chargebacks find no credit of the grant to remove.
	f.wantResult(f.adjust("adj_first", polar.AdjustmentChargeback, "approved", "txn_meta", 1000), webhookApplied)
	f.wantResult(f.adjust("adj_second", polar.AdjustmentChargeback, "approved", "txn_meta", 1000), webhookApplied)

	f.clock.Set(f.grantExpireTime("txn_due").Add(time.Second))
	f.wantResult(f.adjust("adj_first", polar.AdjustmentChargebackReverse, "approved", "txn_meta", 1000), webhookApplied)
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerUsage, -10 * usd, 0},
		wantEntry{LedgerManualTopUp, 5 * usd, 5 * usd},
		wantEntry{LedgerManualTopUp, 8 * usd, 13 * usd},
		wantEntry{LedgerExpiry, -5 * usd, 8 * usd},
	)
	f.wantLowBalance(acct, 2, true)
	f.checkInvariant(acct)
}
