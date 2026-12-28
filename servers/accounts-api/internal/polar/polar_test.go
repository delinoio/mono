// SPDX-License-Identifier: FSL-1.1-ALv2

package polar_test

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
)

const accountID = "0197f2c0-0000-7000-8000-000000000001"

var secret = polar.WebhookSecret("test-webhook-secret-0123456789")

func TestParseWebhookSecret(t *testing.T) {
	t.Parallel()
	key, err := polar.ParseWebhookSecret("whsec_" + base64.StdEncoding.EncodeToString(secret))
	if err != nil || string(key) != string(secret) {
		t.Fatalf("ParseWebhookSecret = %q, %v", key, err)
	}
	for name, value := range map[string]string{
		"empty": "", "no prefix": base64.StdEncoding.EncodeToString(secret), "not base64": "whsec_***", "short": "whsec_c2hvcnQ=",
	} {
		if _, err := polar.ParseWebhookSecret(value); err == nil || (value != "" && strings.Contains(err.Error(), value)) {
			t.Errorf("%s: err = %v, want an error without the value", name, err)
		}
	}
}

func TestVerifySignature(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	body := []byte(`{"type":"order.paid"}`)
	const id, ts = "evt_1", "1700000000"
	sign := func(secret polar.WebhookSecret, id, ts string, body []byte) string {
		return "v1," + base64.StdEncoding.EncodeToString(polar.Sign(secret, id, ts, body))
	}
	valid := sign(secret, id, ts, body)
	other := sign(polar.WebhookSecret("other"), id, ts, body)
	for _, tc := range []struct {
		name, id, ts, signature string
		body                    []byte
		at                      time.Time
		want                    error
	}{
		{"valid", id, ts, valid, body, now, nil},
		{"rotated secret", id, ts, other + " " + valid, body, now, nil},
		{"other version next to v1", id, ts, "v2,abc " + valid, body, now, nil},
		{"at the tolerance", id, ts, valid, body, now.Add(polar.SignatureTolerance), nil},
		{"missing", "", "", "", body, now, polar.ErrSignatureMissing},
		{"missing ID", "", ts, valid, body, now, polar.ErrSignatureMalformed},
		{"missing timestamp", id, "", valid, body, now, polar.ErrSignatureMalformed},
		{"missing signature", id, ts, "", body, now, polar.ErrSignatureMalformed},
		{"only another version", id, ts, "v2," + valid[3:], body, now, polar.ErrSignatureMalformed},
		{"no version", id, ts, "abc", body, now, polar.ErrSignatureMalformed},
		{"short signature", id, ts, "v1,YWJj", body, now, polar.ErrSignatureMalformed},
		{"stale", id, ts, valid, body, now.Add(polar.SignatureTolerance + time.Second), polar.ErrSignatureStale},
		{"future", id, ts, valid, body, now.Add(-polar.SignatureTolerance - time.Second), polar.ErrSignatureStale},
		{"other secret", id, ts, other, body, now, polar.ErrSignatureMismatch},
		{"other body", id, ts, valid, []byte(`{}`), now, polar.ErrSignatureMismatch},
		{"other ID", "evt_2", ts, valid, body, now, polar.ErrSignatureMismatch},
		{"other timestamp", id, "1700000001", valid, body, now, polar.ErrSignatureMismatch},
	} {
		header := http.Header{}
		for name, value := range map[string]string{
			polar.HeaderWebhookID: tc.id, polar.HeaderWebhookTimestamp: tc.ts, polar.HeaderWebhookSignature: tc.signature,
		} {
			if value != "" {
				header.Set(name, value)
			}
		}
		if err := polar.VerifySignature(header, tc.body, secret, tc.at, polar.SignatureTolerance); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestParseEvent(t *testing.T) {
	t.Parallel()
	ev, err := polar.ParseEvent("evt_1", []byte(`{"type":"order.paid","timestamp":"2026-12-26T02:02:39.064668Z","data":{"id":"o"}}`))
	if err != nil || ev.ID != "evt_1" || ev.Type != polar.EventOrderPaid || ev.Timestamp.Nanosecond() != 64668000 || string(ev.Data) != `{"id":"o"}` {
		t.Fatalf("ParseEvent = %+v, %v", ev, err)
	}
	for _, body := range []string{`{`, `{}`, `{"type":"order.paid"}`, `{"data":{}}`} {
		if _, err := polar.ParseEvent("evt_1", []byte(body)); err == nil {
			t.Errorf("ParseEvent(%s) succeeded", body)
		}
	}
	if _, err := polar.ParseEvent("", []byte(`{"type":"a","data":{}}`)); err == nil {
		t.Error("an event without an ID was accepted")
	}
}

func TestAdjustments(t *testing.T) {
	t.Parallel()
	for status, ok := range map[polar.RefundStatus]bool{"pending": false, "succeeded": true, "failed": false, "canceled": false} {
		adj, got := polar.Refund{ID: "r", Status: status, Amount: 5, OrderID: "o"}.Adjustment()
		if got != ok || adj != (polar.Adjustment{ID: "r", Action: polar.AdjustmentRefund, OrderID: "o", AmountCents: 5}) {
			t.Errorf("refund %s = %+v, %v", status, adj, got)
		}
	}
	for _, tc := range []struct {
		status polar.DisputeStatus
		action polar.AdjustmentAction
		id     string
		open   bool
	}{
		{"needs_response", polar.AdjustmentChargeback, "d", true},
		{"under_review", polar.AdjustmentChargeback, "d", true},
		{"lost", polar.AdjustmentChargeback, "d", false},
		{"won", polar.AdjustmentChargebackReverse, "d/won", false},
		{"early_warning", "", "", false},
		{"prevented", "", "", false},
	} {
		dispute := polar.Dispute{ID: "d", Status: tc.status, Amount: 5, OrderID: "o"}
		adj, ok := dispute.Adjustment()
		if ok != (tc.action != "") || dispute.Open() != tc.open || (ok && (adj.Action != tc.action || adj.ID != tc.id)) {
			t.Errorf("dispute %s = %+v, %v, open %v", tc.status, adj, ok, dispute.Open())
		}
	}
}

func newClient(t *testing.T) (*polar.Client, *polartest.Server) {
	t.Helper()
	fake := polartest.New(t)
	return polar.New(polar.Config{BaseURL: fake.URL, AccessToken: polartest.AccessToken}), fake
}

func TestClientEnsureCustomer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	client, fake := newClient(t)
	first, created, err := client.EnsureCustomer(ctx, accountID, "Acme", "owner@example.com", true)
	if err != nil || !created {
		t.Fatalf("first customer = %+v, created %v, %v", first, created, err)
	}
	second, created, err := client.EnsureCustomer(ctx, accountID, "Acme", "owner@example.com", true)
	if err != nil || created || second != first {
		t.Fatalf("second = %+v, %v, want %+v", second, err, first)
	}

	// A concurrent request created the customer between the lookup and the
	// creation.
	const raced = "0197f2c0-0000-7000-8000-000000000002"
	racing := polar.New(polar.Config{BaseURL: fake.URL, AccessToken: polartest.AccessToken, Client: &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost {
				if _, _, err := client.EnsureCustomer(ctx, raced, "Acme", "owner@example.com", true); err != nil {
					return nil, err
				}
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	}})
	if customer, created, err := racing.EnsureCustomer(ctx, raced, "Acme", "owner@example.com", true); err != nil || created || customer.ExternalID != raced {
		t.Fatalf("raced customer = %+v, %v", customer, err)
	}

	// A rejection of the values stays a rejection.
	if _, _, err := client.EnsureCustomer(ctx, "0197f2c0-0000-7000-8000-000000000003", "Acme", "", true); polar.Classify(err) != polar.OutcomeRejected {
		t.Fatalf("customer without an email = %v, want a rejection", err)
	}
	if err := client.DeleteCustomer(ctx, accountID); err != nil {
		t.Fatal(err)
	}
	if err := client.DeleteCustomer(ctx, accountID); !polar.IsNotFound(err) {
		t.Fatalf("second deletion = %v, want not found", err)
	}
}

func TestClientSubscription(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	client, fake := newClient(t)
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Microsecond)
	fake.SetSubscription(polar.Subscription{ID: "sub_1", Status: polar.SubscriptionStatusActive, CurrentPeriodEnd: &end, CreatedAt: time.Now()})

	sub, err := client.CancelSubscriptionAtPeriodEnd(ctx, "sub_1")
	if err != nil || !sub.CancelAtPeriodEnd || sub.Status != polar.SubscriptionStatusActive || !sub.EndsAt.Equal(end) {
		t.Fatalf("scheduled = %+v, %v", sub, err)
	}
	if _, err := client.CancelSubscriptionAtPeriodEnd(ctx, "sub_1"); polar.Classify(err) != polar.OutcomeRejected || polar.ErrorCode(err) != polar.CodeAlreadyCanceled {
		t.Fatalf("second cancellation = %v, want a rejection with %s", err, polar.CodeAlreadyCanceled)
	}
	if sub, err = client.ResumeSubscription(ctx, "sub_1"); err != nil || sub.CancelAtPeriodEnd {
		t.Fatalf("resumed = %+v, %v", sub, err)
	}
	if sub, err = client.RevokeSubscription(ctx, "sub_1"); err != nil || sub.Status != polar.SubscriptionStatusCanceled {
		t.Fatalf("revoked = %+v, %v", sub, err)
	}
	if _, err := client.RevokeSubscription(ctx, "sub_1"); polar.Classify(err) != polar.OutcomeRejected {
		t.Fatalf("second revocation = %v, want a rejection", err)
	}
	if _, err := client.GetSubscription(ctx, "sub_2"); !polar.IsNotFound(err) {
		t.Fatalf("missing subscription = %v", err)
	}
}

