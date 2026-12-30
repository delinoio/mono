// SPDX-License-Identifier: FSL-1.1-ALv2

// Package paddletest is a fake Paddle Billing API for tests, and builders of
// signed webhook deliveries. The fake keeps subscriptions in memory, records
// every request and can be told to fail one-time charges and other calls.
package paddletest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
)

// APIKey is the API key that the fake accepts.
const APIKey = "pdl_test_api_key"

// CodeInvalidRequest is the error code of the answer to a request whose body
// cannot be read or is not a JSON object.
const CodeInvalidRequest = "invalid_request"

// Request is one recorded request.
type Request struct {
	Method string
	Path   string
	Body   map[string]any
}

// Failure makes a call fail with a Paddle error answer.
type Failure struct {
	Status int
	Code   string
	// Hang makes the fake wait for the client to give up instead of
	// answering, which a client sees as an unknown outcome.
	Hang bool
	// Truncate answers with the status and the first bytes of a body, then
	// breaks the connection, so a client fails while it reads the body.
	Truncate bool
}

// rawResponse is a verbatim answer that replaces the normal handling of a
// request.
type rawResponse struct {
	status int
	body   string
}

const (
	// renewalLockWindow is how long before the next renewal Paddle locks a
	// subscription for edits.
	renewalLockWindow = 30 * time.Minute
	// codeLockedRenewal is the Paddle error code of an edit to a subscription
	// that is locked for its renewal. The production client does not
	// distinguish it, so it lives here and not in the paddle package.
	codeLockedRenewal = "subscription_locked_renewal"
)

// Server is the fake Paddle API.
type Server struct {
	URL string

	now func() time.Time

	mu            sync.Mutex
	requests      []Request
	subscriptions map[string]*paddle.Subscription
	transactions  map[string]*paddle.Transaction
	chargeFailure *Failure
	failures      map[string]Failure
	raw           map[string]rawResponse
	seq           atomic.Int64

	// shutdown is closed when the test ends, before the HTTP server closes,
	// so that a handler that waits on a Hang rule returns.
	shutdown     chan struct{}
	shutdownOnce sync.Once
}

// New starts a fake Paddle API that stops when the test ends.
func New(t testing.TB) *Server {
	return newServer(t, time.Now)
}

func newServer(t testing.TB, now func() time.Time) *Server {
	t.Helper()
	s := &Server{
		now:           now,
		subscriptions: map[string]*paddle.Subscription{},
		transactions:  map[string]*paddle.Transaction{},
		failures:      map[string]Failure{},
		raw:           map[string]rawResponse{},
		shutdown:      make(chan struct{}),
	}
	srv := httptest.NewServer(http.HandlerFunc(s.serve))
	// httptest.Server.Close waits for active handlers and does not cancel
	// their request contexts. Release hanging handlers first, or a live
	// client would block the teardown.
	t.Cleanup(func() {
		s.shutdownOnce.Do(func() { close(s.shutdown) })
		srv.Close()
	})
	s.URL = srv.URL
	return s
}

// NewID returns a Paddle-style ID with prefix, such as `txn_...`.
func (s *Server) NewID(prefix string) string {
	return fmt.Sprintf("%s_%026d", prefix, s.seq.Add(1))
}

// SetSubscription stores a subscription as Paddle would return it.
func (s *Server) SetSubscription(sub paddle.Subscription) {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := cloneSubscription(sub)
	s.subscriptions[sub.ID] = &copied
}

// Subscription returns the stored subscription.
func (s *Server) Subscription(id string) (paddle.Subscription, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.subscriptions[id]
	if !ok {
		return paddle.Subscription{}, false
	}
	return cloneSubscription(*sub), true
}

// cloneSubscription returns a copy of sub that shares no pointer or map with
// it, so that a caller cannot change the stored state through a snapshot and
// the fake cannot change a snapshot that a caller holds.
func cloneSubscription(sub paddle.Subscription) paddle.Subscription {
	sub.CustomData = cloneJSONObject(sub.CustomData)
	if sub.CurrentBillingPeriod != nil {
		period := *sub.CurrentBillingPeriod
		sub.CurrentBillingPeriod = &period
	}
	if sub.NextBilledAt != nil {
		next := *sub.NextBilledAt
		sub.NextBilledAt = &next
	}
	if sub.ScheduledChange != nil {
		change := *sub.ScheduledChange
		if change.EffectiveAt != nil {
			effective := *change.EffectiveAt
			change.EffectiveAt = &effective
		}
		sub.ScheduledChange = &change
	}
	if sub.CanceledAt != nil {
		canceled := *sub.CanceledAt
		sub.CanceledAt = &canceled
	}
	return sub
}

