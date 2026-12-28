// SPDX-License-Identifier: FSL-1.1-ALv2

// Package testenv runs accounts-api in process for integration tests: a
// fresh Postgres database (skipped without ACCOUNTS_TEST_DATABASE_URL), the
// production handler from internal/app, a test Logto issuer, the fake Logto
// directory, a test email sender, a fake Polar API and a controllable clock.
package testenv

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/accounts-api/internal/app"
	"github.com/delinoio/mono/servers/accounts-api/internal/auth"
	"github.com/delinoio/mono/servers/accounts-api/internal/auth/authtest"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/accounts-api/internal/db"
	"github.com/delinoio/mono/servers/accounts-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
	"github.com/delinoio/mono/servers/accounts-api/internal/email"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar"
	"github.com/delinoio/mono/servers/accounts-api/internal/polar/polartest"
	"github.com/delinoio/mono/servers/internal/dbfixture"
)

// Polar configuration of the test server.
const (
	PolarSubscriptionProductID = "00000000-0000-4000-8000-00000000000a"
	PolarTopUpProductID        = "00000000-0000-4000-8000-00000000000b"
)

// PolarWebhookSecret signs the webhook deliveries of the test server.
var PolarWebhookSecret = polar.WebhookSecret("testenv-webhook-secret-0123456789")

// WebOrigin is the web app origin of invitation links in tests.
const WebOrigin = "https://accounts.example.test"

// Machine-to-machine clients of UsageService in tests: UsageClientID may use
// OwnSand, UnmappedClientID may use no service.
const (
	UsageClientID    = "ownsand-m2m"
	UnmappedClientID = "unmapped-m2m"
)

// Clock is a settable clock. Each read advances it by one millisecond, so
// consecutive events, such as two joins, have distinct times as they would on
// a real clock.
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

// Now returns the current test time and advances the clock by a millisecond.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now
	c.now = c.now.Add(time.Millisecond)
	return now
}

// Advance moves the clock forward.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Set moves the clock to at. Tests call it right after New to pin the
// wall-clock-dependent fixtures, such as 12-month grant expiry, to a fixed date.
func (c *Clock) Set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = at.UTC().Truncate(time.Microsecond)
}

// SafeBuffer is a goroutine-safe log buffer.
type SafeBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *SafeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *SafeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// defaultWebhookTimeout bounds one webhook delivery so a handler that never
// answers cannot hold a test or its fixture teardown.
const defaultWebhookTimeout = 30 * time.Second

// Env is a running accounts-api.
type Env struct {
	t         testing.TB
	DB        *db.DB
	URL       string
	Issuer    *authtest.Issuer
	Directory *directory.Fake // Available when New starts the server.
	Email     *email.Fake     // Available when the environment uses the fake sender.
	Polar     *polartest.Server
	Billing   *billing.Service
	Clock     *Clock
	Logs      *SafeBuffer
}

// Option adjusts the environment that New and its variants start.
type Option func(*options)

type options struct {
	minPoolConns int
	commitFault  *dbfixture.CommitFault
}

// WithCommitFault routes the connections of the application pool, which the
// handlers and the billing service use, through fault, which can lose the
// reply of a COMMIT. The application gets its own pool on the same database;
// Env.DB keeps the unmodified pool for reads and setup.
func WithCommitFault(fault *dbfixture.CommitFault) Option {
	return func(o *options) { o.commitFault = fault }
}

// WithMinPoolConns opts a fixture into a database pool of at least n
// connections. Use it where the staged operations hold n pooled connections at
// once, for example two requests that wait behind a standalone lock holder, so
// a test URL with pool_max_conns=1 cannot keep the second operation from
// reaching PostgreSQL. A higher configured limit stays in force. Without this
// option the pool keeps the limit of ACCOUNTS_TEST_DATABASE_URL.
func WithMinPoolConns(n int) Option {
	return func(o *options) { o.minPoolConns = n }
}

