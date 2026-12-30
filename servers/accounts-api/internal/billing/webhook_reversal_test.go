// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"net/http"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

func (f *fixture) reversalCount() int {
	return f.count(`SELECT count(*) FROM credit_reversals`)
}

func (f *fixture) grantRefunded(txnID string) int64 {
	f.t.Helper()
	var refunded int64
	if err := f.db.Pool.QueryRow(ctx(), `SELECT refunded_usd_micros FROM credit_grants WHERE paddle_transaction_id = $1`,
		txnID).Scan(&refunded); err != nil {
		f.t.Fatal(err)
	}
	return refunded
}

func (f *fixture) buy(acct, txnID string, cents int64) {
	f.t.Helper()
	if got := f.webhookResult(paddle.EventTransactionCompleted, purchase(txnID, acct, LedgerManualTopUp, cents)); got != webhookApplied {
		f.t.Fatalf("purchase %s result = %q", txnID, got)
	}
}

func (f *fixture) adjust(id, action, status, txnID string, cents int64) string {
	f.t.Helper()
	return f.webhookResult(paddle.EventAdjustmentUpdated, paddletest.Adjustment(id, action, status, txnID, cents))
}

func (f *fixture) wantResult(got, want string) {
	f.t.Helper()
	if got != want {
		f.t.Fatalf("result = %q, want %q", got, want)
	}
}

func TestWebhookChargebackReversalPaysDebtThenRestoresCredit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buyRecorded(acct, "txn_buy", 1000)
	f.deduct(acct, 4*usd)
	f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 1000), webhookApplied)
	if f.balance(acct) != -4*usd || f.grantRefunded("txn_buy") != 10*usd {
		t.Fatalf("balance %d, refunded %d", f.balance(acct), f.grantRefunded("txn_buy"))
	}
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookApplied)
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerUsage, -4 * usd, 6 * usd},
		wantEntry{LedgerRefund, -10 * usd, -4 * usd},
		wantEntry{LedgerChargebackReversal, 10 * usd, 6 * usd},
	)
	if f.balance(acct) != 6*usd || f.grantRefunded("txn_buy") != 0 || f.reversalCount() != 1 {
		t.Fatalf("balance %d, refunded %d, reversals %d", f.balance(acct), f.grantRefunded("txn_buy"), f.reversalCount())
	}
	var remaining int64
	if err := f.db.Pool.QueryRow(ctx(), `SELECT remaining_usd_micros FROM credit_grants WHERE paddle_transaction_id = 'txn_buy'`).Scan(&remaining); err != nil || remaining != 6*usd {
		t.Fatalf("remaining %d, %v", remaining, err)
	}

	// A replay with a new event ID, and the same event again, change nothing.
	f.clock.Advance(time.Second)
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookIgnored)
	event := paddletest.Event("evt_same", paddle.EventAdjustmentUpdated, f.clock.Now(),
		paddletest.Adjustment("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000))
	if code := f.deliver(event, paddle.SignatureHeaderValue(whSecret, f.clock.Now(), event)); code != http.StatusOK {
		t.Fatal(code)
	}
	if code := f.deliver(event, paddle.SignatureHeaderValue(whSecret, f.clock.Now(), event)); code != http.StatusOK {
		t.Fatal(code)
	}
	if f.balance(acct) != 6*usd || f.reversalCount() != 1 || len(f.ledger(acct)) != 4 {
		t.Fatalf("balance %d, reversals %d, entries %d", f.balance(acct), f.reversalCount(), len(f.ledger(acct)))
	}
}

func TestWebhookChargebackReversalBeforeChargeback(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_buy", 1000)
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookPending)
	// A repeated delivery keeps one pending row.
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookPending)
	if f.pendingCount() != 1 || f.balance(acct) != 10*usd {
		t.Fatalf("pending %d, balance %d", f.pendingCount(), f.balance(acct))
	}
	// The worker leaves a reversal that has nothing to restore.
	if err := f.s.ReconcilePendingAdjustments(ctx()); err != nil {
		t.Fatal(err)
	}
	if f.pendingCount() != 1 || len(f.ledger(acct)) != 1 {
		t.Fatalf("pending %d, entries %d", f.pendingCount(), len(f.ledger(acct)))
	}
	f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 1000), webhookApplied)
	if f.balance(acct) != 0 {
		t.Fatalf("balance %d", f.balance(acct))
	}
	if err := f.s.ReconcilePendingAdjustments(ctx()); err != nil {
		t.Fatal(err)
	}
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
		wantEntry{LedgerChargebackReversal, 10 * usd, 10 * usd},
	)
	if f.pendingCount() != 0 || f.reversalCount() != 1 || f.grantRefunded("txn_buy") != 0 {
		t.Fatalf("pending %d, reversals %d, refunded %d", f.pendingCount(), f.reversalCount(), f.grantRefunded("txn_buy"))
	}
}

