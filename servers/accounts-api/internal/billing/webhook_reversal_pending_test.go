// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"testing"
	"time"
)

func (f *fixture) debitQueueCount() int {
	return f.count(`SELECT count(*) FROM pending_credit_adjustments`)
}

func (f *fixture) reversalQueueCount() int {
	return f.count(`SELECT count(*) FROM pending_credit_reversals`)
}

func TestPendingReversalsUseSeparateQueue(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()

	// A reversal of a purchase that has no grant yet.
	f.wantResult(f.adjust("adj_rev_early", "chargeback_reverse", "approved", "txn_later", 1000), webhookPending)
	// A reversal that finds nothing to restore, and its repeated delivery.
	f.buy(acct, "txn_buy", 1000)
	f.wantResult(f.adjust("adj_rev_idle", "chargeback_reverse", "approved", "txn_buy", 1000), webhookPending)
	f.wantResult(f.adjust("adj_rev_idle", "chargeback_reverse", "approved", "txn_buy", 1000), webhookPending)
	// A refund of a purchase that has no grant yet is an pending debit.
	f.wantResult(f.adjust("adj_refund", "refund", "approved", "txn_other", 500), webhookPending)

	if got := f.reversalQueueCount(); got != 2 {
		t.Fatalf("pending reversals = %d, want 2", got)
	}
	if got := f.debitQueueCount(); got != 1 {
		t.Fatalf("debit queue rows = %d, want only the refund", got)
	}
	if got := f.count(`SELECT count(*) FROM pending_credit_adjustments WHERE action = 'chargeback_reverse'`); got != 0 {
		t.Fatalf("chargeback_reverse rows in the debit queue = %d", got)
	}
}

func TestPendingReversalAppliesOnceAfterChargeback(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_buy", 1000)
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookPending)

	f.clock.Advance(time.Second)
	f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 1000), webhookApplied)
	if err := f.s.ReconcilePendingAdjustments(ctx()); err != nil {
		t.Fatal(err)
	}
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
		wantEntry{LedgerChargebackReversal, 10 * usd, 10 * usd},
	)
	if f.pendingCount() != 0 || f.reversalCount() != 1 {
		t.Fatalf("pending %d, reversals %d", f.pendingCount(), f.reversalCount())
	}
	// A second worker run and a replay of the reversal restore nothing more.
	if err := f.s.ReconcilePendingAdjustments(ctx()); err != nil {
		t.Fatal(err)
	}
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookIgnored)
	if f.balance(acct) != 10*usd || f.reversalCount() != 1 || len(f.ledger(acct)) != 3 {
		t.Fatalf("balance %d, reversals %d, entries %d", f.balance(acct), f.reversalCount(), len(f.ledger(acct)))
	}
	f.checkInvariant(acct)
}

// Refunds keep their queue and stay idempotent.
func TestPendingRefundAppliesOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.wantResult(f.adjust("adj_refund", "refund", "approved", "txn_buy", 400), webhookPending)
	f.wantResult(f.adjust("adj_refund", "refund", "approved", "txn_buy", 400), webhookPending)
	if f.debitQueueCount() != 1 || f.reversalQueueCount() != 0 {
		t.Fatalf("debits %d, reversals %d", f.debitQueueCount(), f.reversalQueueCount())
	}
	f.buy(acct, "txn_buy", 1000)
	f.wantResult(f.adjust("adj_refund", "refund", "approved", "txn_buy", 400), webhookIgnored)
	if err := f.s.ReconcilePendingAdjustments(ctx()); err != nil {
		t.Fatal(err)
	}
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -4 * usd, 6 * usd},
	)
	if f.pendingCount() != 0 || f.refundCount() != 1 {
		t.Fatalf("pending %d, refunds %d", f.pendingCount(), f.refundCount())
	}
}

func TestReversalReplayWithoutRecordedConsumption(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_buy", 1000)
	f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 1000), webhookApplied)
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 400), webhookApplied)
	if _, err := f.db.Pool.Exec(ctx(), `UPDATE credit_reversals SET consumed_usd_micros = NULL
		WHERE paddle_adjustment_id = 'adj_rev'`); err != nil {
		t.Fatal(err)
	}

	// Neither a new delivery nor a queued copy can establish a remainder.
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 400), webhookIgnored)
	f.insertPendingReversal("adj_rev", "txn_buy", 4*usd, f.clock.Now())
	if err := f.s.ReconcilePendingAdjustments(ctx()); err != nil {
		t.Fatal(err)
	}
	if f.pendingCount() != 0 || f.reversalCount() != 1 {
		t.Fatalf("pending %d, reversals %d", f.pendingCount(), f.reversalCount())
	}
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
		wantEntry{LedgerChargebackReversal, 4 * usd, 4 * usd},
	)
	f.checkInvariant(acct)
}
