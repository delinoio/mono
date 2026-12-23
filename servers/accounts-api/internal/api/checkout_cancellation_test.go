// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func TestCheckoutCancellationConverges(t *testing.T) {
	t.Parallel()
	for _, binding := range []string{"creation", "payment"} {
		for _, order := range []struct {
			name              string
			cancellationFirst bool
			overlap           bool
		}{
			{name: "provider-order"},
			{name: "cancellation-first", cancellationFirst: true},
			{name: "binding-commits-first", overlap: true},
			{name: "cancellation-commits-first", cancellationFirst: true, overlap: true},
		} {
			t.Run(binding+"/"+order.name, func(t *testing.T) {
				var envOptions []testenv.Option
				if order.overlap {
					// Both webhook deliveries wait in PostgreSQL at once: the first at
					// the commit gate and the second at the subscription lock.
					envOptions = append(envOptions, testenv.WithMinPoolConns(stagedRequestConns))
				}
				env := testenv.New(t, envOptions...)
				owner := newPerson(env, "owner")
				accountID := createAccount(t, owner, "Checkout").GetBillingAccountId()
				org := newOrg(t)
				link(t, env, accountID, org, owner.ID, "Checkout organization")
				start := func() string {
					t.Helper()
					resp, err := env.Credit(owner.ID).StartSubscription(ctx(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{
						BillingAccountId: accountID,
					}))
					if err != nil {
						t.Fatal(err)
					}
					return resp.Msg.GetPaddleTransactionId()
				}
				transactionID := start()
				subscriptionID := env.Paddle.NewID("sub")
				createdAt := env.Clock.Now().Truncate(time.Millisecond)
				canceledAt := createdAt.Add(time.Minute)
				// The cancellation carries no checkout ID or entity update time.
				// Provider event time, rather than delivery time, orders it.
				cancellation := paddletest.Event("evt_checkout_cancel", "subscription.canceled", canceledAt, map[string]any{
					"id": subscriptionID, "status": paddle.SubscriptionStatusCanceled,
				})
				creation := paddletest.Event("evt_checkout_create", "subscription.created", createdAt, map[string]any{
					"id": subscriptionID, "status": paddle.SubscriptionStatusActive,
					"transaction_id": transactionID, "updated_at": createdAt,
				})
				paymentData := paddletest.Transaction(paddletest.TransactionData{
					ID: transactionID, SubscriptionID: subscriptionID, Origin: paddle.OriginWeb,
					PriceID: testenv.PaddlePriceID, SubtotalCents: 1000, PeriodEnd: createdAt.AddDate(0, 1, 0),
				})
				payment := paddletest.Event("evt_checkout_payment", paddle.EventTransactionCompleted, createdAt, paymentData)
				bind := creation
				if binding == "payment" {
					bind = payment
				}
				first, second := bind, cancellation
				if order.cancellationFirst {
					first, second = cancellation, bind
				}

				if order.overlap {
					overlapCheckoutWebhooks(t, env, first, second)
				} else {
					postCheckoutWebhook(t, env, first)
					if order.cancellationFirst {
						sub, err := billing.LoadSubscription(ctx(), env.DB.Pool, accountID, false)
						if err != nil || sub.Status != billing.SubscriptionPending || sub.PaddleSubscriptionID != "" ||
							sub.CheckoutTransactionID != transactionID {
							t.Fatalf("subscription before trusted binding = %+v, %v", sub, err)
						}
						var result string
						var boundAccount *string
						err = env.DB.Pool.QueryRow(ctx(), `SELECT result, billing_account_id::text FROM paddle_events
							WHERE paddle_event_id = 'evt_checkout_cancel'`).Scan(&result, &boundAccount)
						if err != nil || result != "pending" || boundAccount != nil {
							t.Fatalf("cancellation event = %q, %v, %v", result, boundAccount, err)
						}
					}
					postCheckoutWebhook(t, env, second)
				}
				// The selected binder and the cancellation alone must resolve the
				// checkout. The complementary binding event below can also consume
				// the pending row, so this check runs before it is delivered.
				if !checkCancellationResolved(t, env, accountID, subscriptionID, canceledAt) {
					t.FailNow()
				}
				// Both delivery paths also receive the other binding event late.
				for _, body := range [][]byte{creation, payment, cancellation, creation, payment} {
					postCheckoutWebhook(t, env, body)
				}
				// A second event ID for the same purchase must also be idempotent.
				postCheckoutWebhook(t, env, paddletest.Event("evt_checkout_payment_again", paddle.EventTransactionCompleted, createdAt, paymentData))

				resp, err := env.Credit(owner.ID).GetSubscription(ctx(), connect.NewRequest(&accountsv1.GetSubscriptionRequest{
					BillingAccountId: accountID,
				}))
				if err != nil || resp.Msg.GetSubscription().GetStatus() != accountsv1.SubscriptionStatus_SUBSCRIPTION_STATUS_CANCELED ||
					resp.Msg.GetSubscription().GetCurrentPeriodEnd() != nil || resp.Msg.GetSubscription().GetCancelAtPeriodEnd() {
					t.Fatalf("GetSubscription = %v, %v; want CANCELED with no billing period or scheduled change", resp, err)
				}
				balance := balanceOf(t, env, owner.ID, accountID)
				if balance.GetBalanceUsdMicros() != 10*usd || len(balance.GetCreditGrants()) != 1 {
					t.Fatalf("balance = %v; want one $10 grant", balance)
				}
				statuses := poll(t, env, 0, 0).GetStatuses()
				if len(statuses) != 1 || statuses[0].GetOrganizationId() != org || statuses[0].GetStatus() != blocked ||
					statuses[0].GetReason() != accountsv1.BillingStatusReason_BILLING_STATUS_REASON_NO_ACTIVE_SUBSCRIPTION {
					t.Fatalf("billing standing = %v; want BLOCKED with no active subscription", statuses)
				}
				if order.cancellationFirst && statuses[0].GetLastAllowedSequence() != 0 {
					t.Fatalf("billing standing briefly became ALLOWED: %v", statuses[0])
				}
				if !checkCancellationResolved(t, env, accountID, subscriptionID, canceledAt) {
					t.FailNow()
				}
				if replacement := start(); replacement == "" || replacement == transactionID {
					t.Fatalf("replacement checkout = %q; prior checkout = %q", replacement, transactionID)
				}
				t.Log("CANCELED, BLOCKED with positive credit, one grant after replays, replacement checkout created")
			})
		}
	}
}

