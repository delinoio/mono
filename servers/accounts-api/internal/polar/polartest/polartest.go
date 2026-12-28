// SPDX-License-Identifier: FSL-1.1-ALv2

// Package polartest is a fake Polar API for tests, and builders of signed
// webhook deliveries. The fake keeps customer members, checkouts, subscriptions and
// orders in memory, records every request and can be told to fail charges and
// other calls. Its answers follow the behavior of the Polar sandbox.
package polartest

import (
	"encoding/base64"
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

	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
)

// AccessToken is the access token that the fake accepts.
const AccessToken = "polar_oat_test"

// Error names of the fake that the production client does not distinguish.
const (
	// CodeInvalidRequest answers a request whose body cannot be read or is not
	// a JSON object.
	CodeInvalidRequest = "RequestValidationError"
	// CodeValidation answers a request with a value that Polar rejects.
	CodeValidation = "PolarRequestValidationError"
)

// Request is one recorded request.
type Request struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

// Failure makes a call fail with a Polar error answer.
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

// checkoutExpiry is the expiry of the checkouts that the fake creates. The
// tests have their own clocks, so the fake never lets a checkout expire by
// itself; use SetCheckout for an expired one.
var checkoutExpiry = time.Date(9000, 1, 1, 0, 0, 0, 0, time.UTC)

// Server is the fake Polar API.
type Server struct {
	URL string

	now func() time.Time

	mu            sync.Mutex
	requests      []Request
	customers     map[string]polar.Customer          // by external ID
	members       map[string]map[string]polar.Member // customer ID, then member ID
	checkouts     map[string]polar.Checkout
	subscriptions map[string]*polar.Subscription
	orders        map[string]*polar.Order
	charges       map[string]map[string]any // create bodies of draft orders
	invoices      map[string]bool
	chargeFailure *Failure
	failures      map[string]Failure
	raw           map[string]rawResponse
	seq           atomic.Int64

	// shutdown is closed when the test ends, before the HTTP server closes,
	// so that a handler that waits on a Hang rule returns.
	shutdown     chan struct{}
	shutdownOnce sync.Once
}

// New starts a fake Polar API that stops when the test ends.
func New(t testing.TB) *Server {
	return newServer(t, time.Now)
}

func newServer(t testing.TB, now func() time.Time) *Server {
	t.Helper()
	s := &Server{
		now:           now,
		customers:     map[string]polar.Customer{},
		members:       map[string]map[string]polar.Member{},
		checkouts:     map[string]polar.Checkout{},
		subscriptions: map[string]*polar.Subscription{},
		orders:        map[string]*polar.Order{},
		charges:       map[string]map[string]any{},
		invoices:      map[string]bool{},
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

// NewID returns a new Polar ID, which is a UUID. Later IDs sort after earlier
// ones.
func (s *Server) NewID() string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012x", 0x1000+s.seq.Add(1))
}

// Customer returns the customer with the external ID.
func (s *Server) Customer(externalID string) (polar.Customer, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	customer, ok := s.customers[externalID]
	return customer, ok
}

// SetCheckout stores a checkout as Polar would return it.
func (s *Server) SetCheckout(checkout polar.Checkout) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkouts[checkout.ID] = checkout
}

// SetCheckoutStatus changes the status of a checkout that the fake created,
// for example to `succeeded` to model a checkout that was paid.
func (s *Server) SetCheckoutStatus(id string, status polar.CheckoutStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if checkout, ok := s.checkouts[id]; ok {
		checkout.Status = status
		s.checkouts[id] = checkout
	}
}

// Checkout returns the stored checkout.
func (s *Server) Checkout(id string) (polar.Checkout, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	checkout, ok := s.checkouts[id]
	return checkout, ok
}

// SetSubscription stores a subscription as Polar would return it.
func (s *Server) SetSubscription(sub polar.Subscription) {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := cloneSubscription(sub)
	s.subscriptions[sub.ID] = &copied
}

// Subscription returns the stored subscription.
func (s *Server) Subscription(id string) (polar.Subscription, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.subscriptions[id]
	if !ok {
		return polar.Subscription{}, false
	}
	return cloneSubscription(*sub), true
}

// SetOrder stores an order as Polar would return it, for example the order
// behind a webhook delivery. The invoice routes answer only for a stored order
// that is paid.
func (s *Server) SetOrder(order polar.Order) {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := cloneOrder(order)
	s.orders[order.ID] = &copied
}

