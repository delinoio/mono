// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

func (f *fixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.db.Pool.QueryRow(ctx(), query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// pendingCount counts the pending adjustments of both pending tables.
func (f *fixture) pendingCount() int {
	return f.count(`SELECT (SELECT count(*) FROM pending_credit_adjustments)
		+ (SELECT count(*) FROM pending_credit_reversals)`)
}

func (f *fixture) refundCount() int {
	return f.count(`SELECT count(*) FROM credit_refunds`)
}

// purchase returns the event data of a completed purchase. A subscription
// payment and a one-time charge both grant credit; kind selects which.
func purchase(txnID, acct string, kind LedgerKind, cents int64) map[string]any {
	if kind == LedgerSubscriptionCredit {
		return polartest.Order(polartest.OrderData{
			ID: txnID, BillingReason: polar.BillingReasonSubscriptionCreate, BillingAccountID: acct, ProductID: subscriptionProductID, SubtotalCents: cents,
		})
	}
	return polartest.Order(polartest.OrderData{
		ID: txnID, BillingReason: polar.BillingReasonPurchase, ProductID: topUpProductID, BillingAccountID: acct, SubtotalCents: cents,
	})
}

// TestAdjustmentBeforePurchaseMatchesGrantFirst checks that an approved
// adjustment has the same final ledger effect in either delivery order, for a
// subscription credit and for a top-up.
func TestAdjustmentBeforePurchaseMatchesGrantFirst(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		kind  LedgerKind
		cents int64
		want  []wantEntry
	}{
		{"subscription credit", LedgerSubscriptionCredit, 1000, []wantEntry{
			{LedgerSubscriptionCredit, 10 * usd, 10 * usd}, {LedgerRefund, -4 * usd, 6 * usd}}},
		{"top-up", LedgerManualTopUp, 2500, []wantEntry{
			{LedgerManualTopUp, 25 * usd, 25 * usd}, {LedgerRefund, -4 * usd, 21 * usd}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			control, late := f.account(), f.account()

			delivery := 0
			deliverOK := func(eventType string, data any) {
				t.Helper()
				delivery++
				if code := f.webhook(eventType, data); code != http.StatusOK {
					t.Fatalf("delivery %d (%s) returned HTTP %d, want HTTP %d", delivery, eventType, code, http.StatusOK)
				}
			}

			deliverOK(polar.EventOrderPaid, purchase("txn_control", control, tc.kind, tc.cents))
			deliverOK(polartest.EventAdjustmentCreated, polartest.Adjustment("adj_control", "refund", true, "txn_control", 400))

			// The adjustment arrives first. Its notification is acknowledged,
			// remembered and has no balance effect yet.
			deliverOK(polartest.EventAdjustmentCreated, polartest.Adjustment("adj_late", "refund", true, "txn_late", 400))
			if f.pendingCount() != 1 || f.refundCount() != 1 {
				t.Fatalf("pending %d, refunds %d", f.pendingCount(), f.refundCount())
			}
			f.wantLedger(late)
			// Polar repeats the adjustment, and sends it as updated too.
			deliverOK(polartest.EventAdjustmentCreated, polartest.Adjustment("adj_late", "refund", true, "txn_late", 400))
			deliverOK(polartest.EventAdjustmentUpdated, polartest.Adjustment("adj_late", "refund", true, "txn_late", 400))
			if f.pendingCount() != 1 {
				t.Fatalf("pending rows = %d, want 1", f.pendingCount())
			}

			data := purchase("txn_late", late, tc.kind, tc.cents)
			// The first payment creates the grant and must apply the queued refund
			// in the same transaction. Check right after it: a later repeat
			// delivery goes through the existing-grant path and could otherwise
			// hide a skipped drain on the new-grant path.
			deliverOK(polar.EventOrderPaid, data)
			f.wantLedger(late, tc.want...)
			if f.pendingCount() != 0 || f.refundCount() != 2 {
				t.Fatalf("after the first payment: pending %d, refunds %d, want 0 and 2", f.pendingCount(), f.refundCount())
			}
			for range 2 {
				deliverOK(polar.EventOrderPaid, data)
			}
			// Adjustments that follow the grant are no-ops.
			deliverOK(polartest.EventAdjustmentUpdated, polartest.Adjustment("adj_late", "refund", true, "txn_late", 400))

			f.wantLedger(control, tc.want...)
			f.wantLedger(late, tc.want...)
			if f.balance(control) != f.balance(late) {
				t.Fatalf("balances differ: %d and %d", f.balance(control), f.balance(late))
			}
			if f.pendingCount() != 0 || f.refundCount() != 2 {
				t.Fatalf("pending %d, refunds %d, want 0 and 2", f.pendingCount(), f.refundCount())
			}
		})
	}
}

// TestPendingAdjustmentsKeepTheCapAndAccumulate checks that pending adjustments
// apply oldest first and together debit at most the purchase credit. The refund
// arrives first with a higher ID and leaves $4 of the $10 cap for the chargeback.
func TestPendingAdjustmentsKeepTheCapAndAccumulate(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.webhook(polartest.EventAdjustmentCreated, polartest.Adjustment("adj_b", "refund", true, "txn_buy", 600))
	f.clock.Advance(time.Second)
	f.webhook(polartest.EventAdjustmentCreated, polartest.Adjustment("adj_a", "chargeback", true, "txn_buy", 1000))
	f.webhook(polar.EventOrderPaid, purchase("txn_buy", acct, LedgerSubscriptionCredit, 1000))
	f.wantLedger(acct,
		wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -6 * usd, 4 * usd},
		wantEntry{LedgerRefund, -4 * usd, 0},
	)
	if f.pendingCount() != 0 {
		t.Fatalf("pending rows = %d", f.pendingCount())
	}
}

