// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

// startCheckout runs StartSubscription in its own transaction, as the RPC
// does, and returns the checkout ID or the error that rolled it back.
func (f *fixture) startCheckout(acct string) (string, error) {
	f.t.Helper()
	var checkout polar.Checkout
	err := f.db.InTx(ctx(), func(tx pgx.Tx) error {
		var err error
		checkout, _, _, err = f.s.StartSubscription(ctx(), tx, &TxObservations{}, acct, testOwner, f.s.timestamp())
		return err
	})
	return checkout.ID, err
}

func (f *fixture) checkoutRows(acct string) int {
	f.t.Helper()
	return f.count(`SELECT count(*) FROM paddle_checkouts WHERE billing_account_id = $1`, acct)
}

func (f *fixture) createCheckoutRequests() int {
	n := 0
	for _, r := range f.polar.Requests() {
		if r.Method == http.MethodPost && r.Path == "/v1/checkouts/" {
			n++
		}
	}
	return n
}

// checkoutLookups counts the GET /v1/checkouts/{id} requests sent to
// Polar for one checkout ID.
func (f *fixture) checkoutLookups(id string) int {
	n := 0
	for _, r := range f.polar.Requests() {
		if r.Method == http.MethodGet && r.Path == "/v1/checkouts/"+id {
			n++
		}
	}
	return n
}

