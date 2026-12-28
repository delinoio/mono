// SPDX-License-Identifier: FSL-1.1-ALv2

// Package polar is the minimal hand-written client of the Polar API that
// accounts-api uses, and the verification and parsing of Polar webhook
// deliveries (docs/servers-accounts-api-foundation.md, Payments and credits
// and Polar webhook). It uses only the Go standard library.
//
// API reference: https://polar.sh/docs/api-reference/introduction. Every
// request sends `Authorization: Bearer <organization access token>` and pins
// the API version with `Polar-Version`.
package polar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Environment is a Polar environment.
type Environment string

const (
	// EnvironmentSandbox is the Polar sandbox, for development and tests.
	EnvironmentSandbox Environment = "sandbox"
	// EnvironmentProduction is the live Polar environment.
	EnvironmentProduction Environment = "production"
)

// ParseEnvironment returns the environment of a configuration value.
func ParseEnvironment(value string) (Environment, bool) {
	switch Environment(value) {
	case EnvironmentSandbox, EnvironmentProduction:
		return Environment(value), true
	default:
		return "", false
	}
}

// BaseURL returns the API base URL of the environment.
func (e Environment) BaseURL() string {
	if e == EnvironmentProduction {
		return "https://api.polar.sh"
	}
	return "https://sandbox-api.polar.sh"
}

// apiVersion is the Polar API version that the client speaks. The webhook
// endpoint must use the same version, because it shapes the payloads.
const apiVersion = "2026-10"

// maxResponseBytes bounds Polar responses.
const maxResponseBytes = 1 << 20

// requestTimeout bounds one request of the default HTTP client.
const requestTimeout = 15 * time.Second

// ChargeTimeout bounds one FinalizeOrder request of the default HTTP client. A
// charge moves money, so a caller must give it the same budget: a shorter
// client timeout discards an answer that the caller still waits for.
const ChargeTimeout = 20 * time.Second

// Config configures the client.
type Config struct {
	// BaseURL is the API base URL, normally Environment.BaseURL(); tests use
	// a fake.
	BaseURL string
	// AccessToken is the organization access token. Secret: never log it.
	AccessToken string
	// Client sends every request, charges included, with its own timeout. The
	// default bounds a charge by ChargeTimeout and other requests by 15
	// seconds.
	Client *http.Client
}

// Client calls the Polar Billing API.
type Client struct {
	baseURL string
	token   string
	http    *http.Client
	// chargeHTTP sends the FinalizeOrder requests.
	chargeHTTP *http.Client

	// invoiceWait and invoicePoll bound the wait for a generated invoice.
	// They are fields so that tests can shorten them.
	invoiceWait time.Duration
	invoicePoll time.Duration
}

// New returns a client.
func New(cfg Config) *Client {
	client, chargeClient := cfg.Client, cfg.Client
	if cfg.Client == nil {
		client = &http.Client{Timeout: requestTimeout}
		chargeClient = &http.Client{Timeout: ChargeTimeout}
	}
	return &Client{baseURL: strings.TrimRight(cfg.BaseURL, "/"), token: cfg.AccessToken,
		http: client, chargeHTTP: chargeClient,
		invoiceWait: 10 * time.Second, invoicePoll: time.Second}
}

// APIError is an error response of the Polar API. It keeps only the status and
// the error name; the detail text is dropped so that no payment detail can
// reach a log or a client.
type APIError struct {
	Status int
	Code   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("polar api status %d code %q", e.Status, e.Code)
}

// Error names that the server distinguishes: the `error` member of an error
// answer.
const (
	// CodeNotFound means the requested entity does not exist.
	CodeNotFound = "ResourceNotFound"
	// CodePaymentFailed: the bank declined the charge of a saved payment
	// method, or the customer has none.
	CodePaymentFailed = "PaymentFailed"
	// CodePaymentActionRequired: the bank wants the customer to authenticate
	// the charge, for example with 3D Secure.
	CodePaymentActionRequired = "PaymentActionRequired"
	// CodeOrderNotDraft: the order was finalized before, or its charge is in
	// progress.
	CodeOrderNotDraft = "OrderNotDraft"
	// CodeAlreadyCanceled: the subscription is canceled, or its cancellation
	// is scheduled already. Polar sends it with the status 403.
	CodeAlreadyCanceled = "AlreadyCanceledSubscription"
	// CodeInvoiceMissing: the invoice of the order was not generated yet.
	CodeInvoiceMissing = "InvoiceDoesNotExist"
)

// Outcome classifies the result of a request that may change state at Polar.
type Outcome int

