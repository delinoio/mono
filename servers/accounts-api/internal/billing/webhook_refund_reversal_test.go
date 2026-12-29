// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

func refundUpdate(id, orderID string, status polar.RefundStatus, cents int64, modifiedAt time.Time) map[string]any {
	return map[string]any{
		"id": id, "order_id": orderID, "status": status, "amount": cents, "modified_at": modifiedAt,
	}
}

func TestRefundReversalRestoresCreditOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	accountID := f.account()
	f.buyRecorded(accountID, "order", 1000)
	at := f.clock.Now()
	succeeded := refundUpdate("refund", "order", polar.RefundStatusSucceeded, 1000, at)
	failed := refundUpdate("refund", "order", polar.RefundStatusFailed, 1000, at.Add(time.Second))
	f.wantResult(f.webhookResult(polar.EventRefundCreated, succeeded), webhookApplied)
	f.clock.Advance(time.Second)
	body := polartest.Event("evt_refund_failed", polar.EventRefundUpdated, f.clock.Now(), failed)
	for range 2 {
		if code := f.deliver(body, polartest.SignatureHeaders(whSecret, f.clock.Now(), body)); code != http.StatusOK {
			t.Fatalf("failed refund webhook status = %d", code)
		}
	}
	f.clock.Advance(time.Second)
	f.wantResult(f.webhookResult(polar.EventRefundUpdated, failed), webhookIgnored)
	f.wantResult(f.webhookResult(polar.EventRefundUpdated, succeeded), webhookIgnored)
	f.wantLedger(accountID,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
		wantEntry{LedgerRefundReversal, 10 * usd, 10 * usd},
	)
	if refunded, reversals := f.grantRefunded("order"), f.reversalCount(); refunded != 0 || reversals != 0 {
		t.Fatalf("refunded = %d, chargeback reversals = %d", refunded, reversals)
	}
}

func TestRefundReversalIgnoresOlderSuccessAndAppliesNewerSuccess(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	accountID := f.account()
	f.buyRecorded(accountID, "order", 1000)
	at := f.clock.Now()
	f.wantResult(f.webhookResult(polar.EventRefundUpdated, refundUpdate("refund", "order", polar.RefundStatusCanceled, 1000, at)), webhookIgnored)
	for _, earlier := range []time.Time{at.Add(-time.Second), at} {
		f.wantResult(f.webhookResult(polar.EventRefundCreated, refundUpdate("refund", "order", polar.RefundStatusSucceeded, 1000, earlier)), webhookIgnored)
	}
	f.wantLedger(accountID, wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd})

	f.clock.Advance(time.Second)
	newer := refundUpdate("refund", "order", polar.RefundStatusSucceeded, 1000, at.Add(time.Second))
	f.wantResult(f.webhookResult(polar.EventRefundUpdated, newer), webhookApplied)
	f.clock.Advance(time.Second)
	f.wantResult(f.webhookResult(polar.EventRefundUpdated, refundUpdate("refund", "order", polar.RefundStatusFailed, 1000, at)), webhookIgnored)
	f.wantResult(f.webhookResult(polar.EventRefundUpdated, newer), webhookIgnored)
	f.wantLedger(accountID, wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd}, wantEntry{LedgerRefund, -10 * usd, 0})

	failed := refundUpdate("refund", "order", polar.RefundStatusFailed, 1000, at.Add(2*time.Second))
	f.wantResult(f.webhookResult(polar.EventRefundUpdated, failed), webhookApplied)
	f.clock.Advance(time.Second)
	f.wantResult(f.webhookResult(polar.EventRefundUpdated, refundUpdate("refund", "order", polar.RefundStatusSucceeded, 1000, at.Add(3*time.Second))), webhookApplied)
	f.wantLedger(accountID,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
		wantEntry{LedgerRefundReversal, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
	)
}

