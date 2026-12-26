// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func TestZeroCreditSubscriptionInvoices(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	owner := env.Credit(f.Owner.ID)
	start, err := owner.StartSubscription(ctx(), connect.NewRequest(&accountsv1.StartSubscriptionRequest{
		BillingAccountId: f.AccountID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	checkoutID := start.Msg.GetPaddleTransactionId()
	subID := env.Polar.NewID()
	checkoutTime := env.Clock.Now()
	checkout := polartest.Order(polartest.OrderData{
		ID: checkoutID, SubscriptionID: subID, BillingReason: polar.BillingReasonSubscriptionCreate,
		ProductID: testenv.PolarSubscriptionProductID, SubtotalCents: 1000, DiscountCents: 1000,
	})
	complete := func(eventID string, payment map[string]any) {
		t.Helper()
		now := env.Clock.Now()
		body := polartest.Event(eventID, polar.EventOrderPaid, now, payment)
		sig := polartest.SignatureHeaders(testenv.PolarWebhookSecret, now, body)
		if code := env.PostWebhook(body, sig); code != http.StatusOK {
			t.Fatalf("completion status = %d, want 200", code)
		}
	}
	list := func(token string, size int32) *accountsv1.ListInvoicesResponse {
		t.Helper()
		resp, err := owner.ListInvoices(ctx(), connect.NewRequest(&accountsv1.ListInvoicesRequest{
			BillingAccountId: f.AccountID, PageToken: token, PageSize: size,
		}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg
	}

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := env.DB.Pool.Exec(ctx(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE FUNCTION fail_invoice_commit() RETURNS trigger LANGUAGE plpgsql
		AS $$ BEGIN RAISE EXCEPTION 'injected invoice commit failure'; END $$;
		CREATE CONSTRAINT TRIGGER fail_invoice_commit AFTER UPDATE ON paddle_events
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fail_invoice_commit()`)
	body := polartest.Event("evt_zero_checkout", polar.EventOrderPaid, checkoutTime, checkout)
	sig := polartest.SignatureHeaders(testenv.PolarWebhookSecret, checkoutTime, body)
	if code := env.PostWebhook(body, sig); code != http.StatusInternalServerError {
		t.Fatalf("failed completion status = %d, want 500", code)
	}
	if got := list("", 10).GetInvoices(); len(got) != 0 {
		t.Fatalf("invoices after rollback = %v, want none", got)
	}
	exec(`DROP TRIGGER fail_invoice_commit ON paddle_events`)
	for range 2 {
		if code := env.PostWebhook(body, sig); code != http.StatusOK {
			t.Fatalf("completion retry status = %d, want 200", code)
		}
	}

	processTime := func(eventID string) time.Time {
		t.Helper()
		var at time.Time
		if err := env.DB.Pool.QueryRow(ctx(), `SELECT process_time FROM paddle_events WHERE paddle_event_id = $1`,
			eventID).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	checkoutTime = processTime("evt_zero_checkout")
	env.Clock.Advance(time.Minute)
	renewalID := env.Polar.NewID()
	// The webhook does not create the order in the fake Polar API, which
	// generates an invoice only for a paid order.
	env.Polar.SetOrder(polar.Order{ID: renewalID, Status: polar.OrderStatusPaid})
	renewal := polartest.Order(polartest.OrderData{
		ID: renewalID, SubscriptionID: subID, BillingReason: polar.BillingReasonSubscriptionCycle,
		ProductID: testenv.PolarSubscriptionProductID, SubtotalCents: 1000, DiscountCents: 1000,
	})
	complete("evt_zero_renewal", renewal)
	renewalTime := processTime("evt_zero_renewal")
	complete("evt_zero_checkout_replay", checkout)
	complete("evt_zero_renewal_replay", renewal)
	if b := balanceOf(t, env, f.Owner.ID, f.AccountID).GetBalanceUsdMicros(); b != 0 {
		t.Fatalf("balance after zero-credit payments = %d, want zero", b)
	}
	if got := ledgerKinds(t, env, f.Owner.ID, f.AccountID); len(got) != 0 {
		t.Fatalf("ledger after zero-credit payments = %v, want empty", got)
	}
	var grantCount int
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM credit_grants WHERE billing_account_id = $1`,
		f.AccountID).Scan(&grantCount); err != nil || grantCount != 0 {
		t.Fatalf("grant count = %d, error = %v, want zero grants", grantCount, err)
	}

	paidID := env.Polar.NewID()
	complete("evt_paid_renewal", polartest.Order(polartest.OrderData{
		ID: paidID, SubscriptionID: subID, BillingReason: polar.BillingReasonSubscriptionCycle,
		ProductID: testenv.PolarSubscriptionProductID, SubtotalCents: 1000, DiscountCents: 400,
	}))
	paid := list("", 1).GetInvoices()
	if len(paid) != 1 || paid[0].GetPaddleTransactionId() != paidID ||
		!paid[0].GetCreateTime().AsTime().Equal(processTime("evt_paid_renewal")) {
		t.Fatalf("paid invoice = %v, want the original webhook processing time", paid)
	}
	// Give the paid and zero-credit renewals the same date to test the ID tie-breaker.
	exec(`UPDATE credit_grants SET create_time = $1 WHERE paddle_transaction_id = $2`, renewalTime, paidID)
	// Invoice IDs are UUID v7 values that grow with time, so the generated IDs
	// hide a query that orders by ID alone. Give the zero-credit invoices the
	// lowest and the highest UUID so that the descending ID order (checkout,
	// paid, renewal) differs from the time order (paid and renewal tie, then
	// checkout). The paid grant ID, a v7 UUID, lies between both values and
	// still wins the tie against the renewal.
	const (
		renewalInvoiceID  = "00000000-0000-7000-8000-000000000001"
		checkoutInvoiceID = "ffffffff-ffff-7fff-bfff-ffffffffffff"
	)
	exec(`UPDATE zero_credit_subscription_invoices SET invoice_id = $1::uuid WHERE paddle_transaction_id = $2`,
		renewalInvoiceID, renewalID)
	exec(`UPDATE zero_credit_subscription_invoices SET invoice_id = $1::uuid WHERE paddle_transaction_id = $2`,
		checkoutInvoiceID, checkoutID)
	const subscriptionCredit = accountsv1.LedgerEntryKind_LEDGER_ENTRY_KIND_SUBSCRIPTION_CREDIT
	token := ""
	for _, want := range []struct {
		id     string
		amount int64
		date   time.Time
	}{
		{paidID, 6 * usd, renewalTime},
		{renewalID, 0, renewalTime},
		{checkoutID, 0, checkoutTime},
	} {
		page := list(token, 1)
		got := page.GetInvoices()
		if len(got) != 1 || got[0].GetPaddleTransactionId() != want.id || got[0].GetKind() != subscriptionCredit ||
			got[0].GetAmountUsdMicros() != want.amount || !got[0].GetCreateTime().AsTime().Equal(want.date) {
			t.Fatalf("page = %v, want invoice %+v", page, want)
		}
		token = page.GetNextPageToken()
	}
	if token != "" {
		t.Fatal("unexpected fourth page")
	}
	var grantID string
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT credit_grant_id::text FROM credit_grants WHERE paddle_transaction_id = $1`,
		paidID).Scan(&grantID); err != nil {
		t.Fatal(err)
	}
	if grantID <= renewalInvoiceID || grantID >= checkoutInvoiceID {
		t.Fatalf("paid grant ID %s is not between %s and %s", grantID, renewalInvoiceID, checkoutInvoiceID)
	}
	oldToken := forgedPageToken(t, "ListInvoices", f.AccountID, grantID, renewalTime.UnixMicro())
	got := list(oldToken, 10).GetInvoices()
	if len(got) != 2 || got[0].GetPaddleTransactionId() != renewalID || got[1].GetPaddleTransactionId() != checkoutID {
		t.Fatalf("invoices after legacy token = %v, want zero-credit renewal and checkout", got)
	}

	lookup := func(userID, accountID string) (string, error) {
		resp, err := env.Credit(userID).GetInvoiceUrl(ctx(), connect.NewRequest(&accountsv1.GetInvoiceUrlRequest{
			BillingAccountId: accountID, PaddleTransactionId: renewalID,
		}))
		if err != nil {
			return "", err
		}
		return resp.Msg.GetInvoiceUrl(), nil
	}
	other := createAccount(t, f.Outsider, "Other").GetBillingAccountId()
	before := len(env.Polar.Requests())
	_, err = lookup(f.Outsider.ID, other)
	wantCode(t, err, connect.CodeNotFound)
	_, err = lookup(f.Viewer.ID, f.AccountID)
	wantCode(t, err, connect.CodePermissionDenied)
	if len(env.Polar.Requests()) != before {
		t.Fatal("unauthorized invoice lookup reached Polar")
	}
	for _, user := range []string{f.Owner.ID, f.Admin.ID} {
		link, err := lookup(user, f.AccountID)
		if err != nil || !strings.Contains(link, renewalID) {
			t.Fatalf("authorized invoice lookup failed: %v", err)
		}
	}
	path := "/v1/orders/" + renewalID + "/invoice"
	env.Polar.Fail("GET "+path, &polartest.Failure{Status: http.StatusNotFound, Code: polar.CodeNotFound})
	_, err = lookup(f.Owner.ID, f.AccountID)
	wantCode(t, err, connect.CodeFailedPrecondition)
	env.Polar.Fail("GET "+path, &polartest.Failure{Status: http.StatusServiceUnavailable, Code: "unavailable"})
	_, err = lookup(f.Admin.ID, f.AccountID)
	wantCode(t, err, connect.CodeUnavailable)
	// A request timeout is transient, so it is unavailable and not a missing invoice.
	env.Polar.Fail("GET "+path, &polartest.Failure{Status: http.StatusRequestTimeout, Code: "request_timeout"})
	_, err = lookup(f.Owner.ID, f.AccountID)
	wantCode(t, err, connect.CodeUnavailable)
	requests := env.Polar.Requests()[before:]
	// The first lookup asks Polar to generate the invoice, once.
	generated := 0
	for _, r := range requests {
		if r.Path != path {
			t.Fatalf("request to %s, want only the invoice endpoint", r.Path)
		}
		if r.Method == http.MethodPost {
			generated++
		}
	}
	if generated != 1 {
		t.Fatalf("invoice generations = %d, want 1", generated)
	}

	env.Polar.Fail("GET "+path, nil)

	// A paid representation of the same transaction takes precedence.
	complete("evt_grant_supersedes_zero", polartest.Order(polartest.OrderData{
		ID: renewalID, SubscriptionID: subID, BillingReason: polar.BillingReasonSubscriptionCycle,
		ProductID: testenv.PolarSubscriptionProductID, SubtotalCents: 1000,
	}))
	got = list("", 10).GetInvoices()
	if len(got) != 3 || got[0].GetPaddleTransactionId() != renewalID || got[0].GetAmountUsdMicros() != 10*usd {
		t.Fatalf("invoices after grant supersedes zero-credit record = %v", got)
	}
}