const (
	// OutcomeOK: Polar accepted the request.
	OutcomeOK Outcome = iota
	// OutcomeRejected: Polar rejected the request (a 4xx answer other than
	// 401, 403, 404 and 429, or a 403 answer that says that the subscription
	// is canceled already). Nothing changed at Polar.
	OutcomeRejected
	// OutcomeNotApplied: Polar did not process the request (401, 403, 429,
	// or a request that could not be built or sent). Nothing changed at
	// Polar.
	OutcomeNotApplied
	// OutcomeUnknown: the result is unknown (a 5xx answer, a timeout or a
	// broken connection after the request was sent). Polar may or may not
	// have applied it.
	OutcomeUnknown
	// OutcomeNotFound: the entity does not exist (404).
	OutcomeNotFound
)

// Classify returns the outcome of err from a client call.
func Classify(err error) Outcome {
	if err == nil {
		return OutcomeOK
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.Status == http.StatusNotFound:
			return OutcomeNotFound
		case apiErr.Status == http.StatusForbidden && apiErr.Code == CodeAlreadyCanceled:
			return OutcomeRejected
		case apiErr.Status == http.StatusUnauthorized, apiErr.Status == http.StatusForbidden,
			apiErr.Status == http.StatusTooManyRequests:
			return OutcomeNotApplied
		case apiErr.Status >= 400 && apiErr.Status < 500:
			return OutcomeRejected
		default:
			return OutcomeUnknown
		}
	}
	var notSent *notSentError
	if errors.As(err, &notSent) {
		return OutcomeNotApplied
	}
	return OutcomeUnknown
}

// ErrInvalidResponse matches (with errors.Is) the error of a successful (2xx)
// answer that cannot provide the requested entity: an oversized body, an
// empty or undecodable body, or a null entity.
// Polar may have applied the request, so Classify reports OutcomeUnknown, but
// a caller can tell this case from a transport failure or a 5xx answer.
var ErrInvalidResponse = errors.New("polar response is invalid")

// invalidResponseError reports a 2xx answer without a usable entity. Its text
// never includes the answer body.
type invalidResponseError struct{ msg string }

func (e *invalidResponseError) Error() string { return e.msg }

// Is makes the error match ErrInvalidResponse.
func (e *invalidResponseError) Is(target error) bool { return target == ErrInvalidResponse }

func invalidResponse(msg string) error { return &invalidResponseError{msg: msg} }

// ErrorCode returns the Polar error code of err, or "".
func ErrorCode(err error) string {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code
	}
	return ""
}

// notSentError marks an error before the request reached the network.
type notSentError struct{ err error }

func (e *notSentError) Error() string { return e.err.Error() }
func (e *notSentError) Unwrap() error { return e.err }

// sendTrace records transport evidence for one call, including redirects. It
// proves a request unsent only when a connection attempt failed and no
// connection was ever obtained or written to; anything else stays ambiguous.
// The httptrace hooks can run on dial goroutines, so the state is locked.
type sendTrace struct {
	mu            sync.Mutex
	connectFailed bool
	maybeSent     bool
}

func (t *sendTrace) clientTrace() *httptrace.ClientTrace {
	markMaybeSent := func() {
		t.mu.Lock()
		t.maybeSent = true
		t.mu.Unlock()
	}
	return &httptrace.ClientTrace{
		ConnectDone: func(_, _ string, err error) {
			if err == nil {
				return
			}
			t.mu.Lock()
			t.connectFailed = true
			t.mu.Unlock()
		},
		// A connection (fresh or reused) was handed to the request: from here
		// on, bytes may have been written.
		GotConn:              func(httptrace.GotConnInfo) { markMaybeSent() },
		WroteHeaderField:     func(string, []string) { markMaybeSent() },
		WroteHeaders:         markMaybeSent,
		WroteRequest:         func(httptrace.WroteRequestInfo) { markMaybeSent() },
		GotFirstResponseByte: markMaybeSent,
	}
}

func (t *sendTrace) provedUnsent() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.connectFailed && !t.maybeSent
}

type errorEnvelope struct {
	Error string `json:"error"`
}

// do sends one request and decodes a 2xx answer into out.
func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	return c.send(ctx, c.http, method, path, body, out, 0)
}

