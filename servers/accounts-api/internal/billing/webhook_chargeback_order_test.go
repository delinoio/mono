// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

func (f *fixture) sum(query string) int64 {
	f.t.Helper()
	var n int64
	if err := f.db.Pool.QueryRow(ctx(), query).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// removedTotal is the credit that refunds and chargebacks removed in total;
// restoredTotal is the credit that reversals restored.
func (f *fixture) removedTotal() int64 {
	return f.sum(`SELECT COALESCE(SUM(amount_usd_micros), 0)::bigint FROM credit_refunds`)
}

func (f *fixture) restoredTotal() int64 {
	return f.sum(`SELECT COALESCE(SUM(amount_usd_micros), 0)::bigint FROM credit_reversals`)
}

func (f *fixture) reconcile() {
	f.t.Helper()
	if err := f.s.ReconcilePendingAdjustments(ctx()); err != nil {
		f.t.Fatal(err)
	}
}

// replayAdjustments delivers the adjustments again, under their own IDs with
// new event IDs and under one repeated event ID, and checks that nothing
// changes.
func (f *fixture) replayAdjustments(acct string, adjustments map[string]map[string]any) {
	f.t.Helper()
	balance, entries, removed, restored, pending := f.balance(acct), len(f.ledger(acct)), f.removedTotal(), f.restoredTotal(), f.pendingCount()
	f.clock.Advance(time.Second)
	for _, data := range adjustments {
		for range 2 {
			event := paddletest.Event("evt_replay_same", paddle.EventAdjustmentUpdated, f.clock.Now(), data)
			if code := f.deliver(event, paddle.SignatureHeaderValue(whSecret, f.clock.Now(), event)); code != http.StatusOK {
				f.t.Fatal(code)
			}
		}
		if got := f.webhookResult(paddle.EventAdjustmentUpdated, data); got != webhookIgnored {
			f.t.Fatalf("replay with a new event ID = %q, want %q", got, webhookIgnored)
		}
	}
	f.reconcile()
	if f.balance(acct) != balance || len(f.ledger(acct)) != entries || f.removedTotal() != removed ||
		f.restoredTotal() != restored || f.pendingCount() != pending {
		f.t.Fatalf("a replay changed balance %d->%d, entries %d->%d, removed %d->%d, restored %d->%d, pending %d->%d",
			balance, f.balance(acct), entries, len(f.ledger(acct)), removed, f.removedTotal(), restored, f.restoredTotal(),
			pending, f.pendingCount())
	}
}

// TestChargebackReversalWaitsForItsChargebackNotForARefund checks that a
// reversal of an $80 chargeback that arrives next to an unrelated $20 refund
// of the same $100 purchase restores $80 in either delivery order, so the
// refund stays effective.
func TestChargebackReversalWaitsForItsChargebackNotForARefund(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		run  func(f *fixture, acct string)
	}{
		{"chargeback before reversal", func(f *fixture, acct string) {
			f.buy(acct, "txn_buy", 10000)
			f.wantResult(f.adjust("adj_refund", "refund", "approved", "txn_buy", 2000), webhookApplied)
			f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 8000), webhookApplied)
			f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 8000), webhookApplied)
			f.reconcile()
		}},
		{"reversal before chargeback", func(f *fixture, acct string) {
			f.buy(acct, "txn_buy", 10000)
			f.wantResult(f.adjust("adj_refund", "refund", "approved", "txn_buy", 2000), webhookApplied)
			f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 8000), webhookPending)
			// The refund is the only removed credit, so the reversal keeps
			// waiting for its chargeback.
			f.reconcile()
			if f.pendingCount() != 1 || f.reversalCount() != 0 || f.balance(acct) != 80*usd {
				f.t.Fatalf("pending %d, reversals %d, balance %d", f.pendingCount(), f.reversalCount(), f.balance(acct))
			}
			f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 8000), webhookApplied)
			f.reconcile()
		}},
		{"reversal and chargeback before purchase", func(f *fixture, acct string) {
			f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 8000), webhookPending)
			f.clock.Advance(time.Second)
			f.wantResult(f.adjust("adj_refund", "refund", "approved", "txn_buy", 2000), webhookPending)
			f.clock.Advance(time.Second)
			f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 8000), webhookPending)
			f.clock.Advance(time.Second)
			f.buy(acct, "txn_buy", 10000)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			tc.run(f, acct)
			if f.balance(acct) != 80*usd || f.grantRefunded("txn_buy") != 20*usd {
				t.Fatalf("balance %d, refunded %d, want 80 and 20", f.balance(acct)/usd, f.grantRefunded("txn_buy")/usd)
			}
			if f.pendingCount() != 0 || f.reversalCount() != 1 || f.restoredTotal() != 80*usd || f.removedTotal() != 100*usd {
				t.Fatalf("pending %d, reversals %d, restored %d, removed %d", f.pendingCount(), f.reversalCount(),
					f.restoredTotal()/usd, f.removedTotal()/usd)
			}
			f.checkInvariant(acct)
			f.replayAdjustments(acct, map[string]map[string]any{
				"refund": paddletest.Adjustment("adj_refund", "refund", "approved", "txn_buy", 2000),
				"cb":     paddletest.Adjustment("adj_cb", "chargeback", "approved", "txn_buy", 8000),
				"rev":    paddletest.Adjustment("adj_rev", "chargeback_reverse", "approved", "txn_buy", 8000),
			})
		})
	}
}