func TestClientCharge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	client, fake := newClient(t)
	draft := func() polar.Order {
		t.Helper()
		order, err := client.CreateDraftOrder(ctx, polar.Charge{
			CustomerID: "cus_1", ProductID: "prod_1", AmountCents: 2500, Description: "Credit",
			Metadata: polar.Metadata{polar.MetadataTopUpID: "top_1"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return order
	}
	order := draft()
	if len(fake.Charges()) != 0 {
		t.Fatal("a draft order charged the customer")
	}
	if paid, err := client.FinalizeOrder(ctx, order.ID); err != nil || paid.Status != polar.OrderStatusPaid {
		t.Fatalf("finalized = %+v, %v", paid, err)
	}
	if _, err := client.FinalizeOrder(ctx, order.ID); polar.ErrorCode(err) != polar.CodeOrderNotDraft {
		t.Fatalf("second finalization = %v, want %s", err, polar.CodeOrderNotDraft)
	}
	charges := fake.Charges()
	if polartest.ChargeTopUpID(charges[0]) != "top_1" || polartest.ChargeAmountCents(charges[0]) != "2500" || charges[0].Body["currency"] != "usd" {
		t.Fatalf("charge = %+v", charges[0])
	}

	fake.FailCharges(&polartest.Failure{Status: http.StatusPaymentRequired, Code: polar.CodePaymentActionRequired})
	order = draft()
	if _, err := client.FinalizeOrder(ctx, order.ID); polar.Classify(err) != polar.OutcomeRejected || polar.ErrorCode(err) != polar.CodePaymentActionRequired {
		t.Fatalf("finalization = %v, want %s", err, polar.CodePaymentActionRequired)
	}
	link, err := client.OrderPaymentURL(ctx, "cus_1", order.ID)
	if want := "https://polar.example.test/delino/portal/orders/" + order.ID + "/pay?customer_session_token=polar_cst_secret"; err != nil || link != want {
		t.Fatalf("payment page = %q, %v, want %q", link, err, want)
	}
	for _, body := range []string{
		`{}`, `{"token":"t","customer_portal_url":"http://polar.example.test/delino/portal"}`,
		`{"token":"t","customer_portal_url":"https://polar.example.test/delino"}`,
		`{"customer_portal_url":"https://polar.example.test/delino/portal"}`,
	} {
		fake.Respond("POST /v1/customer-sessions/", http.StatusCreated, body)
		if _, err := client.OrderPaymentURL(ctx, "cus_1", order.ID); !errors.Is(err, polar.ErrInvalidResponse) {
			t.Errorf("session %s: err = %v", body, err)
		}
	}
}

// A 2xx answer that does not confirm the request is an unknown outcome.
func TestClientRejectsUnconfirmedAnswers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	calls := map[string]struct {
		key    string
		call   func(*polar.Client) error
		bodies []string
	}{
		"checkout": {"POST /v1/checkouts/", func(c *polar.Client) error {
			_, err := c.CreateCheckout(ctx, polar.CheckoutRequest{ProductID: "p", CustomerID: "c"})
			return err
		}, []string{`{"id":"co","status":"open"}`, `{"id":"co","status":"expired","url":"https://x.test"}`, `{"status":"open","url":"https://x.test"}`}},
		"customer": {"GET /v1/customers/", func(c *polar.Client) error {
			_, err := c.GetCustomer(ctx, accountID)
			return err
		}, []string{`{"id":"cus_1"}`, `{"id":"cus_1","external_id":"other"}`, `{"external_id":"` + accountID + `"}`}},
		"cancellation": {"PATCH /v1/subscriptions/", func(c *polar.Client) error {
			_, err := c.CancelSubscriptionAtPeriodEnd(ctx, "sub_1")
			return err
		}, []string{
			`{"id":"sub_1","cancel_at_period_end":false}`,
			`{"id":"sub_1","cancel_at_period_end":true}`,
			`{"id":"sub_1","cancel_at_period_end":true,"current_period_end":"2027-01-01T00:00:00Z"}`,
			`{"id":"sub_1","cancel_at_period_end":true,"current_period_end":"2027-01-01T00:00:00Z","ends_at":"2027-01-02T00:00:00Z"}`,
		}},
		"resumption": {"PATCH /v1/subscriptions/", func(c *polar.Client) error {
			_, err := c.ResumeSubscription(ctx, "sub_1")
			return err
		}, []string{`{"id":"sub_1"}`, `{"id":"sub_1","cancel_at_period_end":true}`}},
		"draft order": {"POST /v1/orders/", func(c *polar.Client) error {
			_, err := c.CreateDraftOrder(ctx, polar.Charge{})
			return err
		}, []string{`{"id":"o"}`, `{"id":"o","status":"paid"}`, `{"status":"draft"}`}},
		"charge": {"POST /v1/orders/", func(c *polar.Client) error {
			_, err := c.FinalizeOrder(ctx, "o")
			return err
		}, []string{`{"id":"o"}`, `{"id":"o","status":"draft"}`, `{"id":"other","status":"paid"}`}},
	}
	for name, tc := range calls {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client, fake := newClient(t)
			for _, body := range append(tc.bodies, ``, ` `, `null`, `{}`, `[`, `"text"`) {
				fake.Respond(tc.key, http.StatusOK, body)
				err := tc.call(client)
				if !errors.Is(err, polar.ErrInvalidResponse) || polar.Classify(err) != polar.OutcomeUnknown {
					t.Errorf("answer %q: err = %v, want an invalid response with an unknown outcome", body, err)
				}
			}
		})
	}
}

