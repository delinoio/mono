// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"testing"
	"time"
)

// legacyQueueCount counts the rows that the release before the reversal
// support drains with an unfiltered SELECT of pending_credit_adjustments and
// applies as debits.
func (f *fixture) legacyQueueCount() int {
	return f.count(`SELECT count(*) FROM pending_credit_adjustments`)
}

func (f *fixture) reversalQueueCount() int {
	return f.count(`SELECT count(*) FROM pending_credit_reversals`)
}

// storeLegacyReversal stores a reversal the way the 00017 release did: a
// `chargeback_reverse` row in pending_credit_adjustments.
func (f *fixture) storeLegacyReversal(id, txnID string, amount int64, at time.Time) {
	f.t.Helper()
	insertPending(f.t, f.db, id, txnID, "chargeback_reverse", amount, at)
}

// A pending reversal waits in pending_credit_reversals, so the release before
// the reversal support, which drains every pending_credit_adjustments row as
// a debit, cannot see it.
func TestPendingReversalStaysOutOfTheLegacyQueue(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()

	// A reversal of a purchase that has no grant yet.
	f.wantResult(f.adjust("adj_rev_early", "chargeback_reverse", "approved", "txn_later", 1000), webhookPending)
	// A reversal that finds nothing to restore, and its repeated delivery.
	f.buy(acct, "txn_buy", 1000)
	f.wantResult(f.adjust("adj_rev_idle", "chargeback_reverse", "approved", "txn_buy", 1000), webhookPending)
	f.wantResult(f.adjust("adj_rev_idle", "chargeback_reverse", "approved", "txn_buy", 1000), webhookPending)
	// A refund of a purchase that has no grant yet is an ordinary legacy row.
	f.wantResult(f.adjust("adj_refund", "refund", "approved", "txn_other", 500), webhookPending)

	if got := f.reversalQueueCount(); got != 2 {
		t.Fatalf("pending reversals = %d, want 2", got)
	}
	if got := f.legacyQueueCount(); got != 1 {
		t.Fatalf("legacy queue rows = %d, want only the refund", got)
	}
	if got := f.count(`SELECT count(*) FROM pending_credit_adjustments WHERE action = 'chargeback_reverse'`); got != 0 {
		t.Fatalf("chargeback_reverse rows in the legacy queue = %d", got)
	}
}

// The release before the reversal support drains the legacy queue as debits.
// Run on the state that the current release leaves, that drain finds no
// reversal, so a rollback or an overlap cannot debit or delete one, and the
// current release still restores the credit once the chargeback arrives.
func TestPendingReversalSurvivesTheLegacyDrain(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_buy", 1000)
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookPending)

	// The unfiltered drain of the previous release.
	var drained int
	if err := f.db.Pool.QueryRow(ctx(), `WITH drained AS (
		DELETE FROM pending_credit_adjustments WHERE paddle_transaction_id = 'txn_buy' RETURNING 1)
		SELECT count(*) FROM drained`).Scan(&drained); err != nil {
		t.Fatal(err)
	}
	if drained != 0 || f.reversalQueueCount() != 1 {
		t.Fatalf("the legacy drain touched %d rows, pending reversals %d", drained, f.reversalQueueCount())
	}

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

// The 00017 release keeps writing reversals to pending_credit_adjustments
// during a rollout. The current worker applies such a row once and deletes it.
func TestWorkerAppliesLegacyPendingReversalOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_buy", 1000)
	f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 1000), webhookApplied)
	f.storeLegacyReversal("adj_rev/won", "txn_buy", 10*usd, f.clock.Now())

	for range 2 {
		if err := f.s.ReconcilePendingAdjustments(ctx()); err != nil {
			t.Fatal(err)
		}
	}
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
		wantEntry{LedgerChargebackReversal, 10 * usd, 10 * usd},
	)
	if f.pendingCount() != 0 || f.reversalCount() != 1 || f.grantRefunded("txn_buy") != 0 {
		t.Fatalf("pending %d, reversals %d, refunded %d", f.pendingCount(), f.reversalCount(), f.grantRefunded("txn_buy"))
	}
	// Polar redelivers the reversal: nothing is restored again.
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookIgnored)
	if f.balance(acct) != 10*usd || len(f.ledger(acct)) != 3 {
		t.Fatalf("balance %d, entries %d", f.balance(acct), len(f.ledger(acct)))
	}
	f.checkInvariant(acct)
}

// A reversal with a row in both tables restores once and leaves no row.
func TestReversalInBothQueuesRestoresOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_buy", 1000)
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookPending)
	// The 00017 release stores the same adjustment after the current one did.
	f.storeLegacyReversal("adj_rev/won", "txn_buy", 10*usd, f.clock.Now())
	if f.legacyQueueCount() != 1 || f.reversalQueueCount() != 1 {
		t.Fatalf("legacy %d, reversals %d", f.legacyQueueCount(), f.reversalQueueCount())
	}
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
}

// A redelivery of a reversal that the 00017 release stored does not add a
// second pending row.
func TestRedeliveredReversalKeepsOneLegacyRow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_buy", 1000)
	f.storeLegacyReversal("adj_rev/won", "txn_buy", 10*usd, f.clock.Now())
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookPending)
	if f.legacyQueueCount() != 1 || f.reversalQueueCount() != 0 {
		t.Fatalf("legacy %d, reversals %d", f.legacyQueueCount(), f.reversalQueueCount())
	}
}

// A legacy reversal row of a purchase without a grant applies after the
// chargeback when the grant-creating webhook arrives.
func TestGrantAppliesLegacyPendingReversalAfterChargeback(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.storeLegacyReversal("adj_rev/won", "txn_buy", 10*usd, f.clock.Now())
	f.clock.Advance(time.Second)
	f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 1000), webhookPending)
	f.clock.Advance(time.Second)
	f.buy(acct, "txn_buy", 1000)
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
		wantEntry{LedgerChargebackReversal, 10 * usd, 10 * usd},
	)
	if f.pendingCount() != 0 || f.reversalCount() != 1 {
		t.Fatalf("pending %d, reversals %d", f.pendingCount(), f.reversalCount())
	}
}

// Refunds keep their queue and stay idempotent.
func TestPendingRefundStaysInTheLegacyQueueAndAppliesOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.wantResult(f.adjust("adj_refund", "refund", "approved", "txn_buy", 400), webhookPending)
	f.wantResult(f.adjust("adj_refund", "refund", "approved", "txn_buy", 400), webhookPending)
	if f.legacyQueueCount() != 1 || f.reversalQueueCount() != 0 {
		t.Fatalf("legacy %d, reversals %d", f.legacyQueueCount(), f.reversalQueueCount())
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
