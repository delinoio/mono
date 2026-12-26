// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

// closeAccount runs CloseAccount in its own transaction, as
// DeleteBillingAccount does, and returns the error that rolled it back.
func (f *fixture) closeAccount(acct string) error {
	f.t.Helper()
	return f.s.InObservedTx(ctx(), func(tx pgx.Tx, observations *TxObservations) error {
		_, err := f.s.CloseAccount(ctx(), tx, observations, acct)
		return err
	})
}

// wantPendingCheckout asserts that the billing account still has the pending
// subscription with the open checkout transaction and its checkout record.
func (f *fixture) wantPendingCheckout(acct, txnID string) {
	f.t.Helper()
	stored, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
	if err != nil {
		f.t.Fatal(err)
	}
	if stored.Status != SubscriptionPending || stored.CheckoutID != txnID {
		f.t.Fatalf("subscription = %s with checkout %q, want PENDING with %q", stored.Status, stored.CheckoutID, txnID)
	}
	if n := f.count(`SELECT count(*) FROM paddle_checkouts WHERE billing_account_id = $1 AND paddle_transaction_id = $2`, acct, txnID); n != 1 {
		f.t.Fatalf("checkout records = %d, want 1", n)
	}
}

func (f *fixture) deleteCustomerRequests() int {
	n := 0
	for _, r := range f.polar.Requests() {
		if r.Method == http.MethodDelete && strings.HasPrefix(r.Path, "/v1/customers/external/") {
			n++
		}
	}
	return n
}

// An account whose first checkout is still open has no subscription to
// cancel, so the deletion must delete the Polar customer: the payer could
// otherwise pay the checkout after the deletion.
func TestCloseAccountDeletesTheCustomerOfAPendingCheckout(t *testing.T) {
	t.Parallel()
	for _, status := range []polar.CheckoutStatus{polar.CheckoutStatusOpen, polar.CheckoutStatusExpired, polar.CheckoutStatusFailed} {
		t.Run(string(status), func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			checkoutID := f.checkout(acct)
			f.polar.SetCheckoutStatus(checkoutID, status)
			f.grant(acct, LedgerManualTopUp, 25*usd)

			if err := f.closeAccount(acct); err != nil {
				t.Fatal(err)
			}
			if _, ok := f.polar.Customer(acct); ok {
				t.Fatal("the Polar customer still exists")
			}
			stored, _ := LoadSubscription(ctx(), f.db.Pool, acct, false)
			if stored.Status != SubscriptionCanceled || stored.CheckoutID != "" {
				t.Fatalf("stored subscription = %s with checkout %q", stored.Status, stored.CheckoutID)
			}
			f.wantLedger(acct,
				wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd},
				wantEntry{LedgerExpiry, -25 * usd, 0},
			)
		})
	}
}

// hangCallTimeout is the deadline of the Polar call that the fake never
// answers. It leaves a loaded machine time to deliver the request first.
const hangCallTimeout = time.Second