func TestWebhookChargebackReversalBeforePurchase(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	// The reversal is the oldest row, yet the purchase applies the
	// chargeback first.
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookPending)
	f.clock.Advance(time.Second)
	f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 1000), webhookPending)
	f.clock.Advance(time.Second)
	f.buy(acct, "txn_buy", 1000)
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
		wantEntry{LedgerChargebackReversal, 10 * usd, 10 * usd},
	)
	if f.pendingCount() != 0 || f.balance(acct) != 10*usd || f.grantRefunded("txn_buy") != 0 {
		t.Fatalf("pending %d, balance %d, refunded %d", f.pendingCount(), f.balance(acct), f.grantRefunded("txn_buy"))
	}
}

func TestWebhookChargebackReversalIsCappedByRemovedCredit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_buy", 1000)
	f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 400), webhookApplied)
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookApplied)
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -4 * usd, 6 * usd},
		wantEntry{LedgerChargebackReversal, 4 * usd, 10 * usd},
	)
}

func TestWebhookChargebackReversalOfExpiredGrant(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_buy", 1000)
	f.wantResult(f.adjust("adj_cb", "chargeback", "approved", "txn_buy", 1000), webhookApplied)
	f.clock.Set(f.grantExpireTime("txn_buy").Add(time.Minute))
	f.wantResult(f.adjust("adj_rev", "chargeback_reverse", "approved", "txn_buy", 1000), webhookApplied)
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
		wantEntry{LedgerChargebackReversal, 10 * usd, 10 * usd},
		wantEntry{LedgerExpiry, -10 * usd, 0},
	)
	if f.balance(acct) != 0 {
		t.Fatalf("balance %d", f.balance(acct))
	}
}

func TestWebhookChargebackReversalStatusAndSign(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.buy(acct, "txn_buy", 1000)
	// Two disputes of the purchase. A won dispute reverses its own chargeback,
	// so the two reversals restore $4 and $6.
	f.wantResult(f.adjust("adj_first", "chargeback", "approved", "txn_buy", 400), webhookApplied)
	f.wantResult(f.adjust("adj_second", "chargeback", "approved", "txn_buy", 600), webhookApplied)
	for _, status := range []string{"pending_approval", "rejected", "reversed"} {
		f.wantResult(f.adjust("adj_first", "chargeback_reverse", status, "txn_buy", 400), webhookIgnored)
	}
	if f.balance(acct) != 0 || f.pendingCount() != 0 || f.reversalCount() != 0 {
		t.Fatalf("balance %d, pending %d, reversals %d", f.balance(acct), f.pendingCount(), f.reversalCount())
	}
	// Paddle does not document the sign of a reversal, so both restore.
	f.wantResult(f.adjust("adj_neg", "chargeback_reverse", "approved", "txn_buy", -400), webhookApplied)
	f.wantResult(f.adjust("adj_pos", "chargeback_reverse", "approved", "txn_buy", 600), webhookApplied)
	if f.balance(acct) != 10*usd || f.grantRefunded("txn_buy") != 0 {
		t.Fatalf("balance %d, refunded %d", f.balance(acct), f.grantRefunded("txn_buy"))
	}
	// A refund or chargeback with a negative subtotal stays invalid.
	for _, action := range []string{"refund", "chargeback"} {
		f.wantResult(f.adjust("adj_bad_"+action, action, "approved", "txn_buy", -1000), webhookInvalidPayload)
	}
	f.checkInvariant(acct)
}