// SetTransactionStatus changes the status of a transaction that the fake
// created, for example to `completed` to model a checkout that was paid.
func (s *Server) SetTransactionStatus(id, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if txn, ok := s.transactions[id]; ok {
		txn.Status = status
		txn.UpdatedAt = nextUpdateTime(s.now(), txn.CreatedAt, txn.UpdatedAt)
	}
}

// SetTransaction stores a transaction as Paddle would return it, for example
// the transaction behind a webhook delivery. The invoice route answers only
// for a stored transaction that is eligible for an invoice, see
// InvoiceEligible. A later call with the same ID replaces the transaction.
func (s *Server) SetTransaction(txn paddle.Transaction) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored := cloneTransaction(txn)
	s.transactions[txn.ID] = &stored
}

// InvoiceableTransaction returns a transaction that Paddle can produce an
// invoice for: an automatically collected transaction that is completed and
// has a nonzero total.
func InvoiceableTransaction(id string) paddle.Transaction {
	var txn paddle.Transaction
	txn.ID = id
	txn.Status = paddle.TransactionStatusCompleted
	txn.CollectionMode = paddle.CollectionModeAutomatic
	txn.Details.Totals.Total = "1000"
	return txn
}

// InvoiceEligible reports whether Paddle produces an invoice PDF for txn
// (https://developer.paddle.com/api-reference/transactions/get-invoice-pdf).
// An automatically collected transaction needs the status `completed`. A
// manually collected transaction needs the status `billed` or `completed`.
// Both need a total above zero. A transaction without a collection mode is
// automatically collected, which is the Paddle default.
func InvoiceEligible(txn paddle.Transaction) bool {
	switch txn.CollectionMode {
	case "", paddle.CollectionModeAutomatic:
		if txn.Status != paddle.TransactionStatusCompleted {
			return false
		}
	case collectionModeManual:
		if txn.Status != paddle.TransactionStatusBilled && txn.Status != paddle.TransactionStatusCompleted {
			return false
		}
	default:
		return false
	}
	total, err := strconv.ParseInt(txn.Details.Totals.Total, 10, 64)
	return err == nil && total > 0
}

// collectionModeManual makes Paddle send an invoice and wait for a payment.
const collectionModeManual = "manual"

// nextUpdateTime advances by at least one microsecond even when the wall
// clock repeats a reading or moves backward.
func nextUpdateTime(now time.Time, previous ...time.Time) time.Time {
	for _, timestamp := range previous {
		if minimum := timestamp.Add(time.Microsecond); minimum.After(now) {
			now = minimum
		}
	}
	return now.UTC()
}

// Transaction returns a snapshot of the stored transaction.
func (s *Server) Transaction(id string) (paddle.Transaction, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	txn, ok := s.transactions[id]
	if !ok {
		return paddle.Transaction{}, false
	}
	return cloneTransaction(*txn), true
}

// cloneTransaction returns a copy of txn that shares no slice, map or pointer
// with it, so that a caller cannot change the stored state through a seed
// value or a snapshot and the fake cannot change a value that a caller holds.
// It keeps a nil field nil and an empty field empty.
func cloneTransaction(txn paddle.Transaction) paddle.Transaction {
	txn.CustomData = cloneJSONObject(txn.CustomData)
	if txn.Items != nil {
		items := slices.Clone(txn.Items)
		for i := range items {
			items[i].Price.CustomData = cloneJSONObject(items[i].Price.CustomData)
		}
		txn.Items = items
	}
	if txn.Payments != nil {
		txn.Payments = slices.Clone(txn.Payments)
	}
	if txn.BillingPeriod != nil {
		period := *txn.BillingPeriod
		txn.BillingPeriod = &period
	}
	if txn.BilledAt != nil {
		billed := *txn.BilledAt
		txn.BilledAt = &billed
	}
	return txn
}

// FailCharges makes every following one-time charge fail with f; nil
// restores success. The fake stores a copy of *f, so a later change of the
// caller's value does not change the rule.
func (s *Server) FailCharges(f *Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f == nil {
		s.chargeFailure = nil
		return
	}
	snapshot := *f
	s.chargeFailure = &snapshot
}