// checkCancellationResolved reports whether the checkout of accountID is
// canceled for subscriptionID at canceledAt and whether no pending
// cancellation row remains for subscriptionID. It reports each difference
// through report and returns false when there is any. The caller decides how
// to stop, so a test double can observe the failure.
func checkCancellationResolved(t *testing.T, env *testenv.Env, accountID, subscriptionID string, canceledAt time.Time) bool {
	t.Helper()
	return reportCancellationResolved(t, t, env, accountID, subscriptionID, canceledAt)
}

// reportCancellationResolved is checkCancellationResolved with a separate
// reporter, so that TestCancellationResolvedCheck can record the failure
// instead of failing its own test.
func reportCancellationResolved(t *testing.T, report fixtureReporter, env *testenv.Env, accountID, subscriptionID string, canceledAt time.Time) bool {
	t.Helper()
	report.Helper()
	resolved := true
	stored, err := billing.LoadSubscription(ctx(), env.DB.Pool, accountID, false)
	switch {
	case err != nil:
		report.Errorf("load stored cancellation: %v", err)
		resolved = false
	case stored.Status != billing.SubscriptionCanceled || stored.PaddleSubscriptionID != subscriptionID ||
		stored.PaddleUpdateTime == nil || !stored.PaddleUpdateTime.Equal(canceledAt):
		report.Errorf("stored cancellation = %+v; want %s for %q updated at %v", stored, billing.SubscriptionCanceled, subscriptionID, canceledAt)
		resolved = false
	}
	var pending int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM pending_subscription_cancellations
		WHERE paddle_subscription_id = $1`, subscriptionID).Scan(&pending); err != nil {
		report.Errorf("count pending cancellations: %v", err)
		resolved = false
	} else if pending != 0 {
		report.Errorf("pending cancellations for %q = %d; want the checkout to consume them", subscriptionID, pending)
		resolved = false
	}
	return resolved
}

// TestCancellationResolvedCheck proves that the check in
// TestCheckoutCancellationConverges fails when the selected binding event
// does nothing: only the cancellation arrives, so the checkout stays pending
// with its cancellation queued. It then delivers the binding event and
// expects the same check to pass.
func TestCancellationResolvedCheck(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Checkout").GetBillingAccountId()
	resp, err := env.Credit(owner.ID).StartSubscription(ctx(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{
		BillingAccountId: accountID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	transactionID := resp.Msg.GetPaddleTransactionId()
	subscriptionID := env.Paddle.NewID("sub")
	createdAt := env.Clock.Now().Truncate(time.Millisecond)
	canceledAt := createdAt.Add(time.Minute)
	postCheckoutWebhook(t, env, paddletest.Event("evt_control_cancel", "subscription.canceled", canceledAt, map[string]any{
		"id": subscriptionID, "status": paddle.SubscriptionStatusCanceled,
	}))

	// The binder is ignored: the check must fail on the stored subscription
	// and on the pending row.
	report := &recordingReporter{}
	if reportCancellationResolved(t, report, env, accountID, subscriptionID, canceledAt) {
		t.Fatal("check passed although no binding event resolved the cancellation")
	}
	if failures := report.recorded(); len(failures) != 2 {
		t.Fatalf("check failures = %q; want one for the stored subscription and one for the pending row", failures)
	}

	postCheckoutWebhook(t, env, paddletest.Event("evt_control_create", "subscription.created", createdAt, map[string]any{
		"id": subscriptionID, "status": paddle.SubscriptionStatusActive,
		"transaction_id": transactionID, "updated_at": createdAt,
	}))
	report = &recordingReporter{}
	if !reportCancellationResolved(t, report, env, accountID, subscriptionID, canceledAt) {
		t.Fatalf("check failed after the binding event: %q", report.recorded())
	}
}

func postCheckoutWebhook(t *testing.T, env *testenv.Env, body []byte) {
	t.Helper()
	if code := env.PostWebhook(body, paddle.SignatureHeaderValue(testenv.PaddleWebhookSecret, env.Clock.Now(), body)); code != http.StatusOK {
		t.Fatalf("webhook status = %d; want 200", code)
	}
}

// overlapSlack is extra time on top of the phase budgets of an overlap
// fixture. It covers work that no phase budget names: the request setup, the
// holder commit round trip and the scheduling of the delivery goroutines.
const overlapSlack = 5 * time.Second

// overlapBudgets are the time limits of one overlap fixture run.
type overlapBudgets struct {
	// observation bounds each of the two lock observations.
	observation time.Duration
	// completion bounds the wait for each delivery after the gate release.
	completion time.Duration
}

// defaultOverlapBudgets are the limits of the checkout webhook tests.
var defaultOverlapBudgets = overlapBudgets{observation: lockObservationTimeout, completion: lockObservationTimeout}

// deliveryTimeout is the HTTP timeout of the first delivery. That delivery
// starts before both lock observations and returns only after the gate
// release, so its budget covers both observations and the completion window.
// A shorter budget lets the delivery expire while the fixture still waits for
// it, which is a fixture failure and not a product failure. The budget stays
// bounded, so a stalled delivery still fails.
func (b overlapBudgets) deliveryTimeout() time.Duration {
	return 2*b.observation + b.completion + overlapSlack
}

func overlapCheckoutWebhooks(t *testing.T, env *testenv.Env, first, second []byte) {
	t.Helper()
	overlapCheckoutWebhooksWithin(t, env, first, second, defaultOverlapBudgets, nil)
}

// overlapCheckoutWebhooksWithin is overlapCheckoutWebhooks with explicit
// budgets. beforeRelease, when it is not nil, runs after both lock
// observations and before the gate release, so that a test can make the
// phases use their budgets.
func overlapCheckoutWebhooksWithin(t *testing.T, env *testenv.Env, first, second []byte, budgets overlapBudgets, beforeRelease func()) {
	t.Helper()
	// Hold the first delivery after its status work but before commit. The
	// second delivery must wait before looking up subscription ownership.
	_, err := env.DB.Pool.Exec(ctx(), `CREATE FUNCTION hold_checkout_webhook_commit() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN PERFORM pg_advisory_xact_lock(32411); RETURN NEW; END; $$;
		CREATE TRIGGER hold_checkout_webhook_commit BEFORE UPDATE ON paddle_events
			FOR EACH ROW EXECUTE FUNCTION hold_checkout_webhook_commit();`)
	if err != nil {
		t.Fatal(err)
	}
	holder := beginDedicatedHolder(t, env)
	if _, err := holder.Exec(ctx(), `SELECT pg_advisory_xact_lock(32411)`); err != nil {
		t.Fatal(err)
	}
	deliver := func(body []byte) <-chan webhookResult {
		done := make(chan webhookResult, 1)
		go func() {
			// Report through the channel: FailNow is not allowed off the test goroutine.
			sig := paddle.SignatureHeaderValue(testenv.PaddleWebhookSecret, env.Clock.Now(), body)
			code, err := env.PostWebhookStatusWithin(body, sig, budgets.deliveryTimeout())
			done <- webhookResult{code: code, err: err}
		}()
		return done
	}
	// waitForWaiters polls like waitForLockWaiterCount but also fails from the
	// test goroutine as soon as a delivery reports a transport error.
	waitForWaiters := func(lockName, query string, deliveries ...<-chan webhookResult) {
		t.Helper()
		observation := fmt.Sprintf("observe %s waiters (expected 1)", lockName)
		err := observeLockWaiters(env.DB.Pool, budgets.observation, observation, query, func(waiting int) (bool, error) {
			for _, done := range deliveries {
				select {
				case res := <-done:
					if res.err != nil {
						return false, fmt.Errorf("webhook delivery failed: %w", res.err)
					}
					return false, fmt.Errorf("webhook delivery finished with status %d before the lock waiter appeared", res.code)
				default:
				}
			}
			return waiting == 1, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	firstDone := deliver(first)
	const waitingAt = `SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND wait_event = 'advisory' AND query LIKE `
	waitForWaiters("webhook commit gate", waitingAt+`'UPDATE paddle_events%'`, firstDone)
	secondDone := deliver(second)
	waitForWaiters("Paddle subscription lock", waitingAt+`'%paddle_subscription:%'`, firstDone, secondDone)
	if beforeRelease != nil {
		beforeRelease()
	}
	if err := holder.Commit(ctx()); err != nil {
		t.Fatal(err)
	}
	for _, done := range []<-chan webhookResult{firstDone, secondDone} {
		select {
		case res := <-done:
			if res.err != nil {
				t.Fatalf("overlapping webhook delivery: %v", res.err)
			}
			if res.code != http.StatusOK {
				t.Fatalf("overlapping webhook status = %d; want 200", res.code)
			}
		case <-time.After(budgets.completion):
			t.Fatal("overlapping webhook did not complete after releasing the commit gate")
		}
	}
}

func TestOverlapBudgetsCoverEveryFixturePhase(t *testing.T) {
	t.Parallel()
	b := defaultOverlapBudgets
	// The first delivery starts before both observations and ends after the
	// release, so its timeout must outlast every wait of the fixture.
	if got, min := b.deliveryTimeout(), 2*b.observation+b.completion; got <= min {
		t.Fatalf("delivery timeout = %v; want more than the two observations and the completion window (%v)", got, min)
	}
	if got := b.deliveryTimeout(); got > 5*time.Minute {
		t.Fatalf("delivery timeout = %v; want a bounded budget", got)
	}
}

// TestOverlapCheckoutWebhooksOutlastSlowObservations proves that the first
// delivery stays alive for the whole fixture. Short budgets keep the test
// fast, and the pause before the release stands for observations that used
// most of their budgets: the first delivery then runs longer than one
// observation plus the completion window, which a delivery timeout of the
// observation budget alone could not cover.
func TestOverlapCheckoutWebhooksOutlastSlowObservations(t *testing.T) {
	t.Parallel()
	budgets := overlapBudgets{observation: 2 * time.Second, completion: 2 * time.Second}
	for _, cancellationFirst := range []bool{false, true} {
		name := "binding-first"
		if cancellationFirst {
			name = "cancellation-first"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t, testenv.WithMinPoolConns(stagedRequestConns))
			owner := newPerson(env, "owner")
			accountID := createAccount(t, owner, "Checkout").GetBillingAccountId()
			org := newOrg(t)
			link(t, env, accountID, org, owner.ID, "Checkout organization")
			resp, err := env.Credit(owner.ID).StartSubscription(ctx(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{
				BillingAccountId: accountID,
			}))
			if err != nil {
				t.Fatal(err)
			}
			transactionID := resp.Msg.GetPaddleTransactionId()
			subscriptionID := env.Paddle.NewID("sub")
			createdAt := env.Clock.Now().Truncate(time.Millisecond)
			cancellation := paddletest.Event("evt_slow_cancel", "subscription.canceled", createdAt.Add(time.Minute), map[string]any{
				"id": subscriptionID, "status": paddle.SubscriptionStatusCanceled,
			})
			creation := paddletest.Event("evt_slow_create", "subscription.created", createdAt, map[string]any{
				"id": subscriptionID, "status": paddle.SubscriptionStatusActive,
				"transaction_id": transactionID, "updated_at": createdAt,
			})
			first, second := creation, cancellation
			if cancellationFirst {
				first, second = cancellation, creation
			}
			started := time.Now()
			overlapCheckoutWebhooksWithin(t, env, first, second, budgets, func() {
				time.Sleep(budgets.observation + budgets.completion/2)
			})
			// The delivery ran longer than a timeout of one observation budget.
			if elapsed := time.Since(started); elapsed <= budgets.observation {
				t.Fatalf("fixture took %v; want it to outlast one observation budget (%v)", elapsed, budgets.observation)
			}
		})
	}
}

// webhookResult is the outcome of one webhook delivery made off the test goroutine.
type webhookResult struct {
	code int
	err  error
}

func TestCheckoutCancellationKeepsDifferentPendingCheckout(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Checkout").GetBillingAccountId()
	other := newPerson(env, "other")
	otherAccountID := createAccount(t, other, "Other checkout").GetBillingAccountId()
	start := func(owner person, accountID string) string {
		t.Helper()
		resp, err := env.Credit(owner.ID).StartSubscription(ctx(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{
			BillingAccountId: accountID,
		}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.GetPaddleTransactionId()
	}
	oldCheckout := start(owner, accountID)
	env.Paddle.SetTransactionStatus(oldCheckout, paddle.TransactionStatusCanceled)
	currentCheckout := start(owner, accountID)
	otherCheckout := start(other, otherAccountID)
	requirePending := func(accountID, checkoutID string) {
		t.Helper()
		sub, err := billing.LoadSubscription(ctx(), env.DB.Pool, accountID, false)
		if err != nil || sub.Status != billing.SubscriptionPending || sub.CheckoutTransactionID != checkoutID || sub.PaddleSubscriptionID != "" {
			t.Fatalf("subscription = %+v, %v; want pending checkout %q", sub, err, checkoutID)
		}
	}
	send := func(eventType string, data any) {
		t.Helper()
		if code := env.Webhook(eventType, data); code != http.StatusOK {
			t.Fatalf("%s status = %d; want 200", eventType, code)
		}
	}
	createdAt := env.Clock.Now()
	oldSubscription := env.Paddle.NewID("sub")
	send("subscription.canceled", map[string]any{
		"id": oldSubscription, "status": paddle.SubscriptionStatusCanceled, "updated_at": createdAt.Add(time.Minute),
		"custom_data": map[string]string{paddle.CustomDataBillingAccountID: otherAccountID},
	})
	requirePending(accountID, currentCheckout)
	requirePending(otherAccountID, otherCheckout)
	var mappings int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM paddle_subscriptions`).Scan(&mappings); err != nil || mappings != 0 {
		t.Fatalf("mappings before a trusted binding = %d, %v; want zero", mappings, err)
	}

	send("subscription.created", map[string]any{
		"id": oldSubscription, "status": paddle.SubscriptionStatusActive, "transaction_id": oldCheckout, "updated_at": createdAt,
	})
	send(paddle.EventTransactionCompleted, paddletest.Transaction(paddletest.TransactionData{
		ID: oldCheckout, SubscriptionID: oldSubscription, Origin: paddle.OriginWeb,
		PriceID: testenv.PaddlePriceID, SubtotalCents: 1000,
	}))
	requirePending(accountID, currentCheckout)
	requirePending(otherAccountID, otherCheckout)

	currentSubscription := env.Paddle.NewID("sub")
	send("subscription.created", map[string]any{
		"id": currentSubscription, "status": paddle.SubscriptionStatusActive, "transaction_id": currentCheckout,
	})
	sub, err := billing.LoadSubscription(ctx(), env.DB.Pool, accountID, false)
	if err != nil || sub.Status != billing.SubscriptionActive || sub.PaddleSubscriptionID != currentSubscription {
		t.Fatalf("current subscription = %+v, %v; want ACTIVE for %q", sub, err, currentSubscription)
	}
	requirePending(otherAccountID, otherCheckout)
	t.Log("old cancellation and checkout events preserved both pending checkouts, then the current checkout became ACTIVE")
}