// A provider error leaves the checkout record, the pending subscription, the
// Polar customer and the credit as they were, and the caller can retry.
func TestCloseAccountPendingCheckoutProviderFailureChangesNothing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		failure *polartest.Failure
		raw     string
		status  int
		want    connect.Code
	}{
		"unavailable":    {failure: &polartest.Failure{Status: http.StatusServiceUnavailable, Code: "unavailable"}, want: connect.CodeUnavailable},
		"timeout":        {failure: &polartest.Failure{Hang: true}, want: connect.CodeUnavailable},
		"truncated 502":  {failure: &polartest.Failure{Status: http.StatusBadGateway, Code: "bad_gateway", Truncate: true}, want: connect.CodeUnavailable},
		"empty 404":      {status: http.StatusNotFound, want: connect.CodeUnavailable},
		"plain-text 404": {status: http.StatusNotFound, raw: "Not Found", want: connect.CodeUnavailable},
		"other-name 404": {failure: &polartest.Failure{Status: http.StatusNotFound, Code: "RouteNotFound"}, want: connect.CodeUnavailable},
		"unreadable 404": {failure: &polartest.Failure{Status: http.StatusNotFound, Truncate: true}, want: connect.CodeUnavailable},
		"rate limited":   {failure: &polartest.Failure{Status: http.StatusTooManyRequests, Code: "RateLimited"}, want: connect.CodeUnavailable},
		"rejected":       {failure: &polartest.Failure{Status: http.StatusUnprocessableEntity, Code: polartest.CodeValidation}, want: connect.CodeFailedPrecondition},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			txnID := f.checkout(acct)
			grantID := f.grant(acct, LedgerManualTopUp, 25*usd)
			if tc.failure != nil {
				f.polar.Fail("DELETE /v1/customers/", tc.failure)
			} else {
				body := strings.ReplaceAll(tc.raw, "%ID%", txnID)
				f.polar.Respond("DELETE /v1/customers/", tc.status, body)
			}

			// A hanging call ends only at the deadline of the Polar client,
			// so give the failed closure a client with a short one.
			client := f.s.polar
			hang := tc.failure != nil && tc.failure.Hang
			if hang {
				f.s.polar = polar.New(polar.Config{
					BaseURL:     f.polar.URL,
					AccessToken: polartest.AccessToken,
					Client:      &http.Client{Timeout: hangCallTimeout},
				})
			}

			before := len(f.polar.Requests())
			start := time.Now()
			wantConnectCode(t, "close account", f.closeAccount(acct), tc.want)
			if elapsed := time.Since(start); hang && elapsed < hangCallTimeout {
				t.Fatalf("closure failed after %v, before the %v deadline", elapsed, hangCallTimeout)
			}
			f.s.polar = client
			if tc.want == connect.CodeUnavailable {
				requests := f.polar.Requests()[before:]
				if len(requests) != 2 || requests[0].Path != "/v1/checkouts/"+txnID || requests[1].Path != "/v1/customers/external/"+acct {
					t.Fatalf("Polar requests = %+v, want the checkout lookup and the customer deletion", requests)
				}
			}
			if f.count(`SELECT count(*) FROM credit_grants WHERE credit_grant_id = $1 AND remaining_usd_micros = $2`, grantID, 25*usd) != 1 {
				t.Fatal("remaining credit grant changed after the failed deletion")
			}
			f.wantPendingCheckout(acct, txnID)
			if f.balance(acct) != 25*usd {
				t.Fatalf("balance = %d, want the credit untouched", f.balance(acct))
			}
			f.wantLedger(acct, wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd})
			if _, ok := f.polar.Customer(acct); !ok {
				t.Fatal("the failed deletion removed the Polar customer")
			}

			// The failure is gone: the retry closes the checkout.
			f.polar.Fail("DELETE /v1/customers/", nil)
			f.polar.Respond("DELETE /v1/customers/", 0, "")
			if err := f.closeAccount(acct); err != nil {
				t.Fatal(err)
			}
			if _, ok := f.polar.Customer(acct); ok {
				t.Fatal("the retry kept the Polar customer")
			}
		})
	}
}

// A payment that completed the checkout before the cancellation cannot be
// canceled any more. The deletion fails with failed_precondition and keeps
// everything; after the subscription webhook names the subscription, the
// retry cancels the subscription as for any established subscription.
func TestCloseAccountPendingCheckoutPaidMeanwhile(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	txnID := f.checkout(acct)
	f.polar.SetCheckoutStatus(txnID, polar.CheckoutStatusSucceeded)

	wantConnectCode(t, "close account", f.closeAccount(acct), connect.CodeFailedPrecondition)
	f.wantPendingCheckout(acct, txnID)

	subID := f.polar.NewID()
	f.polar.SetSubscription(polar.Subscription{ID: subID, Status: polar.SubscriptionStatusActive, CheckoutID: txnID, CreatedAt: f.clock.Now()})
	f.tx(func(tx pgx.Tx) error {
		acctState, err := lockAccount(ctx(), tx, acct)
		if err != nil {
			return err
		}
		sub, _ := f.polar.Subscription(subID)
		sub.CustomerID = "ctm_1"
		_, err = f.s.applySubscription(ctx(), tx, &TxObservations{}, acctState, sub, f.s.timestamp())
		return err
	})
	if err := f.closeAccount(acct); err != nil {
		t.Fatal(err)
	}
	if sub, _ := f.polar.Subscription(subID); sub.Status != polar.SubscriptionStatusCanceled {
		t.Fatalf("Polar subscription %s, want canceled", sub.Status)
	}
	stored, _ := LoadSubscription(ctx(), f.db.Pool, acct, false)
	if stored.Status != SubscriptionCanceled {
		t.Fatalf("stored status %s", stored.Status)
	}
}