// Fail makes requests matching key fail with f. Use `<method> <path prefix>`
// as the key, for example `POST /transactions`. Of the failure rules that
// match the request method, the longest matching literal path prefix wins.
// A nil failure removes the rule. The fake stores a copy of *f, so a later
// change of the caller's value does not change the rule.
func (s *Server) Fail(key string, f *Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f == nil {
		delete(s.failures, key)
		return
	}
	s.failures[key] = *f
}

// Respond returns the given status and verbatim body for requests matching key.
// Use `<method> <path prefix>` as the key, for example `POST /transactions`
// with `{"data":null}` as the body to exercise malformed success responses.
// Of the response rules that match the request method, the longest matching
// literal path prefix wins. A failure set with Fail or FailCharges takes
// precedence. A zero status removes the override.
func (s *Server) Respond(key string, status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if status == 0 {
		delete(s.raw, key)
		return
	}
	s.raw[key] = rawResponse{status: status, body: body}
}

// Requests returns snapshots of the recorded requests in order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshots := append([]Request(nil), s.requests...)
	for i := range snapshots {
		snapshots[i].Body = cloneJSONObject(snapshots[i].Body)
	}
	return snapshots
}

func cloneJSONObject(object map[string]any) map[string]any {
	cloned := maps.Clone(object)
	for key, value := range cloned {
		cloned[key] = cloneJSONValue(value)
	}
	return cloned
}

func cloneJSONValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		return cloneJSONObject(value)
	case []any:
		cloned := slices.Clone(value)
		for i, element := range cloned {
			cloned[i] = cloneJSONValue(element)
		}
		return cloned
	default:
		return cloneTypedContainer(value)
	}
}

// cloneTypedContainer copies a typed slice, array or map, such as a
// `[]string` or `map[string]string` that a test stored in custom data, so a
// snapshot shares no container storage with its source. It keeps the concrete
// type, a nil container nil and an empty container empty, and recurses into
// the elements. Pointers, structs and scalars stay as they are: the fake only
// stores JSON-like values.
func cloneTypedContainer(value any) any {
	original := reflect.ValueOf(value)
	switch original.Kind() {
	case reflect.Slice:
		if original.IsNil() {
			return value
		}
		cloned := reflect.MakeSlice(original.Type(), original.Len(), original.Len())
		for i := range original.Len() {
			cloned.Index(i).Set(cloneReflectElement(original.Index(i)))
		}
		return cloned.Interface()
	case reflect.Array:
		cloned := reflect.New(original.Type()).Elem()
		for i := range original.Len() {
			cloned.Index(i).Set(cloneReflectElement(original.Index(i)))
		}
		return cloned.Interface()
	case reflect.Map:
		if original.IsNil() {
			return value
		}
		cloned := reflect.MakeMapWithSize(original.Type(), original.Len())
		for iter := original.MapRange(); iter.Next(); {
			cloned.SetMapIndex(iter.Key(), cloneReflectElement(iter.Value()))
		}
		return cloned.Interface()
	default:
		return value
	}
}

// cloneReflectElement clones one element of a typed container and returns it
// as a value that is assignable to the element type.
func cloneReflectElement(element reflect.Value) reflect.Value {
	cloned := cloneJSONValue(element.Interface())
	if cloned == nil {
		return reflect.Zero(element.Type())
	}
	return reflect.ValueOf(cloned)
}

// Charges returns the recorded one-time charge requests.
func (s *Server) Charges() []Request {
	var out []Request
	for _, r := range s.Requests() {
		if isChargeRoute(r.Method, r.Path) {
			out = append(out, r)
		}
	}
	return out
}

// isChargeRoute reports whether the request is a one-time charge, which is
// exactly `POST /subscriptions/{id}/charge` with a non-empty ID that has no
// slash. The path is not trimmed, so a leading, doubled or trailing slash is
// not a charge route; Paddle does not serve such a path either, and the
// fake must not apply the charge failure or record a charge for it.
func isChargeRoute(method, path string) bool {
	if method != http.MethodPost {
		return false
	}
	rest, ok := strings.CutPrefix(path, "/subscriptions/")
	if !ok {
		return false
	}
	id, ok := strings.CutSuffix(rest, "/charge")
	return ok && id != "" && !strings.Contains(id, "/")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) writeError(w http.ResponseWriter, r *http.Request, f *Failure) {
	if f.Hang {
		select {
		case <-r.Context().Done():
		case <-s.shutdown:
		}
		return
	}
	if f.Truncate {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "1024")
		w.WriteHeader(f.Status)
		_, _ = w.Write([]byte("{"))
		w.(http.Flusher).Flush()
		// Aborting the handler closes the connection before the declared
		// length is written; net/http recovers this panic without a log.
		panic(http.ErrAbortHandler)
	}
	writeJSON(w, f.Status, map[string]any{
		"error": map[string]any{"type": "request_error", "code": f.Code, "detail": "fake failure"},
		"meta":  map[string]any{"request_id": "req_fake"},
	})
}