func TestCappedRefundAppliesAfterChargebackReversal(t *testing.T) {
	t.Parallel()
	for _, order := range permutations([]string{"purchase", "refund", "chargeback", "reversal"}) {
		t.Run(strings.Join(order, "-"), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			purchaseData := f.recorded(acct, purchase("txn_buy", acct, LedgerManualTopUp, 10000))
			adjustments := map[string]map[string]any{
				"refund":     paddletest.Adjustment("adj_refund", paddle.AdjustmentRefund, "approved", "txn_buy", 5000),
				"chargeback": paddletest.Adjustment("adj_cb", paddle.AdjustmentChargeback, "approved", "txn_buy", 10000),
				"reversal":   paddletest.Adjustment("adj_rev", paddle.AdjustmentChargebackReverse, "approved", "txn_buy", 10000),
			}
			for _, name := range order {
				f.clock.Advance(time.Second)
				if name == "purchase" {
					f.wantResult(f.webhookResult(paddle.EventTransactionCompleted, purchaseData), webhookApplied)
				} else {
					f.webhookResult(paddle.EventAdjustmentUpdated, adjustments[name])
				}
			}
			f.reconcile()
			if balance, refunded := f.balance(acct), f.grantRefunded("txn_buy"); balance != 50*usd || refunded != 50*usd {
				t.Fatalf("balance %d, grant refunded %d, want %d each", balance, refunded, 50*usd)
			}
			if amount := f.sum(`SELECT amount_usd_micros FROM credit_refunds WHERE paddle_adjustment_id = 'adj_refund'`); amount != 50*usd {
				t.Fatalf("refund amount %d, want %d", amount, 50*usd)
			}
			if pending, reversals := f.pendingCount(), f.reversalCount(); pending != 0 || reversals != 1 {
				t.Fatalf("pending %d, reversals %d, want 0 and 1", pending, reversals)
			}
			f.checkInvariant(acct)
			entries := len(f.ledger(acct))
			f.webhookResult(paddle.EventTransactionCompleted, purchaseData)
			if balance := f.balance(acct); balance != 50*usd || len(f.ledger(acct)) != entries {
				t.Fatalf("purchase replay changed balance or ledger: balance %d, entries %d (was %d)", balance, len(f.ledger(acct)), entries)
			}
			f.replayAdjustments(acct, adjustments)
			f.checkInvariant(acct)
		})
	}
}