// New starts accounts-api on a fresh database.
func New(t testing.TB, opts ...Option) *Env {
	t.Helper()
	return NewWithResend(t, "", opts...)
}

// NewWithResend starts accounts-api with Resend pointed at a test endpoint.
// An empty base URL selects the fake sender.
func NewWithResend(t testing.TB, baseURL string, opts ...Option) *Env {
	t.Helper()
	fake := directory.NewFake()
	env := newEnv(t, fake, baseURL, opts)
	env.Directory = fake
	return env
}

// NewWithDirectory starts accounts-api with the supplied directory.
// Use Client and Issuer to authenticate users from that directory.
func NewWithDirectory(t testing.TB, lookup directory.Directory, opts ...Option) *Env {
	t.Helper()
	return newEnv(t, lookup, "", opts)
}

func newEnv(t testing.TB, lookup directory.Directory, resendURL string, opts []Option) *Env {
	t.Helper()
	var settings options
	for _, opt := range opts {
		opt(&settings)
	}
	database := dbtest.NewWithMinPoolConns(t, settings.minPoolConns)
	appDB := database
	if settings.commitFault != nil {
		cfg := database.Pool.Config()
		settings.commitFault.Install(cfg)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		if err := pool.Ping(ctx); err != nil {
			t.Fatal(err)
		}
		// The dialer field stays nil: the pool is closed through t.Cleanup.
		appDB = &db.DB{Pool: pool}
	}
	logs := &SafeBuffer{}
	logger := slog.New(slog.NewJSONHandler(io.MultiWriter(logs), &slog.HandlerOptions{Level: slog.LevelDebug}))
	env := &Env{
		t:      t,
		DB:     database,
		Issuer: authtest.NewIssuer(t),
		Polar:  polartest.New(t),
		Clock:  &Clock{now: time.Now().UTC().Truncate(time.Microsecond)},
		Logs:   logs,
	}
	var sender email.Sender
	if resendURL == "" {
		env.Email = email.NewFake()
		sender = env.Email
	} else {
		resend, err := email.NewResend(email.ResendConfig{
			APIKey: "test-key", From: "billing@example.com", BaseURL: resendURL, Logger: logger,
		})
		if err != nil {
			t.Fatal(err)
		}
		sender = resend
	}
	env.Billing = billing.New(billing.Config{
		DB:                    appDB,
		Polar:                 polar.New(polar.Config{BaseURL: env.Polar.URL, AccessToken: polartest.AccessToken}),
		Directory:             lookup,
		Email:                 sender,
		Logger:                logger,
		Now:                   env.Clock.Now,
		WebhookSecret:         PolarWebhookSecret,
		SubscriptionProductID: PolarSubscriptionProductID,
		TopUpProductID:        PolarTopUpProductID,
		WebOrigin:             WebOrigin,
	})
	handler := app.Handler(app.Options{
		DB:      appDB,
		Billing: env.Billing,
		Validator: auth.NewLogtoValidator(auth.LogtoConfig{
			Issuer: env.Issuer.URL, Audience: authtest.Audience, Logger: logger,
		}),
		Directory:   lookup,
		Email:       sender,
		Logger:      logger,
		Now:         env.Clock.Now,
		Audience:    authtest.Audience,
		CORSOrigins: []string{WebOrigin},
		WebOrigin:   WebOrigin,

		UsageClients:   map[string][]accountsv1.ServiceId{UsageClientID: {accountsv1.ServiceId_SERVICE_ID_OWNSAND}, "sandrun-test": {accountsv1.ServiceId_SERVICE_ID_SANDRUN}, "sandflow-test": {accountsv1.ServiceId_SERVICE_ID_SANDFLOW}, "gateway-test": {accountsv1.ServiceId_SERVICE_ID_GATEWAY}},
		ProductClients: map[string]accountsv1.Product{UsageClientID: accountsv1.Product_PRODUCT_OWNSAND, "sandrun-test": accountsv1.Product_PRODUCT_SANDRUN, "sandcrew-test": accountsv1.Product_PRODUCT_SANDCREW},
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	env.URL = srv.URL
	return env
}

// bearer adds an Authorization header to every request.
type bearer string

func (b bearer) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if b != "" {
			req.Header().Set("Authorization", "Bearer "+string(b))
		}
		return next(ctx, req)
	}
}