// send is do with the HTTP client of the caller. expectedStatus can require
// an exact success status; zero accepts any 2xx response.
func (c *Client) send(ctx context.Context, client *http.Client, method, path string, body any, out any, expectedStatus int) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return &notSentError{err: fmt.Errorf("encode polar request: %w", err)}
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return &notSentError{err: fmt.Errorf("build polar request: %w", err)}
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Polar-Version", apiVersion)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	trace := &sendTrace{}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace.clientTrace()))
	resp, err := client.Do(req)
	if err != nil {
		if trace.provedUnsent() {
			// Every attempt of this call failed to connect and no request
			// byte was written, so Polar never saw the request.
			return &notSentError{err: fmt.Errorf("polar request %s %s: %w", method, redactPath(path), err)}
		}
		// The URL error can name the base URL but never the access token, which
		// travels only in a header.
		return fmt.Errorf("polar request %s %s: %w", method, redactPath(path), err)
	}
	defer resp.Body.Close()
	// Read one byte past the cap so that an oversized body is detected
	// instead of silently truncated.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			// The status line already decides the outcome (for example a 429
			// is never applied and a 5xx stays unknown), so keep it and
			// discard the partial body: it never reaches the error.
			return &APIError{Status: resp.StatusCode}
		}
		return fmt.Errorf("read polar response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		// The status stays the outcome. The body adds the error name only when
		// it is complete and decodes: an oversized (cut) or undecodable body may
		// be a truncated prefix, so it is discarded and the error carries the
		// status only.
		if len(raw) > maxResponseBytes {
			return &APIError{Status: resp.StatusCode}
		}
		var env errorEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return &APIError{Status: resp.StatusCode}
		}
		return &APIError{Status: resp.StatusCode, Code: env.Error}
	}
	// A successful response that exceeds the cap is rejected even when its
	// prefix decodes: the decoded entity may not be the whole answer.
	if len(raw) > maxResponseBytes {
		return invalidResponse("polar response too large")
	}
	if expectedStatus != 0 && resp.StatusCode != expectedStatus {
		return invalidResponse("polar response has an unexpected success status")
	}
	if out == nil {
		return nil
	}
	// Decoding a JSON null into out is a no-op that would return a zero entity
	// as a success.
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return invalidResponse("polar response is empty")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return invalidResponse("polar response is not valid")
	}
	return nil
}

// redactPath keeps only the resource name for error texts.
func redactPath(path string) string {
	segment, _, _ := strings.Cut(strings.TrimPrefix(path, "/v1/"), "/")
	return "/v1/" + segment
}

// EnsureCustomer returns the Polar customer of a billing account and creates
// it when it does not exist and createIfMissing is true. created confirms
// that this call created the customer. The external ID is the billing account ID.
//
// The customer is a team customer, because Polar requires that the email of an
// individual customer is unique in the organization, while one person can own
// several billing accounts. A team customer keeps the email on its owner.
func (c *Client) EnsureCustomer(ctx context.Context, externalID, name, ownerEmail string, createIfMissing bool) (customer Customer, created bool, err error) {
	existing, err := c.GetCustomer(ctx, externalID)
	if err == nil || !IsNotFound(err) || !createIfMissing {
		return existing, false, err
	}
	var newCustomer Customer
	err = c.send(ctx, c.http, http.MethodPost, "/v1/customers/", map[string]any{
		"type":        "team",
		"name":        name,
		"external_id": externalID,
		"owner":       map[string]any{"email": ownerEmail},
		"metadata":    Metadata{MetadataBillingAccountID: externalID},
	}, &newCustomer, http.StatusCreated)
	if Classify(err) == OutcomeRejected {
		// A concurrent request can have created the customer. Keep the
		// rejection when the customer still does not exist.
		if existing, getErr := c.GetCustomer(ctx, externalID); getErr == nil {
			return existing, false, nil
		}
	}
	if err != nil {
		return Customer{}, false, err
	}
	if newCustomer.ID == "" || newCustomer.ExternalID != externalID {
		return Customer{}, false, invalidResponse("polar response does not identify the requested customer")
	}
	return newCustomer, true, nil
}

// GetCustomer reads the customer of a billing account
// (`GET /v1/customers/external/{external_id}`).
func (c *Client) GetCustomer(ctx context.Context, externalID string) (Customer, error) {
	var out Customer
	if err := c.do(ctx, http.MethodGet, "/v1/customers/external/"+url.PathEscape(externalID), nil, &out); err != nil {
		return Customer{}, err
	}
	if out.ID == "" || out.ExternalID != externalID {
		return Customer{}, invalidResponse("polar response does not identify the requested customer")
	}
	return out, nil
}

// DeleteCustomer deletes the customer of a billing account
// (`DELETE /v1/customers/external/{external_id}`). Polar then cancels its
// active subscriptions, and nobody can pay its open checkouts and draft
// orders. Polar has no call that closes a checkout. Polar keeps the customer
// information of past orders.
func (c *Client) DeleteCustomer(ctx context.Context, externalID string) error {
	return c.do(ctx, http.MethodDelete, "/v1/customers/external/"+url.PathEscape(externalID), nil, nil)
}