func TestCappedRefundDoesNotUseCreditRestoredAfterExpiry(t *testing.T) {
	t.Parallel()
	for _, order := range permutations([]string{"chargeback", "refund"}) {
		t.Run(strings.Join(order, "-"), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			f.buyRecorded(acct, "txn_buy", 10000)
			adjustments := map[string]map[string]any{
				"refund":     paddletest.Adjustment("adj_refund", paddle.AdjustmentRefund, "approved", "txn_buy", 5000),
				"chargeback": paddletest.Adjustment("adj_cb", paddle.AdjustmentChargeback, "approved", "txn_buy", 10000),
				"reversal":   paddletest.Adjustment("adj_rev", paddle.AdjustmentChargebackReverse, "approved", "txn_buy", 10000),
			}
			for _, name := range order {
				f.wantResult(f.webhookResult(paddle.EventAdjustmentUpdated, adjustments[name]), webhookApplied)
			}
			f.clock.Set(f.grantExpireTime("txn_buy").Add(time.Minute))
			f.wantResult(f.webhookResult(paddle.EventAdjustmentUpdated, adjustments["reversal"]), webhookApplied)
			if balance := f.balance(acct); balance != 0 {
				t.Fatalf("balance %d, want 0", balance)
			}
			entries := f.ledger(acct)
			if entries[len(entries)-1].Kind != LedgerExpiry {
				t.Fatalf("last ledger entry is %s, want %s", entries[len(entries)-1].Kind, LedgerExpiry)
			}
			f.checkInvariant(acct)
			f.replayAdjustments(acct, adjustments)
		})
	}
}

func TestCappedRefundsApplyOldestFirstAfterChargebackShortfalls(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		purchaseLast bool
		reversalLast bool
	}{
		{"purchase first", false, true},
		{"all adjustments pending", true, false},
		{"reversal after the pending refunds are drained", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			wantResult := webhookApplied
			if tc.purchaseLast {
				wantResult = webhookPending
			} else {
				f.buyRecorded(acct, "txn_buy", 10000)
			}
			f.wantResult(f.adjust("dispute_a", paddle.AdjustmentChargeback, "approved", "txn_buy", 10000), wantResult)
			f.clock.Advance(time.Second)
			f.wantResult(f.adjust("dispute_b", paddle.AdjustmentChargeback, "approved", "txn_buy", 6000), wantResult)
			f.clock.Advance(time.Second)
			f.wantResult(f.adjust("adj_z_older", paddle.AdjustmentRefund, "approved", "txn_buy", 3000), wantResult)
			f.clock.Advance(time.Second)
			f.wantResult(f.adjust("adj_a_newer", paddle.AdjustmentRefund, "approved", "txn_buy", 3000), wantResult)
			f.clock.Advance(time.Second)
			if !tc.reversalLast {
				f.wantResult(f.adjust("adj_rev_a", paddle.AdjustmentChargebackReverse, "approved", "txn_buy", 10000), webhookPending)
			}
			if tc.purchaseLast {
				f.buyRecorded(acct, "txn_buy", 10000)
			}
			if tc.reversalLast {
				f.clock.Advance(time.Second)
				f.wantResult(f.adjust("adj_rev_a", paddle.AdjustmentChargebackReverse, "approved", "txn_buy", 10000), webhookApplied)
			}
			for _, adj := range []struct {
				id     string
				amount int64
			}{
				{"dispute_b", 60 * usd},
				{"adj_z_older", 30 * usd},
				{"adj_a_newer", 10 * usd},
			} {
				var amount int64
				if err := f.db.Pool.QueryRow(ctx(), `SELECT amount_usd_micros FROM credit_refunds WHERE paddle_adjustment_id = $1`, adj.id).Scan(&amount); err != nil {
					t.Fatal(err)
				}
				if amount != adj.amount {
					t.Errorf("%s amount %d, want %d", adj.id, amount, adj.amount)
				}
			}
			if balance, refunded, pending := f.balance(acct), f.grantRefunded("txn_buy"), f.pendingCount(); balance != 0 || refunded != 100*usd || pending != 0 {
				t.Fatalf("balance %d, grant refunded %d, pending %d, want 0, %d, and 0", balance, refunded, pending, 100*usd)
			}
			f.checkInvariant(acct)
		})
	}
}