// Order returns the stored order.
func (s *Server) Order(id string) (polar.Order, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	order, ok := s.orders[id]
	if !ok {
		return polar.Order{}, false
	}
	return cloneOrder(*order), true
}

func cloneTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	copied := *t
	return &copied
}

// cloneSubscription returns a copy of sub that shares no pointer or map with
// it, so that a caller cannot change the stored state through a snapshot and
// the fake cannot change a snapshot that a caller holds.
func cloneSubscription(sub polar.Subscription) polar.Subscription {
	sub.Metadata = cloneJSONObject(sub.Metadata)
	sub.CurrentPeriodEnd = cloneTime(sub.CurrentPeriodEnd)
	sub.EndsAt = cloneTime(sub.EndsAt)
	sub.EndedAt = cloneTime(sub.EndedAt)
	sub.PastDueAt = cloneTime(sub.PastDueAt)
	sub.ModifiedAt = cloneTime(sub.ModifiedAt)
	return sub
}

// cloneOrder is cloneSubscription for an order.
func cloneOrder(order polar.Order) polar.Order {
	order.Metadata = cloneJSONObject(order.Metadata)
	order.ModifiedAt = cloneTime(order.ModifiedAt)
	if order.NetAmount != nil {
		net := *order.NetAmount
		order.NetAmount = &net
	}
	if order.Subscription != nil {
		sub := cloneSubscription(*order.Subscription)
		order.Subscription = &sub
	}
	return order
}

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

// FailCharges makes every following charge of a draft order fail with f; nil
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
// as the key, for example `POST /v1/checkouts`. Of the failure rules that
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
// Use `<method> <path prefix>` as the key, for example `POST /v1/checkouts`
// with `null` as the body to exercise malformed success responses.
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

// Charges returns the recorded charges of draft orders in order. The body of a
// charge is the body of the request that created its order.
func (s *Server) Charges() []Request {
	var out []Request
	for _, r := range s.Requests() {
		id, ok := chargeRoute(r.Method, r.Path)
		if !ok {
			continue
		}
		s.mu.Lock()
		r.Body = cloneJSONObject(s.charges[id])
		s.mu.Unlock()
		out = append(out, r)
	}
	return out
}

// chargeRoute returns the order ID of a request that charges a draft order,
// which is exactly `POST /v1/orders/{id}/finalize`.
func chargeRoute(method, path string) (id string, ok bool) {
	if method != http.MethodPost {
		return "", false
	}
	rest, ok := strings.CutPrefix(path, "/v1/orders/")
	if !ok {
		return "", false
	}
	id, ok = strings.CutSuffix(rest, "/finalize")
	return id, ok && id != "" && !strings.Contains(id, "/")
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
	writeFailure(w, f.Status, f.Code)
}

func writeFailure(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]any{"error": code, "detail": "fake failure"})
}

func writeNotFound(w http.ResponseWriter) {
	writeFailure(w, http.StatusNotFound, polar.CodeNotFound)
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
	// body. Polar rejects it because a body must be an object.
	if body == nil {
		return nil, errors.New("decode request body: JSON null is not an object")
	}
	return body, nil
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	authorized := r.Header.Get("Authorization") == "Bearer "+AccessToken && r.Header.Get("Polar-Version") == "2026-10"
	// An unreadable or malformed body is reported after the failure rules and
	// overrides, which keep precedence, and before any route changes state.
	body, bodyErr := readJSONBody(r.Body)
	_, isCharge := chargeRoute(r.Method, r.URL.Path)
	s.mu.Lock()
	s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: body})
	if !authorized {
		// The history has the rejected request, but no failure rule or route
		// sees it.
		s.mu.Unlock()
		s.writeError(w, r, &Failure{Status: http.StatusUnauthorized, Code: "Unauthorized"})
		return
	}
	// The rule is a copy, so writeError reads it without the lock.
	failure, hasFailure := longestMatchingRule(s.failures, r.Method, r.URL.Path)
	if !hasFailure && isCharge && s.chargeFailure != nil {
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
		s.writeError(w, r, &Failure{Status: http.StatusUnprocessableEntity, Code: CodeInvalidRequest})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	path, ok := strings.CutPrefix(r.URL.Path, "/v1/")
	if !ok {
		writeNotFound(w)
		return
	}
	parts := strings.Split(strings.TrimSuffix(path, "/"), "/")
	switch {
	case len(parts) >= 3 && parts[0] == "customers" && parts[2] == "members":
		s.serveCustomerMembers(w, r, parts[1], parts[3:], body)
	case parts[0] == "customers":
		s.serveCustomer(w, r.Method, parts, body)
	case parts[0] == "checkouts":
		s.serveCheckout(w, r.Method, parts, body)
	case parts[0] == "subscriptions" && len(parts) == 2:
		s.serveSubscription(w, r.Method, parts[1], body)
	case parts[0] == "orders":
		s.serveOrder(w, r.Method, parts, body)
	case path == "customer-sessions/" && r.Method == http.MethodPost:
		writeJSON(w, http.StatusCreated, map[string]any{
			"token":               "polar_cst_secret",
			"customer_portal_url": "https://polar.example.test/delino/portal?customer_session_token=polar_cst_secret",
		})
	default:
		writeNotFound(w)
	}
}