// IsNotFound reports whether Polar itself says that the entity does not exist.
// A 404 without its error name can come from a proxy or a wrong route.
func IsNotFound(err error) bool {
	return Classify(err) == OutcomeNotFound && ErrorCode(err) == CodeNotFound
}

// CheckoutRequest describes a new checkout session.
type CheckoutRequest struct {
	ProductID        string
	CustomerID       string
	BillingAccountID string
	// SuccessURL is the page after the payment, and ReturnURL is the target of
	// the back button.
	SuccessURL string
	ReturnURL  string
}

// CreateCheckout creates a checkout session for one product
// (`POST /v1/checkouts/`).
func (c *Client) CreateCheckout(ctx context.Context, req CheckoutRequest) (Checkout, error) {
	var out Checkout
	if err := c.do(ctx, http.MethodPost, "/v1/checkouts/", map[string]any{
		"products":    []string{req.ProductID},
		"customer_id": req.CustomerID,
		"success_url": req.SuccessURL,
		"return_url":  req.ReturnURL,
		"metadata":    Metadata{MetadataBillingAccountID: req.BillingAccountID},
	}, &out); err != nil {
		return Checkout{}, err
	}
	// A 2xx answer alone leaves the checkout unconfirmed.
	if out.ID == "" || out.URL == "" || out.Status != CheckoutStatusOpen {
		return Checkout{}, invalidResponse("polar response is not an open checkout")
	}
	return out, nil
}

// GetCheckout reads a checkout session (`GET /v1/checkouts/{id}`).
func (c *Client) GetCheckout(ctx context.Context, id string) (Checkout, error) {
	var out Checkout
	err := c.do(ctx, http.MethodGet, "/v1/checkouts/"+url.PathEscape(id), nil, &out)
	return out, err
}

// GetSubscription reads a subscription (`GET /v1/subscriptions/{id}`).
func (c *Client) GetSubscription(ctx context.Context, id string) (Subscription, error) {
	var out Subscription
	err := c.do(ctx, http.MethodGet, "/v1/subscriptions/"+url.PathEscape(id), nil, &out)
	return out, err
}

// CancelSubscriptionAtPeriodEnd schedules the cancellation at the end of the
// paid period. The answer must confirm the schedule and its date.
func (c *Client) CancelSubscriptionAtPeriodEnd(ctx context.Context, id string) (Subscription, error) {
	var out Subscription
	if err := c.do(ctx, http.MethodPatch, "/v1/subscriptions/"+url.PathEscape(id),
		map[string]any{"cancel_at_period_end": true}, &out); err != nil {
		return Subscription{}, err
	}
	if !out.CancelAtPeriodEnd || out.CurrentPeriodEnd == nil || out.CurrentPeriodEnd.IsZero() ||
		out.EndsAt == nil || !out.EndsAt.Equal(*out.CurrentPeriodEnd) {
		return Subscription{}, invalidResponse("polar response did not confirm the scheduled cancellation")
	}
	return out, nil
}

// ResumeSubscription removes a scheduled cancellation. The answer must say
// explicitly that no cancellation is scheduled.
func (c *Client) ResumeSubscription(ctx context.Context, id string) (Subscription, error) {
	var out struct {
		Subscription
		// A pointer keeps an omitted member distinct from false.
		CancelAtPeriodEnd *bool `json:"cancel_at_period_end"`
	}
	if err := c.do(ctx, http.MethodPatch, "/v1/subscriptions/"+url.PathEscape(id),
		map[string]any{"cancel_at_period_end": false}, &out); err != nil {
		return Subscription{}, err
	}
	if out.CancelAtPeriodEnd == nil || *out.CancelAtPeriodEnd {
		return Subscription{}, invalidResponse("polar response did not confirm removal of the scheduled cancellation")
	}
	return out.Subscription, nil
}

// RevokeSubscription cancels a subscription now
// (`DELETE /v1/subscriptions/{id}`). The caller must check that the answer
// names the subscription and has the status `canceled`.
func (c *Client) RevokeSubscription(ctx context.Context, id string) (Subscription, error) {
	var out Subscription
	err := c.do(ctx, http.MethodDelete, "/v1/subscriptions/"+url.PathEscape(id), nil, &out)
	return out, err
}