func TestRefundReversalCancelsPendingRemoval(t *testing.T) {
	t.Parallel()
	for _, failFirst := range []bool{false, true} {
		name := "success first"
		if failFirst {
			name = "failure first"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			accountID := f.account()
			at := f.clock.Now()
			succeeded := refundUpdate("refund", "order", polar.RefundStatusSucceeded, 1000, at)
			failed := refundUpdate("refund", "order", polar.RefundStatusFailed, 1000, at.Add(time.Second))
			if failFirst {
				f.wantResult(f.webhookResult(polar.EventRefundUpdated, failed), webhookIgnored)
				f.wantResult(f.webhookResult(polar.EventRefundCreated, succeeded), webhookIgnored)
			} else {
				f.wantResult(f.webhookResult(polar.EventRefundCreated, succeeded), webhookPending)
				f.wantResult(f.webhookResult(polar.EventRefundUpdated, failed), webhookApplied)
			}
			if f.pendingCount() != 0 {
				t.Fatalf("pending adjustments = %d", f.pendingCount())
			}
			f.buyRecorded(accountID, "order", 1000)
			f.wantResult(f.webhookResult(polar.EventRefundUpdated, succeeded), webhookIgnored)
			f.wantLedger(accountID, wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd})
		})
	}
}

func TestRefundReversalRestoresOnlyRemovedCredit(t *testing.T) {
	t.Parallel()
	for _, metadataOnly := range []bool{false, true} {
		name := "recorded"
		if metadataOnly {
			name = "metadata only"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			accountID := f.account()
			removed := int64(10 * usd)
			if metadataOnly {
				f.buy(accountID, "order", 1000)
				removed = 6 * usd
			} else {
				f.buyRecorded(accountID, "order", 1000)
			}
			f.deduct(accountID, 4*usd)
			f.wantResult(f.webhookResult(polar.EventRefundCreated, refundUpdate("refund", "order", polar.RefundStatusSucceeded, 1000, f.clock.Now())), webhookApplied)
			f.clock.Advance(time.Second)
			f.wantResult(f.webhookResult(polar.EventRefundUpdated, refundUpdate("refund", "order", polar.RefundStatusCanceled, 1000, f.clock.Now())), webhookApplied)
			f.wantLedger(accountID,
				wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
				wantEntry{LedgerUsage, -4 * usd, 6 * usd},
				wantEntry{LedgerRefund, -removed, 6*usd - removed},
				wantEntry{LedgerRefundReversal, removed, 6 * usd},
			)
		})
	}
}

func TestRefundReversalReappliesCappedChargeback(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	accountID := f.account()
	f.buyRecorded(accountID, "order", 1000)
	f.wantResult(f.webhookResult(polar.EventRefundCreated, refundUpdate("refund", "order", polar.RefundStatusSucceeded, 1000, f.clock.Now())), webhookApplied)
	f.wantResult(f.adjust("dispute", polar.AdjustmentChargeback, "approved", "order", 1000), webhookApplied)
	f.clock.Advance(time.Second)
	f.wantResult(f.webhookResult(polar.EventRefundUpdated, refundUpdate("refund", "order", polar.RefundStatusFailed, 1000, f.clock.Now())), webhookApplied)
	f.wantLedger(accountID,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
		wantEntry{LedgerRefundReversal, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
	)
	f.wantResult(f.adjust("dispute", polar.AdjustmentChargebackReverse, "approved", "order", 1000), webhookApplied)
	if balance, refunded := f.balance(accountID), f.grantRefunded("order"); balance != 10*usd || refunded != 0 {
		t.Fatalf("balance = %d, refunded = %d", balance, refunded)
	}
}

func TestRefundReversalExpiresRestoredCredit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	accountID := f.account()
	f.buyRecorded(accountID, "order", 1000)
	f.wantResult(f.webhookResult(polar.EventRefundCreated, refundUpdate("refund", "order", polar.RefundStatusSucceeded, 1000, f.clock.Now())), webhookApplied)
	f.clock.Set(f.grantExpireTime("order").Add(time.Second))
	f.wantResult(f.webhookResult(polar.EventRefundUpdated, refundUpdate("refund", "order", polar.RefundStatusFailed, 1000, f.clock.Now())), webhookApplied)
	f.wantLedger(accountID,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
		wantEntry{LedgerRefundReversal, 10 * usd, 10 * usd},
		wantEntry{LedgerExpiry, -10 * usd, 0},
	)
}