func TestCheckoutCancellationUsesProviderUpdateTime(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	for _, tc := range []struct {
		name             string
		creationOffset   time.Duration
		want             billing.SubscriptionStatus
		wantUpdateOffset time.Duration
	}{
		{name: "newer-creation", creationOffset: 2 * time.Minute, want: billing.SubscriptionActive, wantUpdateOffset: 2 * time.Minute},
		{name: "tied-creation", creationOffset: time.Minute, want: billing.SubscriptionCanceled, wantUpdateOffset: time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accountID := createAccount(t, owner, "Checkout").GetBillingAccountId()
			resp, err := env.Credit(owner.ID).StartSubscription(ctx(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{
				BillingAccountId: accountID,
			}))
			if err != nil {
				t.Fatal(err)
			}
			transactionID := resp.Msg.GetPaddleTransactionId()
			subscriptionID := env.Paddle.NewID("sub")
			stamp := env.Clock.Now().Truncate(time.Millisecond)
			// The older cancellation arrives after the newer observation.
			// A late occurred_at does not supersede the entity's updated_at.
			for _, offset := range []time.Duration{time.Minute, 0} {
				body := paddletest.Event(env.Paddle.NewID("evt"), "subscription.canceled", stamp.Add(time.Hour), map[string]any{
					"id": subscriptionID, "status": paddle.SubscriptionStatusCanceled, "updated_at": stamp.Add(offset),
				})
				postCheckoutWebhook(t, env, body)
			}
			createdAt := stamp.Add(tc.creationOffset)
			for range 2 {
				body := paddletest.Event(env.Paddle.NewID("evt"), "subscription.created", createdAt, map[string]any{
					"id": subscriptionID, "status": paddle.SubscriptionStatusActive, "transaction_id": transactionID, "updated_at": createdAt,
				})
				postCheckoutWebhook(t, env, body)
			}
			wantTime := stamp.Add(tc.wantUpdateOffset)
			sub, err := billing.LoadSubscription(ctx(), env.DB.Pool, accountID, false)
			if err != nil || sub.Status != tc.want || sub.PaddleSubscriptionID != subscriptionID ||
				sub.PaddleUpdateTime == nil || !sub.PaddleUpdateTime.Equal(wantTime) {
				t.Fatalf("subscription = %+v, %v; want %q at %v", sub, err, tc.want, wantTime)
			}
		})
	}
}