// A checkout or a customer that Polar does not know any more counts as closed.
func TestCloseAccountPendingCheckoutMissingAtPolar(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"GET /v1/checkouts/", "DELETE /v1/customers/"} {
		t.Run(path, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			f.checkout(acct)
			f.polar.Fail(path, &polartest.Failure{Status: http.StatusNotFound, Code: polar.CodeNotFound})
			if err := f.closeAccount(acct); err != nil {
				t.Fatal(err)
			}
			stored, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
			if err != nil || stored.Status != SubscriptionCanceled || stored.CheckoutID != "" {
				t.Fatalf("stored subscription = %+v, %v, want canceled with no checkout reference", stored, err)
			}
			if n := f.deleteCustomerRequests(); n != 1 {
				t.Fatalf("customer deletions = %d, want 1", n)
			}
		})
	}
}

// A checkout that cannot be read is not closed, because its payment can be in
// progress.
func TestCloseAccountPendingCheckoutUnreadable(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	checkoutID := f.checkout(acct)
	f.grant(acct, LedgerManualTopUp, 25*usd)
	f.polar.Fail("GET /v1/checkouts/", &polartest.Failure{Status: http.StatusServiceUnavailable, Code: "unavailable"})

	wantConnectCode(t, "close account", f.closeAccount(acct), connect.CodeUnavailable)
	f.wantPendingCheckout(acct, checkoutID)
	f.wantLedger(acct, wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd})
	if n := f.deleteCustomerRequests(); n != 0 {
		t.Fatalf("customer deletions = %d, want 0", n)
	}

	f.polar.Fail("GET /v1/checkouts/", nil)
	if err := f.closeAccount(acct); err != nil {
		t.Fatal(err)
	}
}

// A top-up that waits for the authentication of the payer has an order that
// the payer can still pay, so the deletion deletes the customer also with an
// established subscription.
func TestCloseAccountDeletesTheCustomerOfAPayableTopUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.polar.FailCharges(&polartest.Failure{Status: http.StatusPaymentRequired, Code: polar.CodePaymentActionRequired})
	if err := f.manualTopUp(acct, topUpKey); err != nil {
		t.Fatal(err)
	}
	if err := f.closeAccount(acct); err != nil {
		t.Fatal(err)
	}
	if n := f.deleteCustomerRequests(); n != 1 {
		t.Fatalf("customer deletions = %d, want 1", n)
	}
}

// An account that never started a checkout, and an established
// subscription, do not delete the customer.
func TestCloseAccountKeepsTheCustomerWithoutAnOpenPayment(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	empty := f.account()
	if err := f.closeAccount(empty); err != nil {
		t.Fatal(err)
	}
	active := f.account()
	f.activate(active)
	if err := f.closeAccount(active); err != nil {
		t.Fatal(err)
	}
	if n := f.deleteCustomerRequests(); n != 0 {
		t.Fatalf("%d customer deletions, want 0", n)
	}
}

func (f *fixture) cancelRequests() (immediate int) {
	for _, r := range f.polar.Requests() {
		if r.Method == http.MethodDelete && strings.HasPrefix(r.Path, "/v1/subscriptions/") {
			immediate++
		}
	}
	return immediate
}

func (f *fixture) getSubscriptionRequests() int {
	n := 0
	for _, r := range f.polar.Requests() {
		if r.Method == http.MethodGet && strings.HasPrefix(r.Path, "/v1/subscriptions/") {
			n++
		}
	}
	return n
}

var errLaterWrite = errors.New("a later write of the deletion failed")

