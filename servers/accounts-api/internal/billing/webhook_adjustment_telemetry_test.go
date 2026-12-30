// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

const (
	refundMessage         = "billing_credit_refunded"
	pendingMessage        = "billing_refund_pending"
	reconciliationMessage = "billing_pending_adjustments_reconciled"
)

type adjustmentLog struct {
	Message       string `json:"msg"`
	Level         string `json:"level"`
	AccountID     string `json:"billing_account_id"`
	EventID       string `json:"paddle_event_id"`
	GrantID       string `json:"credit_grant_id"`
	TransactionID string `json:"paddle_transaction_id"`
	AdjustmentID  string `json:"paddle_adjustment_id"`
	Action        string `json:"action"`
	Amount        *int64 `json:"amount_usd_micros"`
	FromPending   *bool  `json:"from_pending"`
	Stored        *bool  `json:"stored"`
	PendingRows   *int   `json:"pending_rows"`
	Balance       *int64 `json:"balance_after_usd_micros"`
}

type adjustmentLogs struct {
	fixture *fixture
	buffer  bytes.Buffer
}

func (f *fixture) captureAdjustmentLogs() *adjustmentLogs {
	logs := &adjustmentLogs{fixture: f}
	f.s.logger = slog.New(slog.NewJSONHandler(&logs.buffer, nil))
	return logs
}

func (logs *adjustmentLogs) refund(accountID, transactionID, adjustmentID, action string, amount, balance int64, fromPending bool) adjustmentLog {
	return adjustmentLog{
		Message: refundMessage, Level: "INFO", AccountID: accountID,
		GrantID: *logs.fixture.ledger(accountID)[0].CreditGrantID, TransactionID: transactionID,
		AdjustmentID: adjustmentID, Action: action, Amount: new(amount),
		FromPending: new(fromPending), Balance: new(balance),
	}
}

func (logs *adjustmentLogs) reconciliation(accountID, transactionID string, rows int, balance int64) adjustmentLog {
	return adjustmentLog{
		Message: reconciliationMessage, Level: "INFO", AccountID: accountID,
		GrantID: *logs.fixture.ledger(accountID)[0].CreditGrantID, TransactionID: transactionID,
		PendingRows: new(rows), Balance: new(balance),
	}
}

func (logs *adjustmentLogs) want(want ...adjustmentLog) {
	t := logs.fixture.t
	t.Helper()
	var got []string
	dec := json.NewDecoder(bytes.NewReader(logs.buffer.Bytes()))
	for dec.More() {
		var record adjustmentLog
		if err := dec.Decode(&record); err != nil {
			t.Fatalf("decode billing log: %v", err)
		}
		if record.Message == refundMessage || record.Message == reconciliationMessage || record.Message == pendingMessage {
			got = append(got, adjustmentLogJSON(t, record))
		}
	}
	var expected []string
	for _, record := range want {
		expected = append(expected, adjustmentLogJSON(t, record))
	}
	if !slices.Equal(got, expected) {
		t.Fatalf("adjustment logs = %v, want %v", got, expected)
	}
}

func adjustmentLogJSON(t *testing.T, record adjustmentLog) string {
	t.Helper()
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (f *fixture) injectAdjustmentCommitFailure() {
	f.t.Helper()
	if _, err := f.db.Pool.Exec(ctx(), `CREATE FUNCTION fail_adjustment_commit() RETURNS trigger LANGUAGE plpgsql
		AS $$ BEGIN RAISE EXCEPTION 'injected adjustment commit failure'; END $$;
		CREATE CONSTRAINT TRIGGER fail_adjustment_commit AFTER INSERT ON credit_refunds
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_adjustment_commit()`); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) removeAdjustmentCommitFailure() {
	f.t.Helper()
	if _, err := f.db.Pool.Exec(ctx(), `DROP TRIGGER fail_adjustment_commit ON credit_refunds`); err != nil {
		f.t.Fatal(err)
	}
}

func TestReconcilePendingAdjustmentsCommitFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	logs := f.captureAdjustmentLogs()
	acct := f.seedPendingPurchase("txn_buy", "refund", false)
	credit := wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd}
	f.injectAdjustmentCommitFailure()

	err := f.s.ReconcilePendingAdjustments(ctx())
	if err == nil || !strings.Contains(err.Error(), "txn_buy") || !strings.Contains(err.Error(), "injected adjustment commit failure") {
		t.Fatalf("run error = %v, want the injected commit failure for txn_buy", err)
	}
	logs.want()
	f.wantLedger(acct, credit)
	if f.pendingCount() != 1 || f.refundCount() != 0 || f.balance(acct) != 10*usd {
		t.Fatalf("after rollback: pending %d, refunds %d, balance %d", f.pendingCount(), f.refundCount(), f.balance(acct))
	}

	f.removeAdjustmentCommitFailure()
	if err := f.s.ReconcilePendingAdjustments(ctx()); err != nil {
		t.Fatal(err)
	}
	f.wantLedger(acct, credit, wantEntry{LedgerRefund, -4 * usd, 6 * usd})
	if f.pendingCount() != 0 || f.refundCount() != 1 || f.balance(acct) != 6*usd {
		t.Fatalf("after retry: pending %d, refunds %d, balance %d", f.pendingCount(), f.refundCount(), f.balance(acct))
	}
	logs.want(logs.refund(acct, "txn_buy", "adj_txn_buy", "refund", 4*usd, 6*usd, true),
		logs.reconciliation(acct, "txn_buy", 1, 6*usd))
}

func TestWebhookAdjustmentCommitFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	logs := f.captureAdjustmentLogs()
	acct := f.account()
	insertPurchaseGrant(t, f.db, acct, "txn_buy", 10*usd, f.clock.Now())
	credit := wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd}
	f.injectAdjustmentCommitFailure()

	body := paddletest.Event("evt_refund", paddle.EventAdjustmentCreated, f.clock.Now(),
		paddletest.Adjustment("adj_refund", "refund", "approved", "txn_buy", 400))
	sig := paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body)
	if code := f.deliver(body, sig); code != http.StatusInternalServerError {
		t.Fatalf("failed commit status = %d, want 500", code)
	}
	logs.want()
	f.wantLedger(acct, credit)
	if f.eventCount() != 0 || f.refundCount() != 0 || f.balance(acct) != 10*usd {
		t.Fatalf("after rollback: events %d, refunds %d, balance %d", f.eventCount(), f.refundCount(), f.balance(acct))
	}

	f.removeAdjustmentCommitFailure()
	for range 2 {
		if code := f.deliver(body, sig); code != http.StatusOK {
			t.Fatalf("retry or replay status = %d, want 200", code)
		}
	}
	f.wantLedger(acct, credit, wantEntry{LedgerRefund, -4 * usd, 6 * usd})
	if f.eventCount() != 1 || f.refundCount() != 1 || f.balance(acct) != 6*usd {
		t.Fatalf("after retry and replay: events %d, refunds %d, balance %d", f.eventCount(), f.refundCount(), f.balance(acct))
	}
	logs.want(logs.refund(acct, "txn_buy", "adj_refund", "refund", 4*usd, 6*usd, false))
}

func TestWebhookPendingAdjustmentLogsAfterCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	logs := f.captureAdjustmentLogs()
	adjustment := paddletest.Adjustment("adj_refund", "refund", "approved", "txn_buy", 400)
	deliver := func(eventID, eventType string) int {
		body := paddletest.Event(eventID, eventType, f.clock.Now(), adjustment)
		return f.deliver(body, paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body))
	}
	if _, err := f.db.Pool.Exec(ctx(), `CREATE FUNCTION fail_pending_event_update() RETURNS trigger LANGUAGE plpgsql
		AS $$ BEGIN RAISE EXCEPTION 'injected pending event update failure'; END $$;
		CREATE TRIGGER fail_pending_event_update BEFORE UPDATE ON paddle_events
		FOR EACH ROW EXECUTE FUNCTION fail_pending_event_update()`); err != nil {
		t.Fatal(err)
	}

	if code := deliver("evt_refund_created", paddle.EventAdjustmentCreated); code != http.StatusInternalServerError {
		t.Fatalf("failed update status = %d, want 500", code)
	}
	logs.want()
	if f.eventCount() != 0 || f.pendingCount() != 0 {
		t.Fatalf("after rollback: events %d, pending %d", f.eventCount(), f.pendingCount())
	}

	if _, err := f.db.Pool.Exec(ctx(), `DROP TRIGGER fail_pending_event_update ON paddle_events`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if code := deliver("evt_refund_created", paddle.EventAdjustmentCreated); code != http.StatusOK {
			t.Fatalf("retry or replay status = %d, want 200", code)
		}
	}
	if code := deliver("evt_refund_updated", paddle.EventAdjustmentUpdated); code != http.StatusOK {
		t.Fatalf("conflicting event status = %d, want 200", code)
	}
	if f.eventCount() != 2 || f.pendingCount() != 1 {
		t.Fatalf("after retry, replay and conflict: events %d, pending %d", f.eventCount(), f.pendingCount())
	}
	insert := adjustmentLog{
		Message: pendingMessage, Level: "WARN", EventID: "evt_refund_created",
		TransactionID: "txn_buy", AdjustmentID: "adj_refund", Action: "refund",
		Amount: new(int64(4 * usd)), Stored: new(true),
	}
	conflict := insert
	conflict.EventID = "evt_refund_updated"
	conflict.Stored = new(false)
	logs.want(insert, conflict)
}

func TestPendingAdjustmentPaymentDeleteFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	if code := f.webhook(paddle.EventAdjustmentCreated,
		paddletest.Adjustment("adj_refund", "refund", "approved", "txn_buy", 400)); code != http.StatusOK {
		t.Fatalf("pending adjustment status = %d, want 200", code)
	}
	logs := f.captureAdjustmentLogs()
	f.injectPendingAdjustmentFailures()
	if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO reconciliation_faults VALUES ('txn_buy')`); err != nil {
		t.Fatal(err)
	}
	body := paddletest.Event("evt_pay", paddle.EventTransactionCompleted, f.clock.Now(),
		purchase("txn_buy", acct, LedgerSubscriptionCredit, 1000))
	sig := paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body)
	if code := f.deliver(body, sig); code != http.StatusInternalServerError {
		t.Fatalf("failed payment status = %d, want 500", code)
	}
	logs.want()
	f.wantLedger(acct)
	if f.eventCount() != 1 || f.pendingCount() != 1 || f.refundCount() != 0 || f.balance(acct) != 0 {
		t.Fatalf("after rollback: events %d, pending %d, refunds %d, balance %d", f.eventCount(), f.pendingCount(), f.refundCount(), f.balance(acct))
	}

	if _, err := f.db.Pool.Exec(ctx(), `DELETE FROM reconciliation_faults`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if code := f.deliver(body, sig); code != http.StatusOK {
			t.Fatalf("retry or replay status = %d, want 200", code)
		}
	}
	f.wantLedger(acct, wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd}, wantEntry{LedgerRefund, -4 * usd, 6 * usd})
	if f.eventCount() != 2 || f.pendingCount() != 0 || f.refundCount() != 1 || f.balance(acct) != 6*usd {
		t.Fatalf("after retry and replay: events %d, pending %d, refunds %d, balance %d", f.eventCount(), f.pendingCount(), f.refundCount(), f.balance(acct))
	}
	logs.want(logs.refund(acct, "txn_buy", "adj_refund", "refund", 4*usd, 6*usd, true))
}

func (f *fixture) insertPendingReversal(id, transactionID string, amount int64, at time.Time) {
	f.t.Helper()
	if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO pending_credit_reversals
		(paddle_adjustment_id, paddle_transaction_id, amount_usd_micros, create_time)
		VALUES ($1, $2, $3, $4)`, id, transactionID, amount, at); err != nil {
		f.t.Fatal(err)
	}
}

// The grant has no refunded credit before the run, so the reversal becomes
// eligible only after the chargeback of the same transaction applies.
func TestReconcilePendingAdjustmentsCountsReversalClearedByChargeback(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	logs := f.captureAdjustmentLogs()
	acct := f.account()
	now := f.clock.Now()
	insertPurchaseGrant(t, f.db, acct, "txn_buy", 10*usd, now)
	insertPending(t, f.db, "adj_chargeback", "txn_buy", "chargeback", 4*usd, now)
	f.insertPendingReversal("adj_reversal", "txn_buy", 4*usd, now)

	if err := f.s.ReconcilePendingAdjustments(ctx()); err != nil {
		t.Fatal(err)
	}
	if f.pendingCount() != 0 || f.balance(acct) != 10*usd {
		t.Fatalf("pending %d, balance %d", f.pendingCount(), f.balance(acct))
	}
	logs.wantReconciliation(acct, "txn_buy", 2, 10*usd)
}

// Only the first reversal finds chargeback exposure; the second stays pending.
func TestReconcilePendingAdjustmentsExcludesDeferredReversals(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	now := f.clock.Now()
	insertPurchaseGrant(t, f.db, acct, "txn_buy", 10*usd, now)
	if code := f.webhook(paddle.EventAdjustmentCreated,
		paddletest.Adjustment("adj_chargeback", "chargeback", "approved", "txn_buy", 400)); code != http.StatusOK {
		t.Fatalf("chargeback status = %d, want 200", code)
	}
	f.insertPendingReversal("adj_reversal_1", "txn_buy", 4*usd, now)
	f.insertPendingReversal("adj_reversal_2", "txn_buy", 4*usd, now.Add(time.Second))
	logs := f.captureAdjustmentLogs()

	if err := f.s.ReconcilePendingAdjustments(ctx()); err != nil {
		t.Fatal(err)
	}
	if f.pendingCount() != 1 || f.balance(acct) != 10*usd {
		t.Fatalf("pending %d, balance %d", f.pendingCount(), f.balance(acct))
	}
	logs.wantReconciliation(acct, "txn_buy", 1, 10*usd)
}

// wantReconciliation checks that exactly one reconciliation record follows the
// per-adjustment records and reports rows and balance.
func (logs *adjustmentLogs) wantReconciliation(accountID, transactionID string, rows int, balance int64) {
	t := logs.fixture.t
	t.Helper()
	var last adjustmentLog
	var count int
	dec := json.NewDecoder(bytes.NewReader(logs.buffer.Bytes()))
	for dec.More() {
		var record adjustmentLog
		if err := dec.Decode(&record); err != nil {
			t.Fatalf("decode billing log: %v", err)
		}
		if record.Message == reconciliationMessage {
			count++
		}
		if record.Message == refundMessage || record.Message == reconciliationMessage {
			last = record
		}
	}
	got, want := adjustmentLogJSON(t, last), adjustmentLogJSON(t, logs.reconciliation(accountID, transactionID, rows, balance))
	if count != 1 || got != want {
		t.Fatalf("reconciliation records = %d, last adjustment log = %s, want %s", count, got, want)
	}
}
