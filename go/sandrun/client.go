// SPDX-License-Identifier: Apache-2.0

// Package sandrun is the Go SDK of the SandRun public API. It gives programs, the
// SandRun CLI and the SandRun MCP server one client for the Connect RPC services
// of delino.sandrun.v1, with helpers for pagination, the queue watch, dev
// session commands and dev session file sync and download.
//
// The owning contract is docs/packages-sandrun-sdk-foundation.md. The SDK
// keeps credentials in memory only, sends them only to the configured API
// origin and logs nothing unless the caller passes a logger. It never logs
// request messages, credentials, command arguments, environment values,
// command output or file contents.
package sandrun

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// DefaultBaseURL is the production API origin.
const DefaultBaseURL = "https://sandrun.api.delino.io"

// APIKeyPrefix is the fixed prefix of personal API keys. The server tells a
// personal API key and a Logto access token apart by it.
const APIKeyPrefix = "sandrun_"

// TokenSource returns the current credential: a Logto access token for the
// API resource https://sandrun.api.delino.io, or a personal API key. The SDK
// calls it before every RPC, so it should cache a token until shortly
// before it expires. An empty token or a failure other than a network or
// context error produces a [CredentialError].
type TokenSource func(ctx context.Context) (string, error)

// Options configures a Client.
type Options struct {
	// BaseURL is the API origin, for example https://sandrun.api.delino.io or
	// http://127.0.0.1:18400 for a local control plane. The origin must
	// have a hostname. A nonempty port must be between 0 and 65535.
	// The default client uses HTTP/2 without TLS (h2c with prior knowledge)
	// for an http:// origin and does not fall back to HTTP/1.1, so an
	// HTTP/1.1-only cleartext server fails. To reach one, set HTTPClient with
	// a Transport that speaks HTTP/1.1. The origin must not have a path,
	// query, fragment or user info.
	// Empty means DefaultBaseURL.
	BaseURL string
	// APIKey is a personal API key (sandrun_...). Set exactly one of APIKey and
	// TokenSource.
	APIKey string
	// TokenSource returns a Logto access token (or a personal API key).
	TokenSource TokenSource
	// HTTPClient overrides the HTTP client. The SDK uses its Transport when
	// set (otherwise the default h2c transport for http:// origins), keeps its
	// timeout, never follows redirects and uses no cookie jar.
	HTTPClient *http.Client
	// Logger receives debug records about RPC failures, retries and
	// reconnects. Nil logs nothing.
	Logger *slog.Logger
}

// Client is a SandRun API client. It is safe for concurrent use.
type Client struct {
	baseURL    string
	credential credential
	logger     *slog.Logger
	timing     timing

	organizations  OrganizationService
	ownSandLinks   OwnSandLinkService
	gitHub         sandrunv1connect.GitHubServiceClient
	runnerProfiles sandrunv1connect.RunnerProfileServiceClient
	work           sandrunv1connect.WorkServiceClient
	apiKeys        sandrunv1connect.ApiKeyServiceClient
	audit          sandrunv1connect.AuditServiceClient
	devSessions    sandrunv1connect.DevSessionServiceClient
}

// timing holds the delays of the helpers. Tests shorten them.
type timing struct {
	// backoffMin and backoffMax bound the reconnect delay of WatchQueue
	// and the retry delay of exec continuations.
	backoffMin, backoffMax time.Duration
	// retryBudget bounds exec retries without progress, each write chunk,
	// and the time between accepted bytes during a read.
	retryBudget time.Duration
	// waitInterval is the default polling interval of WaitDevSession.
	waitInterval time.Duration
}

func defaultTiming() timing {
	return timing{
		backoffMin:   time.Second,
		backoffMax:   30 * time.Second,
		retryBudget:  2 * time.Minute,
		waitInterval: 2 * time.Second,
	}
}

// ErrNoCredential reports a client without an API key or token source.
var ErrNoCredential = errors.New("sandrun: no credential: set Options.APIKey or Options.TokenSource")