func (s *Server) serveCustomer(w http.ResponseWriter, method string, parts []string, body map[string]any) {
	if len(parts) == 1 && method == http.MethodPost {
		externalID, _ := body["external_id"].(string)
		owner, _ := body["owner"].(map[string]any)
		email, _ := owner["email"].(string)
		// An individual customer needs an email that is unique in the
		// organization, so accounts-api must create a team customer.
		if _, exists := s.customers[externalID]; exists || externalID == "" || email == "" || body["type"] != "team" {
			writeFailure(w, http.StatusUnprocessableEntity, CodeValidation)
			return
		}
		customer := polar.Customer{ID: s.NewID(), ExternalID: externalID}
		s.customers[externalID] = customer
		s.members[customer.ID] = make(map[string]polar.Member)
		s.addCustomerMember(customer.ID, email, polar.MemberRoleOwner)
		writeJSON(w, http.StatusCreated, customer)
		return
	}
	if len(parts) != 3 || parts[1] != "external" {
		writeNotFound(w)
		return
	}
	customer, ok := s.customers[parts[2]]
	switch {
	case !ok:
		writeNotFound(w)
	case method == http.MethodGet:
		writeJSON(w, http.StatusOK, customer)
	case method == http.MethodDelete:
		delete(s.customers, parts[2])
		delete(s.members, customer.ID)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeNotFound(w)
	}
}

func (s *Server) serveCheckout(w http.ResponseWriter, method string, parts []string, body map[string]any) {
	switch {
	case len(parts) == 1 && method == http.MethodPost:
		customerID, _ := body["customer_id"].(string)
		id := s.NewID()
		checkout := polar.Checkout{
			ID: id, Status: polar.CheckoutStatusOpen, CustomerID: customerID, ExpiresAt: checkoutExpiry,
			URL: "https://polar.example.test/checkout/polar_c_" + id,
		}
		s.checkouts[id] = checkout
		writeJSON(w, http.StatusCreated, checkout)
	case len(parts) == 2 && method == http.MethodGet:
		checkout, ok := s.checkouts[parts[1]]
		if !ok {
			writeNotFound(w)
			return
		}
		writeJSON(w, http.StatusOK, checkout)
	default:
		writeNotFound(w)
	}
}