func TestNonActiveSubscriptionLeavesCheckoutPending(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	for _, tc := range []struct {
		name       string
		completion string
		want       billing.SubscriptionStatus
	}{
		{name: "activation", completion: paddle.SubscriptionStatusActive, want: billing.SubscriptionActive},
		{name: "trial", completion: paddle.SubscriptionStatusTrialing, want: billing.SubscriptionActive},
		{name: "cancellation", completion: paddle.SubscriptionStatusCanceled, want: billing.SubscriptionCanceled},
		{name: "payment", want: billing.SubscriptionActive},
		{name: "payment-after-early-cancellation", want: billing.SubscriptionCanceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accountID := createAccount(t, owner, "Checkout").GetBillingAccountId()
			credit := env.Credit(owner.ID)
			request := &accountsv1.StartSubscriptionRequest{BillingAccountId: accountID}
			checkout, err := credit.StartSubscription(ctx(), connect.NewRequest(request))
			if err != nil {
				t.Fatal(err)
			}
			txnID := checkout.Msg.GetPaddleTransactionId()
			subID := env.Paddle.NewID("sub")
			now := env.Clock.Now()
			for _, status := range []string{paddle.SubscriptionStatusPastDue, paddle.SubscriptionStatusPaused} {
				postCheckoutWebhook(t, env, paddletest.Event(env.Paddle.NewID("evt"), "subscription.updated", now, map[string]any{
					"id": subID, "status": status, "transaction_id": txnID,
				}))
				sub, err := billing.LoadSubscription(ctx(), env.DB.Pool, accountID, false)
				if err != nil || sub.Status != billing.SubscriptionPending ||
					sub.CheckoutTransactionID != txnID || sub.PaddleSubscriptionID != "" {
					t.Fatalf("subscription after %s = %+v, %v", status, sub, err)
				}
			}
			retry, err := credit.StartSubscription(ctx(), connect.NewRequest(request))
			if err != nil || retry.Msg.GetPaddleTransactionId() != txnID {
				t.Fatalf("StartSubscription retry = %v, %v; want original checkout %s", retry, err, txnID)
			}

			switch {
			case tc.completion != "":
				postCheckoutWebhook(t, env, paddletest.Event(env.Paddle.NewID("evt"), "subscription.updated", now.Add(time.Minute), map[string]any{
					"id": subID, "status": tc.completion, "transaction_id": txnID,
				}))
			default:
				if tc.want == billing.SubscriptionCanceled {
					postCheckoutWebhook(t, env, paddletest.Event(env.Paddle.NewID("evt"), "subscription.canceled", now.Add(time.Minute), map[string]any{
						"id": subID, "status": paddle.SubscriptionStatusCanceled,
					}))
				}
				postCheckoutWebhook(t, env, paddletest.Event(env.Paddle.NewID("evt"), paddle.EventTransactionCompleted, now, paddletest.Transaction(paddletest.TransactionData{
					ID: txnID, SubscriptionID: subID, Origin: paddle.OriginWeb,
					PriceID: testenv.PaddlePriceID, SubtotalCents: 1000, PeriodEnd: now.AddDate(0, 1, 0),
				})))
				if balance := balanceOf(t, env, owner.ID, accountID); balance.GetBalanceUsdMicros() != 10*usd {
					t.Fatalf("balance after payment = %v; want $10", balance)
				}
			}
			sub, err := billing.LoadSubscription(ctx(), env.DB.Pool, accountID, false)
			if err != nil || sub.Status != tc.want || sub.PaddleSubscriptionID != subID || sub.CheckoutTransactionID != "" {
				t.Fatalf("subscription after checkout completes = %+v, %v; want %s", sub, err, tc.want)
			}
		})
	}
}