func TestPendingCappedRefundAndReversalRollBackTogether(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.wantResult(f.adjust("adj_cb", paddle.AdjustmentChargeback, "approved", "txn_buy", 10000), webhookPending)
	f.clock.Advance(time.Second)
	f.wantResult(f.adjust("adj_refund", paddle.AdjustmentRefund, "approved", "txn_buy", 5000), webhookPending)
	f.wantResult(f.adjust("adj_rev", paddle.AdjustmentChargebackReverse, "approved", "txn_buy", 10000), webhookPending)
	if _, err := f.db.Pool.Exec(ctx(), `ALTER TABLE credit_refunds ADD CONSTRAINT fixture_reject_refund_amount
		CHECK (paddle_adjustment_id <> 'adj_refund' OR amount_usd_micros = 0)`); err != nil {
		t.Fatal(err)
	}
	data := f.recorded(acct, purchase("txn_buy", acct, LedgerManualTopUp, 10000))
	body := paddletest.Event("evt_buy", paddle.EventTransactionCompleted, f.clock.Now(), data)
	signature := paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body)
	if code := f.deliver(body, signature); code != http.StatusInternalServerError {
		t.Fatalf("purchase status %d, want %d", code, http.StatusInternalServerError)
	}
	if f.balance(acct) != 0 || len(f.ledger(acct)) != 0 || f.pendingCount() != 3 || f.refundCount() != 0 || f.reversalCount() != 0 {
		t.Fatal("the rejected refund left partial changes from the purchase webhook")
	}
	if _, err := f.db.Pool.Exec(ctx(), `ALTER TABLE credit_refunds DROP CONSTRAINT fixture_reject_refund_amount`); err != nil {
		t.Fatal(err)
	}
	if code := f.deliver(body, signature); code != http.StatusOK {
		t.Fatalf("purchase retry status %d, want %d", code, http.StatusOK)
	}
	if balance, pending := f.balance(acct), f.pendingCount(); balance != 50*usd || pending != 0 {
		t.Fatalf("purchase retry balance %d and pending %d, want %d and 0", balance, pending, 50*usd)
	}
	f.checkInvariant(acct)
}

