// SPDX-License-Identifier: FSL-1.1-ALv2

package accounts

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
)

// Synthetic credential markers. Basic auth carries them form-encoded.
const (
	redirectTestClientID     = "redirect-client"
	redirectTestClientSecret = "redirect-secret"
)

// recordedRequest is the part of a request that the redirect tests compare.
type recordedRequest struct {
	method string
	host   string
	path   string
	auth   string
	body   string
}

// recorder is an HTTP handler that answers a fixed token response and records
// each request. A test uses it as a redirect target that must see no request.
type recorder struct {
	mu   sync.Mutex
	reqs []recordedRequest
}

func (r *recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	_ = req.ParseForm()
	r.mu.Lock()
	r.reqs = append(r.reqs, recordedRequest{
		method: req.Method,
		host:   req.Host,
		path:   req.URL.Path,
		auth:   req.Header.Get("Authorization"),
		body:   req.PostForm.Encode(),
	})
	r.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"access_token":"redirect-token","token_type":"Bearer","expires_in":3600}`))
}

func (r *recorder) requests() []recordedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedRequest(nil), r.reqs...)
}

func redirectTokenConfig(endpoint string, client *http.Client) TokenConfig {
	return TokenConfig{Endpoint: endpoint, ClientID: redirectTestClientID, ClientSecret: redirectTestClientSecret, HTTPClient: client}
}

// TestTokenSourceRefusesRedirectToAnotherOrigin covers the default client of
// NewTokenSource: the token request fails and the other origin sees nothing.
func TestTokenSourceRefusesRedirectToAnotherOrigin(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()

			other := &recorder{}
			otherSrv := httptest.NewServer(other)
			t.Cleanup(otherSrv.Close)
			var hits atomic.Int64
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				http.Redirect(w, r, otherSrv.URL+"/oidc/token", status)
			}))
			t.Cleanup(origin.Close)

			src := NewTokenSource(redirectTokenConfig(origin.URL+"/oidc/token", nil))
			token, err := src.Token(context.Background())
			if token != "" || !errors.Is(err, errCrossOriginRedirect) {
				t.Fatalf("token = %q, error = %v, want empty token and %v", token, err, errCrossOriginRedirect)
			}
			if strings.Contains(err.Error(), redirectTestClientSecret) {
				t.Fatalf("the error leaks the secret: %v", err)
			}
			if got := hits.Load(); got != 1 {
				t.Fatalf("the configured origin saw %d requests, want 1", got)
			}
			if got := other.requests(); len(got) != 0 {
				t.Fatalf("the other origin received %+v", got)
			}
		})
	}
}

// pinnedTransport sends every request to addr, whatever its URL host, so that
// a test can use host names that resolve nowhere (a subdomain).
func pinnedTransport(addr string) *http.Transport {
	var d net.Dialer
	return &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return d.DialContext(ctx, network, addr)
	}}
}

// TestDefaultClientRefusesRedirectToSubdomainAndKeepsSchemeAndPort covers the
// redirects that Go's own header stripping does not cover: a subdomain of the
// configured host keeps the Authorization header, and a 307 or 308 redirect
// repeats the form body.
func TestDefaultClientRefusesRedirectToSubdomainAndKeepsSchemeAndPort(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		status   int
		location func(port string) string
	}{
		{"subdomain 307", http.StatusTemporaryRedirect, func(port string) string { return "http://api.accounts.test:" + port + "/oidc/token" }},
		{"subdomain 308", http.StatusPermanentRedirect, func(port string) string { return "http://api.accounts.test:" + port + "/oidc/token" }},
		{"subdomain 302", http.StatusFound, func(port string) string { return "http://api.accounts.test:" + port + "/oidc/token" }},
		{"parent domain 307", http.StatusTemporaryRedirect, func(port string) string { return "http://test:" + port + "/oidc/token" }},
		{"other port 307", http.StatusTemporaryRedirect, func(port string) string { return "http://accounts.test:1" + port + "/oidc/token" }},
		{"default port", http.StatusTemporaryRedirect, func(string) string { return "http://accounts.test/oidc/token" }},
		{"https downgrade of the scheme", http.StatusTemporaryRedirect, func(port string) string { return "https://accounts.test:" + port + "/oidc/token" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := &recorder{}
			var port atomic.Value
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Host != "accounts.test:"+port.Load().(string) {
					// A request that the policy should have stopped.
					rec.ServeHTTP(w, r)
					return
				}
				rec.ServeHTTP(&discard{header: http.Header{}}, r)
				http.Redirect(w, r, tc.location(port.Load().(string)), tc.status)
			}))
			t.Cleanup(srv.Close)
			u, err := url.Parse(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			port.Store(u.Port())
			client := newDefaultHTTPClient()
			client.Transport = pinnedTransport(u.Host)

			src := NewTokenSource(redirectTokenConfig("http://accounts.test:"+u.Port()+"/oidc/token", client))
			token, err := src.Token(context.Background())
			if token != "" || !errors.Is(err, errCrossOriginRedirect) {
				t.Fatalf("token = %q, error = %v, want empty token and %v", token, err, errCrossOriginRedirect)
			}
			got := rec.requests()
			if len(got) != 1 || got[0].host != "accounts.test:"+u.Port() {
				t.Fatalf("requests = %+v, want only the request to the configured origin", got)
			}
		})
	}
}

// discard is a response writer that drops the response.
type discard struct{ header http.Header }

func (d *discard) Header() http.Header         { return d.header }
func (d *discard) Write(p []byte) (int, error) { return len(p), nil }
func (d *discard) WriteHeader(int)             {}

// TestTokenSourceFollowsRedirectWithinTheOrigin keeps the same-origin
// behavior: a 307 redirect repeats the request with its credentials and body.
func TestTokenSourceFollowsRedirectWithinTheOrigin(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	mux := http.NewServeMux()
	mux.HandleFunc("/oidc/token", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/oidc/token/v2", http.StatusTemporaryRedirect)
	})
	mux.Handle("/oidc/token/v2", rec)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	src := NewTokenSource(redirectTokenConfig(srv.URL+"/oidc/token", nil))
	token, err := src.Token(context.Background())
	if token != "redirect-token" || err != nil {
		t.Fatalf("token = %q, error = %v", token, err)
	}
	got := rec.requests()
	if len(got) != 1 || got[0].method != http.MethodPost || got[0].path != "/oidc/token/v2" || !strings.HasPrefix(got[0].auth, "Basic ") ||
		!strings.Contains(got[0].body, "grant_type=client_credentials") {
		t.Fatalf("redirected request = %+v", got)
	}
}

// TestDefaultClientsFollowRedirectWithALeadingZeroPort covers a redirect that
// spells the configured TCP port with a leading zero: the port is the same, so
// the token and usage requests reach the same origin with their credentials.
func TestDefaultClientsFollowRedirectWithALeadingZeroPort(t *testing.T) {
	t.Parallel()

	// respell serves next under /moved and redirects every other request there,
	// on the same host with the port written as 0<port>.
	respell := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/moved/") {
				http.StripPrefix("/moved", next).ServeHTTP(w, r)
				return
			}
			host, port, err := net.SplitHostPort(r.Host)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			http.Redirect(w, r, "http://"+net.JoinHostPort(host, "0"+port)+"/moved"+r.URL.Path, http.StatusTemporaryRedirect)
		})
	}

	rec := &recorder{}
	tokenSrv := httptest.NewServer(respell(rec))
	t.Cleanup(tokenSrv.Close)
	tokens := NewTokenSource(redirectTokenConfig(tokenSrv.URL+"/oidc/token", nil))
	usage := &usageRecorder{}
	inner := http.NewServeMux()
	inner.Handle(accountsv1connect.NewUsageServiceHandler(usage))
	var usageAuth atomic.Value
	api := httptest.NewServer(respell(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		usageAuth.Store(r.Header.Get("Authorization"))
		inner.ServeHTTP(w, r)
	})))
	t.Cleanup(api.Close)

	client := NewUsageClient(nil, api.URL, tokens)
	if _, err := client.ReportUsage(context.Background(), connect.NewRequest(&accountsv1.ReportUsageRequest{})); err != nil {
		t.Fatalf("ReportUsage: %v", err)
	}
	if got := rec.requests(); len(got) != 1 || got[0].path != "/oidc/token" || !strings.HasPrefix(got[0].auth, "Basic ") ||
		!strings.Contains(got[0].body, "grant_type=client_credentials") {
		t.Fatalf("redirected token request = %+v", got)
	}
	if got := usage.calls.Load(); got != 1 {
		t.Fatalf("the usage handler saw %d requests, want 1", got)
	}
	if got := usageAuth.Load(); got != "Bearer redirect-token" {
		t.Fatalf("redirected usage Authorization = %v", got)
	}
}

func TestTokenSourceStopsAfterTenRedirects(t *testing.T) {
	t.Parallel()

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "/loop", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	src := NewTokenSource(redirectTokenConfig(srv.URL+"/oidc/token", nil))
	_, err := src.Token(context.Background())
	if err == nil || errors.Is(err, errCrossOriginRedirect) {
		t.Fatalf("error = %v, want the redirect limit error", err)
	}
	if got := hits.Load(); got != 10 {
		t.Fatalf("requests = %d, want 10 (the first request and 9 redirects); error = %v", got, err)
	}
}

// TestSuppliedHTTPClientKeepsItsRedirectPolicy checks that the package changes
// only the client that it creates.
func TestSuppliedHTTPClientKeepsItsRedirectPolicy(t *testing.T) {
	t.Parallel()

	other := &recorder{}
	otherSrv := httptest.NewServer(other)
	t.Cleanup(otherSrv.Close)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherSrv.URL+"/oidc/token", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(origin.Close)

	// The supplied client has its own transport: a shared one would be closed
	// by the httptest servers that other parallel tests close.
	supplied := &http.Client{Timeout: time.Minute, Transport: http.DefaultTransport.(*http.Transport).Clone()}
	src := NewTokenSource(redirectTokenConfig(origin.URL+"/oidc/token", supplied))
	if token, err := src.Token(context.Background()); token != "redirect-token" || err != nil {
		t.Fatalf("token = %q, error = %v", token, err)
	}
	if supplied.CheckRedirect != nil || supplied.Timeout != time.Minute {
		t.Fatalf("the supplied client was changed: %+v", supplied)
	}
	if got := other.requests(); len(got) != 1 {
		t.Fatalf("the supplied client follows the redirect, but the other origin saw %+v", got)
	}
}

func TestDefaultHTTPClientKeepsTheTimeout(t *testing.T) {
	t.Parallel()

	client := newDefaultHTTPClient()
	if client.Timeout != 30*time.Second || client.CheckRedirect == nil {
		t.Fatalf("default client = %+v", client)
	}
	// A shared connection pool is closed by the httptest servers that other
	// tests close, which fails requests of this client in the middle of a
	// redirect chain.
	if client.Transport == nil || client.Transport == http.DefaultTransport {
		t.Fatalf("default client transport = %v, want its own transport", client.Transport)
	}
}

// usageRecorder is a UsageService that records the requests it receives.
type usageRecorder struct {
	accountsv1connect.UnimplementedUsageServiceHandler
	calls atomic.Int64
}

func (h *usageRecorder) ReportUsage(_ context.Context, req *connect.Request[accountsv1.ReportUsageRequest]) (*connect.Response[accountsv1.ReportUsageResponse], error) {
	h.calls.Add(1)
	if req.Header().Get("Authorization") == "" {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("no token"))
	}
	return connect.NewResponse(&accountsv1.ReportUsageResponse{}), nil
}

func (h *usageRecorder) LinkOrganization(context.Context, *connect.Request[accountsv1.LinkOrganizationRequest]) (*connect.Response[accountsv1.LinkOrganizationResponse], error) {
	h.calls.Add(1)
	return connect.NewResponse(&accountsv1.LinkOrganizationResponse{}), nil
}

// TestUsageClientRefusesRedirectToAnotherOrigin covers the default client of
// NewUsageClient for the unary RPC and for the gRPC-Web LinkOrganization
// call: the bearer token and the request never reach the other origin.
func TestUsageClientRefusesRedirectToAnotherOrigin(t *testing.T) {
	t.Parallel()

	tokenSrv := httptest.NewServer(&recorder{})
	t.Cleanup(tokenSrv.Close)
	tokens := NewTokenSource(redirectTokenConfig(tokenSrv.URL+"/oidc/token", nil))

	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()

			other := &recorder{}
			otherSrv := httptest.NewServer(other)
			t.Cleanup(otherSrv.Close)
			otherUsage := &usageRecorder{}
			otherMux := http.NewServeMux()
			otherMux.Handle(accountsv1connect.NewUsageServiceHandler(otherUsage))
			otherAPI := httptest.NewServer(otherMux)
			t.Cleanup(otherAPI.Close)
			var originHits atomic.Int64
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				originHits.Add(1)
				http.Redirect(w, r, otherAPI.URL+r.URL.Path, status)
			}))
			t.Cleanup(origin.Close)

			client := NewUsageClient(nil, origin.URL+"/", tokens)
			ctx := context.Background()
			if _, err := client.ReportUsage(ctx, connect.NewRequest(&accountsv1.ReportUsageRequest{})); err == nil || !strings.Contains(err.Error(), errCrossOriginRedirect.Error()) {
				t.Fatalf("ReportUsage error = %v, want %q", err, errCrossOriginRedirect)
			}
			if _, err := client.LinkOrganization(ctx, connect.NewRequest(&accountsv1.LinkOrganizationRequest{})); err == nil || !strings.Contains(err.Error(), errCrossOriginRedirect.Error()) {
				t.Fatalf("LinkOrganization error = %v, want %q", err, errCrossOriginRedirect)
			}
			if got := originHits.Load(); got != 2 {
				t.Fatalf("the configured origin saw %d requests, want 2", got)
			}
			if got := otherUsage.calls.Load(); got != 0 {
				t.Fatalf("the other origin handled %d requests, want 0", got)
			}
		})
	}
}

// TestUsageClientFollowsRedirectWithinTheOrigin keeps the same-origin
// behavior of the default usage client.
func TestUsageClientFollowsRedirectWithinTheOrigin(t *testing.T) {
	t.Parallel()

	tokenSrv := httptest.NewServer(&recorder{})
	t.Cleanup(tokenSrv.Close)
	tokens := NewTokenSource(redirectTokenConfig(tokenSrv.URL+"/oidc/token", nil))
	usage := &usageRecorder{}
	inner := http.NewServeMux()
	inner.Handle(accountsv1connect.NewUsageServiceHandler(usage))
	mux := http.NewServeMux()
	mux.Handle("/moved/", http.StripPrefix("/moved", inner))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/moved"+r.URL.Path, http.StatusTemporaryRedirect)
	})
	api := httptest.NewServer(mux)
	t.Cleanup(api.Close)

	client := NewUsageClient(nil, api.URL, tokens)
	if _, err := client.ReportUsage(context.Background(), connect.NewRequest(&accountsv1.ReportUsageRequest{})); err != nil {
		t.Fatalf("ReportUsage: %v", err)
	}
	if got := usage.calls.Load(); got != 1 {
		t.Fatalf("the usage handler saw %d requests, want 1", got)
	}
}

func TestSameOrigin(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		a, b string
		want bool
	}{
		{"identical", "https://accounts.api.delino.io/a", "https://accounts.api.delino.io/b?x=1", true},
		{"host case", "https://Accounts.API.delino.io", "https://accounts.api.delino.io", true},
		{"explicit default port", "https://accounts.api.delino.io", "https://accounts.api.delino.io:443", true},
		{"explicit default http port", "http://accounts.test", "http://accounts.test:80", true},
		{"leading-zero default port", "https://accounts.test", "https://accounts.test:0443", true},
		{"leading-zero default http port", "http://accounts.test:00080", "http://accounts.test", true},
		{"leading-zero port", "http://accounts.test:8080", "http://accounts.test:08080", true},
		{"leading-zero port in the first URL", "http://accounts.test:08080", "http://accounts.test:8080", true},
		{"leading-zero other port", "http://accounts.test:8080", "http://accounts.test:08081", false},
		{"port beyond the TCP range is not truncated", "http://accounts.test:80", "http://accounts.test:65616", false},
		{"user info is not part of the origin", "https://accounts.test", "https://user@accounts.test", true},
		{"subdomain", "https://accounts.api.delino.io", "https://evil.accounts.api.delino.io", false},
		{"parent domain", "https://accounts.api.delino.io", "https://api.delino.io", false},
		{"suffix lookalike", "https://accounts.api.delino.io", "https://accounts.api.delino.io.evil.test", false},
		{"other port", "https://accounts.test", "https://accounts.test:8443", false},
		{"scheme downgrade", "https://accounts.test", "http://accounts.test", false},
		{"http to https on another default port", "http://accounts.test", "https://accounts.test", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			a, err := url.Parse(tc.a)
			if err != nil {
				t.Fatal(err)
			}
			b, err := url.Parse(tc.b)
			if err != nil {
				t.Fatal(err)
			}
			if got := sameOrigin(a, b); got != tc.want {
				t.Fatalf("sameOrigin(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}