// TestPendingAdjustmentWithoutGrantHasNoEffect checks that a purchase that
// never creates a grant is not affected, and that adjustments that are not
// approved, or that belong to another purchase, are not applied.
func TestPendingAdjustmentWithoutGrantHasNoEffect(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	// The unapproved adjustment is acknowledged with HTTP 200 and recorded as
	// ignored, so Polar does not redeliver it.
	if _, result := f.webhookResultWithEventID(polartest.EventAdjustmentCreated,
		polartest.Adjustment("adj_wait", "refund", false, "txn_other", 500)); result != webhookIgnored {
		t.Fatalf("unapproved adjustment result %q, want %q", result, webhookIgnored)
	}
	if f.pendingCount() != 0 || f.refundCount() != 0 || f.balance(acct) != 0 {
		t.Fatalf("an unapproved adjustment had an effect: pending %d, refunds %d, balance %d",
			f.pendingCount(), f.refundCount(), f.balance(acct))
	}
	f.wantLedger(acct)
	f.webhook(polartest.EventAdjustmentUpdated, polartest.Adjustment("adj_other", "refund", true, "txn_other", 500))
	if f.pendingCount() != 1 {
		t.Fatalf("pending rows = %d, want 1", f.pendingCount())
	}
	f.webhook(polar.EventOrderPaid, purchase("txn_buy", acct, LedgerSubscriptionCredit, 1000))
	f.wantLedger(acct, wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd})
	if f.pendingCount() != 1 || f.refundCount() != 0 {
		t.Fatalf("pending %d, refunds %d", f.pendingCount(), f.refundCount())
	}
	// A bad signature never stores or applies anything.
	body := polartest.Event("evt_forged", polartest.EventAdjustmentCreated, f.clock.Now(),
		polartest.Adjustment("adj_forged", "refund", true, "txn_buy", 1000))
	if code := f.deliver(body, polartest.SignatureHeaders(polar.WebhookSecret("wrong"), f.clock.Now(), body)); code != http.StatusUnauthorized {
		t.Fatal(code)
	}
	f.wantLedger(acct, wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd})
	if f.pendingCount() != 1 {
		t.Fatalf("pending rows = %d", f.pendingCount())
	}
}

// overlapDeliveryBudget covers the observation of the staged purchase lock
// (overlapTimeout) and the deliveries after its release (overlapTimeout).
const overlapDeliveryBudget = 2 * overlapTimeout

// signedDelivery is a webhook request that is ready to send. The caller builds
// it before it starts the workers, because the helpers that build it call
// testing.T methods that only the test goroutine may call.
type signedDelivery struct {
	body      []byte
	signature string
}