func (b bearer) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (b bearer) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

// Client returns a BillingAccountService client that sends token; an empty
// token sends no Authorization header.
func (e *Env) Client(token string) accountsv1connect.BillingAccountServiceClient {
	return accountsv1connect.NewBillingAccountServiceClient(http.DefaultClient, e.URL,
		connect.WithInterceptors(bearer(token)))
}

func (e *Env) Organizations(user string) accountsv1connect.OrganizationServiceClient {
	token := e.Issuer.Sign(e.t, authtest.Claims{Subject: user, ClientID: "web-app", Scopes: []string{auth.ScopeOrganizations}})
	return accountsv1connect.NewOrganizationServiceClient(http.DefaultClient, e.URL, connect.WithInterceptors(bearer(token)))
}

func (e *Env) ProductAccess(client string) accountsv1connect.ProductAccessServiceClient {
	token := e.Issuer.MachineToken(e.t, client, auth.ScopeProductAccess)
	return accountsv1connect.NewProductAccessServiceClient(http.DefaultClient, e.URL, connect.WithInterceptors(bearer(token)))
}

// Credit returns a CreditService client that sends a valid user access
// token of userID.
func (e *Env) Credit(userID string) accountsv1connect.CreditServiceClient {
	e.t.Helper()
	return accountsv1connect.NewCreditServiceClient(http.DefaultClient, e.URL,
		connect.WithInterceptors(bearer(e.Issuer.UserToken(e.t, userID))))
}

// Usage returns a UsageService client that sends token; an empty token
// sends no Authorization header.
func (e *Env) Usage(token string) accountsv1connect.UsageServiceClient {
	return accountsv1connect.NewUsageServiceClient(http.DefaultClient, e.URL, connect.WithInterceptors(bearer(token)))
}

// Service returns a UsageService client with a machine-to-machine token of
// UsageClientID with the scope `accounts:report-usage`.
func (e *Env) Service() accountsv1connect.UsageServiceClient {
	e.t.Helper()
	return e.Usage(e.Issuer.MachineToken(e.t, UsageClientID, auth.ScopeReportUsage))
}

// BillingUsage returns a BillingUsageService client that sends a valid user
// access token of userID.
func (e *Env) BillingUsage(userID string) accountsv1connect.BillingUsageServiceClient {
	e.t.Helper()
	return e.BillingUsageClient(e.Issuer.UserToken(e.t, userID))
}

// BillingUsageClient returns a BillingUsageService client that sends token.
func (e *Env) BillingUsageClient(token string) accountsv1connect.BillingUsageServiceClient {
	return accountsv1connect.NewBillingUsageServiceClient(http.DefaultClient, e.URL, connect.WithInterceptors(bearer(token)))
}

// AccountClient returns an AccountService client that sends token.
func (e *Env) AccountClient(token string) accountsv1connect.AccountServiceClient {
	return accountsv1connect.NewAccountServiceClient(http.DefaultClient, e.URL, connect.WithInterceptors(bearer(token)))
}

var eventSeq struct {
	sync.Mutex
	n int
}

// Webhook posts a signed Polar event and returns the HTTP status.
func (e *Env) Webhook(eventType string, data any) int {
	e.t.Helper()
	eventSeq.Lock()
	eventSeq.n++
	id := fmt.Sprintf("evt_testenv_%d", eventSeq.n)
	eventSeq.Unlock()
	now := e.Clock.Now()
	body := polartest.Event(id, eventType, now, data)
	return e.PostWebhook(body, polartest.SignatureHeaders(PolarWebhookSecret, now, body))
}