// Polar confirms the cancellation, then a later write of the deletion
// transaction fails and the local rows roll back. The retry has to complete
// the local deletion from what Polar reports: the subscription is canceled,
// so the retry must not need a second cancellation, and the credit is
// forfeited once.
func TestCloseAccountRetryAfterRollbackReconcilesWithPolar(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	subID := f.activate(acct)
	f.grant(acct, LedgerManualTopUp, 25*usd)

	err := f.s.InObservedTx(ctx(), func(tx pgx.Tx, observations *TxObservations) error {
		if _, err := f.s.CloseAccount(ctx(), tx, observations, acct); err != nil {
			return err
		}
		return errLaterWrite
	})
	if !errors.Is(err, errLaterWrite) {
		t.Fatalf("first attempt = %v", err)
	}
	if sub, _ := f.polar.Subscription(subID); sub.Status != polar.SubscriptionStatusCanceled {
		t.Fatalf("Polar subscription %s, want canceled by the first attempt", sub.Status)
	}
	// The rollback restored the local rows, and the credit is intact.
	stored, _ := LoadSubscription(ctx(), f.db.Pool, acct, false)
	if stored.Status != SubscriptionActive || stored.ProviderSubscriptionID != subID {
		t.Fatalf("stored subscription after the rollback = %s %q", stored.Status, stored.ProviderSubscriptionID)
	}
	f.wantLedger(acct, wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd})

	if err := f.closeAccount(acct); err != nil {
		t.Fatalf("retry = %v", err)
	}
	stored, _ = LoadSubscription(ctx(), f.db.Pool, acct, false)
	if stored.Status != SubscriptionCanceled {
		t.Fatalf("stored status after the retry = %s", stored.Status)
	}
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd},
		wantEntry{LedgerExpiry, -25 * usd, 0},
	)
	if f.getSubscriptionRequests() != 1 {
		t.Fatalf("the retry made %d subscription reads, want 1", f.getSubscriptionRequests())
	}

	// A further attempt on the committed deletion finds the local
	// subscription canceled and makes no Polar call and no second forfeiture.
	before := len(f.polar.Requests())
	if err := f.closeAccount(acct); err != nil {
		t.Fatal(err)
	}
	if len(f.polar.Requests()) != before {
		t.Fatal("a closed account called Polar again")
	}
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd},
		wantEntry{LedgerExpiry, -25 * usd, 0},
	)
}

// When the retry cannot read the subscription at Polar, or Polar rejects
// the cancellation of a subscription that is not canceled, the deletion fails
// and changes nothing.
func TestCloseAccountRetryAfterRollbackNeedsPolarConfirmation(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*fixture, string, string) {
		f := newFixture(t)
		acct := f.account()
		subID := f.activate(acct)
		f.grant(acct, LedgerManualTopUp, 25*usd)
		return f, acct, subID
	}
	t.Run("read fails", func(t *testing.T) {
		f, acct, subID := setup(t)
		err := f.s.InObservedTx(ctx(), func(tx pgx.Tx, observations *TxObservations) error {
			if _, err := f.s.CloseAccount(ctx(), tx, observations, acct); err != nil {
				return err
			}
			return errLaterWrite
		})
		if !errors.Is(err, errLaterWrite) {
			t.Fatalf("first attempt = %v", err)
		}
		f.polar.Fail("GET /v1/subscriptions/", &polartest.Failure{Status: http.StatusBadRequest, Code: "bad_request"})
		wantConnectCode(t, "retry", f.closeAccount(acct), connect.CodeUnavailable)
		stored, _ := LoadSubscription(ctx(), f.db.Pool, acct, false)
		if stored.Status != SubscriptionActive || stored.ProviderSubscriptionID != subID {
			t.Fatalf("stored subscription = %s", stored.Status)
		}
		f.wantLedger(acct, wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd})
		// Polar is readable again: the retry completes.
		f.polar.Fail("GET /v1/subscriptions/", nil)
		if err := f.closeAccount(acct); err != nil {
			t.Fatal(err)
		}
		f.wantLedger(acct,
			wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd},
			wantEntry{LedgerExpiry, -25 * usd, 0},
		)
	})
	t.Run("rejected while active", func(t *testing.T) {
		f, acct, subID := setup(t)
		f.polar.Fail("DELETE /v1/subscriptions/", &polartest.Failure{Status: http.StatusBadRequest, Code: "subscription_locked_pending_changes"})
		wantConnectCode(t, "close", f.closeAccount(acct), connect.CodeFailedPrecondition)
		if sub, _ := f.polar.Subscription(subID); sub.Status != polar.SubscriptionStatusActive {
			t.Fatalf("Polar subscription %s", sub.Status)
		}
		stored, _ := LoadSubscription(ctx(), f.db.Pool, acct, false)
		if stored.Status != SubscriptionActive {
			t.Fatalf("stored status = %s", stored.Status)
		}
		f.wantLedger(acct, wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd})
	})
}