// signDelivery builds the signed request that webhook sends for an event with
// a new event ID.
func (f *fixture) signDelivery(eventType string, data any) signedDelivery {
	f.t.Helper()
	body := polartest.Event(fmt.Sprintf("evt_%d", txnSeq.Add(1)), eventType, f.clock.Now(), data)
	return signedDelivery{body: body, signature: polartest.SignatureHeaders(whSecret, f.clock.Now(), body)}
}

// startDeliveryWorkers starts one worker for each delivery. The workers share
// one context with the deadline budget, which reaches the request of every
// delivery and so the pool admission, the transaction control and the SQL of
// the handler. The result of a worker is the HTTP status of its delivery. See
// startWorkerGroup for the cleanup.
func (f *fixture) startDeliveryWorkers(t groupT, deliveries []signedDelivery, budget time.Duration, unblock func()) *workerGroup[int] {
	t.Helper()
	var next atomic.Int32
	return startWorkerGroup(t, f.t.Context(), len(deliveries), budget, unblock, func(workerCtx context.Context) int {
		d := deliveries[next.Add(1)-1]
		return f.deliverContext(workerCtx, d.body, d.signature)
	})
}

// TestOverlappingAdjustmentAndPurchaseApplyOnce delivers the purchase and its
// adjustment at the same time. Whatever the interleaving, the purchase has
// one grant, the adjustment removes credit once and no pending row is left.
func TestOverlappingAdjustmentAndPurchaseApplyOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	// Four deliveries are in flight at once; the lock holder has its own
	// connection.
	const deliveries = 4
	f.requirePoolCapacity(deliveries)
	for i := range 12 {
		acct := f.account()
		txn := fmt.Sprintf("txn_race_%d", i)
		adj := fmt.Sprintf("adj_race_%d", i)
		pay := purchase(txn, acct, LedgerSubscriptionCredit, 1000)
		refund := polartest.Adjustment(adj, "refund", true, txn, 300)
		// Hold the purchase lock, which every delivery takes first, so that
		// all four deliveries are open transactions that wait for it. The
		// release then lets them run against each other.
		release := f.holdLockOnDedicatedConn(
			`SELECT pg_advisory_xact_lock(hashtextextended('paddle_credit_txn:' || $1::text, 0))`, txn)
		// Two notifications of the adjustment and two of the payment.
		workers := f.startDeliveryWorkers(t, []signedDelivery{
			f.signDelivery(polartest.EventAdjustmentCreated, refund),
			f.signDelivery(polartest.EventAdjustmentUpdated, refund),
			f.signDelivery(polar.EventOrderPaid, pay),
			f.signDelivery(polar.EventOrderPaid, pay),
		}, overlapDeliveryBudget, release)
		f.waitForLockWaiters(deliveries)
		release()
		codes := workers.wait(t, "overlapping deliveries after releasing the purchase lock")
		if len(codes) != deliveries {
			t.Fatalf("round %d: got %d delivery results, want %d", i, len(codes), deliveries)
		}
		for _, code := range codes {
			if code != http.StatusOK {
				t.Fatalf("round %d: status %d", i, code)
			}
		}
		f.wantLedger(acct,
			wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd},
			wantEntry{LedgerRefund, -3 * usd, 7 * usd},
		)
		if n := f.count(`SELECT count(*) FROM credit_grants WHERE paddle_transaction_id = $1`, txn); n != 1 {
			t.Fatalf("round %d: %d grants", i, n)
		}
		if n := f.count(`SELECT count(*) FROM pending_credit_adjustments WHERE paddle_transaction_id = $1`, txn); n != 0 {
			t.Fatalf("round %d: %d pending rows", i, n)
		}
	}
}