func TestClientInvoice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	client, fake := newClient(t)
	fake.SetOrder(polar.Order{ID: "paid", Status: polar.OrderStatusPaid})
	fake.SetOrder(polar.Order{ID: "draft", Status: polar.OrderStatusDraft})
	for range 2 {
		link, err := client.InvoiceURL(ctx, "paid")
		if err != nil || !strings.Contains(link, "paid.pdf") {
			t.Fatalf("invoice = %q, %v", link, err)
		}
	}
	generated := 0
	for _, r := range fake.Requests() {
		if r.Method == http.MethodPost {
			generated++
		}
	}
	if generated != 1 {
		t.Fatalf("generations = %d, want 1", generated)
	}
	if _, err := client.InvoiceURL(ctx, "draft"); polar.Classify(err) != polar.OutcomeRejected {
		t.Fatalf("invoice of a draft = %v, want a rejection", err)
	}
	if _, err := client.InvoiceURL(ctx, "missing"); !polar.IsNotFound(err) {
		t.Fatalf("invoice of a missing order = %v", err)
	}
	// The wait ends with the context.
	fake.SetOrder(polar.Order{ID: "slow", Status: polar.OrderStatusPaid})
	fake.Respond("POST /v1/orders/slow/invoice", http.StatusAccepted, "null")
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := client.InvoiceURL(short, "slow"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slow invoice = %v, want the deadline", err)
	}
}

