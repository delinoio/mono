// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

func TestSubscriptionCreditLimitedToPaidAmount(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		subtotal       int64
		discount       int64
		malformed      bool
		missingTotals  bool
		zeroInvoice    bool
		paid, grant    int64
		message, level string
	}{
		{name: "full payment", subtotal: 1000, grant: 10 * usd},
		{name: "above cap", subtotal: 1500, grant: 10 * usd},
		{name: "partial payment", subtotal: 1000, discount: 400, paid: 6 * usd, grant: 6 * usd, message: "billing_subscription_credit_reduced", level: "WARN"},
		{name: "zero payment", subtotal: 1000, discount: 1000, zeroInvoice: true, message: "billing_subscription_credit_skipped", level: "ERROR"},
		{name: "negative payment", subtotal: 1000, discount: 1100, paid: -usd, message: "billing_subscription_credit_skipped", level: "ERROR"},
		{name: "invalid payment", subtotal: 1000, malformed: true, message: "billing_subscription_credit_skipped", level: "ERROR"},
		{name: "missing totals", missingTotals: true, message: "billing_subscription_credit_skipped", level: "ERROR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			txnID := f.checkout(acct)
			logs := f.captureLogs()
			payment := paddletest.Transaction(paddletest.TransactionData{
				ID: txnID, SubscriptionID: "sub_checkout", Origin: paddle.OriginWeb, PriceID: priceID,
				SubtotalCents: tc.subtotal, DiscountCents: tc.discount, TaxCents: 100,
			})
			if tc.missingTotals {
				delete(payment, "details")
			}
			if tc.malformed {
				payment["details"] = map[string]any{"totals": map[string]any{"subtotal": "invalid", "discount": "0"}}
			}
			var deliveredIDs []string
			for range 2 {
				eventID, result := f.webhookResultWithEventID(paddle.EventTransactionCompleted, payment)
				if result != webhookApplied {
					t.Fatalf("payment result %q, want %q", result, webhookApplied)
				}
				deliveredIDs = append(deliveredIDs, eventID)
			}
			var want []wantEntry
			if tc.grant > 0 {
				want = append(want, wantEntry{LedgerSubscriptionCredit, tc.grant, tc.grant})
			}
			f.wantLedger(acct, want...)
			invoices, err := ListInvoices(ctx(), f.db.Pool, acct, time.Time{}, "", 10)
			wantInvoice := tc.zeroInvoice || tc.grant > 0
			if err != nil || (len(invoices) == 1) != wantInvoice || len(invoices) > 1 {
				t.Fatalf("invoices = %v, err = %v, want one invoice = %t", invoices, err, wantInvoice)
			}
			sub, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
			if err != nil || sub.Status != SubscriptionActive || sub.PaddleSubscriptionID != "sub_checkout" {
				t.Fatalf("subscription = %+v, err = %v", sub, err)
			}

			type creditDecision struct {
				Message       string `json:"msg"`
				Level         string `json:"level"`
				AccountID     string `json:"billing_account_id"`
				TransactionID string `json:"paddle_transaction_id"`
				EventID       string `json:"paddle_event_id"`
				Paid          *int64 `json:"paid_usd_micros"`
				Granted       *int64 `json:"granted_usd_micros"`
			}
			var decisions []creditDecision
			dec := json.NewDecoder(logs)
			for {
				var decision creditDecision
				if err := dec.Decode(&decision); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				switch decision.Message {
				case "billing_subscription_credit_reduced", "billing_subscription_credit_skipped":
					decisions = append(decisions, decision)
				}
			}
			wantCount := 0
			if tc.message != "" {
				wantCount = 1
				if tc.grant == 0 {
					wantCount = 2
				}
			}
			if len(decisions) != wantCount {
				t.Fatalf("credit decisions = %+v, want %d", decisions, wantCount)
			}
			// Decision i is logged while delivery i is processed: a reduced grant is
			// logged once, by the first delivery; a skipped credit is logged by both.
			for i, decision := range decisions {
				want := creditDecision{
					Message: tc.message, Level: tc.level, AccountID: acct, TransactionID: txnID,
					EventID: deliveredIDs[i], Paid: &tc.paid,
				}
				if tc.grant > 0 {
					want.Granted = &tc.grant
				}
				if !reflect.DeepEqual(decision, want) {
					t.Errorf("credit decision %d = %+v, want %+v", i, decision, want)
				}
			}
		})
	}
}