// The immediate cancellation must be confirmed. A 2xx answer without the
// canceled subscription of the account leaves the account, the subscription
// and the credit as they were and fails with unavailable, so the owner can
// retry; a confirmed cancellation and an explicit not-found still complete the
// deletion.
func TestCloseAccountRequiresConfirmedCancellation(t *testing.T) {
	t.Parallel()
	const canceled = `{"id":"%ID%","status":"canceled"}`
	for name, tc := range map[string]struct {
		status int
		body   string
		want   connect.Code
	}{
		"null entity":             {http.StatusOK, `null`, connect.CodeUnavailable},
		"empty entity":            {http.StatusOK, `{}`, connect.CodeUnavailable},
		"not JSON":                {http.StatusOK, `ok`, connect.CodeUnavailable},
		"other subscription":      {http.StatusOK, `{"id":"sub_other","status":"canceled"}`, connect.CodeUnavailable},
		"status active":           {http.StatusOK, `{"id":"%ID%","status":"active"}`, connect.CodeUnavailable},
		"scheduled cancellation":  {http.StatusOK, `{"id":"%ID%","status":"active","cancel_at_period_end":true}`, connect.CodeUnavailable},
		"missing status":          {http.StatusOK, `{"id":"%ID%"}`, connect.CodeUnavailable},
		"unknown status":          {http.StatusOK, `{"id":"%ID%","status":"archived"}`, connect.CodeUnavailable},
		"accepted without entity": {http.StatusAccepted, `{}`, connect.CodeUnavailable},
		"no content":              {http.StatusNoContent, ``, connect.CodeUnavailable},
		"confirmed":               {http.StatusOK, canceled, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			subID := f.activate(acct)
			f.grant(acct, LedgerManualTopUp, 25*usd)
			f.polar.Respond("DELETE /v1/subscriptions/", tc.status, strings.ReplaceAll(tc.body, "%ID%", subID))
			logs := f.captureLogs()

			err := f.closeAccount(acct)
			stored, _ := LoadSubscription(ctx(), f.db.Pool, acct, false)
			if tc.want != 0 {
				// Every unconfirmed answer, decoded or not, logs the same
				// warning and never the call-failure event or the body.
				if got := strings.Count(logs.String(), `"msg":"billing_provider_cancel_unconfirmed"`); got != 1 {
					t.Fatalf("billing_provider_cancel_unconfirmed logged %d times, want 1: %s", got, logs)
				}
				if strings.Contains(logs.String(), "billing_provider_call_failed") || strings.Contains(logs.String(), `"error"`) {
					t.Fatalf("log carries a call failure or error text: %s", logs)
				}
				if !strings.Contains(logs.String(), `"operation":"cancel_subscription_immediately"`) {
					t.Fatalf("log lacks the operation: %s", logs)
				}
			}
			if tc.want == 0 {
				if err != nil || stored.Status != SubscriptionCanceled {
					t.Fatalf("closeAccount = %v, stored status %s; want a completed deletion", err, stored.Status)
				}
				f.wantLedger(acct,
					wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd},
					wantEntry{LedgerExpiry, -25 * usd, 0},
				)
				return
			}
			wantConnectCode(t, "close account", err, tc.want)
			if stored.Status != SubscriptionActive || stored.ProviderSubscriptionID != subID {
				t.Fatalf("stored subscription = %s %q, want it unchanged", stored.Status, stored.ProviderSubscriptionID)
			}
			f.wantLedger(acct, wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd})
			if f.balance(acct) != 25*usd {
				t.Fatalf("balance = %d, want the credit intact", f.balance(acct))
			}
			// The Polar answer is fine again: the retry completes.
			f.polar.Respond("DELETE /v1/subscriptions/", 0, "")
			if err := f.closeAccount(acct); err != nil {
				t.Fatalf("retry = %v", err)
			}
		})
	}
}