// serveSubscription reads, schedules and cancels. Like Polar it rejects a
// second cancellation with the status 403.
func (s *Server) serveSubscription(w http.ResponseWriter, method, id string, body map[string]any) {
	sub, ok := s.subscriptions[id]
	if !ok {
		writeNotFound(w)
		return
	}
	now := s.now().UTC()
	modified := func() {
		at := nextUpdateTime(now, sub.UpdateTime())
		sub.ModifiedAt = &at
	}
	switch method {
	case http.MethodGet:
	case http.MethodPatch:
		cancel, present := body["cancel_at_period_end"].(bool)
		if !present {
			writeFailure(w, http.StatusUnprocessableEntity, CodeValidation)
			return
		}
		if sub.Status == polar.SubscriptionStatusCanceled || (cancel && sub.CancelAtPeriodEnd) {
			writeFailure(w, http.StatusForbidden, polar.CodeAlreadyCanceled)
			return
		}
		sub.CancelAtPeriodEnd = cancel
		sub.EndsAt = nil
		if cancel {
			sub.EndsAt = cloneTime(sub.CurrentPeriodEnd)
		}
		modified()
	case http.MethodDelete:
		if sub.Status == polar.SubscriptionStatusCanceled {
			writeFailure(w, http.StatusForbidden, polar.CodeAlreadyCanceled)
			return
		}
		sub.Status = polar.SubscriptionStatusCanceled
		sub.CancelAtPeriodEnd = false
		sub.EndedAt, sub.EndsAt = &now, &now
		modified()
	default:
		writeNotFound(w)
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

func (s *Server) serveOrder(w http.ResponseWriter, method string, parts []string, body map[string]any) {
	if len(parts) == 1 && method == http.MethodPost {
		amount, _ := body["amount"].(float64)
		net := int64(amount)
		order := &polar.Order{
			ID: s.NewID(), Status: polar.OrderStatusDraft, BillingReason: polar.BillingReasonPurchase,
			NetAmount: &net, CreatedAt: s.now().UTC(),
		}
		order.Currency, _ = body["currency"].(string)
		order.CustomerID, _ = body["customer_id"].(string)
		order.ProductID, _ = body["product_id"].(string)
		order.Metadata, _ = body["metadata"].(map[string]any)
		if order.CustomerID == "" || order.ProductID == "" || net <= 0 {
			writeFailure(w, http.StatusUnprocessableEntity, CodeValidation)
			return
		}
		s.orders[order.ID] = order
		s.charges[order.ID] = body
		writeJSON(w, http.StatusCreated, order)
		return
	}
	if len(parts) < 2 {
		writeNotFound(w)
		return
	}
	id := parts[1]
	order, ok := s.orders[id]
	if !ok {
		writeNotFound(w)
		return
	}
	switch {
	case len(parts) == 2 && method == http.MethodGet:
		writeJSON(w, http.StatusOK, order)
	case len(parts) == 3 && parts[2] == "finalize" && method == http.MethodPost:
		if order.Status != polar.OrderStatusDraft {
			writeFailure(w, http.StatusPreconditionFailed, polar.CodeOrderNotDraft)
			return
		}
		order.Status = polar.OrderStatusPaid
		writeJSON(w, http.StatusOK, order)
	case len(parts) == 3 && parts[2] == "invoice" && (method == http.MethodGet || method == http.MethodPost):
		s.serveInvoice(w, method, order)
	default:
		writeNotFound(w)
	}
}

// serveInvoice generates the invoice of a paid order on request, and answers
// with a link only after that, like Polar.
func (s *Server) serveInvoice(w http.ResponseWriter, method string, order *polar.Order) {
	switch {
	case method == http.MethodPost && (order.Status == polar.OrderStatusDraft || order.Status == polar.OrderStatusPending):
		writeFailure(w, http.StatusUnprocessableEntity, CodeValidation)
	case method == http.MethodPost:
		s.invoices[order.ID] = true
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, "null")
	case !s.invoices[order.ID]:
		writeFailure(w, http.StatusNotFound, polar.CodeInvoiceMissing)
	default:
		writeJSON(w, http.StatusOK, map[string]any{
			"url": "https://polar.example.test/invoices/" + order.ID + ".pdf?token=secret",
		})
	}
}

// ChargeTopUpID returns the `top_up_id` metadata of a recorded charge.
func ChargeTopUpID(r Request) string {
	metadata, _ := r.Body["metadata"].(map[string]any)
	return polar.MetadataString(metadata, polar.MetadataTopUpID)
}

// ChargeAmountCents returns the amount of a recorded charge.
func ChargeAmountCents(r Request) string {
	amount, _ := r.Body["amount"].(float64)
	return strconv.FormatInt(int64(amount), 10)
}

// Event types that Event resolves to the Polar event type of its data.
const (
	// EventAdjustmentCreated and EventAdjustmentUpdated stand for the refund or
	// dispute event of an Adjustment.
	EventAdjustmentCreated = "adjustment.created"
	EventAdjustmentUpdated = "adjustment.updated"
)

// eventIDMember carries the event ID from Event to SignatureHeaders. Polar
// sends the ID only in a header; the parser ignores the member.
const eventIDMember = "polartest_event_id"

// Event builds the JSON body of a webhook delivery with the event ID.
func Event(eventID, eventType string, timestamp time.Time, data any) []byte {
	if adj, ok := data.(AdjustmentData); ok {
		_, change, _ := strings.Cut(eventType, ".")
		eventType, data = adj.entity+"."+change, adj.data
	}
	body, err := json.Marshal(map[string]any{
		"type":        eventType,
		"timestamp":   timestamp.UTC().Format(time.RFC3339Nano),
		"data":        data,
		eventIDMember: eventID,
	})
	if err != nil {
		panic(err)
	}
	return body
}

// SignatureHeaders returns the signature headers of a body from Event at time
// ts, as one value for SetSignature.
func SignatureHeaders(secret polar.WebhookSecret, ts time.Time, body []byte) string {
	var envelope map[string]json.RawMessage
	id := ""
	if json.Unmarshal(body, &envelope) == nil {
		_ = json.Unmarshal(envelope[eventIDMember], &id)
	}
	if id == "" {
		id = "msg_without_event"
	}
	unix := strconv.FormatInt(ts.Unix(), 10)
	return id + ";" + unix + ";v1," + base64.StdEncoding.EncodeToString(polar.Sign(secret, id, unix, body))
}

// SetSignature sets the headers of a value from SignatureHeaders. Another value
// is a malformed signature header without an ID and a timestamp.
func SetSignature(header http.Header, value string) {
	parts := strings.SplitN(value, ";", 3)
	if len(parts) != 3 {
		header.Set(polar.HeaderWebhookSignature, value)
		return
	}
	header.Set(polar.HeaderWebhookID, parts[0])
	header.Set(polar.HeaderWebhookTimestamp, parts[1])
	header.Set(polar.HeaderWebhookSignature, parts[2])
}

// OrderData is the data of an order event.
type OrderData struct {
	ID             string
	SubscriptionID string
	BillingReason  polar.BillingReason
	// CheckoutID is the checkout of the order. The first order of a
	// subscription without a value uses ID, so a test can pay a checkout with
	// one ID.
	CheckoutID string
	// BillingAccountID goes into the metadata when set.
	BillingAccountID string
	ProductID        string
	// TopUpID goes into the metadata of a top-up order.
	TopUpID       string
	SubtotalCents int64
	DiscountCents int64
	TaxCents      int64
	Currency      string
	PeriodEnd     time.Time
	Status        polar.OrderStatus
}

// Order returns the data object of an order event.
func Order(d OrderData) map[string]any {
	if d.Currency == "" {
		d.Currency = "usd"
	}
	if d.Status == "" {
		d.Status = polar.OrderStatusPaid
	}
	if d.CheckoutID == "" && d.BillingReason == polar.BillingReasonSubscriptionCreate {
		d.CheckoutID = d.ID
	}
	metadata := map[string]any{}
	if d.BillingAccountID != "" {
		metadata[polar.MetadataBillingAccountID] = d.BillingAccountID
	}
	if d.TopUpID != "" {
		metadata[polar.MetadataTopUpID] = d.TopUpID
	}
	net := d.SubtotalCents - d.DiscountCents
	data := map[string]any{
		"id":              d.ID,
		"status":          d.Status,
		"billing_reason":  d.BillingReason,
		"currency":        d.Currency,
		"product_id":      d.ProductID,
		"subtotal_amount": d.SubtotalCents,
		"discount_amount": d.DiscountCents,
		"net_amount":      net,
		"tax_amount":      d.TaxCents,
		"total_amount":    net + d.TaxCents,
		"checkout_id":     nil,
		"subscription_id": nil,
		"subscription":    nil,
		"metadata":        metadata,
		"created_at":      time.Now().UTC(),
		"modified_at":     nil,
	}
	if d.CheckoutID != "" {
		data["checkout_id"] = d.CheckoutID
	}
	if d.SubscriptionID != "" {
		data["subscription_id"] = d.SubscriptionID
		if !d.PeriodEnd.IsZero() {
			data["subscription"] = map[string]any{"id": d.SubscriptionID, "current_period_end": d.PeriodEnd}
		}
	}
	return data
}

// AdjustmentData is the data of a refund or dispute event.
type AdjustmentData struct {
	entity string
	data   map[string]any
}

// Adjustment returns the refund or dispute whose event has the effect of
// action on the order. done is false for an entity that did not move money yet:
// a pending refund, or the early warning of a dispute.
func Adjustment(id string, action polar.AdjustmentAction, done bool, orderID string, cents int64) AdjustmentData {
	data := map[string]any{"id": id, "order_id": orderID, "amount": cents, "tax_amount": 0, "currency": "usd"}
	if action == polar.AdjustmentRefund {
		data["status"] = polar.RefundStatusSucceeded
		if !done {
			data["status"] = polar.RefundStatusPending
		}
		return AdjustmentData{entity: "refund", data: data}
	}
	switch {
	case !done:
		data["status"] = polar.DisputeStatusEarlyWarning
	case action == polar.AdjustmentChargebackReverse:
		data["status"] = polar.DisputeStatusWon
	default:
		data["status"] = polar.DisputeStatusNeedsResponse
	}
	return AdjustmentData{entity: "dispute", data: data}
}
