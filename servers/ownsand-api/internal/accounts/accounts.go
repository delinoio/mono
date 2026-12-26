// SPDX-License-Identifier: FSL-1.1-ALv2

// Package accounts is the control plane's client of the delino-accounts
// API: a Logto machine-to-machine access token source (the client
// credentials grant) and a UsageService client that sends the token. The
// owning contracts are the Billing section of
// docs/servers-ownsand-api-foundation.md and
// docs/protos-delino-accounts-api-contract.md.
package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
)

// Logto API resource and scope of the delino-accounts usage API.
const (
	Resource         = "https://accounts.api.delino.io"
	ScopeReportUsage = "accounts:report-usage"
)

// Token caching.
const (
	// refreshMargin is how long before its expiry a cached token is
	// replaced. A token that lives less than twice the margin is replaced
	// after half of its lifetime.
	refreshMargin = time.Minute
	// maxTokenResponse is the largest token response body accepted.
	maxTokenResponse = 64 << 10
	// tokenRequestTimeout bounds one token request, whatever the timeout of
	// the configured HTTP client.
	tokenRequestTimeout = 30 * time.Second
)

// TokenConfig configures a TokenSource.
type TokenConfig struct {
	// Endpoint is the Logto token endpoint, `<tenant endpoint>/oidc/token`.
	Endpoint     string
	ClientID     string
	ClientSecret string
	// Resource and Scope default to Resource and ScopeReportUsage.
	Resource string
	Scope    string
	// HTTPClient defaults to a client with a 30-second timeout that follows
	// only redirects to the origin of Endpoint. A client that the caller
	// supplies keeps its own redirect policy.
	HTTPClient *http.Client
	// Now defaults to time.Now.
	Now func() time.Time
}

// TokenSource returns Logto machine-to-machine access tokens from the client
// credentials grant and caches each token until shortly before it expires.
// It is safe for concurrent use; concurrent callers share one token request
// and each caller waits for it only as long as its own context lives.
type TokenSource struct {
	cfg TokenConfig

	// mu guards only the fields below and is never held across a request.
	mu        sync.Mutex
	token     string
	refreshAt time.Time
	// flight is the token request in progress, or nil.
	flight *tokenFlight
}

// tokenFlight is one token request that all concurrent callers share. The
// result fields are written before done is closed and read only after it.
type tokenFlight struct {
	done  chan struct{}
	token string
	err   error
	// waiters counts the callers that started or joined the flight. It is
	// guarded by TokenSource.mu and exists only so that tests can tell that
	// a caller waits on the flight; no production code reads it.
	waiters int
}

// flightWaiters returns the number of callers that started or joined the
// token request in progress, or 0 when none is in progress. Tests use it to
// wait until a caller is in the in-flight wait.
func (s *TokenSource) flightWaiters() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.flight == nil {
		return 0
	}
	return s.flight.waiters
}

// NewTokenSource returns a token source for cfg.
func NewTokenSource(cfg TokenConfig) *TokenSource {
	if cfg.Resource == "" {
		cfg.Resource = Resource
	}
	if cfg.Scope == "" {
		cfg.Scope = ScopeReportUsage
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = newDefaultHTTPClient()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &TokenSource{cfg: cfg}
}

// defaultRequestTimeout is the timeout of the HTTP client that the package
// creates when the caller supplies none.
const defaultRequestTimeout = 30 * time.Second

// errCrossOriginRedirect is the error of a redirect to another origin. The
// caller sees it wrapped in the *url.Error of net/http, which names the
// redirect target without its password; the error holds no credential.
var errCrossOriginRedirect = errors.New("redirect to a different origin refused")

// newDefaultHTTPClient returns the client that NewTokenSource and
// NewUsageClient use when the caller supplies none. Both clients send
// credentials (the client secret and the access token) to one configured
// origin, so the client refuses a redirect to another origin instead of
// forwarding the request. Go already drops the Authorization header on a
// redirect to another host or port, but it keeps the header on a redirect to
// a subdomain of the host and repeats the request body of a 307 or 308
// redirect.
//
// The client has its own transport, a clone of http.DefaultTransport, so its
// connection pool is not shared with other code in the process. The shared
// pool is closed by any caller of http.DefaultTransport.CloseIdleConnections,
// which httptest.Server.Close also calls; that call breaks a request that is
// in the middle of a redirect chain with "CloseIdleConnections called".
func newDefaultHTTPClient() *http.Client {
	client := &http.Client{Timeout: defaultRequestTimeout, CheckRedirect: sameOriginRedirect}
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		client.Transport = base.Clone()
	}
	return client
}