// A 5xx answer is an ordinary call failure: it logs billing_provider_call_failed,
// not the unconfirmed-cancellation warning, and changes nothing.
func TestCloseAccountServerErrorLogsCallFailedNotUnconfirmed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	subID := f.activate(acct)
	f.grant(acct, LedgerManualTopUp, 25*usd)
	f.polar.Fail("DELETE /v1/subscriptions/", &polartest.Failure{Status: http.StatusServiceUnavailable, Code: "unavailable"})
	logs := f.captureLogs()

	wantConnectCode(t, "close account", f.closeAccount(acct), connect.CodeUnavailable)
	if !strings.Contains(logs.String(), `"msg":"billing_provider_call_failed"`) || strings.Contains(logs.String(), "billing_provider_cancel_unconfirmed") {
		t.Fatalf("unexpected log events: %s", logs)
	}
	stored, _ := LoadSubscription(ctx(), f.db.Pool, acct, false)
	if stored.Status != SubscriptionActive || stored.ProviderSubscriptionID != subID || f.balance(acct) != 25*usd {
		t.Fatalf("stored subscription = %s %q, balance %d, want them unchanged", stored.Status, stored.ProviderSubscriptionID, f.balance(acct))
	}
}

// An explicit not-found of the subscription at Polar still completes the
// deletion.
func TestCloseAccountCompletesWhenPolarDoesNotKnowTheSubscription(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.activate(acct)
	f.grant(acct, LedgerManualTopUp, 25*usd)
	f.polar.Fail("DELETE /v1/subscriptions/", &polartest.Failure{Status: http.StatusNotFound, Code: polar.CodeNotFound})
	if err := f.closeAccount(acct); err != nil {
		t.Fatal(err)
	}
	stored, _ := LoadSubscription(ctx(), f.db.Pool, acct, false)
	if stored.Status != SubscriptionCanceled {
		t.Fatalf("stored status %s", stored.Status)
	}
	f.wantLedger(acct,
		wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd},
		wantEntry{LedgerExpiry, -25 * usd, 0},
	)
}

// A 404 without the error name of Polar does not confirm that the subscription
// is gone: the deletion fails with unavailable and changes nothing. After
// Polar confirms the cancellation, the retry deletes once and forfeits each
// grant once.
func TestCloseAccountAmbiguousSubscriptionNotFoundChangesNothing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		failure *polartest.Failure
		raw     string
		status  int
	}{
		"empty 404":      {status: http.StatusNotFound},
		"plain-text 404": {status: http.StatusNotFound, raw: "Not Found"},
		"other-code 404": {failure: &polartest.Failure{Status: http.StatusNotFound, Code: "route_not_found"}},
		"unreadable 404": {failure: &polartest.Failure{Status: http.StatusNotFound, Truncate: true}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			subID := f.activate(acct)
			f.grant(acct, LedgerManualTopUp, 25*usd)
			f.grant(acct, LedgerManualTopUp, 10*usd)
			if tc.failure != nil {
				f.polar.Fail("DELETE /v1/subscriptions/", tc.failure)
			} else {
				f.polar.Respond("DELETE /v1/subscriptions/", tc.status, tc.raw)
			}

			wantConnectCode(t, "close account", f.closeAccount(acct), connect.CodeUnavailable)
			stored, _ := LoadSubscription(ctx(), f.db.Pool, acct, false)
			if stored.Status != SubscriptionActive || stored.ProviderSubscriptionID != subID {
				t.Fatalf("stored subscription = %s %q, want it unchanged", stored.Status, stored.ProviderSubscriptionID)
			}
			if f.balance(acct) != 35*usd {
				t.Fatalf("balance = %d, want the credit intact", f.balance(acct))
			}
			f.wantLedger(acct,
				wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd},
				wantEntry{LedgerManualTopUp, 10 * usd, 35 * usd},
			)

			// Polar confirms the cancellation: the retry deletes once.
			f.polar.Fail("DELETE /v1/subscriptions/", nil)
			f.polar.Respond("DELETE /v1/subscriptions/", 0, "")
			if err := f.closeAccount(acct); err != nil {
				t.Fatalf("retry = %v", err)
			}
			stored, _ = LoadSubscription(ctx(), f.db.Pool, acct, false)
			if stored.Status != SubscriptionCanceled {
				t.Fatalf("stored status %s, want canceled", stored.Status)
			}
			f.wantLedger(acct,
				wantEntry{LedgerManualTopUp, 25 * usd, 25 * usd},
				wantEntry{LedgerManualTopUp, 10 * usd, 35 * usd},
				wantEntry{LedgerExpiry, -25 * usd, 10 * usd},
				wantEntry{LedgerExpiry, -10 * usd, 0},
			)
		})
	}
}