func longestMatchingRule[T any](rules map[string]T, requestMethod, path string) (T, bool) {
	var best T
	bestKeyLength := -1
	for key, rule := range rules {
		method, prefix, _ := strings.Cut(key, " ")
		// Matching keys share a method. Comparing key lengths also prefers
		// an explicit empty prefix over a bare method.
		if method == requestMethod && len(key) > bestKeyLength && strings.HasPrefix(path, prefix) {
			best = rule
			bestKeyLength = len(key)
		}
	}
	return best, bestKeyLength >= 0
}

// readJSONBody reads a request body that is empty or a JSON object. It
// returns an error when the body cannot be read completely, is not valid
// JSON or is the JSON value `null`, and never returns a partly read body.
func readJSONBody(r io.Reader) (map[string]any, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read request body: %w", err)
	}
	if len(raw) == 0 {
		return nil, nil
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, fmt.Errorf("decode request body: %w", err)
	}
	// Unmarshal accepts `null`, with or without surrounding whitespace, into
	// a map and leaves it nil, which a handler cannot tell from an empty
	// body. Paddle rejects it because a body must be an object.
	if body == nil {
		return nil, errors.New("decode request body: JSON null is not an object")
	}
	return body, nil
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	// An unreadable or malformed body is reported after the failure rules and
	// overrides, which keep precedence, and before any route changes state.
	body, bodyErr := readJSONBody(r.Body)
	s.mu.Lock()
	s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.Path, Body: body})
	if r.Header.Get("Authorization") != "Bearer "+APIKey || r.Header.Get("Paddle-Version") != "1" {
		s.mu.Unlock()
		s.writeError(w, r, &Failure{Status: http.StatusForbidden, Code: "forbidden"})
		return
	}
	// The rule is a copy, so writeError reads it without the lock.
	failure, hasFailure := longestMatchingRule(s.failures, r.Method, r.URL.Path)
	if !hasFailure && isChargeRoute(r.Method, r.URL.Path) && s.chargeFailure != nil {
		failure, hasFailure = *s.chargeFailure, true
	}
	var override rawResponse
	var hasOverride bool
	if !hasFailure {
		override, hasOverride = longestMatchingRule(s.raw, r.Method, r.URL.Path)
	}
	s.mu.Unlock()
	if hasFailure {
		s.writeError(w, r, &failure)
		return
	}
	if hasOverride {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(override.status)
		_, _ = io.WriteString(w, override.body)
		return
	}
	if bodyErr != nil {
		s.writeError(w, r, &Failure{Status: http.StatusBadRequest, Code: CodeInvalidRequest})
		return
	}

	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/transactions":
		now := s.now().UTC()
		mode, _ := body["collection_mode"].(string)
		txn := paddle.Transaction{ID: s.NewID("txn"), Status: paddle.TransactionStatusDraft, CollectionMode: mode, CreatedAt: now, UpdatedAt: now}
		if custom, ok := body["custom_data"].(map[string]any); ok {
			txn.CustomData = custom
		}
		// Status updates change only the stored copy.
		stored := txn
		s.mu.Lock()
		s.transactions[txn.ID] = &stored
		s.mu.Unlock()
		writeJSON(w, http.StatusCreated, map[string]any{"data": txn})
	case len(parts) == 3 && parts[0] == "transactions" && parts[2] == "invoice" && r.Method == http.MethodGet:
		s.serveInvoice(w, parts[1])
	case len(parts) == 2 && parts[0] == "transactions" && (r.Method == http.MethodGet || r.Method == http.MethodPatch):
		s.serveTransaction(w, r, parts[1], body)
	case len(parts) >= 2 && parts[0] == "subscriptions":
		s.serveSubscription(w, r, parts, body)
	default:
		s.writeError(w, r, &Failure{Status: http.StatusNotFound, Code: "not_found"})
	}
}