// Charge is a one-time charge of a saved payment method.
type Charge struct {
	CustomerID string
	ProductID  string
	// AmountCents is the tax-exclusive price in USD cents. The product must
	// have the tax behavior `exclusive`.
	AmountCents int64
	// Description is the line item text on the invoice.
	Description string
	Metadata    Metadata
}

// CreateDraftOrder creates the draft order of a charge (`POST /v1/orders/`,
// https://polar.sh/docs/features/off-session-charges). A draft order charges
// nothing, so a caller that loses the answer has charged nothing.
func (c *Client) CreateDraftOrder(ctx context.Context, charge Charge) (Order, error) {
	var out Order
	if err := c.do(ctx, http.MethodPost, "/v1/orders/", map[string]any{
		"customer_id": charge.CustomerID,
		"product_id":  charge.ProductID,
		"amount":      charge.AmountCents,
		"currency":    "usd",
		"description": charge.Description,
		"metadata":    charge.Metadata,
	}, &out); err != nil {
		return Order{}, err
	}
	if out.ID == "" || out.Status != OrderStatusDraft {
		return Order{}, invalidResponse("polar response is not a draft order")
	}
	return out, nil
}

// GetOrder reads an order (`GET /v1/orders/{id}`).
func (c *Client) GetOrder(ctx context.Context, id string) (Order, error) {
	var out Order
	err := c.do(ctx, http.MethodGet, "/v1/orders/"+url.PathEscape(id), nil, &out)
	return out, err
}

// FinalizeOrder charges the default payment method of the customer for a draft
// order (`POST /v1/orders/{id}/finalize`). Polar charges one order at most
// once: a second call fails with CodeOrderNotDraft. A declined charge fails
// with the status 402, and the order stays a draft.
func (c *Client) FinalizeOrder(ctx context.Context, id string) (Order, error) {
	var out Order
	if err := c.send(ctx, c.chargeHTTP, http.MethodPost, "/v1/orders/"+url.PathEscape(id)+"/finalize", map[string]any{}, &out, 0); err != nil {
		return Order{}, err
	}
	if out.ID != id || (out.Status != OrderStatusPaid && out.Status != OrderStatusPending) {
		return Order{}, invalidResponse("polar response did not confirm the charge")
	}
	return out, nil
}

// OrderPaymentURL returns the page where the customer authenticates and pays a
// draft order after CodePaymentActionRequired
// (https://polar.sh/docs/features/off-session-charges#payment-authentication).
// The link signs the customer in to the Polar customer portal for one hour.
// Never log it.
func (c *Client) OrderPaymentURL(ctx context.Context, customerID, orderID string) (string, error) {
	var session struct {
		Token     string `json:"token"`
		PortalURL string `json:"customer_portal_url"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/customer-sessions/", map[string]any{"customer_id": customerID}, &session); err != nil {
		return "", err
	}
	// The portal URL holds the origin and the slug of the organization:
	// https://polar.sh/<slug>/portal?...
	page, err := url.Parse(session.PortalURL)
	if err != nil || page.Scheme != "https" || page.Host == "" || session.Token == "" || !strings.HasSuffix(page.Path, "/portal") {
		// The parse error can name the URL, so do not wrap it.
		return "", invalidResponse("polar customer session is not valid")
	}
	page = page.JoinPath("orders", orderID, "pay")
	page.RawQuery = url.Values{"customer_session_token": {session.Token}}.Encode()
	return page.String(), nil
}

// ErrInvoicePending means that Polar still generates the invoice.
var ErrInvoicePending = errors.New("polar invoice is not ready")

// InvoiceURL returns the temporary link to the invoice PDF of an order. Polar
// generates an invoice only on request, so the first call asks for it and
// waits until it is ready, at most invoiceWait. Never log the link.
func (c *Client) InvoiceURL(ctx context.Context, orderID string) (string, error) {
	path := "/v1/orders/" + url.PathEscape(orderID) + "/invoice"
	link, err := c.invoice(ctx, path)
	if ErrorCode(err) != CodeInvoiceMissing {
		return link, err
	}
	if err := c.do(ctx, http.MethodPost, path, nil, nil); err != nil {
		return "", err
	}
	deadline := time.NewTimer(c.invoiceWait)
	defer deadline.Stop()
	tick := time.NewTicker(c.invoicePoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline.C:
			return "", ErrInvoicePending
		case <-tick.C:
		}
		if link, err = c.invoice(ctx, path); ErrorCode(err) != CodeInvoiceMissing {
			return link, err
		}
	}
}

func (c *Client) invoice(ctx context.Context, path string) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return "", err
	}
	if out.URL == "" {
		return "", invalidResponse("polar invoice response has no url")
	}
	return out.URL, nil
}
