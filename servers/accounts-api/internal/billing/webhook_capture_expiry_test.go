// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

func TestPaymentWebhookCreditExpiryUsesPaymentTime(t *testing.T) {
	t.Parallel()
	paid := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	processed := paid.AddDate(0, 0, 2)
	expiry := paid.AddDate(1, 0, 0)
	for _, kind := range []LedgerKind{LedgerSubscriptionCredit, LedgerManualTopUp, LedgerAutoTopUp} {
		t.Run(string(kind), func(t *testing.T) {
			f := newFixture(t)
			f.clock.Set(processed)
			acct := f.account()
			txnID := "txn_top_up"
			data := polartest.OrderData{ID: txnID, BillingReason: polar.BillingReasonPurchase, ProductID: topUpProductID, SubtotalCents: 2500}
			wantAmount := int64(25 * usd)
			if kind == LedgerSubscriptionCredit {
				txnID = f.checkout(acct)
				data = polartest.OrderData{ID: txnID, BillingReason: polar.BillingReasonSubscriptionCreate, SubscriptionID: "sub_checkout", ProductID: subscriptionProductID, SubtotalCents: 1000}
				wantAmount = 10 * usd
			} else {
				topUpID, err := newID()
				if err != nil {
					t.Fatal(err)
				}
				topUpKind := TopUpManual
				var idempotencyKey *string
				if kind == LedgerAutoTopUp {
					topUpKind = TopUpAuto
				} else {
					idempotencyKey = &topUpID
				}
				if _, err := f.db.Pool.Exec(ctx(), `INSERT INTO top_ups (top_up_id, billing_account_id, kind,
					idempotency_key, amount_usd_micros, status, create_time, update_time)
					VALUES ($1, $2, $3, $4, $5, 'charged', $6, $6)`,
					topUpID, acct, string(topUpKind), idempotencyKey, wantAmount, processed); err != nil {
					t.Fatal(err)
				}
				data.TopUpID = topUpID
			}
			payment := polartest.Order(data)
			deliver := func(eventID string) {
				t.Helper()
				body := polartest.Event(eventID, polar.EventOrderPaid, paid, payment)
				if code := f.deliver(body, polartest.SignatureHeaders(whSecret, f.clock.Now(), body)); code != http.StatusOK {
					t.Fatalf("payment %s: HTTP %d", eventID, code)
				}
			}
			deliver("evt_payment")
			deliver("evt_payment")
			f.clock.Advance(time.Hour)
			deliver("evt_payment_replay")
			f.wantLedger(acct, wantEntry{kind, wantAmount, wantAmount})

			var created, eventOccurred, eventProcessed time.Time
			if err := f.db.Pool.QueryRow(ctx(), `SELECT g.create_time, e.occurred_at, e.process_time
				FROM credit_grants g JOIN paddle_events e ON e.billing_account_id = g.billing_account_id
				WHERE g.paddle_transaction_id = $1 AND e.paddle_event_id = 'evt_payment'`, txnID).
				Scan(&created, &eventOccurred, &eventProcessed); err != nil {
				t.Fatal(err)
			}
			if expires := f.grantExpireTime(txnID); !expires.Equal(expiry) || !created.Equal(processed) ||
				!eventOccurred.Equal(paid) || !eventProcessed.Equal(processed) {
				t.Fatalf("expiry %s, grant creation %s, event occurrence %s, event process %s",
					expires, created, eventOccurred, eventProcessed)
			}
			invoices, err := ListInvoices(ctx(), f.db.Pool, acct, time.Time{}, "", 10)
			if err != nil || len(invoices) != 1 || !invoices[0].CreateTime.Equal(processed) {
				t.Fatalf("invoices = %+v, err = %v", invoices, err)
			}
			if data.TopUpID != "" {
				var status TopUpStatus
				if err := f.db.Pool.QueryRow(ctx(), `SELECT status FROM top_ups WHERE top_up_id = $1`, data.TopUpID).
					Scan(&status); err != nil || status != TopUpCompleted {
					t.Fatalf("top-up status = %q, err = %v", status, err)
				}
			}
		})
	}
}

// Without a usable event timestamp, the credit expires 12 months after the
// server processed the payment.
func TestPaymentWebhookCreditExpiryFallback(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	const txnID = "txn_fallback"
	body := polartest.Event("evt_fallback", polar.EventOrderPaid, time.Time{}, purchase(txnID, acct, LedgerManualTopUp, 2500))
	if code := f.deliver(body, polartest.SignatureHeaders(whSecret, f.clock.Now(), body)); code != http.StatusOK {
		t.Fatalf("payment: HTTP %d", code)
	}
	f.wantLedger(acct, wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd})
	if got, want := f.grantExpireTime(txnID), f.clock.Now().UTC().AddDate(1, 0, 0); !got.Equal(want) {
		t.Fatalf("expiry %s, want %s", got, want)
	}
}

func TestPaymentWebhookExpiresNewlyRecordedCredit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		debt          int64
		pendingRefund bool
	}{
		{name: "empty account"},
		{name: "debt and pending refund", debt: 5 * usd, pendingRefund: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			const txnID = "txn_already_due"
			var want []wantEntry
			if tc.debt > 0 {
				f.deduct(acct, tc.debt)
				want = append(want, wantEntry{LedgerUsage, -tc.debt, -tc.debt})
			}
			if tc.pendingRefund {
				data := polartest.Adjustment("adj_early", "refund", true, txnID, 300)
				if result := f.webhookResult(polartest.EventAdjustmentCreated, data); result != webhookPending {
					t.Fatalf("refund result %q, want %q", result, webhookPending)
				}
			}
			// Postgres stores the timestamp at microsecond precision, so this
			// payment expires at the processing time once stored.
			paid := f.clock.Now().UTC().AddDate(-1, 0, 0).Add(time.Nanosecond)
			payment := f.recorded(acct, purchase(txnID, acct, LedgerManualTopUp, 2500))
			for i := range 2 {
				body := polartest.Event(fmt.Sprintf("evt_due_%d", i), polar.EventOrderPaid, paid, payment)
				if code := f.deliver(body, polartest.SignatureHeaders(whSecret, f.clock.Now(), body)); code != http.StatusOK {
					t.Fatalf("payment: HTTP %d", code)
				}
			}
			kept := 25*usd - tc.debt
			want = append(want, wantEntry{LedgerManualTopUp, 25 * usd, kept}, wantEntry{LedgerExpiry, -kept, 0})
			var balance int64
			if tc.pendingRefund {
				balance = -3 * usd
				want = append(want, wantEntry{LedgerRefund, balance, balance})
				if pending := f.pendingCount(); pending != 0 {
					t.Fatalf("pending adjustments = %d, want 0", pending)
				}
			}
			f.wantLedger(acct, want...)
			got, grants, err := Balance(ctx(), f.db.Pool, acct, f.clock.Now())
			if err != nil || got != balance || len(grants) != 0 {
				t.Fatalf("usable balance = %d, grants = %+v, err = %v", got, grants, err)
			}
		})
	}
}