// serveInvoice answers with an invoice link only for a stored transaction
// that is eligible for an invoice. Paddle does not document the error for an
// ineligible transaction, so the fake answers `not_found` for it, like for an
// unknown ID; the client maps both to the same outcome.
func (s *Server) serveInvoice(w http.ResponseWriter, id string) {
	s.mu.Lock()
	txn, ok := s.transactions[id]
	eligible := ok && InvoiceEligible(*txn)
	s.mu.Unlock()
	if !eligible {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"type": "request_error", "code": paddle.CodeNotFound}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{
		"url": "https://paddle.example.test/invoices/" + id + ".pdf?token=secret",
	}})
}

// serveTransaction reads a transaction and applies a cancellation. Like
// Paddle it cancels a transaction that has not been paid and rejects the
// change of a transaction that is completed or canceled.
func (s *Server) serveTransaction(w http.ResponseWriter, r *http.Request, id string, body map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	txn, ok := s.transactions[id]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"type": "request_error", "code": paddle.CodeNotFound}})
		return
	}
	if r.Method == http.MethodPatch && body["status"] == paddle.TransactionStatusCanceled {
		switch txn.Status {
		case paddle.TransactionStatusDraft, paddle.TransactionStatusReady, paddle.TransactionStatusBilled, paddle.TransactionStatusPastDue:
			txn.Status = paddle.TransactionStatusCanceled
			txn.UpdatedAt = nextUpdateTime(s.now(), txn.CreatedAt, txn.UpdatedAt)
		default:
			writeJSON(w, http.StatusConflict, map[string]any{"error": map[string]any{"type": "request_error", "code": "transaction_immutable"}})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": txn})
}

func (s *Server) serveSubscription(w http.ResponseWriter, r *http.Request, parts []string, body map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.subscriptions[parts[1]]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"type": "request_error", "code": "not_found"}})
		return
	}
	now := s.now().UTC()
	switch {
	case len(parts) == 2 && r.Method == http.MethodGet:
	case len(parts) == 2 && r.Method == http.MethodPatch:
		if v, present := body["scheduled_change"]; present && v == nil {
			sub.ScheduledChange = nil
			sub.UpdatedAt = nextUpdateTime(now, sub.UpdatedAt)
		}
	case len(parts) == 3 && parts[2] == "cancel" && r.Method == http.MethodPost:
		// Paddle documents only the success answer of a cancellation. The
		// fake rejects the cancellation of a canceled subscription, the
		// stricter of the possible behaviors, so that a retry after a lost
		// confirmation has to read the subscription instead of repeating
		// the cancellation.
		if sub.Status == paddle.SubscriptionStatusCanceled {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"type": "request_error", "code": "subscription_update_when_canceled"}})
			return
		}
		// Paddle requires the timing of a cancellation. The fake rejects a
		// missing or unknown value instead of treating it as a scheduled
		// cancellation, so that a client that omits or changes the timing
		// fails its test.
		effectiveFrom, _ := body["effective_from"].(string)
		if effectiveFrom != string(paddle.EffectiveImmediately) && effectiveFrom != string(paddle.EffectiveNextBillingPeriod) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"type": "request_error", "code": "invalid_field"}})
			return
		}
		if effectiveFrom == string(paddle.EffectiveImmediately) {
			sub.Status = paddle.SubscriptionStatusCanceled
			sub.CanceledAt = &now
			sub.CurrentBillingPeriod = nil
			sub.ScheduledChange = nil
		} else {
			at := now.Add(30 * 24 * time.Hour)
			if sub.CurrentBillingPeriod != nil {
				at = sub.CurrentBillingPeriod.EndsAt
			}
			sub.ScheduledChange = &paddle.ScheduledChange{Action: "cancel", EffectiveAt: &at}
		}
		sub.UpdatedAt = nextUpdateTime(now, sub.UpdatedAt)
	case isChargeRoute(r.Method, r.URL.Path):
		if sub.Status == paddle.SubscriptionStatusPastDue {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"type": "request_error", "code": paddle.CodeUpdateWhenPastDue}})
			return
		}
		// Paddle locks a subscription for edits, charges included, when the
		// next renewal is less than 30 minutes away or already due but not
		// yet processed, and answers 409 subscription_locked_renewal
		// (https://developer.paddle.com/errors/subscriptions/subscription_locked_renewal/).
		// Paddle does not document the behavior at exactly 30 minutes, so
		// the fake treats that boundary as unlocked and tests do not rely
		// on it.
		if sub.NextBilledAt != nil && now.Add(renewalLockWindow).After(*sub.NextBilledAt) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": map[string]any{"type": "request_error", "code": codeLockedRenewal}})
			return
		}
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"type": "request_error", "code": "not_found"}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": sub})
}

