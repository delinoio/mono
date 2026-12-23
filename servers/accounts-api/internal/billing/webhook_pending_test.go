// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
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
		return paddletest.Transaction(paddletest.TransactionData{
			ID: txnID, Origin: paddle.OriginWeb, BillingAccountID: acct, PriceID: priceID, SubtotalCents: cents,
		})
	}
	return paddletest.Transaction(paddletest.TransactionData{
		ID: txnID, Origin: paddle.OriginSubscriptionCharge, BillingAccountID: acct, SubtotalCents: cents,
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

			deliverOK(paddle.EventTransactionCompleted, purchase("txn_control", control, tc.kind, tc.cents))
			deliverOK(paddle.EventAdjustmentCreated, paddletest.Adjustment("adj_control", "refund", "approved", "txn_control", 400))

			// The adjustment arrives first. Its notification is acknowledged,
			// remembered and has no balance effect yet.
			deliverOK(paddle.EventAdjustmentCreated, paddletest.Adjustment("adj_late", "refund", "approved", "txn_late", 400))
			if f.pendingCount() != 1 || f.refundCount() != 1 {
				t.Fatalf("pending %d, refunds %d", f.pendingCount(), f.refundCount())
			}
			f.wantLedger(late)
			// Paddle repeats the adjustment, and sends it as updated too.
			deliverOK(paddle.EventAdjustmentCreated, paddletest.Adjustment("adj_late", "refund", "approved", "txn_late", 400))
			deliverOK(paddle.EventAdjustmentUpdated, paddletest.Adjustment("adj_late", "refund", "approved", "txn_late", 400))
			if f.pendingCount() != 1 {
				t.Fatalf("pending rows = %d, want 1", f.pendingCount())
			}

			data := purchase("txn_late", late, tc.kind, tc.cents)
			// The first payment creates the grant and must apply the queued refund
			// in the same transaction. Check right after it: a later repeat
			// delivery goes through the existing-grant path and could otherwise
			// hide a skipped drain on the new-grant path.
			deliverOK(paddle.EventTransactionCompleted, data)
			f.wantLedger(late, tc.want...)
			if f.pendingCount() != 0 || f.refundCount() != 2 {
				t.Fatalf("after the first payment: pending %d, refunds %d, want 0 and 2", f.pendingCount(), f.refundCount())
			}
			for range 2 {
				deliverOK(paddle.EventTransactionCompleted, data)
			}
			// Adjustments that follow the grant are no-ops.
			deliverOK(paddle.EventAdjustmentUpdated, paddletest.Adjustment("adj_late", "refund", "approved", "txn_late", 400))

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
	f.webhook(paddle.EventAdjustmentCreated, paddletest.Adjustment("adj_b", "refund", "approved", "txn_buy", 600))
	f.clock.Advance(time.Second)
	f.webhook(paddle.EventAdjustmentCreated, paddletest.Adjustment("adj_a", "chargeback", "approved", "txn_buy", 1000))
	f.webhook(paddle.EventTransactionCompleted, purchase("txn_buy", acct, LedgerSubscriptionCredit, 1000))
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
	// ignored, so Paddle does not redeliver it.
	if _, result := f.webhookResultWithEventID(paddle.EventAdjustmentCreated,
		paddletest.Adjustment("adj_wait", "refund", "pending_approval", "txn_other", 500)); result != webhookIgnored {
		t.Fatalf("unapproved adjustment result %q, want %q", result, webhookIgnored)
	}
	if f.pendingCount() != 0 || f.refundCount() != 0 || f.balance(acct) != 0 {
		t.Fatalf("an unapproved adjustment had an effect: pending %d, refunds %d, balance %d",
			f.pendingCount(), f.refundCount(), f.balance(acct))
	}
	f.wantLedger(acct)
	f.webhook(paddle.EventAdjustmentUpdated, paddletest.Adjustment("adj_other", "refund", "approved", "txn_other", 500))
	if f.pendingCount() != 1 {
		t.Fatalf("pending rows = %d, want 1", f.pendingCount())
	}
	f.webhook(paddle.EventTransactionCompleted, purchase("txn_buy", acct, LedgerSubscriptionCredit, 1000))
	f.wantLedger(acct, wantEntry{LedgerSubscriptionCredit, 10 * usd, 10 * usd})
	if f.pendingCount() != 1 || f.refundCount() != 0 {
		t.Fatalf("pending %d, refunds %d", f.pendingCount(), f.refundCount())
	}
	// A bad signature never stores or applies anything.
	body := paddletest.Event("evt_forged", paddle.EventAdjustmentCreated, f.clock.Now(),
		paddletest.Adjustment("adj_forged", "refund", "approved", "txn_buy", 1000))
	if code := f.deliver(body, paddle.SignatureHeaderValue("wrong", f.clock.Now(), body)); code != http.StatusUnauthorized {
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
	body := paddletest.Event(fmt.Sprintf("evt_%d", txnSeq.Add(1)), eventType, f.clock.Now(), data)
	return signedDelivery{body: body, signature: paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body)}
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
		refund := paddletest.Adjustment(adj, "refund", "approved", txn, 300)
		// Hold the purchase lock, which every delivery takes first, so that
		// all four deliveries are open transactions that wait for it. The
		// release then lets them run against each other.
		release := f.holdLockOnDedicatedConn(
			`SELECT pg_advisory_xact_lock(hashtextextended('paddle_credit_txn:' || $1::text, 0))`, txn)
		// Two notifications of the adjustment and two of the payment.
		workers := f.startDeliveryWorkers(t, []signedDelivery{
			f.signDelivery(paddle.EventAdjustmentCreated, refund),
			f.signDelivery(paddle.EventAdjustmentUpdated, refund),
			f.signDelivery(paddle.EventTransactionCompleted, pay),
			f.signDelivery(paddle.EventTransactionCompleted, pay),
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
// back together, and that Paddle's retry commits one result.
func TestPendingAdjustmentFailureRollsBackTheGrant(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	telemetry := f.captureBillingTelemetry()
	acct := f.account()
	f.webhook(paddle.EventAdjustmentCreated, paddletest.Adjustment("adj_1", "refund", "approved", "txn_buy", 400))

	if _, err := f.db.Pool.Exec(ctx(), `CREATE FUNCTION fail_refund() RETURNS trigger LANGUAGE plpgsql
		AS $$ BEGIN RAISE EXCEPTION 'injected refund failure'; END $$`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Pool.Exec(ctx(), `CREATE TRIGGER fail_refund BEFORE INSERT ON credit_refunds
		FOR EACH ROW EXECUTE FUNCTION fail_refund()`); err != nil {
		t.Fatal(err)
	}
	events := f.eventCount()
	body := paddletest.Event("evt_pay", paddle.EventTransactionCompleted, f.clock.Now(),
		purchase("txn_buy", acct, LedgerSubscriptionCredit, 1000))
	sig := paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body)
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
	if code := f.webhook(paddle.EventTransactionCompleted, purchase("txn_buy", acct, LedgerSubscriptionCredit, 1000)); code != http.StatusOK {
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

// TestWebhookFailureLogCheckRejectsEarlierError checks that wantWebhookFailure
// fails when the first delivery did not fail with the injected error, so the
// rollback fixture cannot pass on an error before the refund write.
func TestWebhookFailureLogCheckRejectsEarlierError(t *testing.T) {
	t.Parallel()
	const record = `{"msg":"billing_paddle_webhook_failed","paddle_event_id":"evt_pay","error":%q}` + "\n"
	otherEvent := `{"msg":"billing_paddle_webhook_failed","paddle_event_id":"evt_other","error":"injected refund failure"}` + "\n"
	for _, tc := range []struct {
		name string
		logs string
		pass bool
	}{
		{"matching error", fmt.Sprintf(record, "ERROR: injected refund failure (SQLSTATE P0001)"), true},
		{"earlier error", fmt.Sprintf(record, "ERROR: injected grant failure (SQLSTATE P0001)"), false},
		{"no failure record", `{"msg":"billing_paddle_webhook","paddle_event_id":"evt_pay"}` + "\n", false},
		{"other event only", otherEvent, false},
		{"duplicate failure", fmt.Sprintf(record, "injected refund failure") + fmt.Sprintf(record, "injected refund failure"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			capture := &billingTelemetryCapture{}
			capture.logs.WriteString(tc.logs)
			message := failureOf(t, func(r failureReporter) {
				capture.wantWebhookFailure(r, "evt_pay", "injected refund failure")
			})
			if tc.pass && message != "" {
				t.Fatalf("matching log rejected: %s", message)
			}
			if !tc.pass && message == "" {
				t.Fatal("wantWebhookFailure accepted a log without the injected failure")
			}
		})
	}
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
	f.webhook(paddle.EventAdjustmentCreated, paddletest.Adjustment("adj_1", "refund", "approved", "txn_buy", 400))
	if _, err := f.db.Pool.Exec(ctx(), `CREATE FUNCTION fail_grant() RETURNS trigger LANGUAGE plpgsql
		AS $$ BEGIN RAISE EXCEPTION 'injected grant failure'; END $$;
		CREATE TRIGGER fail_grant BEFORE INSERT ON credit_grants
		FOR EACH ROW EXECUTE FUNCTION fail_grant()`); err != nil {
		t.Fatal(err)
	}
	body := paddletest.Event("evt_pay", paddle.EventTransactionCompleted, f.clock.Now(),
		purchase("txn_buy", acct, LedgerSubscriptionCredit, 1000))
	sig := paddle.SignatureHeaderValue(whSecret, f.clock.Now(), body)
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
