// SPDX-License-Identifier: FSL-1.1-ALv2

package paddle_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

const secret = "pdl_ntfset_test_secret"

func TestVerifySignature(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_800_000_000, 0)
	body := []byte(`{"event_id":"evt_1"}`)
	valid := paddle.SignatureHeaderValue(secret, now, body)
	other := paddle.SignatureHeaderValue("another secret", now, body)
	_, otherH1, _ := strings.Cut(other, ";")

	for name, tc := range map[string]struct {
		header string
		body   []byte
		now    time.Time
		want   error
	}{
		"valid":                {valid, body, now, nil},
		"valid at tolerance":   {valid, body, now.Add(paddle.SignatureTolerance), nil},
		"rotated secrets":      {valid + ";" + otherH1, body, now, nil},
		"missing":              {"", body, now, paddle.ErrSignatureMissing},
		"no h1":                {"ts=1800000000", body, now, paddle.ErrSignatureMalformed},
		"no ts":                {otherH1, body, now, paddle.ErrSignatureMalformed},
		"bad hex":              {"ts=1800000000;h1=zz", body, now, paddle.ErrSignatureMalformed},
		"bad ts":               {"ts=abc;" + otherH1, body, now, paddle.ErrSignatureMalformed},
		"stale":                {valid, body, now.Add(paddle.SignatureTolerance + time.Second), paddle.ErrSignatureStale},
		"future":               {valid, body, now.Add(-paddle.SignatureTolerance - time.Second), paddle.ErrSignatureStale},
		"other secret":         {other, body, now, paddle.ErrSignatureMismatch},
		"changed body":         {valid, []byte(`{"event_id":"evt_2"}`), now, paddle.ErrSignatureMismatch},
		"added white space":    {valid, append(append([]byte(nil), body...), '\n'), now, paddle.ErrSignatureMismatch},
		"segment without kv":   {"ts=1800000000;garbage", body, now, paddle.ErrSignatureMalformed},
		"unknown keys ignored": {valid + ";v2=abc", body, now, nil},
	} {
		t.Run(name, func(t *testing.T) {
			err := paddle.VerifySignature(tc.header, tc.body, secret, tc.now, paddle.SignatureTolerance)
			if !errors.Is(err, tc.want) {
				t.Fatalf("VerifySignature = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestParseEvent(t *testing.T) {
	t.Parallel()
	ev, err := paddle.ParseEvent(paddletest.Event("evt_1", paddle.EventTransactionCompleted, time.Now(), map[string]any{"id": "txn_1"}))
	if err != nil || ev.EventID != "evt_1" || ev.EventType != paddle.EventTransactionCompleted {
		t.Fatalf("ParseEvent = %+v, %v", ev, err)
	}
	for _, body := range []string{`not json`, `{}`, `{"event_id":"evt_1","event_type":"x"}`} {
		if _, err := paddle.ParseEvent([]byte(body)); err == nil {
			t.Errorf("ParseEvent(%s) succeeded", body)
		}
	}
}

func newClient(t *testing.T) (*paddle.Client, *paddletest.Server) {
	fake := paddletest.New(t)
	return paddle.New(paddle.Config{BaseURL: fake.URL, APIKey: paddletest.APIKey}), fake
}

func TestClientCheckoutAndSubscription(t *testing.T) {
	t.Parallel()
	client, fake := newClient(t)
	ctx := context.Background()
	txn, err := client.CreateCheckoutTransaction(ctx, "pri_sub", paddle.CustomData{paddle.CustomDataBillingAccountID: "acct"})
	if err != nil || !strings.HasPrefix(txn.ID, "txn_") {
		t.Fatalf("CreateCheckoutTransaction = %+v, %v", txn, err)
	}
	req := fake.Requests()[0]
	if req.Path != "/transactions" ||
		req.Body["custom_data"].(map[string]any)["billing_account_id"] != "acct" {
		t.Fatalf("request = %+v", req)
	}
	if got := req.Body["collection_mode"]; got != string(paddle.CollectionModeAutomatic) {
		t.Errorf("collection_mode = %v, want %q", got, paddle.CollectionModeAutomatic)
	}
	items, _ := req.Body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %#v, want exactly one item", req.Body["items"])
	}
	item, _ := items[0].(map[string]any)
	if got := item["price_id"]; got != "pri_sub" {
		t.Errorf("items[0].price_id = %v, want %q", got, "pri_sub")
	}
	if quantity, present := item["quantity"]; !present {
		t.Errorf("items[0].quantity = <missing>, want 1")
	} else if got, ok := quantity.(float64); !ok || got != 1 {
		t.Errorf("items[0].quantity = %#v (%T), want 1", quantity, quantity)
	}

	end := time.Now().UTC().Add(10 * 24 * time.Hour).Truncate(time.Second)
	fake.SetSubscription(paddle.Subscription{ID: "sub_1", Status: paddle.SubscriptionStatusActive,
		CurrentBillingPeriod: &paddle.Period{StartsAt: end.AddDate(0, -1, 0), EndsAt: end}})
	sub, err := client.CancelSubscription(ctx, "sub_1", paddle.EffectiveNextBillingPeriod)
	if err != nil || !sub.CancelsAtPeriodEnd() || sub.Status != paddle.SubscriptionStatusActive {
		t.Fatalf("CancelSubscription = %+v, %v", sub, err)
	}
	cancelRequests := 0
	for _, r := range fake.Requests() {
		if r.Method == http.MethodPost && r.Path == "/subscriptions/sub_1/cancel" {
			cancelRequests++
			if got := r.Body["effective_from"]; got != string(paddle.EffectiveNextBillingPeriod) {
				t.Fatalf("cancel request effective_from = %v, want %q", got, paddle.EffectiveNextBillingPeriod)
			}
		}
	}
	if cancelRequests != 1 {
		t.Fatalf("recorded %d cancel requests, want 1", cancelRequests)
	}
	sub, err = client.RemoveScheduledChange(ctx, "sub_1")
	if err != nil || sub.CancelsAtPeriodEnd() {
		t.Fatalf("RemoveScheduledChange = %+v, %v", sub, err)
	}
	if _, err := client.GetSubscription(ctx, "sub_missing"); paddle.Classify(err) != paddle.OutcomeNotFound {
		t.Fatalf("GetSubscription(missing) = %v", err)
	}
}

// A cancellation at the end of the billing period is confirmed only when the
// scheduled change carries an effective date equal to the end of the current
// billing period.
func TestClientCancelSubscriptionVerifiesEffectiveDate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	client, fake := newClient(t)
	end := time.Now().UTC().Add(10 * 24 * time.Hour).Truncate(time.Second)
	period := fmt.Sprintf(`"current_billing_period":{"starts_at":%q,"ends_at":%q}`,
		end.AddDate(0, -1, 0).Format(time.RFC3339), end.Format(time.RFC3339))
	body := func(fields string) string {
		return `{"data":{"id":"sub_1","status":"active",` + fields + `}}`
	}
	cancelAt := func(at string) string {
		return `"scheduled_change":{"action":"cancel"` + at + `}`
	}
	for name, tc := range map[string]struct {
		body    string
		wantErr bool
	}{
		"matching":          {body(period + `,` + cancelAt(`,"effective_at":"`+end.Format(time.RFC3339)+`"`)), false},
		"same instant":      {body(period + `,` + cancelAt(`,"effective_at":"`+end.In(time.FixedZone("x", 9*3600)).Format(time.RFC3339)+`"`)), false},
		"omitted":           {body(period + `,` + cancelAt(``)), true},
		"null":              {body(period + `,` + cancelAt(`,"effective_at":null`)), true},
		"later":             {body(period + `,` + cancelAt(`,"effective_at":"`+end.Add(time.Hour).Format(time.RFC3339)+`"`)), true},
		"no billing period": {body(cancelAt(`,"effective_at":"` + end.Format(time.RFC3339) + `"`)), true},
		"empty billing period and zero effective date": {body(`"current_billing_period":{},` +
			cancelAt(`,"effective_at":"0001-01-01T00:00:00Z"`)), true},
		"empty billing period and real effective date": {body(`"current_billing_period":{},` +
			cancelAt(`,"effective_at":"`+end.Format(time.RFC3339)+`"`)), true},
		"real period end and zero effective date": {body(period + `,` +
			cancelAt(`,"effective_at":"0001-01-01T00:00:00Z"`)), true},
		"null billing period": {body(`"current_billing_period":null,` +
			cancelAt(`,"effective_at":"`+end.Format(time.RFC3339)+`"`)), true},
	} {
		t.Run(name, func(t *testing.T) {
			fake.Respond("POST /subscriptions", http.StatusOK, tc.body)
			defer fake.Respond("POST /subscriptions", 0, "")
			sub, err := client.CancelSubscription(ctx, "sub_1", paddle.EffectiveNextBillingPeriod)
			if tc.wantErr != (err != nil) {
				t.Fatalf("CancelSubscription = %+v, %v, want error = %v", sub, err, tc.wantErr)
			}
		})
	}
}

func TestClientTransactionCancellation(t *testing.T) {
	t.Parallel()
	client, fake := newClient(t)
	ctx := context.Background()
	txn, err := client.CreateCheckoutTransaction(ctx, "pri_sub", paddle.CustomData{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.GetTransaction(ctx, txn.ID)
	if err != nil || got.ID != txn.ID || got.Status != paddle.TransactionStatusDraft {
		t.Fatalf("GetTransaction = %+v, %v", got, err)
	}
	canceled, err := client.CancelTransaction(ctx, txn.ID)
	if err != nil || canceled.ID != txn.ID || canceled.Status != paddle.TransactionStatusCanceled {
		t.Fatalf("CancelTransaction = %+v, %v", canceled, err)
	}
	reqs := fake.Requests()
	last := reqs[len(reqs)-1]
	if last.Method != http.MethodPatch || last.Path != "/transactions/"+txn.ID || last.Body["status"] != "canceled" || len(last.Body) != 1 {
		t.Fatalf("cancel request = %+v", last)
	}
	// Paddle rejects the change of a canceled or completed transaction.
	if _, err := client.CancelTransaction(ctx, txn.ID); paddle.Classify(err) != paddle.OutcomeRejected {
		t.Fatalf("second CancelTransaction = %v, want a rejection", err)
	}
	if _, err := client.GetTransaction(ctx, "txn_missing"); paddle.Classify(err) != paddle.OutcomeNotFound {
		t.Fatalf("GetTransaction(missing) = %v", err)
	}
	if _, err := client.CancelTransaction(ctx, "txn_missing"); paddle.Classify(err) != paddle.OutcomeNotFound {
		t.Fatalf("CancelTransaction(missing) = %v", err)
	}
}

func TestClientCheckoutRejectsAnUnusableTransaction(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"empty object": `{"data":{}}`,
		"empty ID":     `{"data":{"id":"","status":"draft","collection_mode":"automatic"}}`,
		"no ID":        `{"data":{"status":"draft","collection_mode":"automatic"}}`,
		"canceled":     `{"data":{"id":"txn_canceled","status":"canceled","collection_mode":"automatic"}}`,
		"manual":       `{"data":{"id":"txn_manual","status":"draft","collection_mode":"manual"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			client, fake := newClient(t)
			fake.Respond("POST /transactions", http.StatusCreated, body)
			txn, err := client.CreateCheckoutTransaction(context.Background(), "pri_sub", paddle.CustomData{})
			if err == nil || paddle.Classify(err) != paddle.OutcomeUnknown {
				t.Fatalf("CreateCheckoutTransaction = %+v, %v; want an unknown outcome", txn, err)
			}
			if txn.ID != "" || len(fake.Requests()) != 1 {
				t.Fatalf("transaction = %+v after %d requests", txn, len(fake.Requests()))
			}
		})
	}
}

// A success answer whose data member is the JSON null has no entity. Every
// call that decodes an entity fails with an unknown outcome instead of
// returning a zero entity, while a valid entity still decodes.
func TestClientRejectsANullEntity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	client, fake := newClient(t)
	fake.SetSubscription(paddle.Subscription{ID: "sub_1", Status: paddle.SubscriptionStatusActive})
	for name, tc := range map[string]struct {
		key  string
		call func() error
	}{
		"create checkout": {"POST /transactions", func() error {
			_, err := client.CreateCheckoutTransaction(ctx, "pri_sub", paddle.CustomData{})
			return err
		}},
		"get subscription": {"GET /subscriptions", func() error {
			_, err := client.GetSubscription(ctx, "sub_1")
			return err
		}},
		"cancel subscription": {"POST /subscriptions", func() error {
			_, err := client.CancelSubscription(ctx, "sub_1", paddle.EffectiveNextBillingPeriod)
			return err
		}},
		"remove scheduled change": {"PATCH /subscriptions", func() error {
			_, err := client.RemoveScheduledChange(ctx, "sub_1")
			return err
		}},
		"one-time charge": {"POST /subscriptions", func() error {
			_, err := client.CreateOneTimeCharge(ctx, "sub_1", paddle.Charge{ProductID: "pro", AmountCents: 2500, Description: "xx"})
			return err
		}},
		"invoice": {"GET /transactions", func() error {
			_, err := client.InvoiceURL(ctx, "txn_1")
			return err
		}},
	} {
		for _, body := range []string{`{"data":null}`, `{"data": null }`} {
			t.Run(name+" "+body, func(t *testing.T) {
				fake.Respond(tc.key, http.StatusOK, body)
				defer fake.Respond(tc.key, 0, "")
				err := tc.call()
				if err == nil || paddle.Classify(err) != paddle.OutcomeUnknown {
					t.Fatalf("call = %v, want an unknown outcome", err)
				}
			})
		}
	}

	// Valid entities, including one whose nested members are null, decode.
	fake.Respond("GET /subscriptions", http.StatusOK,
		`{"data":{"id":"sub_1","status":"active","scheduled_change":null,"current_billing_period":null}}`)
	sub, err := client.GetSubscription(ctx, "sub_1")
	if err != nil || sub.ID != "sub_1" || sub.ScheduledChange != nil || sub.CurrentBillingPeriod != nil {
		t.Fatalf("GetSubscription = %+v, %v", sub, err)
	}
}

func TestClientOneTimeCharge(t *testing.T) {
	t.Parallel()
	client, fake := newClient(t)
	ctx := context.Background()
	fake.SetSubscription(paddle.Subscription{ID: "sub_1", Status: paddle.SubscriptionStatusActive})
	_, err := client.CreateOneTimeCharge(ctx, "sub_1", paddle.Charge{
		ProductID: "pro_topup", AmountCents: 2500, Name: "Credit", Description: "Delino credit top-up",
		CustomData: paddle.CustomData{paddle.CustomDataTopUpID: "tu_1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	charge := fake.Charges()[0]
	if charge.Body["effective_from"] != "immediately" || charge.Body["on_payment_failure"] != "prevent_change" ||
		paddletest.ChargeTopUpID(charge) != "tu_1" || paddletest.ChargeAmountCents(charge) != "2500" {
		t.Fatalf("charge body = %+v", charge.Body)
	}
	items, _ := charge.Body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %#v, want exactly one item", charge.Body["items"])
	}
	item, _ := items[0].(map[string]any)
	if quantity, present := item["quantity"]; !present {
		t.Errorf("items[0].quantity = <missing>, want 1")
	} else if got, ok := quantity.(float64); !ok || got != 1 {
		t.Errorf("items[0].quantity = %#v (%T), want 1", quantity, quantity)
	}
	price, _ := item["price"].(map[string]any)
	if productID, present := price["product_id"]; !present {
		t.Errorf("items[0].price.product_id = <missing>, want %q", "pro_topup")
	} else if got, ok := productID.(string); !ok || got != "pro_topup" {
		t.Errorf("items[0].price.product_id = %#v (%T), want %q", productID, productID, "pro_topup")
	}
	unitPrice, _ := price["unit_price"].(map[string]any)
	for _, field := range []struct {
		object map[string]any
		key    string
		path   string
		want   string
	}{
		{unitPrice, "currency_code", "items[0].price.unit_price.currency_code", "USD"},
		{price, "tax_mode", "items[0].price.tax_mode", "external"},
	} {
		value, present := field.object[field.key]
		if !present {
			t.Errorf("%s = <missing>, want %q", field.path, field.want)
		} else if got, ok := value.(string); !ok || got != field.want {
			t.Errorf("%s = %#v (%T), want %q", field.path, value, value, field.want)
		}
	}

	fake.FailCharges(&paddletest.Failure{Status: http.StatusBadRequest, Code: paddle.CodePaymentDeclined})
	_, err = client.CreateOneTimeCharge(ctx, "sub_1", paddle.Charge{ProductID: "pro", AmountCents: 2500, Description: "xx"})
	if paddle.Classify(err) != paddle.OutcomeRejected || paddle.ErrorCode(err) != paddle.CodePaymentDeclined {
		t.Fatalf("declined charge = %v", err)
	}
	if strings.Contains(err.Error(), "fake failure") {
		t.Fatalf("error carries the Paddle detail: %v", err)
	}
	fake.FailCharges(&paddletest.Failure{Status: http.StatusInternalServerError, Code: "internal_error"})
	_, err = client.CreateOneTimeCharge(ctx, "sub_1", paddle.Charge{ProductID: "pro", AmountCents: 2500, Description: "xx"})
	if paddle.Classify(err) != paddle.OutcomeUnknown {
		t.Fatalf("5xx charge = %v", err)
	}
	fake.FailCharges(&paddletest.Failure{Status: http.StatusTooManyRequests, Code: "too_many_requests"})
	_, err = client.CreateOneTimeCharge(ctx, "sub_1", paddle.Charge{ProductID: "pro", AmountCents: 2500, Description: "xx"})
	if paddle.Classify(err) != paddle.OutcomeNotApplied {
		t.Fatalf("429 charge = %v", err)
	}
	fake.FailCharges(nil)

	fake.SetSubscription(paddle.Subscription{ID: "sub_2", Status: paddle.SubscriptionStatusPastDue})
	_, err = client.CreateOneTimeCharge(ctx, "sub_2", paddle.Charge{ProductID: "pro", AmountCents: 2500, Description: "xx"})
	if paddle.ErrorCode(err) != paddle.CodeUpdateWhenPastDue {
		t.Fatalf("past_due charge = %v", err)
	}
}

func TestClientOneTimeChargeResponseIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body string
		want paddle.Outcome
	}{
		{"omitted ID", `{"data":{}}`, paddle.OutcomeUnknown},
		{"empty ID", `{"data":{"id":""}}`, paddle.OutcomeUnknown},
		{"different ID", `{"data":{"id":"sub_other","status":"private_response_detail"}}`, paddle.OutcomeUnknown},
		{"malformed entity", `{"data":{"id":42}}`, paddle.OutcomeUnknown},
		{"matching ID", `{"data":{"id":"sub_1","status":"active"}}`, paddle.OutcomeOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, fake := newClient(t)
			fake.Respond("POST /subscriptions/sub_1/charge", http.StatusOK, tc.body)
			sub, err := client.CreateOneTimeCharge(context.Background(), "sub_1", paddle.Charge{ProductID: "pro", AmountCents: 2500})
			if got := paddle.Classify(err); got != tc.want {
				t.Fatalf("Classify = %v, want %v (error: %v)", got, tc.want, err)
			}
			if tc.want == paddle.OutcomeOK {
				if sub.ID != "sub_1" || sub.Status != paddle.SubscriptionStatusActive {
					t.Fatalf("charge response = %+v, want active subscription sub_1", sub)
				}
				return
			}
			if strings.Contains(err.Error(), "sub_other") || strings.Contains(err.Error(), "private_response_detail") {
				t.Fatalf("error contains response details: %v", err)
			}
		})
	}
}

func TestClientInvoiceAndAuth(t *testing.T) {
	t.Parallel()
	client, fake := newClient(t)
	ctx := context.Background()
	if _, err := client.InvoiceURL(ctx, "txn_1"); paddle.Classify(err) != paddle.OutcomeNotFound {
		t.Fatalf("InvoiceURL of an unknown transaction = %v, want a not found outcome", err)
	}
	fake.SetTransaction(paddletest.InvoiceableTransaction("txn_1"))
	link, err := client.InvoiceURL(ctx, "txn_1")
	if err != nil || !strings.Contains(link, "txn_1") {
		t.Fatalf("InvoiceURL = %q, %v", link, err)
	}
	wrong := paddle.New(paddle.Config{BaseURL: fake.URL, APIKey: "wrong"})
	if _, err := wrong.InvoiceURL(ctx, "txn_1"); paddle.Classify(err) != paddle.OutcomeNotApplied {
		t.Fatalf("wrong key = %v", err)
	}

	// Both failures are injected through Config.Client so that the outcome never
	// depends on a loopback port or on a local listener.
	dialErr := errors.New("injected dial failure")
	refused := paddle.New(paddle.Config{
		BaseURL: "http://paddle.invalid",
		APIKey:  "k",
		Client: &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				// Report the failed connect through the client trace, as the
				// real dialer does, without opening a socket.
				if trace := httptrace.ContextClientTrace(ctx); trace != nil && trace.ConnectDone != nil {
					trace.ConnectDone(network, addr, dialErr)
				}
				return nil, dialErr
			},
		}},
	})
	if _, err := refused.GetSubscription(ctx, "sub"); paddle.Classify(err) != paddle.OutcomeNotApplied {
		// A refused first connection proves that no request byte was sent.
		t.Fatalf("refused connection = %v", err)
	}
	broken := paddle.New(paddle.Config{
		BaseURL: "http://paddle.invalid",
		APIKey:  "k",
		Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("injected transport failure")
		})},
	})
	if _, err := broken.GetSubscription(ctx, "sub"); paddle.Classify(err) != paddle.OutcomeUnknown {
		// A transport error without connect evidence may have sent the request.
		t.Fatalf("transport error = %v", err)
	}
}

// brokenBody yields a partial body and then fails, as a connection that
// breaks while Paddle answers.
type brokenBody struct{ sent bool }

func (b *brokenBody) Read(p []byte) (int, error) {
	if b.sent {
		return 0, io.ErrUnexpectedEOF
	}
	b.sent = true
	return copy(p, `{"error":{"code":"leaked_partial`), nil
}

func (b *brokenBody) Close() error { return nil }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClientUnreadableResponse(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status  int
		want    paddle.Outcome
		wantAPI bool
	}{
		{http.StatusTooManyRequests, paddle.OutcomeNotApplied, true},
		{http.StatusUnauthorized, paddle.OutcomeNotApplied, true},
		{http.StatusForbidden, paddle.OutcomeNotApplied, true},
		{http.StatusNotFound, paddle.OutcomeNotFound, true},
		{http.StatusBadRequest, paddle.OutcomeRejected, true},
		{http.StatusInternalServerError, paddle.OutcomeUnknown, true},
		// A 2xx whose body cannot be read keeps the read error: Paddle may
		// have applied the request.
		{http.StatusOK, paddle.OutcomeUnknown, false},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			client := paddle.New(paddle.Config{BaseURL: "http://paddle.example.test", APIKey: "k", Client: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: tc.status, Header: http.Header{}, Body: &brokenBody{}, Request: r}, nil
				}),
			}})
			_, err := client.GetSubscription(context.Background(), "sub_1")
			if err == nil {
				t.Fatal("GetSubscription succeeded")
			}
			if got := paddle.Classify(err); got != tc.want {
				t.Fatalf("Classify = %v, want %v (%v)", got, tc.want, err)
			}
			var apiErr *paddle.APIError
			if errors.As(err, &apiErr) != tc.wantAPI {
				t.Fatalf("APIError = %v, want %v (%v)", errors.As(err, &apiErr), tc.wantAPI, err)
			}
			if tc.wantAPI && (apiErr.Status != tc.status || apiErr.Code != "" || apiErr.Type != "" || apiErr.RequestID != "") {
				t.Fatalf("APIError = %+v", apiErr)
			}
			if !tc.wantAPI && !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("2xx error = %v, want the read error", err)
			}
			if strings.Contains(err.Error(), "leaked_partial") || paddle.ErrorCode(err) != "" {
				t.Fatalf("error carries the partial body: %v", err)
			}
		})
	}
}