func TestClassify(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status int
		code   string
		want   polar.Outcome
	}{
		{http.StatusPaymentRequired, polar.CodePaymentFailed, polar.OutcomeRejected},
		{http.StatusUnprocessableEntity, polartest.CodeValidation, polar.OutcomeRejected},
		{http.StatusForbidden, polar.CodeAlreadyCanceled, polar.OutcomeRejected},
		{http.StatusForbidden, "NotPermitted", polar.OutcomeNotApplied},
		{http.StatusUnauthorized, "Unauthorized", polar.OutcomeNotApplied},
		{http.StatusTooManyRequests, "", polar.OutcomeNotApplied},
		{http.StatusNotFound, polar.CodeNotFound, polar.OutcomeNotFound},
		{http.StatusBadGateway, "", polar.OutcomeUnknown},
	} {
		client, fake := newClient(t)
		fake.FailCharges(&polartest.Failure{Status: tc.status, Code: tc.code})
		_, err := client.FinalizeOrder(context.Background(), "o")
		if got := polar.Classify(err); got != tc.want || polar.ErrorCode(err) != tc.code {
			t.Errorf("%d %s = %v, want %v (%v)", tc.status, tc.code, got, tc.want, err)
		}
		if strings.Contains(err.Error(), "fake failure") {
			t.Errorf("the error holds the detail: %v", err)
		}
	}
	if polar.Classify(nil) != polar.OutcomeOK {
		t.Error("nil is not OK")
	}
}