// sameOriginRedirect allows a redirect only when its URL has the scheme,
// host and port of the first request of the chain, which is the request to
// the configured origin. It keeps the limit of 10 redirects of the default
// policy.
func sameOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if len(via) == 0 || !sameOrigin(via[0].URL, req.URL) {
		return errCrossOriginRedirect
	}
	return nil
}

// sameOrigin reports whether a and b have the same scheme, host name and
// effective port.
func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		effectivePort(a) == effectivePort(b)
}

// effectivePort returns the explicit port of u, or the default port of its
// scheme. It writes a TCP port without leading zeros, because 0443 and 443
// name the same port. A value that is not a TCP port stays as written.
func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		if number, err := strconv.ParseUint(port, 10, 16); err == nil {
			return strconv.FormatUint(number, 10)
		}
		return port
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	}
	return ""
}

// TokenError is a failed token request. It never contains the client
// secret or a token.
type TokenError struct {
	Status int
	// Code is the OAuth error code of the response, when it has one.
	Code string
}

func (e *TokenError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("token endpoint returned HTTP %d (%s)", e.Status, e.Code)
	}
	return fmt.Sprintf("token endpoint returned HTTP %d", e.Status)
}

// Token returns a cached token or requests a new one. A caller that finds a
// request in progress stops waiting when ctx ends. The caller's context
// error takes precedence when a token and a context error are both ready.
//
// The request does not use the context of the caller that started it: it
// runs detached from every caller context (context.WithoutCancel) with a
// tokenRequestTimeout limit, so a caller that gives up never fails the
// callers that share the request. This is the same choice as the Logto key
// set refresh of the auth package. Remove it only together with a way for
// the last waiting caller to cancel the request.
func (s *TokenSource) Token(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.mu.Lock()
	if s.token != "" && s.cfg.Now().Before(s.refreshAt) {
		token := s.token
		s.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return token, nil
	}
	f := s.flight
	if f == nil {
		f = &tokenFlight{done: make(chan struct{})}
		s.flight = f
		go s.refresh(context.WithoutCancel(ctx), f, s.cfg.Now())
	}
	f.waiters++
	s.mu.Unlock()
	select {
	case <-f.done:
		// Either select case can win if both channels are ready.
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return f.token, f.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// refresh runs the token request of f and publishes its result. It caches the
// token unless Invalidate ran in the meantime.
func (s *TokenSource) refresh(ctx context.Context, f *tokenFlight, now time.Time) {
	ctx, cancel := context.WithTimeout(ctx, tokenRequestTimeout)
	defer cancel()
	token, lifetime, err := s.fetch(ctx)
	s.mu.Lock()
	if err == nil && s.flight == f {
		margin := refreshMargin
		if lifetime < 2*margin {
			margin = lifetime / 2
		}
		s.token, s.refreshAt = token, now.Add(lifetime-margin)
	}
	if s.flight == f {
		s.flight = nil
	}
	s.mu.Unlock()
	f.token, f.err = token, err
	close(f.done)
}

// Invalidate drops the cached token and detaches any active request.
// It never waits for a token request: a request in progress still answers its
// callers, but its token is not cached, and the next Token call starts a new
// request.
func (s *TokenSource) Invalidate() {
	s.mu.Lock()
	s.token, s.refreshAt = "", time.Time{}
	s.flight = nil
	s.mu.Unlock()
}

// InvalidateToken drops the cached token if it matches the token sent by a
// rejected API call. An active refresh stays available for other callers and
// can cache its result.
func (s *TokenSource) InvalidateToken(rejected string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rejected == "" || s.token != rejected {
		return
	}
	s.token, s.refreshAt = "", time.Time{}
}

// errMalformedTokenResponse reports a successful token response that is not a
// valid token response document. It never carries response content.
var errMalformedTokenResponse = errors.New("token endpoint returned a malformed token response")

func (s *TokenSource) fetch(ctx context.Context) (string, time.Duration, error) {
	form := url.Values{
		"grant_type": {"client_credentials"},
		"resource":   {s.cfg.Resource},
		"scope":      {s.cfg.Scope},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.Endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	// client_secret_basic (RFC 6749 section 2.3.1): the ID and the secret
	// are form-encoded before the Basic encoding.
	req.SetBasicAuth(url.QueryEscape(s.cfg.ClientID), url.QueryEscape(s.cfg.ClientSecret))
	resp, err := s.cfg.HTTPClient.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("token request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	// Read one extra byte to distinguish a body at the limit from a larger one.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenResponse+1))
	if len(body) > maxTokenResponse {
		if resp.StatusCode != http.StatusOK {
			return "", 0, &TokenError{Status: resp.StatusCode}
		}
		return "", 0, errMalformedTokenResponse
	}
	if err != nil {
		return "", 0, fmt.Errorf("read token response: %w", err)
	}
	var tr struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
		Error       string `json:"error"`
	}
	// encoding/json keeps decoding after a type mismatch, so a body such as
	// {"access_token":"t","expires_in":"3600"} leaves a usable access token
	// next to a zero lifetime. The decode error is therefore only ignored for
	// an error response, where just the filtered OAuth code is used.
	decodeErr := json.Unmarshal(body, &tr)
	if resp.StatusCode != http.StatusOK {
		return "", 0, &TokenError{Status: resp.StatusCode, Code: oauthCode(tr.Error)}
	}
	if decodeErr != nil {
		// A fixed message: the decode error can quote response content.
		return "", 0, errMalformedTokenResponse
	}
	if tr.AccessToken == "" || (tr.TokenType != "" && !strings.EqualFold(tr.TokenType, "Bearer")) {
		return "", 0, errors.New("token endpoint returned no bearer access token")
	}
	lifetime := time.Duration(tr.ExpiresIn) * time.Second
	if tr.ExpiresIn <= 0 || tr.ExpiresIn > int64(24*time.Hour/time.Second) {
		// Without a usable expiry, cache the token only briefly.
		lifetime = 2 * refreshMargin
	}
	return tr.AccessToken, lifetime, nil
}

// oauthCode keeps an OAuth error code only when it has the shape of one, so
// an unexpected response body never reaches the logs.
func oauthCode(code string) string {
	if len(code) == 0 || len(code) > 64 {
		return ""
	}
	for _, r := range code {
		if (r < 'a' || r > 'z') && r != '_' {
			return ""
		}
	}
	return code
}

// bearerInterceptor adds the machine-to-machine access token to each
// request and drops a cached token that the API rejected.
type bearerInterceptor struct{ tokens *TokenSource }

func (b bearerInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		token, err := b.tokens.Token(ctx)
		if err != nil {
			return nil, connect.NewError(connect.CodeUnavailable, fmt.Errorf("get access token: %w", err))
		}
		req.Header().Set("Authorization", "Bearer "+token)
		resp, err := next(ctx, req)
		if connect.CodeOf(err) == connect.CodeUnauthenticated {
			// Bind the invalidation to the token that this call sent, so a late
			// rejection never drops a newer token.
			b.tokens.InvalidateToken(token)
		}
		return resp, err
	}
}

func (b bearerInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (b bearerInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

// usageClient uses gRPC-Web for LinkOrganization so a wire error requires
// an explicit RPC status. Connect unary can mark a generic JSON HTTP error
// as a wire error after inferring the RPC code from the HTTP status.
type usageClient struct {
	accountsv1connect.UsageServiceClient
	link *connect.Client[accountsv1.LinkOrganizationRequest, accountsv1.LinkOrganizationResponse]
}

func (c *usageClient) LinkOrganization(ctx context.Context, req *connect.Request[accountsv1.LinkOrganizationRequest]) (*connect.Response[accountsv1.LinkOrganizationResponse], error) {
	return c.link.CallUnary(ctx, req)
}

// NewUsageClient returns a UsageService client for the API origin that
// authenticates with tokens. A nil httpClient selects a client with a
// 30-second timeout that follows only redirects to origin.
func NewUsageClient(httpClient *http.Client, origin string, tokens *TokenSource) accountsv1connect.UsageServiceClient {
	if httpClient == nil {
		httpClient = newDefaultHTTPClient()
	}
	origin = strings.TrimSuffix(origin, "/")
	auth := connect.WithInterceptors(bearerInterceptor{tokens: tokens})
	return &usageClient{
		UsageServiceClient: accountsv1connect.NewUsageServiceClient(httpClient, origin, auth),
		link: connect.NewClient[accountsv1.LinkOrganizationRequest, accountsv1.LinkOrganizationResponse](
			httpClient, origin+accountsv1connect.UsageServiceLinkOrganizationProcedure,
			connect.WithSchema(accountsv1.File_delino_accounts_v1_usage_proto.Services().ByName("UsageService").Methods().ByName("LinkOrganization")),
			connect.WithGRPCWeb(), auth,
		),
	}
}