func TestReducedSubscriptionCreditWarningRequiresCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	txnID := f.checkout(acct)
	logs := f.captureLogs()
	payment := paddletest.Transaction(paddletest.TransactionData{
		ID: txnID, SubscriptionID: "sub_checkout", Origin: paddle.OriginWeb, PriceID: priceID,
		SubtotalCents: 1000, DiscountCents: 400,
	})
	body := paddletest.Event("evt_reduced", paddle.EventTransactionCompleted, f.clock.Now(), payment)
	sig := paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body)

	if _, err := f.db.Pool.Exec(ctx(), `CREATE FUNCTION fail_payment_commit() RETURNS trigger LANGUAGE plpgsql
		AS $$ BEGIN RAISE EXCEPTION 'injected payment commit failure'; END $$;
		CREATE CONSTRAINT TRIGGER fail_payment_commit AFTER UPDATE ON paddle_events
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_payment_commit()`); err != nil {
		t.Fatal(err)
	}
	const warning = `"msg":"billing_subscription_credit_reduced"`
	if code := f.deliver(body, sig); code != http.StatusInternalServerError {
		t.Fatalf("failed payment status = %d, want 500", code)
	}
	f.wantLedger(acct)
	if strings.Contains(logs.String(), warning) {
		t.Fatal("reduced credit warning emitted for a rolled-back grant")
	}

	if _, err := f.db.Pool.Exec(ctx(), `DROP TRIGGER fail_payment_commit ON paddle_events`); err != nil {
		t.Fatal(err)
	}
	if code := f.deliver(body, sig); code != http.StatusOK {
		t.Fatalf("retry status = %d, want 200", code)
	}
	f.wantLedger(acct, wantEntry{LedgerSubscriptionCredit, 6 * usd, 6 * usd})
	if got := strings.Count(logs.String(), warning); got != 1 {
		t.Fatalf("reduced credit warnings after retry = %d, want 1", got)
	}
	if code := f.deliver(body, sig); code != http.StatusOK {
		t.Fatalf("replay status = %d, want 200", code)
	}
	if got := strings.Count(logs.String(), warning); got != 1 {
		t.Fatalf("reduced credit warnings after replay = %d, want 1", got)
	}
}

func TestCustomDataPaymentWithFullDiscountAddsNoCredit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	payment := paddletest.Transaction(paddletest.TransactionData{
		ID: "txn_unbound", SubscriptionID: "sub_unbound", Origin: paddle.OriginWeb, BillingAccountID: acct,
		PriceID: priceID, SubtotalCents: 1000, DiscountCents: 1000,
	})
	if result := f.webhookResult(paddle.EventTransactionCompleted, payment); result != webhookIgnored {
		t.Fatalf("payment result %q, want %q", result, webhookIgnored)
	}
	f.wantLedger(acct)
	invoices, err := ListInvoices(ctx(), f.db.Pool, acct, time.Time{}, "", 10)
	if err != nil || len(invoices) != 0 {
		t.Fatalf("unbound payment invoices = %v, err = %v", invoices, err)
	}
	sub, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
	if err != nil || sub.Status != SubscriptionNone || f.count(`SELECT count(*) FROM paddle_subscriptions`) != 0 {
		t.Fatalf("subscription = %+v, err = %v", sub, err)
	}
}

func TestRefundOfReducedSubscriptionCredit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	txnID := f.checkout(acct)
	payment := paddletest.Transaction(paddletest.TransactionData{
		ID: txnID, SubscriptionID: "sub_checkout", Origin: paddle.OriginWeb, PriceID: priceID,
		SubtotalCents: 1000, DiscountCents: 400,
	})
	f.webhookResult(paddle.EventTransactionCompleted, payment)
	refund := paddletest.Adjustment("adj_cap", "refund", "approved", txnID, 1000)
	for range 2 {
		f.webhookResult(paddle.EventAdjustmentCreated, refund)
	}
	f.wantLedger(acct, wantEntry{LedgerSubscriptionCredit, 6 * usd, 6 * usd}, wantEntry{LedgerRefund, -6 * usd, 0})
}

func TestSubscriptionCreditSkippedOnReplayStillReconcilesAdjustment(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	const txnID = "txn_existing"
	at := f.clock.Now()
	insertPurchaseGrant(t, f.db, acct, txnID, 10*usd, at)
	insertPending(t, f.db, "adj_pending", txnID, "refund", 4*usd, at)
	payment := paddletest.Transaction(paddletest.TransactionData{
		ID: txnID, Origin: paddle.OriginWeb, BillingAccountID: acct, PriceID: priceID,
		SubtotalCents: 1000, DiscountCents: 1000,
	})
	if result := f.webhookResult(paddle.EventTransactionCompleted, payment); result != webhookIgnored {
		t.Fatalf("payment result %q, want %q", result, webhookIgnored)
	}
	f.wantLedger(acct, wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd}, wantEntry{LedgerRefund, -4 * usd, 6 * usd})
	if pending := f.pendingCount(); pending != 0 {
		t.Fatalf("pending adjustments = %d, want 0", pending)
	}
}