// The error of a refused token never holds the token.
func TestClientErrorOmitsTheToken(t *testing.T) {
	t.Parallel()
	fake := polartest.New(t)
	client := polar.New(polar.Config{BaseURL: fake.URL, AccessToken: "polar_oat_wrong"})
	if _, err := client.GetOrder(context.Background(), "o"); polar.Classify(err) != polar.OutcomeNotApplied || strings.Contains(err.Error(), "polar_oat_wrong") {
		t.Fatalf("error = %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// brokenBody fails after its content.
type brokenBody struct{ io.Reader }

func (b brokenBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (b brokenBody) Close() error { return nil }

// The status decides the outcome when the body cannot be read or is too
// large; a partial body never reaches the error.
func TestClientUnreadableResponse(t *testing.T) {
	t.Parallel()
	const partial = `{"error":"PaymentFailed","detail":"secret`
	huge := `{"id":"o","status":"paid","error":"PaymentFailed","x":"` + strings.Repeat("x", 1<<20) + `"}`
	for _, tc := range []struct {
		name   string
		status int
		body   io.ReadCloser
		want   polar.Outcome
	}{
		{"429", http.StatusTooManyRequests, brokenBody{strings.NewReader(partial)}, polar.OutcomeNotApplied},
		{"402", http.StatusPaymentRequired, brokenBody{strings.NewReader(partial)}, polar.OutcomeRejected},
		{"502", http.StatusBadGateway, brokenBody{strings.NewReader(partial)}, polar.OutcomeUnknown},
		{"200", http.StatusOK, brokenBody{strings.NewReader(partial)}, polar.OutcomeUnknown},
		{"huge 402", http.StatusPaymentRequired, io.NopCloser(strings.NewReader(huge)), polar.OutcomeRejected},
		{"huge 200", http.StatusOK, io.NopCloser(strings.NewReader(huge)), polar.OutcomeUnknown},
	} {
		client := polar.New(polar.Config{BaseURL: "http://polar.invalid", AccessToken: "t", Client: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Header: http.Header{}, Body: tc.body, Request: r}, nil
			}),
		}})
		_, err := client.FinalizeOrder(context.Background(), "o")
		if err == nil || polar.Classify(err) != tc.want || polar.ErrorCode(err) != "" || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: err = %v (%v), want outcome %v without body content", tc.name, err, polar.Classify(err), tc.want)
		}
	}
}

func TestEnvironment(t *testing.T) {
	t.Parallel()
	for value, base := range map[string]string{
		"sandbox": "https://sandbox-api.polar.sh", "production": "https://api.polar.sh",
	} {
		env, ok := polar.ParseEnvironment(value)
		if !ok || env.BaseURL() != base {
			t.Errorf("%s = %q, %v", value, env.BaseURL(), ok)
		}
	}
	if _, ok := polar.ParseEnvironment("live"); ok {
		t.Error("an unknown environment was accepted")
	}
}

func TestChargebackIDOfReversal(t *testing.T) {
	t.Parallel()
	dispute := polar.Dispute{ID: "d1", Status: polar.DisputeStatusWon, Amount: 5, OrderID: "o"}
	adj, ok := dispute.Adjustment()
	if !ok {
		t.Fatal("won dispute has no adjustment")
	}
	if got, ok := polar.ChargebackIDOfReversal(adj.ID); !ok || got != "d1" {
		t.Errorf("ChargebackIDOfReversal(%q) = %q, %v, want d1, true", adj.ID, got, ok)
	}
	for _, id := range []string{"d1", "/won", "", "d1/lost", "d1/won/x"} {
		if got, ok := polar.ChargebackIDOfReversal(id); ok {
			t.Errorf("ChargebackIDOfReversal(%q) = %q, true, want false", id, got)
		}
	}
}
