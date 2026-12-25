// SPDX-License-Identifier: FSL-1.1-ALv2

package paddletest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
)

func TestOverlappingRules(t *testing.T) {
	const broadKey = "GET /transactions/"
	const invoicePath = "/transactions/txn_demo/invoice"
	const narrowKey = "GET " + invoicePath
	const siblingPath = "/transactions/txn_other/invoice"

	for _, order := range []struct {
		name string
		keys [2]string
	}{
		{"broad first", [2]string{broadKey, narrowKey}},
		{"narrow first", [2]string{narrowKey, broadKey}},
	} {
		t.Run(order.name, func(t *testing.T) {
			t.Run("Fail", func(t *testing.T) {
				fake := New(t)
				failures := map[string]*Failure{
					broadKey:  {Status: http.StatusServiceUnavailable, Code: "fixture_broad"},
					narrowKey: {Status: http.StatusTooManyRequests, Code: "fixture_specific"},
				}
				for _, key := range order.keys {
					fake.Fail(key, failures[key])
				}
				for range 32 {
					assertRuleResponse(t, fake, http.MethodGet, invoicePath, "", http.StatusTooManyRequests, failureBody("fixture_specific"))
				}
				assertRuleResponse(t, fake, http.MethodGet, invoicePath+"-suffix", "", http.StatusTooManyRequests, failureBody("fixture_specific"))
				assertRuleResponse(t, fake, http.MethodGet, siblingPath, "", http.StatusServiceUnavailable, failureBody("fixture_broad"))

				fake.Fail(narrowKey, &Failure{Status: http.StatusBadGateway, Code: "replacement"})
				assertRuleResponse(t, fake, http.MethodGet, invoicePath, "", http.StatusBadGateway, failureBody("replacement"))
				fake.Fail(narrowKey, nil)
				assertRuleResponse(t, fake, http.MethodGet, invoicePath, "", http.StatusServiceUnavailable, failureBody("fixture_broad"))
			})

			t.Run("Respond", func(t *testing.T) {
				fake := New(t)
				fake.SetTransaction(InvoiceableTransaction("txn_demo"))
				responses := map[string]rawResponse{
					broadKey:  {status: http.StatusOK, body: `{"rule":"broad"}`},
					narrowKey: {status: http.StatusAccepted, body: `{"rule":"specific"}`},
				}
				for _, key := range order.keys {
					response := responses[key]
					fake.Respond(key, response.status, response.body)
				}
				for range 32 {
					assertRuleResponse(t, fake, http.MethodGet, invoicePath, "", http.StatusAccepted, `{"rule":"specific"}`)
				}
				assertRuleResponse(t, fake, http.MethodGet, invoicePath+"-suffix", "", http.StatusAccepted, `{"rule":"specific"}`)
				assertRuleResponse(t, fake, http.MethodGet, siblingPath, "", http.StatusOK, `{"rule":"broad"}`)

				fake.Respond(narrowKey, http.StatusCreated, `{"rule":"replacement"}`)
				assertRuleResponse(t, fake, http.MethodGet, invoicePath, "", http.StatusCreated, `{"rule":"replacement"}`)
				fake.Respond(narrowKey, 0, "")
				assertRuleResponse(t, fake, http.MethodGet, invoicePath, "", http.StatusOK, `{"rule":"broad"}`)
				fake.Respond(broadKey, 0, "")
				assertRuleResponse(t, fake, http.MethodGet, invoicePath, "", http.StatusOK,
					"{\"data\":{\"url\":\"https://paddle.example.test/invoices/txn_demo.pdf?token=secret\"}}\n")
			})
		})
	}
}

// TestInvoiceEligibility checks that the invoice route answers like Paddle:
// only a stored transaction with an eligible status and a nonzero total gets
// a link, and an explicit rule still wins over the eligibility check.
func TestInvoiceEligibility(t *testing.T) {
	const id = "txn_demo"
	const path = "/transactions/" + id + "/invoice"
	const notFound = "{\"error\":{\"code\":\"not_found\",\"type\":\"request_error\"}}\n"
	const link = "{\"data\":{\"url\":\"https://paddle.example.test/invoices/txn_demo.pdf?token=secret\"}}\n"
	transaction := func(mode, status, total string) paddle.Transaction {
		txn := InvoiceableTransaction(id)
		txn.CollectionMode, txn.Status, txn.Details.Totals.Total = mode, status, total
		return txn
	}
	for _, tc := range []struct {
		name string
		txn  *paddle.Transaction
		want bool
	}{
		{name: "missing ID"},
		{name: "automatic completed", txn: ptr(transaction("automatic", "completed", "1000")), want: true},
		{name: "default mode completed", txn: ptr(transaction("", "completed", "1000")), want: true},
		{name: "manual billed", txn: ptr(transaction("manual", "billed", "1000")), want: true},
		{name: "manual completed", txn: ptr(transaction("manual", "completed", "1000")), want: true},
		{name: "automatic draft", txn: ptr(transaction("automatic", "draft", "1000"))},
		{name: "automatic ready", txn: ptr(transaction("automatic", "ready", "1000"))},
		{name: "automatic billed", txn: ptr(transaction("automatic", "billed", "1000"))},
		{name: "automatic canceled", txn: ptr(transaction("automatic", "canceled", "1000"))},
		{name: "manual draft", txn: ptr(transaction("manual", "draft", "1000"))},
		{name: "manual canceled", txn: ptr(transaction("manual", "canceled", "1000"))},
		{name: "unknown mode", txn: ptr(transaction("other", "completed", "1000"))},
		{name: "zero total", txn: ptr(transaction("automatic", "completed", "0"))},
		{name: "missing total", txn: ptr(transaction("automatic", "completed", ""))},
		{name: "unparsable total", txn: ptr(transaction("automatic", "completed", "free"))},
		{name: "negative total", txn: ptr(transaction("automatic", "completed", "-5"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := New(t)
			if tc.txn != nil {
				fake.SetTransaction(*tc.txn)
			}
			if tc.want {
				assertRuleResponse(t, fake, http.MethodGet, path, "", http.StatusOK, link)
			} else {
				assertRuleResponse(t, fake, http.MethodGet, path, "", http.StatusNotFound, notFound)
			}
			// Explicit rules keep precedence over the eligibility check.
			fake.Respond("GET "+path, http.StatusAccepted, `{"rule":"response"}`)
			assertRuleResponse(t, fake, http.MethodGet, path, "", http.StatusAccepted, `{"rule":"response"}`)
			fake.Respond("GET "+path, 0, "")
			fake.Fail("GET "+path, &Failure{Status: http.StatusServiceUnavailable, Code: "explicit_failure"})
			assertRuleResponse(t, fake, http.MethodGet, path, "", http.StatusServiceUnavailable, failureBody("explicit_failure"))
		})
	}

	t.Run("status change", func(t *testing.T) {
		fake := New(t)
		txn := transaction("automatic", "draft", "1000")
		fake.SetTransaction(txn)
		assertRuleResponse(t, fake, http.MethodGet, path, "", http.StatusNotFound, notFound)
		fake.SetTransactionStatus(id, paddle.TransactionStatusCompleted)
		assertRuleResponse(t, fake, http.MethodGet, path, "", http.StatusOK, link)
	})
}

func ptr[T any](v T) *T { return &v }

func TestRulePrecedenceAndRecording(t *testing.T) {
	const path = "/subscriptions/sub_demo/charge"
	const requestBody = `{"effective_from":"next_billing_period"}`
	fake := New(t)
	fake.SetSubscription(paddle.Subscription{ID: "sub_demo", Status: paddle.SubscriptionStatusActive})
	fake.Fail("POST /subscriptions/", &Failure{Status: http.StatusServiceUnavailable, Code: "explicit_failure"})
	fake.FailCharges(&Failure{Status: http.StatusTooManyRequests, Code: "charge_failure"})
	fake.Respond("POST "+path, http.StatusAccepted, `{"rule":"response"}`)

	assertRuleResponse(t, fake, http.MethodPost, path, requestBody, http.StatusServiceUnavailable, failureBody("explicit_failure"))
	assertRuleResponse(t, fake, http.MethodGet, path, "", http.StatusNotFound, "{\"error\":{\"code\":\"not_found\",\"type\":\"request_error\"}}\n")
	fake.Fail("POST /subscriptions/", nil)
	assertRuleResponse(t, fake, http.MethodPost, path, requestBody, http.StatusTooManyRequests, failureBody("charge_failure"))
	fake.FailCharges(nil)
	assertRuleResponse(t, fake, http.MethodPost, path, requestBody, http.StatusAccepted, `{"rule":"response"}`)

	post := Request{Method: http.MethodPost, Path: path, Body: map[string]any{"effective_from": "next_billing_period"}}
	want := []Request{post, {Method: http.MethodGet, Path: path}, post, post}
	if got := fake.Requests(); !reflect.DeepEqual(got, want) {
		t.Fatalf("recorded requests = %+v, want %+v", got, want)
	}
}

func assertRuleResponse(t *testing.T, fake *Server, method, path, requestBody string, wantStatus int, wantBody string) {
	t.Helper()
	status, body := sendRequest(t, fake, method, path, requestBody)
	if status != wantStatus || string(body) != wantBody {
		t.Fatalf("%s %s returned status %d and body %q, want %d and %q",
			method, path, status, body, wantStatus, wantBody)
	}
}

// requestTimeout bounds each request that sendRequest sends, from the first
// byte of the request to the last byte of the response body. A fake rule that
// hangs or stalls then fails the test with a diagnostic instead of blocking
// until the Go package timeout, so that the fake can still shut down.
const requestTimeout = 10 * time.Second

func sendRequest(t *testing.T, fake *Server, method, path, requestBody string) (int, []byte) {
	t.Helper()
	status, body, err := requestWithin(t.Context(), requestTimeout, fake, method, path, requestBody)
	if err != nil {
		t.Fatal(err)
	}
	return status, body
}

// requestWithin sends one request to the fake and reads the whole response
// body under a single deadline derived from parent. The deadline stays active
// through the body read, so it bounds both the response headers and the body.
// An error names the method, the path, the timeout and the underlying error.
func requestWithin(parent context.Context, timeout time.Duration, fake *Server, method, path, requestBody string) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, fake.URL+path, strings.NewReader(requestBody))
	if err != nil {
		return 0, nil, fmt.Errorf("%s %s: build request: %w", method, path, err)
	}
	request.Header.Set("Authorization", "Bearer "+APIKey)
	request.Header.Set("Paddle-Version", "1")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, nil, fmt.Errorf("%s %s did not return response headers within %s: %w", method, path, timeout, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return 0, nil, fmt.Errorf("%s %s did not return a complete body within %s (status %d): %w",
			method, path, timeout, response.StatusCode, err)
	}
	return response.StatusCode, body, nil
}