// workerPassBudget bounds one worker pass of a fixture. Each pass gets its own
// budget, so a slow earlier step cannot leave a later pass with an ended
// context.
const workerPassBudget = 10 * time.Second

// workerFailureRecord is the log message of a background task that failed.
const workerFailureRecord = "billing_worker_task_failed"

// runWorkerPass runs one worker pass under its own context and reports a
// failure unless the pass ran to completion. RunOnce returns nothing and
// returns at once when its context has ended, so an ended context after the
// call means that the pass can have skipped its tasks. A task that fails is
// only logged, so a failure record that the pass added also fails the
// fixture. It reports through t and returns whether the pass completed.
func runWorkerPass(t fixtureReporter, name string, runOnce func(context.Context), logs *testenv.SafeBuffer, budget time.Duration) bool {
	t.Helper()
	seen := len(logs.String())
	passCtx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	runOnce(passCtx)
	completed := true
	if err := passCtx.Err(); err != nil {
		t.Errorf("worker pass %q did not run to completion within %s: %v", name, budget, err)
		completed = false
	}
	if added := logs.String()[seen:]; strings.Contains(added, workerFailureRecord) {
		t.Errorf("worker pass %q logged %s: %s", name, workerFailureRecord, added)
		completed = false
	}
	return completed
}