// PostWebhook posts body with the signature header (none when empty) and
// returns the HTTP status. It fails the test on a transport error, so call it
// only from the test goroutine; use PostWebhookStatus elsewhere.
func (e *Env) PostWebhook(body []byte, signature string) int {
	e.t.Helper()
	code, err := e.PostWebhookStatus(body, signature)
	if err != nil {
		e.t.Fatal(err)
	}
	return code
}

// PostWebhookStatus posts body with the signature header (none when empty)
// and returns the HTTP status. Unlike PostWebhook it reports request
// construction and transport errors to the caller and never touches the test,
// so a goroutine other than the test goroutine can call it.
//
// The delivery has a deadline and uses the test context, which the testing
// package cancels before the cleanup functions run. An abandoned delivery
// therefore ends before the server cleanup waits for its handler.
func (e *Env) PostWebhookStatus(body []byte, signature string) (int, error) {
	return e.PostWebhookStatusWithin(body, signature, defaultWebhookTimeout)
}

// PostWebhookStatusWithin is PostWebhookStatus with an explicit delivery
// timeout. A fixture that holds a delivery on purpose (for example at a
// database lock) and needs more time than the default passes a budget that
// covers every wait of that fixture. The delivery still ends when the test
// context ends, and a timeout that is not positive returns an error without
// a request.
func (e *Env) PostWebhookStatusWithin(body []byte, signature string, timeout time.Duration) (int, error) {
	if timeout <= 0 {
		return 0, fmt.Errorf("webhook delivery timeout = %v; want a positive duration", timeout)
	}
	ctx, cancel := context.WithTimeout(e.t.Context(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.URL+"/webhooks/polar", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if signature != "" {
		polartest.SetSignature(req.Header, signature)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

// User registers a Logto user with a primary email and a display name and
// returns a client with a valid user access token.
func (e *Env) User(userID, primaryEmail, name string) accountsv1connect.BillingAccountServiceClient {
	e.t.Helper()
	e.Directory.Set(userID, directory.User{PrimaryEmail: primaryEmail, Name: name})
	return e.Client(e.Issuer.UserToken(e.t, userID))
}

// InvitationToken returns the token of the invitation email sent to addr,
// read from the acceptance link of the newest such email. Emails of another
// kind, such as a billing notice to the same address, are skipped, and the
// token is read only from the line that starts with the acceptance link, so
// text before it (the billing account name is chosen by users and may hold
// "#token=") cannot change the result. A missing link or empty token in the
// newest invitation fails the test.
func (e *Env) InvitationToken(addr string) string {
	e.t.Helper()
	return e.InvitationTokenT(e.t, addr)
}

// InvitationTokenT behaves like InvitationToken but reports a failure on t. A
// subtest passes its own t so a missing or malformed invitation fails that
// subtest and its sibling subtests still run, instead of ending the parent
// test through the Env's testing.TB.
func (e *Env) InvitationTokenT(t testing.TB, addr string) string {
	t.Helper()
	token, err := newestInvitationToken(e.Email.Messages(), addr)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func newestInvitationToken(msgs []email.Message, addr string) (string, error) {
	linkPrefix := email.InvitationLink(WebOrigin, "")
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].To != addr || msgs[i].Kind != email.KindInvitation {
			continue
		}
		for _, line := range strings.Split(msgs[i].Text, "\n") {
			if token, ok := strings.CutPrefix(strings.TrimSpace(line), linkPrefix); ok {
				if token == "" {
					return "", fmt.Errorf("newest invitation email to %s has an empty token", addr)
				}
				return token, nil
			}
		}
		return "", fmt.Errorf("newest invitation email to %s has no acceptance link", addr)
	}
	return "", fmt.Errorf("no invitation email to %s", addr)
}