// New returns a client.
func New(opts Options) (*Client, error) {
	base := opts.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	// Accept one trailing slash as the root path of the origin. Trimming
	// every slash would accept a path such as "//" as an origin.
	base = strings.TrimSuffix(base, "/")
	origin, err := url.Parse(base)
	// Host can contain a port even when Hostname is empty.
	if err != nil || origin.Hostname() == "" || (origin.Scheme != "https" && origin.Scheme != "http") {
		return nil, errors.New("sandrun: invalid base URL: want an http or https origin")
	}
	// url.Parse drops an empty fragment and records a bare "?" only as
	// ForceQuery, so check the raw string. The Connect clients append the
	// RPC path to the origin, which a query or fragment marker would
	// swallow.
	if strings.ContainsAny(base, "?#") || origin.Path != "" || origin.RawQuery != "" || origin.User != nil || origin.Opaque != "" {
		return nil, errors.New("sandrun: invalid base URL: want an origin without path, query, fragment or user info")
	}
	if port := origin.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return nil, errors.New("sandrun: invalid base URL: want a port between 0 and 65535")
		}
	}
	var cred credential
	switch {
	case opts.APIKey != "" && opts.TokenSource != nil:
		return nil, errors.New("sandrun: set only one of Options.APIKey and Options.TokenSource")
	case opts.APIKey != "":
		cred = staticCredential(opts.APIKey)
	case opts.TokenSource != nil:
		cred = tokenCredential(opts.TokenSource)
	default:
		return nil, ErrNoCredential
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	c := &Client{
		baseURL:    base,
		credential: cred,
		logger:     logger,
		timing:     defaultTiming(),
	}
	hc := newHTTPClient(opts.HTTPClient, origin)
	o := connect.WithInterceptors(&authInterceptor{client: c})
	c.organizations = sandrunv1connect.NewOrganizationServiceClient(hc, base, o)
	c.ownSandLinks = sandrunv1connect.NewOwnSandLinkServiceClient(hc, base, o)
	c.gitHub = sandrunv1connect.NewGitHubServiceClient(hc, base, o)
	c.runnerProfiles = sandrunv1connect.NewRunnerProfileServiceClient(hc, base, o)
	c.work = sandrunv1connect.NewWorkServiceClient(hc, base, o)
	c.apiKeys = sandrunv1connect.NewApiKeyServiceClient(hc, base, o)
	c.audit = sandrunv1connect.NewAuditServiceClient(hc, base, o)
	c.devSessions = sandrunv1connect.NewDevSessionServiceClient(hc, base, o)
	return c, nil
}

// BaseURL returns the configured API origin.
func (c *Client) BaseURL() string { return c.baseURL }

// UsesAPIKey reports whether the client authenticates with a static
// personal API key.
func (c *Client) UsesAPIKey() bool {
	_, ok := c.credential.(staticCredential)
	return ok
}

// The service accessors return the generated Connect clients of
// delino.sandrun.v1. Every call sends the client's credential; errors are
// *connect.Error values with the server's Connect code.

// OrganizationService exposes organization reads and SandRun settings.
// Accounts owns the organization lifecycle.
type OrganizationService interface {
	GetOrganization(context.Context, *connect.Request[sandrunv1.GetOrganizationRequest]) (*connect.Response[sandrunv1.GetOrganizationResponse], error)
	ListOrganizations(context.Context, *connect.Request[sandrunv1.ListOrganizationsRequest]) (*connect.Response[sandrunv1.ListOrganizationsResponse], error)
	UpdateOrganizationSettings(context.Context, *connect.Request[sandrunv1.UpdateOrganizationSettingsRequest]) (*connect.Response[sandrunv1.UpdateOrganizationSettingsResponse], error)
}

// OwnSandLinkService reads the automatic link to the same organization.
type OwnSandLinkService interface {
	GetOwnSandLink(context.Context, *connect.Request[sandrunv1.GetOwnSandLinkRequest]) (*connect.Response[sandrunv1.GetOwnSandLinkResponse], error)
}

// Organizations returns the OrganizationService client.
func (c *Client) Organizations() OrganizationService { return c.organizations }

// OwnSandLinks returns the OwnSandLinkService client.
func (c *Client) OwnSandLinks() OwnSandLinkService { return c.ownSandLinks }

// GitHub returns the GitHubService client.
func (c *Client) GitHub() sandrunv1connect.GitHubServiceClient { return c.gitHub }