// TestRunWorkerPass is the negative control of runWorkerPass: the fixture
// guard must fail for a pass that cannot run, so that the fixture cannot pass
// without a reconciliation.
func TestRunWorkerPass(t *testing.T) {
	t.Parallel()
	// runOnce mirrors RunOnce: it runs its task only while the context is live.
	var logs testenv.SafeBuffer
	ran := 0
	runOnce := func(ctx context.Context) {
		if ctx.Err() != nil {
			return
		}
		ran++
	}
	t.Run("completed pass", func(t *testing.T) {
		report := &recordingReporter{}
		before := ran
		if !runWorkerPass(report, "live", runOnce, &logs, time.Minute) || ran != before+1 || len(report.recorded()) != 0 {
			t.Fatalf("completed = false or ran = %d, reported %q", ran-before, report.recorded())
		}
	})
	t.Run("spent budget", func(t *testing.T) {
		report := &recordingReporter{}
		before := ran
		// A negative budget is the budget that an earlier step already spent.
		if runWorkerPass(report, "late", runOnce, &logs, -time.Second) || ran != before {
			t.Fatalf("a pass with a spent budget ran %d times or was accepted", ran-before)
		}
		if failures := report.recorded(); len(failures) != 1 || !strings.Contains(failures[0], `"late"`) {
			t.Fatalf("reported %q, want one failure that names the pass", failures)
		}
	})
	t.Run("failed task", func(t *testing.T) {
		report := &recordingReporter{}
		failing := func(context.Context) { fmt.Fprintf(&logs, `{"msg":%q}`+"\n", workerFailureRecord) }
		if runWorkerPass(report, "broken", failing, &logs, time.Minute) {
			t.Fatal("a pass with a failed task was accepted")
		}
		if failures := report.recorded(); len(failures) != 1 || !strings.Contains(failures[0], `"broken"`) {
			t.Fatalf("reported %q, want one failure that names the pass", failures)
		}
	})
}