// ChargeTopUpID returns the `top_up_id` custom data of a recorded charge.
func ChargeTopUpID(r Request) string {
	items, _ := r.Body["items"].([]any)
	if len(items) == 0 {
		return ""
	}
	item, _ := items[0].(map[string]any)
	price, _ := item["price"].(map[string]any)
	custom, _ := price["custom_data"].(map[string]any)
	id, _ := custom[paddle.CustomDataTopUpID].(string)
	return id
}

// ChargeAmountCents returns the unit price of a recorded charge.
func ChargeAmountCents(r Request) string {
	items, _ := r.Body["items"].([]any)
	if len(items) == 0 {
		return ""
	}
	item, _ := items[0].(map[string]any)
	price, _ := item["price"].(map[string]any)
	unit, _ := price["unit_price"].(map[string]any)
	amount, _ := unit["amount"].(string)
	return amount
}

// Event builds the JSON body of a webhook notification.
func Event(eventID, eventType string, occurredAt time.Time, data any) []byte {
	body, err := json.Marshal(map[string]any{
		"event_id":        eventID,
		"event_type":      eventType,
		"occurred_at":     occurredAt.UTC().Format(time.RFC3339Nano),
		"notification_id": "ntf_" + strings.TrimPrefix(eventID, "evt_"),
		"data":            data,
	})
	if err != nil {
		panic(err)
	}
	return body
}

// TransactionData is the data of a transaction event.
type TransactionData struct {
	ID             string
	SubscriptionID string
	Origin         string
	// BillingAccountID goes into the transaction custom data when set.
	BillingAccountID string
	// PriceID is the catalog price of the item (subscription payments).
	PriceID string
	// TopUpID goes into the custom data of the item price (one-time
	// charges).
	TopUpID       string
	SubtotalCents int64
	DiscountCents int64
	TaxCents      int64
	Currency      string
	PeriodEnd     time.Time
	Status        string
}

// Transaction returns the data object of a transaction event.
func Transaction(d TransactionData) map[string]any {
	if d.Currency == "" {
		d.Currency = "USD"
	}
	if d.Status == "" {
		d.Status = "completed"
	}
	priceID := d.PriceID
	if priceID == "" {
		priceID = "pri_nc_" + d.ID
	}
	price := map[string]any{"id": priceID, "product_id": "pro_fake"}
	if d.TopUpID != "" {
		price["custom_data"] = map[string]any{paddle.CustomDataTopUpID: d.TopUpID}
	}
	data := map[string]any{
		"id":            d.ID,
		"status":        d.Status,
		"origin":        d.Origin,
		"currency_code": d.Currency,
		"items":         []any{map[string]any{"price": price, "quantity": 1}},
		"details": map[string]any{"totals": map[string]any{
			"subtotal":      fmt.Sprint(d.SubtotalCents),
			"discount":      fmt.Sprint(d.DiscountCents),
			"tax":           fmt.Sprint(d.TaxCents),
			"total":         fmt.Sprint(d.SubtotalCents - d.DiscountCents + d.TaxCents),
			"currency_code": d.Currency,
		}},
		"created_at": time.Now().UTC(),
		"updated_at": time.Now().UTC(),
	}
	if d.SubscriptionID != "" {
		data["subscription_id"] = d.SubscriptionID
	}
	if d.BillingAccountID != "" {
		data["custom_data"] = map[string]any{paddle.CustomDataBillingAccountID: d.BillingAccountID}
	}
	if !d.PeriodEnd.IsZero() {
		data["billing_period"] = map[string]any{"starts_at": d.PeriodEnd.AddDate(0, -1, 0), "ends_at": d.PeriodEnd}
	}
	return data
}

// Adjustment returns the data object of an adjustment event.
func Adjustment(id, action, status, transactionID string, subtotalCents int64) map[string]any {
	return map[string]any{
		"id":             id,
		"action":         action,
		"status":         status,
		"transaction_id": transactionID,
		"currency_code":  "USD",
		"totals": map[string]any{
			"subtotal": fmt.Sprint(subtotalCents), "tax": "0", "total": fmt.Sprint(subtotalCents), "currency_code": "USD",
		},
	}
}
