// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

// startCheckout runs StartSubscription in its own transaction, as the RPC
// does, and returns the transaction ID or the error that rolled it back.
func (f *fixture) startCheckout(acct string) (string, error) {
	f.t.Helper()
	var txnID string
	err := f.db.InTx(ctx(), func(tx pgx.Tx) error {
		var err error
		txnID, _, _, err = f.s.StartSubscription(ctx(), tx, &TxObservations{}, acct, f.s.timestamp())
		return err
	})
	return txnID, err
}

func (f *fixture) checkoutRows(acct string) int {
	f.t.Helper()
	return f.count(`SELECT count(*) FROM paddle_checkouts WHERE billing_account_id = $1`, acct)
}

func (f *fixture) createTransactionRequests() int {
	n := 0
	for _, r := range f.paddle.Requests() {
		if r.Method == http.MethodPost && r.Path == "/transactions" {
			n++
		}
	}
	return n
}

// transactionLookups counts the GET /transactions/{id} requests sent to
// Paddle for one transaction ID.
func (f *fixture) transactionLookups(id string) int {
	n := 0
	for _, r := range f.paddle.Requests() {
		if r.Method == http.MethodGet && r.Path == "/transactions/"+id {
			n++
		}
	}
	return n
}

// A success answer whose transaction cannot open a checkout leaves no
// checkout row and no subscription change, and the caller gets the
// provider-unavailable answer. The next start call asks Paddle again.
func TestStartSubscriptionRejectsAnUnusableTransaction(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"empty object":            `{"data":{}}`,
		"empty ID":                `{"data":{"id":"","status":"draft","collection_mode":"automatic"}}`,
		"canceled":                `{"data":{"id":"txn_canceled","status":"canceled","collection_mode":"automatic"}}`,
		"manual collection":       `{"data":{"id":"txn_manual","status":"draft","collection_mode":"manual"}}`,
		"missing status":          `{"data":{"id":"txn_create","collection_mode":"automatic"}}`,
		"unknown status":          `{"data":{"id":"txn_create","status":"unknown","collection_mode":"automatic"}}`,
		"missing collection mode": `{"data":{"id":"txn_create","status":"draft"}}`,
		"unknown collection mode": `{"data":{"id":"txn_create","status":"draft","collection_mode":"unknown"}}`,
		"paid":                    `{"data":{"id":"txn_create","status":"paid","collection_mode":"automatic"}}`,
		"completed":               `{"data":{"id":"txn_create","status":"completed","collection_mode":"automatic"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			f.paddle.Respond("POST /transactions", http.StatusCreated, body)

			id, err := f.startCheckout(acct)
			if id != "" || connect.CodeOf(err) != connect.CodeUnavailable {
				t.Fatalf("StartSubscription = %q, %v; want no ID and unavailable", id, err)
			}
			if n := f.createTransactionRequests(); n != 1 {
				t.Fatalf("create requests = %d, want 1", n)
			}
			if n := f.checkoutRows(acct); n != 0 {
				t.Fatalf("checkout rows = %d, want 0", n)
			}
			sub, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
			if err != nil || sub.Status != SubscriptionNone || sub.exists {
				t.Fatalf("subscription = %+v, %v; want none and unsaved", sub, err)
			}

			// Once Paddle answers with a transaction, the retry succeeds.
			f.paddle.Respond("POST /transactions", 0, "")
			txnID, err := f.startCheckout(acct)
			if err != nil || txnID == "" {
				t.Fatalf("retry = %q, %v", txnID, err)
			}
			if n := f.checkoutRows(acct); n != 1 {
				t.Fatalf("checkout rows after the retry = %d, want 1", n)
			}
		})
	}
}

func TestStartSubscriptionReusesThePendingCheckout(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()

	first, err := f.startCheckout(acct)
	if err != nil || first == "" {
		t.Fatalf("first start = %q, %v", first, err)
	}
	for _, status := range []string{paddle.TransactionStatusDraft, paddle.TransactionStatusReady, paddle.TransactionStatusBilled} {
		t.Run(status, func(t *testing.T) {
			f.paddle.SetTransactionStatus(first, status)
			lookupsBefore := f.transactionLookups(first)
			id, err := f.startCheckout(acct)
			if err != nil || id != first {
				t.Fatalf("repeat start = %q, %v, want %q", id, err, first)
			}
			// The repeat attempt reuses the stored checkout only after
			// Paddle confirms it, so it must look up the stored ID once.
			if n := f.transactionLookups(first) - lookupsBefore; n != 1 {
				t.Fatalf("lookups of %q during the repeat start = %d, want 1", first, n)
			}
		})
	}
	if n := f.createTransactionRequests(); n != 1 {
		t.Fatalf("create requests = %d, want 1", n)
	}
	if n := f.checkoutRows(acct); n != 1 {
		t.Fatalf("checkout rows = %d, want 1", n)
	}
}

func TestStartSubscriptionReplacesMissingCheckout(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	first, err := f.startCheckout(acct)
	if err != nil || first == "" {
		t.Fatalf("first start = %q, %v", first, err)
	}
	f.paddle.Fail("GET /transactions/"+first, &paddletest.Failure{Status: http.StatusNotFound, Code: paddle.CodeNotFound})

	replacement, err := f.startCheckout(acct)
	if err != nil || replacement == "" || replacement == first {
		t.Fatalf("replacement start = %q, %v, want a new checkout", replacement, err)
	}
	sub, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
	if err != nil || sub.Status != SubscriptionPending || sub.CheckoutTransactionID != replacement {
		t.Fatalf("subscription = %+v, %v, want pending checkout %q", sub, err, replacement)
	}
	if n := f.createTransactionRequests(); n != 2 {
		t.Fatalf("create requests = %d, want 2", n)
	}
	if n := f.checkoutRows(acct); n != 2 {
		t.Fatalf("checkout rows = %d, want 2", n)
	}
}

func TestStartSubscriptionRetriesAnUnusableReplacement(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	first, err := f.startCheckout(acct)
	if err != nil || first == "" {
		t.Fatalf("first start = %q, %v", first, err)
	}
	f.paddle.SetTransactionStatus(first, paddle.TransactionStatusCanceled)
	f.paddle.Respond("POST /transactions", http.StatusCreated,
		`{"data":{"id":"txn_manual","status":"draft","collection_mode":"manual"}}`)

	if id, err := f.startCheckout(acct); id != "" || connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("replace checkout = %q, %v; want no ID and unavailable", id, err)
	}
	sub, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
	if err != nil || sub.Status != SubscriptionPending || sub.CheckoutTransactionID != first {
		t.Fatalf("subscription = %+v, %v; want pending checkout %q", sub, err, first)
	}
	if mappings := f.checkoutRows(acct); mappings != 1 {
		t.Fatalf("checkout mappings after failed replacement = %d, want 1", mappings)
	}
	if n := f.createTransactionRequests(); n != 2 {
		t.Fatalf("create requests after failed replacement = %d, want 2", n)
	}

	f.paddle.Respond("POST /transactions", 0, "")
	replacement, err := f.startCheckout(acct)
	if err != nil || replacement == "" || replacement == first {
		t.Fatalf("replacement retry = %q, %v; want a new checkout", replacement, err)
	}
	if mappings := f.count(`SELECT count(*) FROM paddle_checkouts
		WHERE billing_account_id = $1 AND paddle_transaction_id IN ($2, $3)`, acct, first, replacement); mappings != 2 {
		t.Fatalf("original and replacement mappings = %d, want 2", mappings)
	}
	if id, err := f.startCheckout(acct); err != nil || id != replacement {
		t.Fatalf("reuse replacement = %q, %v; want %q", id, err, replacement)
	}
	if n := f.createTransactionRequests(); n != 3 {
		t.Fatalf("create requests after replacement reuse = %d, want 3", n)
	}
}

func TestStartSubscriptionPreservesUnconfirmedCheckout(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		body   string
		status int
	}{
		{"provider unavailable", `{"error":{"code":"unavailable"}}`, http.StatusServiceUnavailable},
		{"wrong error code on 404", `{"error":{"code":"route_not_found"}}`, http.StatusNotFound},
		{"empty 404", "Not Found", http.StatusNotFound},
		{"malformed response", "{", http.StatusOK},
		{"missing ID", `{"data":{"status":"canceled"}}`, http.StatusOK},
		{"mismatched canceled ID", `{"data":{"id":"txn_other","status":"canceled"}}`, http.StatusOK},
		{"missing status", `{"data":{"id":"{id}"}}`, http.StatusOK},
		{"unknown status", `{"data":{"id":"{id}","status":"unknown","collection_mode":"automatic"}}`, http.StatusOK},
		{"missing collection mode", `{"data":{"id":"{id}","status":"draft"}}`, http.StatusOK},
		{"manual collection", `{"data":{"id":"{id}","status":"draft","collection_mode":"manual"}}`, http.StatusOK},
		{"paid", `{"data":{"id":"{id}","status":"paid","collection_mode":"automatic"}}`, http.StatusOK},
		{"completed", `{"data":{"id":"{id}","status":"completed","collection_mode":"automatic"}}`, http.StatusOK},
		{"past due transaction", `{"data":{"id":"{id}","status":"past_due","collection_mode":"automatic"}}`, http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			first, err := f.startCheckout(acct)
			if err != nil || first == "" {
				t.Fatalf("first start = %q, %v", first, err)
			}
			f.paddle.Respond("GET /transactions/"+first, tt.status, strings.ReplaceAll(tt.body, "{id}", first))
			lookupsBefore := f.transactionLookups(first)

			id, err := f.startCheckout(acct)
			if id != "" || connect.CodeOf(err) != connect.CodeUnavailable {
				t.Fatalf("repeat start = %q, %v, want unavailable", id, err)
			}
			// The stored checkout stays unconfirmed: one lookup of its ID
			// and no replacement transaction (checked below).
			if n := f.transactionLookups(first) - lookupsBefore; n != 1 {
				t.Fatalf("lookups of %q during the repeat start = %d, want 1", first, n)
			}
			sub, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
			if err != nil || sub.Status != SubscriptionPending || sub.CheckoutTransactionID != first {
				t.Fatalf("subscription = %+v, %v, want unchanged pending checkout %q", sub, err, first)
			}
			if n := f.createTransactionRequests(); n != 1 {
				t.Fatalf("create requests = %d, want 1", n)
			}
			if n := f.checkoutRows(acct); n != 1 {
				t.Fatalf("checkout rows = %d, want 1", n)
			}
		})
	}
}

func TestStartSubscriptionRejectsExistingSubscription(t *testing.T) {
	t.Parallel()
	for _, status := range []SubscriptionStatus{SubscriptionActive, SubscriptionPastDue} {
		t.Run(string(status), func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			f.tx(func(tx pgx.Tx) error {
				return saveSubscription(ctx(), tx, acct, Subscription{Status: status}, "", f.s.timestamp())
			})

			if id, err := f.startCheckout(acct); id != "" || connect.CodeOf(err) != connect.CodeAlreadyExists {
				t.Fatalf("start = %q, %v, want already_exists", id, err)
			}
			if calls := f.paddle.Requests(); len(calls) != 0 {
				t.Fatalf("Paddle calls = %v, want none", calls)
			}
		})
	}
}

// A null entity in the success answer is not a transaction: the start call
// fails with the provider-unavailable answer and stores nothing.
func TestStartSubscriptionRejectsANullTransaction(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.paddle.Respond("POST /transactions", http.StatusCreated, `{"data":null}`)

	_, err := f.startCheckout(acct)
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeUnavailable {
		t.Fatalf("StartSubscription error = %v, want unavailable", err)
	}
	if n := f.createTransactionRequests(); n != 1 {
		t.Fatalf("create requests = %d, want 1", n)
	}
	if n := f.checkoutRows(acct); n != 0 {
		t.Fatalf("checkout rows = %d, want 0", n)
	}
	if sub, err := LoadSubscription(ctx(), f.db.Pool, acct, false); err != nil || sub.exists {
		t.Fatalf("subscription = %+v, %v; want unsaved", sub, err)
	}
}

// A new checkout saves a pending subscription, so it recomputes the link
// statuses in its transaction with a time read after the Paddle call. A reused
// checkout, a failed Paddle call and a rollback leave the statuses unchanged.
func TestStartSubscriptionRecomputesStatusesForANewCheckout(t *testing.T) {
	t.Parallel()
	// blockedLink returns an account with a canceled subscription and a
	// blocked link.
	blockedLink := func(f *fixture) (acct, org string, blocked OrganizationStatus) {
		acct = f.account()
		subID := f.activate(acct)
		f.cancelSubscription(acct, subID)
		org = f.link(acct, "Checkout standing")
		return acct, org, f.wantStatus(org, StatusBlocked, ReasonNoActiveSubscription)
	}
	suspendedNotices := func(f *fixture) int {
		return f.count(`SELECT count(*) FROM billing_notifications WHERE kind = $1`, string(NotifyOrganizationSuspended))
	}
	wantUnchanged := func(f *fixture, org string, before OrganizationStatus) {
		f.t.Helper()
		if after := f.status(org); after.Status != StatusBlocked || after.Sequence != before.Sequence {
			f.t.Fatalf("status = %+v, want the unchanged %+v", after, before)
		}
		if n := suspendedNotices(f); n != 0 {
			f.t.Fatalf("suspended notices = %d, want 0", n)
		}
	}

	t.Run("deadline passes during the Paddle call", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct, org, blocked := blockedLink(f)
		due := *blocked.SuspendTime
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			f.clock.Set(due.Add(time.Second))
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"data":{"id":"txn_due","status":"draft","collection_mode":"automatic"}}`))
		}))
		t.Cleanup(provider.Close)
		f.s.paddle = paddle.New(paddle.Config{BaseURL: provider.URL, APIKey: paddletest.APIKey})
		f.clock.Set(due.Add(-time.Minute))

		if id, err := f.startCheckout(acct); err != nil || id != "txn_due" {
			t.Fatalf("start = %q, %v", id, err)
		}
		after := f.wantStatus(org, StatusSuspended, ReasonNoActiveSubscription)
		if after.Sequence != blocked.Sequence+1 {
			t.Fatalf("sequence = %d, want %d", after.Sequence, blocked.Sequence+1)
		}
		if n := suspendedNotices(f); n != 1 {
			t.Fatalf("suspended notices = %d, want 1", n)
		}
	})

	t.Run("reused checkout", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct, org, blocked := blockedLink(f)
		first, err := f.startCheckout(acct)
		if err != nil {
			t.Fatal(err)
		}
		f.clock.Set(blocked.SuspendTime.Add(time.Second))
		if id, err := f.startCheckout(acct); err != nil || id != first {
			t.Fatalf("repeat start = %q, %v, want %q", id, err, first)
		}
		wantUnchanged(f, org, blocked)
	})

	t.Run("failed Paddle call", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct, org, blocked := blockedLink(f)
		f.clock.Set(blocked.SuspendTime.Add(time.Second))
		f.paddle.Fail("POST /transactions", &paddletest.Failure{Status: http.StatusServiceUnavailable, Code: "unavailable"})
		if id, err := f.startCheckout(acct); id != "" || connect.CodeOf(err) != connect.CodeUnavailable {
			t.Fatalf("start = %q, %v, want unavailable", id, err)
		}
		wantUnchanged(f, org, blocked)
	})

	t.Run("rolled back", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct, org, blocked := blockedLink(f)
		f.clock.Set(blocked.SuspendTime.Add(time.Second))
		rollback := errors.New("roll back")
		err := f.db.InTx(ctx(), func(tx pgx.Tx) error {
			if _, _, _, err := f.s.StartSubscription(ctx(), tx, &TxObservations{}, acct, f.s.timestamp()); err != nil {
				return err
			}
			return rollback
		})
		if !errors.Is(err, rollback) {
			t.Fatalf("transaction = %v, want the rollback", err)
		}
		wantUnchanged(f, org, blocked)
		if n := f.checkoutRows(acct); n != 0 {
			t.Fatalf("checkout rows = %d, want 0", n)
		}
	})
}