func failureBody(code string) string {
	return `{"error":{"code":"` + code + `","detail":"fake failure","type":"request_error"},"meta":{"request_id":"req_fake"}}` + "\n"
}

// pauseTimeout bounds each wait between a test and a paused POST.
const pauseTimeout = 5 * time.Second

// pausedWriter records a response and holds WriteHeader until release, which
// stops a handler after it sets the status and before it encodes the body.
type pausedWriter struct {
	*httptest.ResponseRecorder
	t        *testing.T
	paused   chan struct{}
	released chan struct{}
	release  func()
}

func newPausedWriter(t *testing.T) *pausedWriter {
	released := make(chan struct{})
	return &pausedWriter{
		ResponseRecorder: httptest.NewRecorder(),
		t:                t,
		paused:           make(chan struct{}),
		released:         released,
		release:          sync.OnceFunc(func() { close(released) }),
	}
}

func (w *pausedWriter) WriteHeader(status int) {
	w.ResponseRecorder.WriteHeader(status)
	close(w.paused)
	select {
	case <-w.released:
	case <-time.After(pauseTimeout):
		w.t.Error("paused writer was not released")
	}
}

func TestCreateTransactionKeepsDraftResponse(t *testing.T) {
	const id = "txn_00000000000000000000000001"
	for _, tc := range []struct {
		name   string
		status string
		update func(*testing.T, *Server)
	}{
		{
			name:   "setter",
			status: paddle.TransactionStatusCompleted,
			update: func(_ *testing.T, fake *Server) {
				fake.SetTransactionStatus(id, paddle.TransactionStatusCompleted)
			},
		},
		{
			name:   "cancel",
			status: paddle.TransactionStatusCanceled,
			update: func(t *testing.T, fake *Server) {
				response := httptest.NewRecorder()
				fake.serve(response, transactionRequest(http.MethodPatch, "/transactions/"+id, `{"status":"canceled"}`))
				if response.Code != http.StatusOK {
					t.Fatalf("PATCH status = %d, want %d", response.Code, http.StatusOK)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := New(t)
			request := transactionRequest(http.MethodPost, "/transactions",
				`{"collection_mode":"automatic","custom_data":{"billing_account_id":"acct_test"}}`)
			response := newPausedWriter(t)
			done := make(chan struct{})
			go func() {
				defer close(done)
				fake.serve(response, request)
			}()
			waitDone := func() {
				select {
				case <-done:
				case <-time.After(pauseTimeout):
					t.Error("POST did not finish")
				}
			}
			// Deferred calls run in reverse order, so a failure releases the
			// writer before it waits for the POST.
			defer waitDone()
			defer response.release()

			// The handler has published the transaction and has not encoded it
			// yet, so the whole update happens before the response body.
			select {
			case <-response.paused:
			case <-done:
				t.Fatalf("POST finished without pausing, status = %d", response.Code)
			case <-time.After(pauseTimeout):
				t.Fatal("POST did not reach WriteHeader")
			}
			tc.update(t, fake)
			updated, ok := fake.Transaction(id)
			if !ok || updated.Status != tc.status || !updated.UpdatedAt.After(updated.CreatedAt) {
				t.Fatalf("transaction before encoding = %+v, found = %t, want %s with a newer update time", updated, ok, tc.status)
			}
			if response.Body.Len() != 0 {
				t.Fatalf("POST encoded %q before release", response.Body)
			}
			response.release()
			waitDone()

			if response.Code != http.StatusCreated {
				t.Fatalf("POST status = %d, want %d", response.Code, http.StatusCreated)
			}
			var body struct {
				Data paddle.Transaction `json:"data"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			created := body.Data
			if created.ID != id || created.Status != paddle.TransactionStatusDraft ||
				created.CollectionMode != "automatic" || len(created.CustomData) != 1 ||
				created.CustomData[paddle.CustomDataBillingAccountID] != "acct_test" {
				t.Fatalf("POST returned unexpected transaction: %+v", created)
			}
			if created.CreatedAt.IsZero() || !created.UpdatedAt.Equal(created.CreatedAt) {
				t.Fatalf("POST timestamps = %v and %v, want equal nonzero times", created.CreatedAt, created.UpdatedAt)
			}

			stored, ok := fake.Transaction(id)
			if !ok || stored.Status != tc.status || !stored.CreatedAt.Equal(created.CreatedAt) ||
				!stored.UpdatedAt.After(created.UpdatedAt) {
				t.Fatalf("stored transaction = %+v, found = %t, want %s with a newer update time", stored, ok, tc.status)
			}
		})
	}
}

func TestTransactionUpdatesAdvanceWithFixedClock(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 27, 8, 15, 48, 0, time.UTC)
	fake := newServer(t, func() time.Time { return now })
	created := transactionResponse(t, fake, http.MethodPost, "/transactions", `{}`, http.StatusCreated)
	if !created.CreatedAt.Equal(now) || !created.UpdatedAt.Equal(now) {
		t.Fatalf("creation timestamps = %v and %v, want %v", created.CreatedAt, created.UpdatedAt, now)
	}

	fake.SetTransactionStatus(created.ID, paddle.TransactionStatusReady)
	updated, ok := fake.Transaction(created.ID)
	if !ok || !updated.UpdatedAt.Equal(now.Add(time.Microsecond)) {
		t.Errorf("stored transaction update = %v, found = %t, want one microsecond after creation", updated.UpdatedAt, ok)
	}

	canceled := transactionResponse(t, fake, http.MethodPatch, "/transactions/"+created.ID, `{"status":"canceled"}`, http.StatusOK)
	if !canceled.UpdatedAt.Equal(now.Add(2 * time.Microsecond)) {
		t.Errorf("canceled transaction update = %v, want two microseconds after creation", canceled.UpdatedAt)
	}
}

func TestSubscriptionUpdatesAdvanceWithFixedClock(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 27, 8, 15, 48, 0, time.UTC)
	fake := newServer(t, func() time.Time { return now })
	client := paddle.New(paddle.Config{BaseURL: fake.URL, APIKey: APIKey})
	const id = "sub_fixed_clock"
	fake.SetSubscription(paddle.Subscription{ID: id, Status: paddle.SubscriptionStatusActive, UpdatedAt: now,
		CurrentBillingPeriod: &paddle.Period{StartsAt: now, EndsAt: now.AddDate(0, 1, 0)}})

	scheduled, err := client.CancelSubscription(t.Context(), id, paddle.EffectiveNextBillingPeriod)
	if err != nil || !scheduled.UpdatedAt.Equal(now.Add(time.Microsecond)) {
		t.Errorf("scheduled cancellation update = %v, error = %v, want one microsecond after seeding", scheduled.UpdatedAt, err)
	}

	cleared, err := client.RemoveScheduledChange(t.Context(), id)
	if err != nil || !cleared.UpdatedAt.Equal(now.Add(2*time.Microsecond)) {
		t.Errorf("cleared cancellation update = %v, error = %v, want two microseconds after seeding", cleared.UpdatedAt, err)
	}

	canceled, err := client.CancelSubscription(t.Context(), id, paddle.EffectiveImmediately)
	if err != nil || !canceled.UpdatedAt.Equal(now.Add(3*time.Microsecond)) {
		t.Errorf("immediate cancellation update = %v, error = %v, want three microseconds after seeding", canceled.UpdatedAt, err)
	}
}

func TestChargeRejectsLockedRenewal(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 27, 8, 15, 48, 0, time.UTC)
	at := func(d time.Duration) *time.Time {
		next := now.Add(d)
		return &next
	}
	const path = "/subscriptions/sub_locked/charge"
	lockedBody := "{\"error\":{\"code\":\"subscription_locked_renewal\",\"type\":\"request_error\"}}\n"
	pastDueBody := "{\"error\":{\"code\":\"subscription_update_when_past_due\",\"type\":\"request_error\"}}\n"
	for _, timing := range []paddle.EffectiveFrom{paddle.EffectiveImmediately, paddle.EffectiveNextBillingPeriod} {
		requestBody := `{"effective_from":"` + string(timing) + `","items":[]}`
		for _, tc := range []struct {
			name       string
			status     string
			nextBilled *time.Time
			wantStatus int
			wantBody   string
		}{
			{"29 minutes before renewal", paddle.SubscriptionStatusActive, at(29 * time.Minute), http.StatusConflict, lockedBody},
			{"renewal already due", paddle.SubscriptionStatusActive, at(-time.Minute), http.StatusConflict, lockedBody},
			{"31 minutes before renewal", paddle.SubscriptionStatusActive, at(31 * time.Minute), http.StatusOK, ""},
			{"no renewal date", paddle.SubscriptionStatusActive, nil, http.StatusOK, ""},
			{"past due inside the window", paddle.SubscriptionStatusPastDue, at(29 * time.Minute), http.StatusBadRequest, pastDueBody},
		} {
			t.Run(string(timing)+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				fake := newServer(t, func() time.Time { return now })
				fake.SetSubscription(paddle.Subscription{ID: "sub_locked", Status: tc.status, NextBilledAt: tc.nextBilled})
				status, body := sendRequest(t, fake, http.MethodPost, path, requestBody)
				if status != tc.wantStatus {
					t.Fatalf("charge status = %d, body %q, want %d", status, body, tc.wantStatus)
				}
				if tc.wantBody != "" && string(body) != tc.wantBody {
					t.Errorf("charge body = %q, want %q", body, tc.wantBody)
				}
			})
		}
	}
}

func TestCancelRejectsMissingOrUnknownTiming(t *testing.T) {
	t.Parallel()

	const path = "/subscriptions/sub_timing/cancel"
	for name, requestBody := range map[string]string{
		"missing":   `{}`,
		"empty":     `{"effective_from":""}`,
		"unknown":   `{"effective_from":"next_month"}`,
		"not text":  `{"effective_from":1}`,
		"wrong key": `{"effective_at":"next_billing_period"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := New(t)
			fake.SetSubscription(paddle.Subscription{ID: "sub_timing", Status: paddle.SubscriptionStatusActive})
			assertRuleResponse(t, fake, http.MethodPost, path, requestBody, http.StatusBadRequest,
				"{\"error\":{\"code\":\"invalid_field\",\"type\":\"request_error\"}}\n")
		})
	}
}

func transactionRequest(method, path, body string) *http.Request {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+APIKey)
	request.Header.Set("Paddle-Version", "1")
	return request
}

func TestTransactionSnapshotIsolation(t *testing.T) {
	const createBody = `{"collection_mode":"automatic","custom_data":{"items":[{"marker":"original"},[42.5]],"active":true,"optional":null,"empty_object":{},"empty_array":[]}}`
	wantCustomData := map[string]any{
		"items":        []any{map[string]any{"marker": "original"}, []any{42.5}},
		"active":       true,
		"optional":     nil,
		"empty_object": map[string]any{},
		"empty_array":  []any{},
	}

	for _, source := range []string{"Requests", "Transaction"} {
		t.Run(source, func(t *testing.T) {
			fake := New(t)
			created := transactionResponse(t, fake, http.MethodPost, "/transactions", createBody, http.StatusCreated)
			if created.ID != "txn_00000000000000000000000001" || created.Status != paddle.TransactionStatusDraft {
				t.Fatalf("created transaction = %q with status %q, want first transaction in draft", created.ID, created.Status)
			}

			var customData map[string]any
			switch source {
			case "Requests":
				request := fake.Requests()[0]
				request.Body["added"] = true
				customData = request.Body["custom_data"].(map[string]any)
			case "Transaction":
				transaction, ok := fake.Transaction(created.ID)
				if !ok {
					t.Fatal("created transaction not found")
				}
				customData = transaction.CustomData
			}
			customData["added"] = true
			items := customData["items"].([]any)
			items[0].(map[string]any)["marker"] = "edited"
			items[1].([]any)[0] = 0.0
			items[0] = nil

			path := "/transactions/" + created.ID
			fetched := transactionResponse(t, fake, http.MethodGet, path, "", http.StatusOK)
			if !reflect.DeepEqual(fetched.CustomData, wantCustomData) {
				t.Errorf("GET custom data = %#v, want %#v", fetched.CustomData, wantCustomData)
			}
			stored, ok := fake.Transaction(created.ID)
			if !ok || !reflect.DeepEqual(stored.CustomData, wantCustomData) {
				t.Errorf("stored custom data = %#v, found = %t, want %#v", stored.CustomData, ok, wantCustomData)
			}
			wantRequests := []Request{
				{Method: http.MethodPost, Path: "/transactions", Body: map[string]any{
					"collection_mode": "automatic",
					"custom_data":     wantCustomData,
				}},
				{Method: http.MethodGet, Path: path},
			}
			if got := fake.Requests(); !reflect.DeepEqual(got, wantRequests) {
				t.Errorf("recorded requests = %#v, want %#v", got, wantRequests)
			}
		})
	}

	fake := New(t)
	created := transactionResponse(t, fake, http.MethodPost, "/transactions", `{}`, http.StatusCreated)
	if stored, ok := fake.Transaction(created.ID); !ok || stored.CustomData != nil {
		t.Errorf("stored custom data = %#v, found = %t, want nil with the transaction present", stored.CustomData, ok)
	}
	if _, ok := fake.Transaction("missing"); ok {
		t.Error("missing transaction reported as present")
	}
}

func TestTransactionSeedAndSnapshotIsolation(t *testing.T) {
	start := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	newSeed := func() paddle.Transaction {
		billed := start.Add(time.Hour)
		return paddle.Transaction{
			ID:         "txn_seeded",
			Status:     paddle.TransactionStatusCompleted,
			CustomData: map[string]any{"nested": map[string]any{"list": []any{"original"}}},
			Items: []paddle.TransactionItem{
				{Price: paddle.Price{ID: "pri_one", CustomData: map[string]any{"top_up_id": "one", "nested": []any{"a"}}}, Quantity: 1},
				{Price: paddle.Price{ID: "pri_two"}, Quantity: 2},
			},
			Payments:      json.RawMessage(`[{"status":"captured"}]`),
			BillingPeriod: &paddle.Period{StartsAt: start, EndsAt: start.AddDate(0, 1, 0)},
			BilledAt:      &billed,
		}
	}
	want := newSeed()

	// mutate edits every mutable field of txn in place.
	mutate := func(txn *paddle.Transaction) {
		txn.CustomData["nested"].(map[string]any)["list"].([]any)[0] = "edited"
		txn.CustomData["added"] = true
		txn.Items[0].Price.CustomData["top_up_id"] = "edited"
		txn.Items[0].Price.CustomData["nested"].([]any)[0] = "edited"
		txn.Items[0].Price.CustomData["added"] = true
		txn.Items[0].Quantity = 99
		txn.Items[1].Price.ID = "edited"
		txn.Items[1] = paddle.TransactionItem{}
		txn.Payments[len(txn.Payments)-2] = 'X'
		txn.BillingPeriod.StartsAt = start.AddDate(1, 0, 0)
		*txn.BilledAt = start.AddDate(1, 0, 0)
	}

	assertUnchanged := func(t *testing.T, fake *Server) {
		t.Helper()
		first, ok := fake.Transaction("txn_seeded")
		if !ok || !reflect.DeepEqual(first, want) {
			t.Errorf("snapshot = %#v, found = %t, want %#v", first, ok, want)
		}
		second, _ := fake.Transaction("txn_seeded")
		if !reflect.DeepEqual(second, want) {
			t.Errorf("second snapshot = %#v, want %#v", second, want)
		}
		fetched := transactionResponse(t, fake, http.MethodGet, "/transactions/txn_seeded", "", http.StatusOK)
		if !reflect.DeepEqual(fetched, want) {
			t.Errorf("GET response = %#v, want %#v", fetched, want)
		}
	}

	t.Run("Seed", func(t *testing.T) {
		fake := New(t)
		seed := newSeed()
		fake.SetTransaction(seed)
		mutate(&seed)
		assertUnchanged(t, fake)
	})

	t.Run("Snapshot", func(t *testing.T) {
		fake := New(t)
		fake.SetTransaction(newSeed())
		snapshot, ok := fake.Transaction("txn_seeded")
		if !ok {
			t.Fatal("seeded transaction not found")
		}
		mutate(&snapshot)
		assertUnchanged(t, fake)
	})

	t.Run("Empty optional fields", func(t *testing.T) {
		fake := New(t)
		seed := paddle.Transaction{ID: "txn_empty", Payments: json.RawMessage{}, Items: []paddle.TransactionItem{}}
		fake.SetTransaction(seed)
		got, _ := fake.Transaction("txn_empty")
		if got.Items == nil || len(got.Items) != 0 || got.Payments == nil || len(got.Payments) != 0 {
			t.Errorf("empty items = %#v and payments = %#v, want both empty and not nil", got.Items, got.Payments)
		}
		if got.CustomData != nil || got.BillingPeriod != nil || got.BilledAt != nil {
			t.Errorf("optional fields = %#v, %#v, %#v, want nil", got.CustomData, got.BillingPeriod, got.BilledAt)
		}

		fake.SetTransaction(paddle.Transaction{ID: "txn_nil"})
		got, _ = fake.Transaction("txn_nil")
		if !reflect.DeepEqual(got, paddle.Transaction{ID: "txn_nil"}) {
			t.Errorf("transaction without optional fields = %#v, want only the ID", got)
		}
	})

	t.Run("Replacement", func(t *testing.T) {
		fake := New(t)
		fake.SetTransaction(newSeed())
		replacement := paddle.Transaction{ID: "txn_seeded", Status: paddle.TransactionStatusCanceled}
		fake.SetTransaction(replacement)
		if got, _ := fake.Transaction("txn_seeded"); !reflect.DeepEqual(got, replacement) {
			t.Errorf("replaced transaction = %#v, want %#v", got, replacement)
		}
	})
}

func TestChargeSnapshotIsolation(t *testing.T) {
	const path = "/subscriptions/sub_test/charge"
	fake := New(t)
	fake.SetSubscription(paddle.Subscription{ID: "sub_test", Status: paddle.SubscriptionStatusActive})
	for _, topUpID := range []string{"first", "second"} {
		body := `{"items":[{"price":{"custom_data":{"top_up_id":"` + topUpID + `"}}}]}`
		if status, _ := sendRequest(t, fake, http.MethodPost, path, body); status != http.StatusOK {
			t.Fatalf("POST %s returned status %d, want %d", path, status, http.StatusOK)
		}
	}
	if status, _ := sendRequest(t, fake, http.MethodGet, path, ""); status != http.StatusNotFound {
		t.Fatalf("GET %s returned status %d, want %d", path, status, http.StatusNotFound)
	}

	charges := fake.Charges()
	if len(charges) != 2 {
		t.Fatalf("recorded %d charges, want 2", len(charges))
	}
	items := charges[0].Body["items"].([]any)
	price := items[0].(map[string]any)["price"].(map[string]any)
	price["custom_data"].(map[string]any)[paddle.CustomDataTopUpID] = "edited-from-charges"

	history := fake.Requests()
	items = history[1].Body["items"].([]any)
	items[0] = nil
	history = fake.Requests()
	charges = fake.Charges()
	for i, wantID := range []string{"first", "second"} {
		if got := ChargeTopUpID(history[i]); got != wantID {
			t.Errorf("top-up ID in fresh history at index %d = %q, want %q", i, got, wantID)
		}
		if got := ChargeTopUpID(charges[i]); got != wantID {
			t.Errorf("top-up ID in fresh charges at index %d = %q, want %q", i, got, wantID)
		}
	}
}

func TestSnapshotPreservesTypedNilJSONContainers(t *testing.T) {
	customData := map[string]any{
		"nil_map":   map[string]any(nil),
		"nil_slice": []any(nil),
	}
	fake := &Server{
		requests:     []Request{{Body: customData}},
		transactions: map[string]*paddle.Transaction{"txn_test": {CustomData: customData}},
	}
	if got := fake.Requests()[0].Body; !reflect.DeepEqual(got, customData) {
		t.Errorf("request body = %#v, want %#v", got, customData)
	}
	if got, _ := fake.Transaction("txn_test"); !reflect.DeepEqual(got.CustomData, customData) {
		t.Errorf("stored custom data = %#v, want %#v", got.CustomData, customData)
	}
}

func transactionResponse(t *testing.T, fake *Server, method, path, requestBody string, wantStatus int) paddle.Transaction {
	t.Helper()
	status, body := sendRequest(t, fake, method, path, requestBody)
	if status != wantStatus {
		t.Fatalf("%s %s returned status %d and body %q, want status %d", method, path, status, body, wantStatus)
	}
	var envelope struct {
		Data paddle.Transaction `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data
}

func TestSubscriptionSnapshotIsolation(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newSeed := func() paddle.Subscription {
		next := start.AddDate(0, 1, 0)
		canceled := start.AddDate(0, 0, 3)
		effective := next
		return paddle.Subscription{
			ID:                   "sub_test",
			Status:               paddle.SubscriptionStatusActive,
			CustomData:           map[string]any{"items": []any{map[string]any{"marker": "original"}}, "plan": "pro"},
			CurrentBillingPeriod: &paddle.Period{StartsAt: start, EndsAt: next},
			NextBilledAt:         &next,
			ScheduledChange:      &paddle.ScheduledChange{Action: "cancel", EffectiveAt: &effective},
			CanceledAt:           &canceled,
		}
	}
	want := newSeed()

	mutate := func(sub *paddle.Subscription) {
		sub.CustomData["plan"] = "edited"
		sub.CustomData["items"].([]any)[0].(map[string]any)["marker"] = "edited"
		sub.CurrentBillingPeriod.EndsAt = start
		*sub.NextBilledAt = start
		sub.ScheduledChange.Action = "edited"
		*sub.ScheduledChange.EffectiveAt = start
		*sub.CanceledAt = start
	}

	t.Run("seed", func(t *testing.T) {
		fake := New(t)
		seed := newSeed()
		fake.SetSubscription(seed)
		mutate(&seed)
		if got, ok := fake.Subscription("sub_test"); !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("stored subscription = %#v, found = %t, want %#v", got, ok, want)
		}
	})

	t.Run("returned snapshot", func(t *testing.T) {
		fake := New(t)
		fake.SetSubscription(newSeed())
		first, ok := fake.Subscription("sub_test")
		if !ok {
			t.Fatal("subscription not found")
		}
		mutate(&first)
		second, ok := fake.Subscription("sub_test")
		if !ok || !reflect.DeepEqual(second, want) {
			t.Errorf("stored subscription = %#v, found = %t, want %#v", second, ok, want)
		}
		if reflect.DeepEqual(first, second) {
			t.Error("mutated snapshot still equals the stored subscription")
		}
		request := transactionRequest(http.MethodGet, "/subscriptions/sub_test", "")
		recorder := httptest.NewRecorder()
		fake.serve(recorder, request)
		var response struct {
			Data paddle.Subscription `json:"data"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("decode response %q: %v", recorder.Body.String(), err)
		}
		if !reflect.DeepEqual(response.Data, want) {
			t.Errorf("GET subscription = %#v, want %#v", response.Data, want)
		}
	})

	t.Run("operations still update state", func(t *testing.T) {
		fake := New(t)
		fake.SetSubscription(newSeed())
		request := transactionRequest(http.MethodPatch, "/subscriptions/sub_test", `{"scheduled_change":null}`)
		fake.serve(httptest.NewRecorder(), request)
		got, ok := fake.Subscription("sub_test")
		if !ok || got.ScheduledChange != nil {
			t.Errorf("scheduled change after PATCH = %#v, found = %t, want nil", got.ScheduledChange, ok)
		}
		if got.CurrentBillingPeriod == nil || !got.CurrentBillingPeriod.EndsAt.Equal(want.CurrentBillingPeriod.EndsAt) {
			t.Errorf("billing period = %#v, want unchanged", got.CurrentBillingPeriod)
		}
	})
}