// A success answer that is not an open checkout leaves no checkout row and no
// subscription change, and the caller gets the provider-unavailable answer.
// The next start call asks Polar again.
func TestStartSubscriptionRejectsAnUnusableCheckout(t *testing.T) {
	t.Parallel()
	const page = `"url":"https://polar.example.test/c","expires_at":"9000-01-01T00:00:00Z"`
	for name, body := range map[string]string{
		"empty object":   `{}`,
		"empty ID":       `{"id":"","status":"open",` + page + `}`,
		"missing URL":    `{"id":"co_1","status":"open","expires_at":"9000-01-01T00:00:00Z"}`,
		"expired":        `{"id":"co_1","status":"expired",` + page + `}`,
		"missing status": `{"id":"co_1",` + page + `}`,
		"unknown status": `{"id":"co_1","status":"unknown",` + page + `}`,
		"confirmed":      `{"id":"co_1","status":"confirmed",` + page + `}`,
		"succeeded":      `{"id":"co_1","status":"succeeded",` + page + `}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			f.polar.Respond("POST /v1/checkouts/", http.StatusCreated, body)

			id, err := f.startCheckout(acct)
			if id != "" || connect.CodeOf(err) != connect.CodeUnavailable {
				t.Fatalf("StartSubscription = %q, %v; want no ID and unavailable", id, err)
			}
			if n := f.createCheckoutRequests(); n != 1 {
				t.Fatalf("create requests = %d, want 1", n)
			}
			if n := f.checkoutRows(acct); n != 0 {
				t.Fatalf("checkout rows = %d, want 0", n)
			}
			sub, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
			if err != nil || sub.Status != SubscriptionNone || sub.exists {
				t.Fatalf("subscription = %+v, %v; want none and unsaved", sub, err)
			}

			// Once Polar answers with a transaction, the retry succeeds.
			f.polar.Respond("POST /v1/checkouts/", 0, "")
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
	lookupsBefore := f.checkoutLookups(first)
	id, err := f.startCheckout(acct)
	if err != nil || id != first {
		t.Fatalf("repeat start = %q, %v, want %q", id, err, first)
	}
	// The repeat attempt reuses the stored checkout only after Polar confirms
	// it, so it must look up the stored ID once.
	if n := f.checkoutLookups(first) - lookupsBefore; n != 1 {
		t.Fatalf("lookups of %q during the repeat start = %d, want 1", first, n)
	}
	if n := f.createCheckoutRequests(); n != 1 {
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
	f.polar.Fail("GET /v1/checkouts/"+first, &polartest.Failure{Status: http.StatusNotFound, Code: polar.CodeNotFound})

	replacement, err := f.startCheckout(acct)
	if err != nil || replacement == "" || replacement == first {
		t.Fatalf("replacement start = %q, %v, want a new checkout", replacement, err)
	}
	sub, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
	if err != nil || sub.Status != SubscriptionPending || sub.CheckoutID != replacement {
		t.Fatalf("subscription = %+v, %v, want pending checkout %q", sub, err, replacement)
	}
	if n := f.createCheckoutRequests(); n != 2 {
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
	f.polar.SetCheckoutStatus(first, polar.CheckoutStatusExpired)
	f.polar.Respond("POST /v1/checkouts/", http.StatusCreated,
		`{"id":"co_other","status":"succeeded","url":"https://polar.example.test/c"}`)

	if id, err := f.startCheckout(acct); id != "" || connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("replace checkout = %q, %v; want no ID and unavailable", id, err)
	}
	sub, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
	if err != nil || sub.Status != SubscriptionPending || sub.CheckoutID != first {
		t.Fatalf("subscription = %+v, %v; want pending checkout %q", sub, err, first)
	}
	if mappings := f.checkoutRows(acct); mappings != 1 {
		t.Fatalf("checkout mappings after failed replacement = %d, want 1", mappings)
	}
	if n := f.createCheckoutRequests(); n != 2 {
		t.Fatalf("create requests after failed replacement = %d, want 2", n)
	}

	f.polar.Respond("POST /v1/checkouts/", 0, "")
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
	if n := f.createCheckoutRequests(); n != 3 {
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
		{"provider unavailable", `{"error":"unavailable"}`, http.StatusServiceUnavailable},
		{"wrong error name on 404", `{"error":"RouteNotFound"}`, http.StatusNotFound},
		{"empty 404", "Not Found", http.StatusNotFound},
		{"malformed response", "{", http.StatusOK},
		{"missing ID", `{"status":"expired"}`, http.StatusOK},
		{"mismatched expired ID", `{"id":"co_other","status":"expired"}`, http.StatusOK},
		{"missing status", `{"id":"{id}"}`, http.StatusOK},
		{"unknown status", `{"id":"{id}","status":"unknown"}`, http.StatusOK},
		{"open without a URL", `{"id":"{id}","status":"open","expires_at":"9000-01-01T00:00:00Z"}`, http.StatusOK},
		{"open without an expiry", `{"id":"{id}","status":"open","url":"https://polar.example.test/c"}`, http.StatusOK},
		{"confirmed", `{"id":"{id}","status":"confirmed"}`, http.StatusOK},
		{"succeeded", `{"id":"{id}","status":"succeeded"}`, http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			acct := f.account()
			first, err := f.startCheckout(acct)
			if err != nil || first == "" {
				t.Fatalf("first start = %q, %v", first, err)
			}
			f.polar.Respond("GET /v1/checkouts/"+first, tt.status, strings.ReplaceAll(tt.body, "{id}", first))
			lookupsBefore := f.checkoutLookups(first)

			id, err := f.startCheckout(acct)
			if id != "" || connect.CodeOf(err) != connect.CodeUnavailable {
				t.Fatalf("repeat start = %q, %v, want unavailable", id, err)
			}
			// The stored checkout stays unconfirmed: one lookup of its ID
			// and no replacement transaction (checked below).
			if n := f.checkoutLookups(first) - lookupsBefore; n != 1 {
				t.Fatalf("lookups of %q during the repeat start = %d, want 1", first, n)
			}
			sub, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
			if err != nil || sub.Status != SubscriptionPending || sub.CheckoutID != first {
				t.Fatalf("subscription = %+v, %v, want unchanged pending checkout %q", sub, err, first)
			}
			if n := f.createCheckoutRequests(); n != 1 {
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
			if calls := f.polar.Requests(); len(calls) != 0 {
				t.Fatalf("Polar calls = %v, want none", calls)
			}
		})
	}
}

// A null entity in the success answer is not a checkout: the start call
// fails with the provider-unavailable answer and stores nothing.
func TestStartSubscriptionRejectsANullCheckout(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.polar.Respond("POST /v1/checkouts/", http.StatusCreated, `null`)

	_, err := f.startCheckout(acct)
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeUnavailable {
		t.Fatalf("StartSubscription error = %v, want unavailable", err)
	}
	if n := f.createCheckoutRequests(); n != 1 {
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
// statuses in its transaction with a time read after the Polar call. A reused
// checkout, a failed Polar call and a rollback leave the statuses unchanged.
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

	t.Run("deadline passes during the Polar call", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct, org, blocked := blockedLink(f)
		due := *blocked.SuspendTime
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v1/customers/") {
				_, _ = w.Write([]byte(`{"id":"cus_due","external_id":"` + acct + `"}`))
				return
			}
			f.clock.Set(due.Add(time.Second))
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"co_due","status":"open","url":"https://polar.example.test/c","expires_at":"9000-01-01T00:00:00Z"}`))
		}))
		t.Cleanup(provider.Close)
		f.s.polar = polar.New(polar.Config{BaseURL: provider.URL, AccessToken: polartest.AccessToken})
		f.clock.Set(due.Add(-time.Minute))

		if id, err := f.startCheckout(acct); err != nil || id != "co_due" {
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

	t.Run("failed Polar call", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		acct, org, blocked := blockedLink(f)
		f.clock.Set(blocked.SuspendTime.Add(time.Second))
		f.polar.Fail("POST /v1/checkouts/", &polartest.Failure{Status: http.StatusServiceUnavailable, Code: "unavailable"})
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
			if _, _, _, err := f.s.StartSubscription(ctx(), tx, &TxObservations{}, acct, testOwner, f.s.timestamp()); err != nil {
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

// An open checkout that is past its expiry is replaced, also before Polar
// changes its status.
func TestStartSubscriptionReplacesAnExpiredOpenCheckout(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	first, err := f.startCheckout(acct)
	if err != nil {
		t.Fatal(err)
	}
	checkout, _ := f.polar.Checkout(first)
	checkout.ExpiresAt = f.clock.Now()
	f.polar.SetCheckout(checkout)
	if replacement, err := f.startCheckout(acct); err != nil || replacement == "" || replacement == first {
		t.Fatalf("replacement start = %q, %v, want a new checkout", replacement, err)
	}
}

// Every billing account has its own team customer, because Polar rejects a
// second individual customer with the same email. A repeated start reuses the
// customer.
func TestStartSubscriptionCreatesOneCustomerPerAccount(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	first, second := f.account(), f.account()
	for _, acct := range []string{first, second} {
		id, err := f.startCheckout(acct)
		if err != nil {
			t.Fatal(err)
		}
		f.polar.SetCheckoutStatus(id, polar.CheckoutStatusExpired)
		if _, err := f.startCheckout(acct); err != nil {
			t.Fatal(err)
		}
		customer, ok := f.polar.Customer(acct)
		if !ok {
			t.Fatalf("account %s has no customer", acct)
		}
		sub, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
		if err != nil || sub.CustomerID != customer.ID {
			t.Fatalf("stored customer = %q, %v, want %q", sub.CustomerID, err, customer.ID)
		}
	}
	creates := 0
	for _, r := range f.polar.Requests() {
		if r.Method != http.MethodPost || r.Path != "/v1/customers/" {
			continue
		}
		creates++
		owner, _ := r.Body["owner"].(map[string]any)
		if r.Body["type"] != "team" || r.Body["name"] != testOwner.AccountName || owner["email"] != "owner@example.com" {
			t.Fatalf("customer request = %+v", r.Body)
		}
	}
	if creates != 2 {
		t.Fatalf("customer requests = %d, want 2", creates)
	}
}

// Without an email address there is no customer, so nothing reaches Polar.
func TestStartSubscriptionNeedsAnEmail(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	want := failedPrecondition("no email")
	err := f.db.InTx(ctx(), func(tx pgx.Tx) error {
		_, _, _, err := f.s.StartSubscription(ctx(), tx, &TxObservations{}, acct, CheckoutOwner{
			Email: func(context.Context) (string, error) { return "", want },
		}, f.s.timestamp())
		return err
	})
	if !errors.Is(err, want) || len(f.polar.Requests()) != 0 {
		t.Fatalf("start = %v with %d Polar calls, want the email error and none", err, len(f.polar.Requests()))
	}
}