func TestWorkerReconcilesCheckoutCancellationAfterRollback(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		offset   time.Duration
		mismatch bool
		want     billing.SubscriptionStatus
	}{
		{name: "newer-cancellation", offset: time.Minute, want: billing.SubscriptionCanceled},
		{name: "tied-cancellation", want: billing.SubscriptionCanceled},
		{name: "older-cancellation", offset: -time.Minute, want: billing.SubscriptionActive},
		{name: "different-subscription", offset: time.Minute, mismatch: true, want: billing.SubscriptionActive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			owner := newPerson(env, "owner")
			accountID := createAccount(t, owner, "Checkout").GetBillingAccountId()
			org := newOrg(t)
			link(t, env, accountID, org, owner.ID, "Checkout organization")
			checkout, err := env.Credit(owner.ID).StartSubscription(ctx(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{
				BillingAccountId: accountID,
			}))
			if err != nil {
				t.Fatal(err)
			}
			txnID := checkout.Msg.GetPaddleTransactionId()
			subID := env.Paddle.NewID("sub")
			canceledID := subID
			if tc.mismatch {
				canceledID = env.Paddle.NewID("sub")
			}
			now := env.Clock.Now()
			eventID := env.Paddle.NewID("evt")
			cancellation := paddletest.Event(eventID, "subscription.canceled", now.Add(tc.offset), map[string]any{
				"id": canceledID, "status": paddle.SubscriptionStatusCanceled,
			})
			postCheckoutWebhook(t, env, cancellation)

			// The rollback writer can remember the canceled ID as a previous
			// subscription, then bind a different current subscription. It
			// never reads the additive cancellation table.
			if err := env.DB.InTx(ctx(), func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx(), `INSERT INTO paddle_subscriptions (paddle_subscription_id, billing_account_id, create_time)
					VALUES ($1, $2, $3)`, subID, accountID, now); err != nil {
					return err
				}
				if tc.mismatch {
					if _, err := tx.Exec(ctx(), `INSERT INTO paddle_subscriptions (paddle_subscription_id, billing_account_id, create_time)
						VALUES ($1, $2, $3)`, canceledID, accountID, now); err != nil {
						return err
					}
				}
				_, err := tx.Exec(ctx(), `UPDATE subscriptions SET status = 'active',
					paddle_subscription_id = $2, checkout_transaction_id = NULL, paddle_update_time = $3
					WHERE billing_account_id = $1`, accountID, subID, now)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			postCheckoutWebhook(t, env, paddletest.Event(env.Paddle.NewID("evt"), paddle.EventTransactionCompleted, now, paddletest.Transaction(paddletest.TransactionData{
				ID: txnID, SubscriptionID: subID, Origin: paddle.OriginWeb,
				PriceID: testenv.PaddlePriceID, SubtotalCents: 1000, PeriodEnd: now.AddDate(0, 1, 0),
			})))
			postCheckoutWebhook(t, env, cancellation)
			before := poll(t, env, 0, 0).GetStatuses()
			if len(before) != 1 || before[0].GetOrganizationId() != org ||
				before[0].GetStatus() != allowed {
				t.Fatalf("standing before the worker = %v; want ALLOWED", before)
			}

			if !runWorkerPass(t, "first", env.Billing.RunOnce, env.Logs, workerPassBudget) {
				t.FailNow()
			}
			postCheckoutWebhook(t, env, cancellation)
			if !runWorkerPass(t, "second, after the duplicate cancellation", env.Billing.RunOnce, env.Logs, workerPassBudget) {
				t.FailNow()
			}

			wantTime := now
			wantStanding := billing.StatusAllowed
			if tc.want == billing.SubscriptionCanceled {
				wantTime = now.Add(tc.offset)
				wantStanding = billing.StatusBlocked
			}
			sub, err := billing.LoadSubscription(ctx(), env.DB.Pool, accountID, false)
			if err != nil || sub.Status != tc.want || sub.PaddleSubscriptionID != subID ||
				sub.PaddleUpdateTime == nil || !sub.PaddleUpdateTime.Equal(wantTime) {
				t.Fatalf("subscription after the worker = %+v, %v; want %s at %v", sub, err, tc.want, wantTime)
			}
			var standing billing.LinkStatus
			err = env.DB.Pool.QueryRow(ctx(), `SELECT billing_status FROM organization_links
				WHERE organization_id = $1 AND unlink_time IS NULL`, org).Scan(&standing)
			if err != nil || standing != wantStanding {
				t.Fatalf("stored standing after the worker = %v, %v; want %v", standing, err, wantStanding)
			}
			var pending bool
			var result string
			err = env.DB.Pool.QueryRow(ctx(), `SELECT result, EXISTS (
				SELECT 1 FROM pending_subscription_cancellations WHERE paddle_subscription_id = $2)
				FROM paddle_events WHERE paddle_event_id = $1`, eventID, canceledID).Scan(&result, &pending)
			if err != nil || pending != tc.mismatch || result != "pending" {
				t.Fatalf("cancellation event = %q, pending row = %t, error = %v", result, pending, err)
			}
		})
	}
}