type namedTags []string

func TestSubscriptionSnapshotIsolatesTypedContainers(t *testing.T) {
	newSeed := func() paddle.Subscription {
		return paddle.Subscription{
			ID: "sub_typed",
			CustomData: map[string]any{
				"tags":        []string{"initial"},
				"named":       namedTags{"initial"},
				"labels":      map[string]string{"env": "initial"},
				"nested":      map[string][]string{"list": {"initial"}},
				"mixed":       []any{[]string{"initial"}, map[string]string{"env": "initial"}},
				"array":       [2]string{"initial", "kept"},
				"nil_slice":   []string(nil),
				"nil_map":     map[string]string(nil),
				"empty_slice": []string{},
				"empty_map":   map[string]string{},
			},
		}
	}
	want := newSeed()

	mutate := func(sub *paddle.Subscription) {
		sub.CustomData["tags"].([]string)[0] = "edited"
		sub.CustomData["named"].(namedTags)[0] = "edited"
		sub.CustomData["labels"].(map[string]string)["env"] = "edited"
		sub.CustomData["nested"].(map[string][]string)["list"][0] = "edited"
		sub.CustomData["mixed"].([]any)[0].([]string)[0] = "edited"
		sub.CustomData["mixed"].([]any)[1].(map[string]string)["env"] = "edited"
		array := sub.CustomData["array"].([2]string)
		array[0] = "edited"
		sub.CustomData["array"] = array
	}

	assertStored := func(t *testing.T, fake *Server) {
		t.Helper()
		got, ok := fake.Subscription("sub_typed")
		if !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("stored subscription = %#v, found = %t, want %#v", got, ok, want)
		}
	}

	t.Run("seed", func(t *testing.T) {
		fake := New(t)
		seed := newSeed()
		fake.SetSubscription(seed)
		mutate(&seed)
		assertStored(t, fake)
	})

	t.Run("returned snapshot", func(t *testing.T) {
		fake := New(t)
		fake.SetSubscription(newSeed())
		first, ok := fake.Subscription("sub_typed")
		if !ok {
			t.Fatal("subscription not found")
		}
		mutate(&first)
		assertStored(t, fake)
		if reflect.DeepEqual(first, want) {
			t.Error("mutated snapshot still equals the stored subscription")
		}
	})

	t.Run("snapshot keeps concrete types and nil-ness", func(t *testing.T) {
		fake := New(t)
		fake.SetSubscription(newSeed())
		got, _ := fake.Subscription("sub_typed")
		if tags, ok := got.CustomData["tags"].([]string); !ok || len(tags) != 1 {
			t.Errorf("tags = %#v, want []string with one element", got.CustomData["tags"])
		}
		if _, ok := got.CustomData["named"].(namedTags); !ok {
			t.Errorf("named = %#v, want namedTags", got.CustomData["named"])
		}
		if slice, ok := got.CustomData["nil_slice"].([]string); !ok || slice != nil {
			t.Errorf("nil_slice = %#v, want a nil []string", got.CustomData["nil_slice"])
		}
		if object, ok := got.CustomData["nil_map"].(map[string]string); !ok || object != nil {
			t.Errorf("nil_map = %#v, want a nil map[string]string", got.CustomData["nil_map"])
		}
		if slice, ok := got.CustomData["empty_slice"].([]string); !ok || slice == nil || len(slice) != 0 {
			t.Errorf("empty_slice = %#v, want a non-nil empty []string", got.CustomData["empty_slice"])
		}
		if object, ok := got.CustomData["empty_map"].(map[string]string); !ok || object == nil || len(object) != 0 {
			t.Errorf("empty_map = %#v, want a non-nil empty map[string]string", got.CustomData["empty_map"])
		}
	})

	t.Run("GET is isolated and encodes nil as null and empty as empty", func(t *testing.T) {
		fake := New(t)
		seed := newSeed()
		fake.SetSubscription(seed)
		mutate(&seed)
		recorder := httptest.NewRecorder()
		fake.serve(recorder, transactionRequest(http.MethodGet, "/subscriptions/sub_typed", ""))
		var response struct {
			Data struct {
				CustomData map[string]json.RawMessage `json:"custom_data"`
			} `json:"data"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("decode response %q: %v", recorder.Body.String(), err)
		}
		wantJSON := map[string]string{
			"tags":        `["initial"]`,
			"named":       `["initial"]`,
			"labels":      `{"env":"initial"}`,
			"nested":      `{"list":["initial"]}`,
			"mixed":       `[["initial"],{"env":"initial"}]`,
			"array":       `["initial","kept"]`,
			"nil_slice":   `null`,
			"nil_map":     `null`,
			"empty_slice": `[]`,
			"empty_map":   `{}`,
		}
		for key, wantValue := range wantJSON {
			if got := string(response.Data.CustomData[key]); got != wantValue {
				t.Errorf("GET custom_data[%q] = %s, want %s", key, got, wantValue)
			}
		}
	})

	t.Run("SetSubscription replaces state", func(t *testing.T) {
		fake := New(t)
		fake.SetSubscription(newSeed())
		fake.SetSubscription(paddle.Subscription{ID: "sub_typed", CustomData: map[string]any{"tags": []string{"replaced"}}})
		got, ok := fake.Subscription("sub_typed")
		if !ok || !reflect.DeepEqual(got.CustomData, map[string]any{"tags": []string{"replaced"}}) {
			t.Errorf("custom data after replace = %#v, found = %t, want the replacement", got.CustomData, ok)
		}
	})
}

// cleanupRecorder lets a test run the cleanup of a fake while the test is
// still running.
type cleanupRecorder struct {
	testing.TB
	cleanups []func()
}

func (c *cleanupRecorder) Cleanup(f func()) { c.cleanups = append(c.cleanups, f) }

func (c *cleanupRecorder) runCleanups() {
	for _, f := range slices.Backward(c.cleanups) {
		f()
	}
}

func TestShutdownReleasesHangRules(t *testing.T) {
	const path = "/subscriptions/sub_hang/charge"
	recorder := &cleanupRecorder{TB: t}
	fake := newServer(recorder, time.Now)
	t.Cleanup(recorder.runCleanups) // Runs the cleanup again if the test fails early; it is idempotent.
	fake.SetSubscription(paddle.Subscription{ID: "sub_hang", Status: paddle.SubscriptionStatusActive})
	fake.FailCharges(&Failure{Hang: true})

	// The caller context stays live for the whole test, so only the shutdown
	// of the fake can release the handler.
	clientDone := make(chan error, 1)
	go func() {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, fake.URL+path, strings.NewReader("{}"))
		if err != nil {
			clientDone <- err
			return
		}
		request.Header.Set("Authorization", "Bearer "+APIKey)
		request.Header.Set("Paddle-Version", "1")
		response, err := http.DefaultClient.Do(request)
		if err == nil {
			response.Body.Close()
		}
		clientDone <- err
	}()

	deadline := time.Now().Add(10 * time.Second)
	for len(fake.Charges()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("hanging request never reached the fake")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case err := <-clientDone:
		t.Fatalf("hanging request finished before shutdown with error %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	closed := make(chan struct{})
	go func() {
		recorder.runCleanups()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("cleanup did not return while a hanging request was active")
	}
	if t.Context().Err() != nil {
		t.Fatal("test context ended before the assertion")
	}
	select {
	case <-clientDone:
	case <-time.After(10 * time.Second):
		t.Fatal("hanging client did not return after shutdown")
	}
}

func TestChargeRouteMatching(t *testing.T) {
	const chargeFailureCode = "charge_failure"
	fake := New(t)
	fake.SetSubscription(paddle.Subscription{ID: "sub_demo", Status: paddle.SubscriptionStatusActive})
	fake.FailCharges(&Failure{Status: http.StatusTooManyRequests, Code: chargeFailureCode})

	assertRuleResponse(t, fake, http.MethodPost, "/subscriptions/sub_demo/charge", "{}", http.StatusTooManyRequests, failureBody(chargeFailureCode))
	if got := len(fake.Charges()); got != 1 {
		t.Fatalf("recorded %d charges after a real charge, want 1", got)
	}

	malformedPaths := []string{
		"/subscriptions/sub_demo/other/charge",
		"/subscriptions/x/y/charge",
		"/transactions/x/charge",
		"/foo/bar/charge",
		"/subscriptions//charge",
		"/charge",
		// A slash that Trim would have dropped must not make a charge.
		"/subscriptions/sub_demo/charge/",
		"//subscriptions/sub_demo/charge",
		"/subscriptions/sub_demo/charge//",
		"//subscriptions/sub_demo/charge/",
	}
	for _, path := range malformedPaths {
		status, body := sendRequest(t, fake, http.MethodPost, path, "{}")
		if status != http.StatusNotFound {
			t.Errorf("POST %s returned status %d and body %q, want %d without the charge failure", path, status, body, http.StatusNotFound)
		}
	}
	if got := len(fake.Charges()); got != 1 {
		t.Errorf("recorded %d charges after unrelated routes, want 1", got)
	}
	// Requests still records the malformed paths, which only Charges drops.
	if got, want := len(fake.Requests()), 1+len(malformedPaths); got != want {
		t.Errorf("recorded %d requests, want %d", got, want)
	}
	if status, _ := sendRequest(t, fake, http.MethodGet, "/subscriptions/sub_demo/charge", ""); status != http.StatusNotFound {
		t.Errorf("GET charge route returned status %d, want %d", status, http.StatusNotFound)
	}
	if got := len(fake.Charges()); got != 1 {
		t.Errorf("recorded %d charges after a GET, want 1", got)
	}
}

// TestChargeRouteNeedsExactPath checks that a path with a slash that is
// trimmed in other routes is neither charged nor failed, with and without a
// charge failure, while the canonical path keeps its behavior.
func TestChargeRouteNeedsExactPath(t *testing.T) {
	t.Parallel()
	const canonical = "/subscriptions/sub_demo/charge"
	extraSlashPaths := []string{canonical + "/", "/" + canonical, canonical + "//"}

	for _, withFailure := range []bool{false, true} {
		name := "no charge failure"
		if withFailure {
			name = "charge failure"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := New(t)
			fake.SetSubscription(paddle.Subscription{ID: "sub_demo", Status: paddle.SubscriptionStatusActive})
			if withFailure {
				fake.FailCharges(&Failure{Status: http.StatusTooManyRequests, Code: "charge_failure"})
			}
			for _, path := range extraSlashPaths {
				status, body := sendRequest(t, fake, http.MethodPost, path, "{}")
				if status != http.StatusNotFound {
					t.Errorf("POST %s returned status %d and body %q, want %d", path, status, body, http.StatusNotFound)
				}
			}
			if got := len(fake.Charges()); got != 0 {
				t.Errorf("recorded %d charges for extra-slash paths, want 0", got)
			}
			if got, want := len(fake.Requests()), len(extraSlashPaths); got != want {
				t.Errorf("recorded %d requests, want %d", got, want)
			}

			wantStatus, wantBody := http.StatusOK, ""
			if withFailure {
				wantStatus, wantBody = http.StatusTooManyRequests, failureBody("charge_failure")
			}
			status, body := sendRequest(t, fake, http.MethodPost, canonical, "{}")
			if status != wantStatus || (wantBody != "" && string(body) != wantBody) {
				t.Errorf("POST %s returned status %d and body %q, want %d", canonical, status, body, wantStatus)
			}
			if got := len(fake.Charges()); got != 1 {
				t.Errorf("recorded %d charges after the canonical charge, want 1", got)
			}
		})
	}
}

func TestRequestBodyValidation(t *testing.T) {
	t.Parallel()
	const validBody = `{"collection_mode":"manual","custom_data":{"k":"v"}}`
	readFailure := errors.New("connection reset")

	t.Run("malformed JSON creates nothing", func(t *testing.T) {
		t.Parallel()
		for _, body := range []string{`{"collection_mode":`, `not json`, `[1,2]`, `{"a":1} trailing`} {
			fake := New(t)
			assertRuleResponse(t, fake, http.MethodPost, "/transactions", body, http.StatusBadRequest, failureBody(CodeInvalidRequest))
			assertNoTransaction(t, fake)
		}
	})

	t.Run("JSON null creates nothing", func(t *testing.T) {
		t.Parallel()
		for _, body := range []string{`null`, ` null `, "\n\tnull\r\n"} {
			fake := New(t)
			assertRuleResponse(t, fake, http.MethodPost, "/transactions", body, http.StatusBadRequest, failureBody(CodeInvalidRequest))
			assertNoTransaction(t, fake)
		}
	})

	t.Run("JSON null leaves a subscription unchanged", func(t *testing.T) {
		t.Parallel()
		fake := New(t)
		seed := paddle.Subscription{ID: "sub_null", Status: paddle.SubscriptionStatusActive}
		fake.SetSubscription(seed)
		for _, request := range []struct{ method, path string }{
			{http.MethodPost, "/subscriptions/sub_null/cancel"},
			{http.MethodPatch, "/subscriptions/sub_null"},
		} {
			for _, body := range []string{`null`, ` null `} {
				assertRuleResponse(t, fake, request.method, request.path, body, http.StatusBadRequest, failureBody(CodeInvalidRequest))
			}
		}
		got, ok := fake.Subscription("sub_null")
		if !ok || !reflect.DeepEqual(got, seed) {
			t.Errorf("subscription = %+v, found = %t, want unchanged %+v", got, ok, seed)
		}
		assertNoTransaction(t, fake)
	})

	t.Run("JSON object bodies still work", func(t *testing.T) {
		t.Parallel()
		fake := New(t)
		fake.SetSubscription(paddle.Subscription{ID: "sub_ok", Status: paddle.SubscriptionStatusActive})
		if status, body := sendRequest(t, fake, http.MethodPost, "/subscriptions/sub_ok/cancel", `{"effective_from":"immediately"}`); status != http.StatusOK {
			t.Errorf("cancel returned status %d and body %q, want %d", status, body, http.StatusOK)
		}
		if got, ok := fake.Subscription("sub_ok"); !ok || got.Status != paddle.SubscriptionStatusCanceled {
			t.Errorf("subscription = %+v, found = %t, want canceled", got, ok)
		}
		transactionResponse(t, fake, http.MethodPost, "/transactions", `{}`, http.StatusCreated)
		transactionResponse(t, fake, http.MethodPost, "/transactions", "", http.StatusCreated)
	})

	t.Run("read error creates nothing even when the bytes read are valid JSON", func(t *testing.T) {
		t.Parallel()
		fake := New(t)
		body := io.MultiReader(strings.NewReader(validBody), iotest.ErrReader(readFailure))
		request := httptest.NewRequest(http.MethodPost, "/transactions", body)
		request.Header.Set("Authorization", "Bearer "+APIKey)
		request.Header.Set("Paddle-Version", "1")
		recorder := httptest.NewRecorder()
		fake.serve(recorder, request)
		if recorder.Code != http.StatusBadRequest || recorder.Body.String() != failureBody(CodeInvalidRequest) {
			t.Fatalf("read error answered status %d and body %q, want %d and %q",
				recorder.Code, recorder.Body.String(), http.StatusBadRequest, failureBody(CodeInvalidRequest))
		}
		assertNoTransaction(t, fake)
	})

	t.Run("valid JSON creates the draft", func(t *testing.T) {
		t.Parallel()
		fake := New(t)
		txn := transactionResponse(t, fake, http.MethodPost, "/transactions", validBody, http.StatusCreated)
		stored, ok := fake.Transaction(txn.ID)
		if !ok || stored.CollectionMode != "manual" || stored.CustomData["k"] != "v" {
			t.Fatalf("stored transaction = %+v, found %v, want the draft from the request body", stored, ok)
		}
		if want := fake.NewID("txn"); want != "txn_00000000000000000000000002" {
			t.Fatalf("next ID = %q, want the second ID after one creation", want)
		}
	})

	t.Run("empty body still works", func(t *testing.T) {
		t.Parallel()
		fake := New(t)
		transactionResponse(t, fake, http.MethodPost, "/transactions", "", http.StatusCreated)
	})

	t.Run("failure rules and overrides win over the body check", func(t *testing.T) {
		t.Parallel()
		fake := New(t)
		fake.Fail("POST /transactions", &Failure{Status: http.StatusServiceUnavailable, Code: "explicit_failure"})
		assertRuleResponse(t, fake, http.MethodPost, "/transactions", "{", http.StatusServiceUnavailable, failureBody("explicit_failure"))
		assertRuleResponse(t, fake, http.MethodPost, "/transactions", " null ", http.StatusServiceUnavailable, failureBody("explicit_failure"))
		fake.Fail("POST /transactions", nil)
		fake.Respond("POST /transactions", http.StatusAccepted, `{"rule":"response"}`)
		assertRuleResponse(t, fake, http.MethodPost, "/transactions", "{", http.StatusAccepted, `{"rule":"response"}`)
		assertRuleResponse(t, fake, http.MethodPost, "/transactions", "null", http.StatusAccepted, `{"rule":"response"}`)
		fake.Respond("POST /transactions", 0, "")
		assertRuleResponse(t, fake, http.MethodPost, "/transactions", "{", http.StatusBadRequest, failureBody(CodeInvalidRequest))
		assertRuleResponse(t, fake, http.MethodPost, "/transactions", "null", http.StatusBadRequest, failureBody(CodeInvalidRequest))
		assertNoTransaction(t, fake)
	})
}

// assertNoTransaction checks that no request created a transaction and that
// no request consumed an ID: the next ID is the first one.
func assertNoTransaction(t *testing.T, fake *Server) {
	t.Helper()
	fake.mu.Lock()
	count := len(fake.transactions)
	fake.mu.Unlock()
	if count != 0 {
		t.Errorf("fake stored %d transactions, want 0", count)
	}
	if got, want := fake.NewID("txn"), "txn_00000000000000000000000001"; got != want {
		t.Errorf("next ID = %q, want %q because no ID was allocated", got, want)
	}
}

func TestFailureRulesAreSnapshots(t *testing.T) {
	t.Parallel()
	fake := New(t)
	fake.SetSubscription(paddle.Subscription{ID: "sub_demo", Status: paddle.SubscriptionStatusActive})
	shared := &Failure{Status: http.StatusServiceUnavailable, Code: "registered"}
	fake.Fail("POST /transactions", shared)
	fake.FailCharges(shared)

	// Editing the caller's value must change neither rule.
	shared.Status = http.StatusTeapot
	shared.Code = "edited"
	shared.Hang = true
	shared.Truncate = true

	const chargePath = "/subscriptions/sub_demo/charge"
	assertRuleResponse(t, fake, http.MethodPost, "/transactions", "{}", http.StatusServiceUnavailable, failureBody("registered"))
	assertRuleResponse(t, fake, http.MethodPost, chargePath, "{}", http.StatusServiceUnavailable, failureBody("registered"))

	// Replacing one rule leaves the other in place.
	fake.Fail("POST /transactions", &Failure{Status: http.StatusBadGateway, Code: "replaced"})
	assertRuleResponse(t, fake, http.MethodPost, "/transactions", "{}", http.StatusBadGateway, failureBody("replaced"))
	assertRuleResponse(t, fake, http.MethodPost, chargePath, "{}", http.StatusServiceUnavailable, failureBody("registered"))

	// Removal still works.
	fake.Fail("POST /transactions", nil)
	fake.FailCharges(nil)
	transactionResponse(t, fake, http.MethodPost, "/transactions", "{}", http.StatusCreated)
	if status, body := sendRequest(t, fake, http.MethodPost, chargePath, "{}"); status != http.StatusOK {
		t.Errorf("charge after removal returned status %d and body %q, want %d", status, body, http.StatusOK)
	}
}

// TestFailureRuleSnapshotRegressionTimesOut shows that the request deadline
// turns the regression that TestFailureRulesAreSnapshots detects into a local
// timeout. The fake copies a rule, so each control simulates a setter that
// kept the caller's pointer by storing the edited (hanging) rule directly,
// one setter at a time. Each subtest ends with the fake's own cleanup, so a
// subtest that returns has also finished the teardown.
func TestFailureRuleSnapshotRegressionTimesOut(t *testing.T) {
	t.Parallel()
	const timeout = 200 * time.Millisecond
	hang := Failure{Status: http.StatusServiceUnavailable, Code: "registered", Hang: true}
	for _, tc := range []struct {
		name   string
		method string
		path   string
		retain func(*Server)
	}{
		{
			name:   "Fail retains pointer",
			method: http.MethodPost,
			path:   "/transactions",
			retain: func(fake *Server) {
				fake.mu.Lock()
				defer fake.mu.Unlock()
				fake.failures["POST /transactions"] = hang
			},
		},
		{
			name:   "FailCharges retains pointer",
			method: http.MethodPost,
			path:   "/subscriptions/sub_demo/charge",
			retain: func(fake *Server) {
				fake.mu.Lock()
				defer fake.mu.Unlock()
				rule := hang
				fake.chargeFailure = &rule
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var fake *Server
			// The inner subtest owns the fake, so its cleanup runs before
			// t.Run returns and proves that the hung handler was released.
			t.Run("request", func(t *testing.T) {
				fake = New(t)
				fake.SetSubscription(paddle.Subscription{ID: "sub_demo", Status: paddle.SubscriptionStatusActive})
				tc.retain(fake)

				started := time.Now()
				_, _, err := requestWithin(t.Context(), timeout, fake, tc.method, tc.path, "{}")
				if err == nil {
					t.Fatalf("%s %s returned a response, want a timeout", tc.method, tc.path)
				}
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("error = %v, want it to wrap %v", err, context.DeadlineExceeded)
				}
				for _, want := range []string{tc.method, tc.path, timeout.String()} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error = %q, want it to contain %q", err, want)
					}
				}
				if elapsed := time.Since(started); elapsed > requestTimeout/2 {
					t.Errorf("request took %s, want about %s", elapsed, timeout)
				}
			})
			select {
			case <-fake.shutdown:
			default:
				t.Error("fake teardown did not run after the request timed out")
			}
		})
	}
}

func TestFailureEditDuringRequestsHasNoRace(t *testing.T) {
	t.Parallel()
	fake := New(t)
	shared := &Failure{Status: http.StatusServiceUnavailable, Code: "registered"}
	fake.Fail("POST /transactions", shared)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 50 {
			shared.Status = http.StatusTeapot + i
		}
	}()
	for range 50 {
		if status, _ := sendRequest(t, fake, http.MethodPost, "/transactions", "{}"); status != http.StatusServiceUnavailable {
			t.Errorf("status = %d, want %d", status, http.StatusServiceUnavailable)
		}
	}
	<-done
}