// TestSecondChargebackSurvivesTheReversalOfTheFirst checks that a full first
// dispute, its reversal and a full second dispute of a $100 purchase end at
// $0 with the same debits in every delivery order, also when the second
// dispute is applied while the first one still holds all the credit.
func TestSecondChargebackSurvivesTheReversalOfTheFirst(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		run  func(f *fixture, acct string)
	}{
		{"chronological", func(f *fixture, acct string) {
			f.buy(acct, "txn_buy", 10000)
			f.wantResult(f.adjust("adj_cb1", "chargeback", "approved", "txn_buy", 10000), webhookApplied)
			f.wantResult(f.adjust("adj_rev1", "chargeback_reverse", "approved", "txn_buy", 10000), webhookApplied)
			f.wantResult(f.adjust("adj_cb2", "chargeback", "approved", "txn_buy", 10000), webhookApplied)
		}},
		{"second chargeback before reversal", func(f *fixture, acct string) {
			f.buy(acct, "txn_buy", 10000)
			f.wantResult(f.adjust("adj_cb1", "chargeback", "approved", "txn_buy", 10000), webhookApplied)
			f.wantResult(f.adjust("adj_cb2", "chargeback", "approved", "txn_buy", 10000), webhookApplied)
			f.wantResult(f.adjust("adj_rev1", "chargeback_reverse", "approved", "txn_buy", 10000), webhookApplied)
		}},
		{"reversal first, then both chargebacks", func(f *fixture, acct string) {
			f.buy(acct, "txn_buy", 10000)
			f.wantResult(f.adjust("adj_rev1", "chargeback_reverse", "approved", "txn_buy", 10000), webhookPending)
			f.wantResult(f.adjust("adj_cb1", "chargeback", "approved", "txn_buy", 10000), webhookApplied)
			f.wantResult(f.adjust("adj_cb2", "chargeback", "approved", "txn_buy", 10000), webhookApplied)
			f.reconcile()
		}},
		{"all before the purchase", func(f *fixture, acct string) {
			f.wantResult(f.adjust("adj_cb1", "chargeback", "approved", "txn_buy", 10000), webhookPending)
			f.clock.Advance(time.Second)
			f.wantResult(f.adjust("adj_rev1", "chargeback_reverse", "approved", "txn_buy", 10000), webhookPending)
			f.clock.Advance(time.Second)
			f.wantResult(f.adjust("adj_cb2", "chargeback", "approved", "txn_buy", 10000), webhookPending)
			f.clock.Advance(time.Second)
			f.buy(acct, "txn_buy", 10000)
		}},
		{"all before the purchase, reconciled by the worker", func(f *fixture, acct string) {
			f.wantResult(f.adjust("adj_cb1", "chargeback", "approved", "txn_buy", 10000), webhookPending)
			f.clock.Advance(time.Second)
			f.wantResult(f.adjust("adj_cb2", "chargeback", "approved", "txn_buy", 10000), webhookPending)
			f.clock.Advance(time.Second)
			f.wantResult(f.adjust("adj_rev1", "chargeback_reverse", "approved", "txn_buy", 10000), webhookPending)
			f.clock.Advance(time.Second)
			f.buy(acct, "txn_buy", 10000)
			f.reconcile()
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			acct := f.account()
			tc.run(f, acct)
			f.reconcile()
			if f.balance(acct) != 0 || f.grantRefunded("txn_buy") != 100*usd {
				t.Fatalf("balance %d, refunded %d, want 0 and 100", f.balance(acct)/usd, f.grantRefunded("txn_buy")/usd)
			}
			// The applied debits and the restoration are the same in every
			// order: two debits of $100 and one restoration of $100.
			if f.removedTotal() != 200*usd || f.restoredTotal() != 100*usd || f.reversalCount() != 1 || f.pendingCount() != 0 {
				t.Fatalf("removed %d, restored %d, reversals %d, pending %d", f.removedTotal()/usd, f.restoredTotal()/usd,
					f.reversalCount(), f.pendingCount())
			}
			f.checkInvariant(acct)
			f.replayAdjustments(acct, map[string]map[string]any{
				"cb1":  paddletest.Adjustment("adj_cb1", "chargeback", "approved", "txn_buy", 10000),
				"cb2":  paddletest.Adjustment("adj_cb2", "chargeback", "approved", "txn_buy", 10000),
				"rev1": paddletest.Adjustment("adj_rev1", "chargeback_reverse", "approved", "txn_buy", 10000),
			})
		})
	}
}