// RunnerProfiles returns the RunnerProfileService client.
func (c *Client) RunnerProfiles() sandrunv1connect.RunnerProfileServiceClient {
	return c.runnerProfiles
}

// Work returns the WorkService client (requests, runners, capacity and the
// raw queue watch stream; prefer WatchQueue for the queue watch).
func (c *Client) Work() sandrunv1connect.WorkServiceClient { return c.work }

// APIKeys returns the ApiKeyService client.
func (c *Client) APIKeys() sandrunv1connect.ApiKeyServiceClient { return c.apiKeys }

// Audit returns the AuditService client.
func (c *Client) Audit() sandrunv1connect.AuditServiceClient { return c.audit }

// DevSessions returns the DevSessionService client. To retry CreateDevSession,
// reuse its UUID v7 ClientRequestId, profile ID and label. Prefer Exec, AttachExec,
// WaitDevSession, Sync and Download for commands, readiness and transfers.
func (c *Client) DevSessions() sandrunv1connect.DevSessionServiceClient { return c.devSessions }

// errCleartextProxy is the error of the default client for a cleartext origin
// that the proxy settings of the environment route through a proxy. It names
// neither the origin nor the proxy, so it never discloses a proxy credential.
// The Connect code failed_precondition is permanent, so the retry loops of
// Exec, AttachExec and WatchQueue stop at once instead of retrying a setting
// that no retry can change.
var errCleartextProxy = connect.NewError(connect.CodeFailedPrecondition, errors.New("sandrun: the default client uses HTTP/2 without TLS (h2c) for an http:// origin and cannot send it through a proxy; use an https:// origin, exclude the origin with NO_PROXY, or set Options.HTTPClient"))

// proxyFromEnvironment selects the proxy of a request in the default client.
// http.ProxyFromEnvironment reads the proxy variables once per process, so
// tests replace this variable.
var proxyFromEnvironment = http.ProxyFromEnvironment

// selectProxy selects the proxy of a request in the default client for an
// https:// origin.
func selectProxy(req *http.Request) (*url.URL, error) { return proxyFromEnvironment(req) }

// rejectProxyForCleartext wraps proxy selection for an http:// origin. Go
// forwards a cleartext request through an HTTPS proxy as HTTP/1.1 and sends
// the h2c preface to an HTTP proxy, so a selected proxy breaks the documented
// h2c-only policy. The transport returns the error before it dials.
func rejectProxyForCleartext(req *http.Request) (*url.URL, error) {
	proxy, err := proxyFromEnvironment(req)
	if err != nil {
		return nil, err
	}
	if proxy != nil {
		return nil, errCleartextProxy
	}
	return nil, nil
}

// newHTTPClient returns the HTTP client of the SDK. An http:// origin may
// use HTTP/2 with prior knowledge (h2c) for server streams; an https://
// origin negotiates HTTP/2 with ALPN. The default transport for an http://
// origin fails a request that the proxy settings of the environment route
// through a proxy, because the h2c-only policy has no proxy path. The client
// never follows redirects, so the credential never leaves the configured
// origin.
func newHTTPClient(base *http.Client, origin *url.URL) *http.Client {
	var rt http.RoundTripper
	if base != nil && base.Transport != nil {
		rt = base.Transport
	} else {
		t := &http.Transport{
			Proxy:                 selectProxy,
			DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:   10 * time.Second,
			IdleConnTimeout:       90 * time.Second,
			ExpectContinueTimeout: time.Second,
			ForceAttemptHTTP2:     true,
			Protocols:             new(http.Protocols),
		}
		if origin.Scheme == "http" {
			t.Proxy = rejectProxyForCleartext
			t.Protocols.SetUnencryptedHTTP2(true)
		} else {
			t.Protocols.SetHTTP1(true)
			t.Protocols.SetHTTP2(true)
		}
		rt = t
	}
	hc := &http.Client{
		Transport: roundUpTimeoutTransport{next: rt},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if base != nil {
		hc.Timeout = base.Timeout
	}
	return hc
}

// errorf returns an SDK error with the "sandrun: " prefix.
func errorf(format string, args ...any) error {
	return fmt.Errorf("sandrun: "+format, args...)
}