// TestPendingAdjustmentFailureRollsBackTheGrant makes the refund write fail
// and checks that the grant, the refund, the ledger and the event record roll
// back together, and that Polar's retry commits one result.
func TestPendingAdjustmentFailureRollsBackTheGrant(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	telemetry := f.captureBillingTelemetry()
	acct := f.account()
	f.webhook(polartest.EventAdjustmentCreated, polartest.Adjustment("adj_1", "refund", true, "txn_buy", 400))

	if _, err := f.db.Pool.Exec(ctx(), `CREATE FUNCTION fail_refund() RETURNS trigger LANGUAGE plpgsql
		AS $$ BEGIN RAISE EXCEPTION 'injected refund failure'; END $$`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Pool.Exec(ctx(), `CREATE TRIGGER fail_refund BEFORE INSERT ON credit_refunds
		FOR EACH ROW EXECUTE FUNCTION fail_refund()`); err != nil {
		t.Fatal(err)
	}
	events := f.eventCount()
	body := polartest.Event("evt_pay", polar.EventOrderPaid, f.clock.Now(),
		purchase("txn_buy", acct, LedgerSubscriptionCredit, 1000))
	sig := polartest.SignatureHeaders(whSecret, f.clock.Now(), body)
	if code := f.deliver(body, sig); code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", code)
	}
	if n := f.count(`SELECT count(*) FROM credit_grants`); n != 0 {
		t.Fatalf("%d grants after the failure", n)
	}
	f.wantLedger(acct)
	if f.balance(acct) != 0 || f.pendingCount() != 1 || f.refundCount() != 0 || f.eventCount() != events {
		t.Fatalf("state changed: balance %d, pending %d, refunds %d, events %d (was %d)",
			f.balance(acct), f.pendingCount(), f.refundCount(), f.eventCount(), events)
	}
	telemetry.wantGrants(t)
	telemetry.wantWebhookFailure(t, "evt_pay", "injected refund failure")

	if _, err := f.db.Pool.Exec(ctx(), `DROP TRIGGER fail_refund ON credit_refunds`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if code := f.deliver(body, sig); code != http.StatusOK {
			t.Fatalf("retry status %d", code)
		}
	}
	f.wantLedger(acct,
		wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd},
		wantEntry{LedgerRefund, -4 * usd, 6 * usd},
	)
	if f.pendingCount() != 0 || f.refundCount() != 1 {
		t.Fatalf("pending %d, refunds %d", f.pendingCount(), f.refundCount())
	}
	grant := f.ledger(acct)[0]
	telemetry.wantGrants(t, grant)

	// A different event ID for the same transaction also adds no grant.
	if code := f.webhook(polar.EventOrderPaid, purchase("txn_buy", acct, LedgerSubscriptionCredit, 1000)); code != http.StatusOK {
		t.Fatalf("transaction replay status %d", code)
	}
	if got := f.balance(acct); got != 6*usd {
		t.Fatalf("balance after the replay = %d, want %d", got, 6*usd)
	}
	telemetry.wantGrants(t, grant)
}

// failureOf runs check with a recording double and returns the Fatalf message,
// or an empty string when check did not fail.
func failureOf(t *testing.T, check func(failureReporter)) string {
	t.Helper()
	recorder := &fatalRecorder{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		check(recorder)
	}()
	select {
	case <-done:
	case <-time.After(workerJoinTimeout):
		t.Fatal("the check did not return")
	}
	message, _ := recorder.message.Load().(string)
	return message
}

// TestPendingAdjustmentFixtureRejectsEarlierFailure delivers the rollback
// fixture's payment with a failure on the grant insert, which runs before the
// refund insert, and checks that the HTTP 500 and the empty state it leaves
// do not satisfy the refund failure check.
func TestPendingAdjustmentFixtureRejectsEarlierFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	telemetry := f.captureBillingTelemetry()
	acct := f.account()
	f.webhook(polartest.EventAdjustmentCreated, polartest.Adjustment("adj_1", "refund", true, "txn_buy", 400))
	if _, err := f.db.Pool.Exec(ctx(), `CREATE FUNCTION fail_grant() RETURNS trigger LANGUAGE plpgsql
		AS $$ BEGIN RAISE EXCEPTION 'injected grant failure'; END $$;
		CREATE TRIGGER fail_grant BEFORE INSERT ON credit_grants
		FOR EACH ROW EXECUTE FUNCTION fail_grant()`); err != nil {
		t.Fatal(err)
	}
	body := polartest.Event("evt_pay", polar.EventOrderPaid, f.clock.Now(),
		purchase("txn_buy", acct, LedgerSubscriptionCredit, 1000))
	sig := polartest.SignatureHeaders(whSecret, f.clock.Now(), body)
	if code := f.deliver(body, sig); code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", code)
	}
	telemetry.wantWebhookFailure(t, "evt_pay", "injected grant failure")

	message := failureOf(t, func(r failureReporter) {
		telemetry.wantWebhookFailure(r, "evt_pay", "injected refund failure")
	})
	if message == "" {
		t.Fatal("the refund failure check accepted an earlier grant failure")
	}
}