// TestReversalOfTheCappedChargebackStaysCapped checks the controls of the
// cap: a chargeback that a refund capped is not removed again when its own
// reversal arrives, and a chargeback that no reversal frees credit for stays
// capped.
func TestReversalOfTheCappedChargebackStaysCapped(t *testing.T) {
	t.Parallel()
	t.Run("refund and capped chargeback with a full reversal", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.buy(acct, "txn_buy", 10000)
		f.wantResult(f.adjust("adj_refund", "refund", "approved", "txn_buy", 2000), webhookApplied)
		// The chargeback asks for $100 but only $80 of credit is left.
		f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 10000), webhookApplied)
		if f.balance(acct) != 0 {
			t.Fatalf("balance %d", f.balance(acct)/usd)
		}
		f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 10000), webhookApplied)
		// Reversing the whole chargeback leaves the $20 refund, and the $20
		// that the cap held back does not come back as a debit.
		if f.balance(acct) != 80*usd || f.grantRefunded("txn_buy") != 20*usd || f.removedTotal() != 100*usd || f.restoredTotal() != 80*usd {
			t.Fatalf("balance %d, refunded %d, removed %d, restored %d", f.balance(acct)/usd, f.grantRefunded("txn_buy")/usd,
				f.removedTotal()/usd, f.restoredTotal()/usd)
		}
		f.checkInvariant(acct)
	})
	t.Run("a refund that took all credit is not restored", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.buy(acct, "txn_buy", 10000)
		f.wantResult(f.adjust("adj_refund", "refund", "approved", "txn_buy", 10000), webhookApplied)
		// The chargeback overlaps the refund and removes nothing.
		f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 10000), webhookApplied)
		f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 10000), webhookApplied)
		if f.balance(acct) != 0 || f.grantRefunded("txn_buy") != 100*usd || f.restoredTotal() != 0 || f.removedTotal() != 100*usd {
			t.Fatalf("balance %d, refunded %d, restored %d, removed %d", f.balance(acct)/usd, f.grantRefunded("txn_buy")/usd,
				f.restoredTotal()/usd, f.removedTotal()/usd)
		}
		f.checkInvariant(acct)
	})
	t.Run("a chargeback without a reversal stays capped", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.buy(acct, "txn_buy", 10000)
		f.wantResult(f.adjust("adj_cb1", "chargeback", "approved", "txn_buy", 10000), webhookApplied)
		f.wantResult(f.adjust("adj_cb2", "chargeback", "approved", "txn_buy", 10000), webhookApplied)
		f.reconcile()
		if f.balance(acct) != 0 || f.removedTotal() != 100*usd || f.refundCount() != 2 {
			t.Fatalf("balance %d, removed %d, refunds %d", f.balance(acct)/usd, f.removedTotal()/usd, f.refundCount())
		}
	})
	t.Run("a partial second chargeback applies up to the restored credit", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct := f.account()
		f.buy(acct, "txn_buy", 10000)
		f.wantResult(f.adjust("adj_cb1", "chargeback", "approved", "txn_buy", 6000), webhookApplied)
		f.wantResult(f.adjust("adj_cb2", "chargeback", "approved", "txn_buy", 6000), webhookApplied)
		f.wantResult(f.adjust("adj_rev1", "chargeback_reverse", "approved", "txn_buy", 6000), webhookApplied)
		// Chronologically: -60, +60, -60.
		if f.balance(acct) != 40*usd || f.grantRefunded("txn_buy") != 60*usd || f.removedTotal() != 120*usd || f.restoredTotal() != 60*usd {
			t.Fatalf("balance %d, refunded %d, removed %d, restored %d", f.balance(acct)/usd, f.grantRefunded("txn_buy")/usd,
				f.removedTotal()/usd, f.restoredTotal()/usd)
		}
		f.checkInvariant(acct)
	})
}

// TestReversalOfALegacyRefundRowRestores checks that a refund row without an
// action, which the previous release writes, still counts as removed credit
// that a reversal can restore, like before the action was recorded.
func TestReversalOfALegacyRefundRowRestores(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_buy", 10000)
	f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 10000), webhookApplied)
	if _, err := f.db.Pool.Exec(ctx(), `UPDATE credit_refunds SET action = NULL, requested_usd_micros = NULL`); err != nil {
		t.Fatal(err)
	}
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 10000), webhookApplied)
	if f.balance(acct) != 100*usd || f.grantRefunded("txn_buy") != 0 || f.restoredTotal() != 100*usd {
		t.Fatalf("balance %d, refunded %d, restored %d", f.balance(acct)/usd, f.grantRefunded("txn_buy")/usd, f.restoredTotal()/usd)
	}
	f.checkInvariant(acct)
}