func TestEnvironment(t *testing.T) {
	t.Parallel()
	if env, ok := paddle.ParseEnvironment("sandbox"); !ok || env.BaseURL() != "https://sandbox-api.paddle.com" {
		t.Fatal("sandbox")
	}
	if env, ok := paddle.ParseEnvironment("production"); !ok || env.BaseURL() != "https://api.paddle.com" {
		t.Fatal("production")
	}
	if _, ok := paddle.ParseEnvironment("live"); ok {
		t.Fatal("live accepted")
	}
}

func TestParseCents(t *testing.T) {
	t.Parallel()
	if v, err := paddle.ParseCents("2500"); err != nil || v != 2500 {
		t.Fatal(v, err)
	}
	if v, err := paddle.ParseCents(""); err != nil || v != 0 {
		t.Fatal(v, err)
	}
	if _, err := paddle.ParseCents("25.00"); err == nil {
		t.Fatal("decimal accepted")
	}
}

func TestClientResponseSizeCap(t *testing.T) {
	t.Parallel()
	const capBytes = 1 << 20 // mirrors the unexported maxResponseBytes
	const valid = `{"data":{"id":"sub_1","status":"active"}}`
	pad := func(prefix string, size int, fill byte) string {
		return prefix + strings.Repeat(string(fill), size-len(prefix))
	}
	errBody := `{"error":{"type":"request_error","code":"not_found"},"meta":{"request_id":"req_1"}}`
	for _, tc := range []struct {
		name     string
		status   int
		body     io.Reader
		wantOK   bool
		wantText string
		wantAPI  string // expected APIError code when non-empty
	}{
		{name: "2xx exactly at the cap", status: 200, body: strings.NewReader(pad(valid, capBytes, ' ')), wantOK: true},
		{name: "2xx one byte over with trailing garbage", status: 200, body: strings.NewReader(pad(valid, capBytes+1, 'x')), wantText: "paddle response too large"},
		{name: "2xx one byte over with trailing space", status: 200, body: strings.NewReader(pad(valid, capBytes+1, ' ')), wantText: "paddle response too large"},
		{name: "non-2xx oversized discards the metadata", status: 404, body: strings.NewReader(pad(errBody, capBytes+10, ' ')), wantAPI: ""},
		{name: "non-2xx truncated JSON discards the metadata", status: 404, body: strings.NewReader(errBody[:len(errBody)-10]), wantAPI: ""},
		{name: "non-2xx in-limit complete keeps the metadata", status: 404, body: strings.NewReader(errBody), wantAPI: "not_found"},
		{name: "non-2xx exactly at the cap keeps the metadata", status: 404, body: strings.NewReader(pad(errBody, capBytes, ' ')), wantAPI: "not_found"},
		{name: "non-2xx oversized garbage keeps the status", status: 500, body: strings.NewReader(strings.Repeat("x", capBytes+10)), wantAPI: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := paddle.New(paddle.Config{BaseURL: "http://paddle.example.test", APIKey: "k", Client: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: tc.status, Header: http.Header{}, Body: io.NopCloser(tc.body), Request: r}, nil
				}),
			}})
			sub, err := client.GetSubscription(context.Background(), "sub_1")
			var apiErr *paddle.APIError
			switch {
			case tc.wantOK:
				if err != nil || sub.ID != "sub_1" {
					t.Fatalf("GetSubscription = %+v, %v", sub, err)
				}
			case tc.wantText != "":
				if err == nil || err.Error() != tc.wantText || errors.As(err, &apiErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantText)
				}
				if !errors.Is(err, paddle.ErrInvalidResponse) || paddle.Classify(err) != paddle.OutcomeUnknown {
					t.Fatalf("error = %v, want ErrInvalidResponse with the unknown outcome", err)
				}
			default:
				if !errors.As(err, &apiErr) || apiErr.Status != tc.status || apiErr.Code != tc.wantAPI {
					t.Fatalf("error = %v, want APIError status %d code %q", err, tc.status, tc.wantAPI)
				}
				if tc.wantAPI == "" && (apiErr.Type != "" || apiErr.RequestID != "") {
					t.Fatalf("status-only error carries metadata: %+v", apiErr)
				}
				if tc.wantAPI != "" && (apiErr.Type != "request_error" || apiErr.RequestID != "req_1") {
					t.Fatalf("complete error lost metadata: %+v", apiErr)
				}
			}
		})
	}
}