func TestRefundReversalRetiresCappedDebit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	accountID := f.account()
	f.buyRecorded(accountID, "order", 1000)
	f.wantResult(f.adjust("dispute", polar.AdjustmentChargeback, "approved", "order", 1000), webhookApplied)
	f.wantResult(f.webhookResult(polar.EventRefundCreated, refundUpdate("refund", "order", polar.RefundStatusSucceeded, 1000, f.clock.Now())), webhookApplied)
	f.clock.Advance(time.Second)
	f.wantResult(f.webhookResult(polar.EventRefundUpdated, refundUpdate("refund", "order", polar.RefundStatusFailed, 1000, f.clock.Now())), webhookApplied)
	f.wantResult(f.adjust("dispute", polar.AdjustmentChargebackReverse, "approved", "order", 1000), webhookApplied)
	f.wantLedger(accountID,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
		wantEntry{LedgerChargebackReversal, 10 * usd, 10 * usd},
	)
}

func TestRefundReversalDiscardsPendingDebitFromPreviousRelease(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	accountID := f.account()
	f.wantResult(f.webhookResult(polar.EventRefundUpdated, refundUpdate("refund", "order", polar.RefundStatusFailed, 1000, f.clock.Now())), webhookIgnored)
	// The previous release can queue an older successful snapshot during rollout.
	if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO pending_credit_adjustments
		(paddle_adjustment_id, paddle_transaction_id, action, amount_usd_micros, create_time)
		VALUES ('refund', 'order', 'refund', $1, $2)`, 10*usd, f.clock.Now()); err != nil {
		t.Fatal(err)
	}
	f.buyRecorded(accountID, "order", 1000)
	f.wantLedger(accountID, wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd})
	if pending := f.pendingCount(); pending != 0 {
		t.Fatalf("pending adjustments = %d", pending)
	}
	// If the previous release handles the debit itself, the database rejects
	// its adjustment write so the ledger and balance changes cannot commit.
	_, err := f.db.Pool.Exec(ctx(), `INSERT INTO credit_refunds
		(paddle_adjustment_id, credit_grant_id, action, amount_usd_micros, requested_usd_micros, create_time)
		SELECT 'refund', credit_grant_id, 'refund', $1, $1, $2 FROM credit_grants WHERE paddle_transaction_id = 'order'`,
		10*usd, f.clock.Now())
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.Message != "refund previously became unsuccessful" {
		t.Fatalf("previous release inserting canceled refund: %v", err)
	}
}

func TestRefundReversalRetriesAfterRollback(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	accountID := f.account()
	f.buyRecorded(accountID, "order", 1000)
	f.wantResult(f.webhookResult(polar.EventRefundCreated, refundUpdate("refund", "order", polar.RefundStatusSucceeded, 1000, f.clock.Now())), webhookApplied)
	f.clock.Advance(time.Second)
	failed := refundUpdate("refund", "order", polar.RefundStatusFailed, 1000, f.clock.Now())
	body := polartest.Event("evt_refund_failed", polar.EventRefundUpdated, f.clock.Now(), failed)
	signature := polartest.SignatureHeaders(whSecret, f.clock.Now(), body)
	if _, err := f.db.Pool.Exec(ctx(), `CREATE FUNCTION fail_refund_reversal_commit() RETURNS trigger LANGUAGE plpgsql
		AS $$ BEGIN RAISE EXCEPTION 'injected refund reversal commit failure'; END $$;
		CREATE CONSTRAINT TRIGGER fail_refund_reversal_commit AFTER DELETE ON credit_refunds
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_refund_reversal_commit()`); err != nil {
		t.Fatal(err)
	}
	if code := f.deliver(body, signature); code != http.StatusInternalServerError {
		t.Fatalf("failed commit status = %d", code)
	}
	f.wantLedger(accountID, wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd}, wantEntry{LedgerRefund, -10 * usd, 0})
	if _, err := f.db.Pool.Exec(ctx(), `DROP TRIGGER fail_refund_reversal_commit ON credit_refunds`); err != nil {
		t.Fatal(err)
	}
	if code := f.deliver(body, signature); code != http.StatusOK {
		t.Fatalf("retried event status = %d", code)
	}
	f.wantLedger(accountID,
		wantEntry{LedgerManualTopUp, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -10 * usd, 0},
		wantEntry{LedgerRefundReversal, 10 * usd, 10 * usd},
	)
}