// A 2xx answer without a usable entity matches ErrInvalidResponse without
// carrying the answer body, while the unknown outcome stays. Transport
// failures and error statuses do not match it.
func TestClientInvalidSuccessResponseMatchesSentinel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		status      int
		body        string
		wantInvalid bool
	}{
		{name: "null data", status: 200, body: `{"data":null}`, wantInvalid: true},
		{name: "missing data", status: 200, body: `{}`, wantInvalid: true},
		{name: "not JSON", status: 200, body: `secret-body`, wantInvalid: true},
		{name: "data of the wrong type", status: 200, body: `{"data":"secret-body"}`, wantInvalid: true},
		{name: "204 without a body", status: 204, wantInvalid: true},
		{name: "500 answer", status: 500, body: `{"data":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := paddle.New(paddle.Config{BaseURL: "http://paddle.example.test", APIKey: "k", Client: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: tc.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(tc.body)), Request: r}, nil
				}),
			}})
			_, err := client.CancelSubscription(context.Background(), "sub_1", paddle.EffectiveImmediately)
			if err == nil {
				t.Fatal("error = nil")
			}
			if got := errors.Is(err, paddle.ErrInvalidResponse); got != tc.wantInvalid {
				t.Fatalf("errors.Is(ErrInvalidResponse) = %v, want %v (%v)", got, tc.wantInvalid, err)
			}
			if paddle.Classify(err) != paddle.OutcomeUnknown {
				t.Fatalf("outcome = %v, want unknown", paddle.Classify(err))
			}
			if strings.Contains(err.Error(), "secret-body") {
				t.Fatalf("error text carries the body: %v", err)
			}
		})
	}
	t.Run("transport failure", func(t *testing.T) {
		client := paddle.New(paddle.Config{BaseURL: "http://paddle.example.test", APIKey: "k", Client: &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("connection reset") }),
		}})
		_, err := client.CancelSubscription(context.Background(), "sub_1", paddle.EffectiveImmediately)
		if err == nil || errors.Is(err, paddle.ErrInvalidResponse) {
			t.Fatalf("error = %v, want a transport failure that does not match ErrInvalidResponse", err)
		}
	})
}
