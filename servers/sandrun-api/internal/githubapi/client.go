// SPDX-License-Identifier: FSL-1.1-ALv2

// Package githubapi is the GitHub REST client of sandrun-api for the SandRun
// GitHub App. It sends REST requests with net/http and signs the RS256 app JWT
// with go-jose. The client reads installation state and caches access tokens
// until shortly before they expire. It handles organization runner groups, JIT
// configurations, runner lookup and removal, user installation and organization
// administrator checks with OAuth, and app webhook deliveries with redelivery.
// It also verifies webhook signatures.
//
// Every GitHub API error is logged with its operation and HTTP status. Tokens,
// JIT configurations, OAuth codes and response bodies are never logged. The
// owning contract is the GitHub App integration section of
// docs/servers-sandrun-api-foundation.md.
package githubapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// APIVersion is the X-GitHub-Api-Version that SandRun sends.
const APIVersion = "2026-03-10"

// maxResponseBytes bounds a GitHub response body that SandRun reads.
const maxResponseBytes = 4 << 20

// maxRateLimitBodyBytes bounds the JSON error body inspected for a secondary limit.
const maxRateLimitBodyBytes = 8 << 10

// tokenRefreshMargin renews a cached installation token this long before it
// expires.
const tokenRefreshMargin = 5 * time.Minute

// Config configures a Client.
type Config struct {
	AppID        int64
	ClientID     string
	ClientSecret string
	PrivateKey   *rsa.PrivateKey
	Slug         string
	// APIOrigin is the REST API origin (https://api.github.com).
	APIOrigin string
	// WebOrigin serves the installation page and the OAuth code exchange
	// (https://github.com).
	WebOrigin string
}

// Client calls the GitHub REST API as the SandRun GitHub App.
type Client struct {
	cfg    Config
	http   *http.Client
	logger *slog.Logger
	now    func() time.Time

	mu     sync.Mutex
	tokens map[int64]cachedToken
}

type cachedToken struct {
	token  string
	expiry time.Time
}

// New returns a client. httpClient nil selects a client with a 30-second
// timeout; now nil selects time.Now.
func New(cfg Config, httpClient *http.Client, logger *slog.Logger, now func() time.Time) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	if now == nil {
		now = time.Now
	}
	cfg.APIOrigin = strings.TrimSuffix(cfg.APIOrigin, "/")
	cfg.WebOrigin = strings.TrimSuffix(cfg.WebOrigin, "/")
	return &Client{cfg: cfg, http: httpClient, logger: logger, now: now, tokens: map[int64]cachedToken{}}
}

// AppID returns the numeric app ID.
func (c *Client) AppID() int64 { return c.cfg.AppID }

// Error is a GitHub API answer with an unexpected status. It holds no
// response body, because a body can echo request data.
type Error struct {
	Op     string
	Status int

	rateLimited bool
	// bodyUnread marks a 403 whose body the client did not read to the end: the
	// read failed, or the body is over maxRateLimitBodyBytes. Without the whole
	// body the client cannot tell a secondary rate limit from a permission
	// refusal, so the caller must treat the answer as transient.
	bodyUnread bool
}

func (e *Error) Error() string { return fmt.Sprintf("github %s: HTTP %d", e.Op, e.Status) }

// StatusOf returns the HTTP status of a GitHub API error, or 0.
func StatusOf(err error) int {
	var e *Error
	if errors.As(err, &e) {
		return e.Status
	}
	return 0
}

// IsRateLimited reports a 429 or a 403 with a GitHub rate-limit header or message.
func IsRateLimited(err error) bool {
	var e *Error
	return errors.As(err, &e) && (e.Status == http.StatusTooManyRequests || e.rateLimited)
}

// IsUnclassifiedForbidden reports a 403 that the client could not check for a
// secondary rate limit, because the body read failed or the body is over the
// classification limit. A caller that retries rate limits retries this answer
// as well.
func IsUnclassifiedForbidden(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.bodyUnread
}

// ErrRunnerRefused is the answer of DeleteRunner when GitHub refuses the
// removal with 422. GitHub documents only 204 and 422 for this endpoint and
// does not document the answer for a runner that runs a job, and it documents
// 422 for other validation failures and for endpoint spam as well. SandRun
// reads no message. A caller that needs the cause reads the documented busy
// flag of the runner (GetRunner) before it treats the refusal as "the runner
// took a job".
var ErrRunnerRefused = errors.New("github refused the runner removal")

// IsNotFound reports a 404 answer.
func IsNotFound(err error) bool { return StatusOf(err) == http.StatusNotFound }

// AppJWT returns a new app JWT: RS256, iat 60 seconds in the past for clock
// drift, exp 9 minutes ahead (GitHub accepts at most 10) and iss the client
// ID, as GitHub recommends.
func (c *Client) AppJWT() (string, error) {
	now := c.now().Unix()
	opts := (&jose.SignerOptions{}).WithType("JWT")
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: c.cfg.PrivateKey}, opts)
	if err != nil {
		return "", fmt.Errorf("sign the app JWT: %w", err)
	}
	claims := jwt.Claims{
		Issuer:   c.cfg.ClientID,
		IssuedAt: jwt.NewNumericDate(time.Unix(now-60, 0)),
		Expiry:   jwt.NewNumericDate(time.Unix(now+9*60, 0)),
	}
	token, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		return "", fmt.Errorf("sign the app JWT: %w", err)
	}
	return token, nil
}

// request is one GitHub call.
type request struct {
	op     string
	method string
	url    string
	// auth is the bearer token; empty sends none.
	auth string
	body any
	// form sends an application/x-www-form-urlencoded body instead.
	form url.Values
	// ok lists the statuses that succeed; out receives their JSON body.
	ok  []int
	out any
	// installationID identifies the cache entry to check on a 401.
	installationID int64
}

// do sends a request and decodes the answer. It returns the response
// headers of a successful answer.
func (c *Client) do(ctx context.Context, r request) (http.Header, error) {
	var body io.Reader
	contentType := ""
	switch {
	case r.form != nil:
		body = strings.NewReader(r.form.Encode())
		contentType = "application/x-www-form-urlencoded"
	case r.body != nil:
		b, err := json.Marshal(r.body)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
		contentType = "application/json"
	}
	req, err := http.NewRequestWithContext(ctx, r.method, r.url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", APIVersion)
	req.Header.Set("User-Agent", "sandrun-api")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if r.form != nil {
		// The OAuth endpoint answers form-encoded unless JSON is accepted.
		req.Header.Set("Accept", "application/json")
	}
	if r.auth != "" {
		req.Header.Set("Authorization", "Bearer "+r.auth)
	}
	if err := api.CheckTeardown(ctx); err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			c.logger.WarnContext(ctx, "github_api_error", slog.String("op", r.op), slog.Int("status", 0), slog.String("error", "request failed"))
		}
		// The error of net/http names the URL, which holds no secret.
		return nil, fmt.Errorf("github %s: %w", r.op, err)
	}
	defer resp.Body.Close()
	for _, s := range r.ok {
		if resp.StatusCode != s {
			continue
		}
		if r.out == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
			return resp.Header, nil
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
		if err != nil && ctx.Err() != nil {
			// The caller canceled or timed out while the body was read. Return the
			// context error, like the transport path above, and drop the partial page.
			return nil, fmt.Errorf("github %s: %w", r.op, ctx.Err())
		}
		if err != nil || len(data) > maxResponseBytes || json.Unmarshal(data, r.out) != nil {
			c.logger.WarnContext(ctx, "github_api_error", slog.String("op", r.op), slog.Int("status", resp.StatusCode), slog.String("error", "invalid response body"))
			return nil, fmt.Errorf("github %s: invalid response body", r.op)
		}
		return resp.Header, nil
	}
	errorBody := io.LimitReader(resp.Body, maxResponseBytes)
	apiErr := &Error{Op: r.op, Status: resp.StatusCode}
	if resp.StatusCode == http.StatusForbidden {
		// GitHub can report a secondary limit in the message alone.
		_, retryAfterErr := strconv.ParseUint(resp.Header.Get("Retry-After"), 10, 64)
		apiErr.rateLimited = resp.Header.Get("X-RateLimit-Remaining") == "0" || retryAfterErr == nil
		if !apiErr.rateLimited {
			var readErr error
			apiErr.rateLimited, readErr = secondaryRateLimitMessage(errorBody)
			// An error is a timeout, a transport failure or a body over the
			// limit, not a complete ordinary 403. Do not rely on ctx.Err():
			// the parent context can stay active when the shorter HTTP
			// deadline fires.
			apiErr.bodyUnread = readErr != nil
		}
	}
	_, _ = io.Copy(io.Discard, errorBody)
	if resp.StatusCode == http.StatusUnauthorized && r.installationID != 0 {
		c.dropToken(r.installationID, r.auth)
	}
	c.logger.WarnContext(ctx, "github_api_error", slog.String("op", r.op), slog.Int("status", resp.StatusCode))
	return nil, apiErr
}

// errRateLimitBodyTooLarge reports an error body over maxRateLimitBodyBytes.
var errRateLimitBodyTooLarge = errors.New("github error body is over the classification limit")

// secondaryRateLimitMessage reports whether the body names a secondary rate
// limit. It returns an error when it did not read the whole body: the read
// failed, or the body is over maxRateLimitBodyBytes.
func secondaryRateLimitMessage(body io.Reader) (bool, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxRateLimitBodyBytes+1))
	if err != nil {
		return false, err
	}
	if len(data) > maxRateLimitBodyBytes {
		return false, errRateLimitBodyTooLarge
	}
	var response struct {
		Message string `json:"message"`
	}
	return json.Unmarshal(data, &response) == nil &&
		strings.HasPrefix(strings.ToLower(response.Message), "you have exceeded a secondary rate limit"), nil
}

func (c *Client) api(path string) string { return c.cfg.APIOrigin + path }

// InstallationState is the current suspension state and account login.
type InstallationState struct {
	Suspended bool
	Login     string
	// AccountID is the numeric ID of the installation's account. It stays the
	// same when the account login changes.
	AccountID int64
}

// InstallationState reads the current installation state with the app JWT.
// GitHub can answer this request even when it refuses to issue an installation token.
func (c *Client) InstallationState(ctx context.Context, installationID int64) (InstallationState, error) {
	jwt, err := c.AppJWT()
	if err != nil {
		return InstallationState{}, err
	}
	var out struct {
		ID          int64           `json:"id"`
		Account     Account         `json:"account"`
		SuspendedAt json.RawMessage `json:"suspended_at"`
	}
	if _, err := c.do(ctx, request{op: "get_installation", method: http.MethodGet,
		url: c.api("/app/installations/" + strconv.FormatInt(installationID, 10)), auth: jwt,
		ok: []int{http.StatusOK}, out: &out}); err != nil {
		return InstallationState{}, err
	}
	if out.ID != installationID {
		return InstallationState{}, errors.New("github get_installation: unexpected installation ID")
	}
	// An explicit null means active. A missing field or invalid timestamp
	// cannot confirm either state.
	var suspendedAt *time.Time
	if len(out.SuspendedAt) == 0 || json.Unmarshal(out.SuspendedAt, &suspendedAt) != nil {
		return InstallationState{}, errors.New("github get_installation: invalid or missing suspended_at")
	}
	login := out.Account.Login
	if login == "" || strings.TrimSpace(login) != login {
		return InstallationState{}, errors.New("github get_installation: invalid or missing account login")
	}
	return InstallationState{Suspended: suspendedAt != nil, Login: login, AccountID: out.Account.ID}, nil
}

// InstallationToken returns an installation access token, from the cache
// while it is valid for more than tokenRefreshMargin.
func (c *Client) InstallationToken(ctx context.Context, installationID int64) (string, error) {
	now := c.now()
	c.mu.Lock()
	t, ok := c.tokens[installationID]
	c.mu.Unlock()
	if ok && now.Add(tokenRefreshMargin).Before(t.expiry) {
		return t.token, nil
	}
	jwt, err := c.AppJWT()
	if err != nil {
		return "", err
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if _, err := c.do(ctx, request{op: "create_installation_token", method: http.MethodPost,
		url: c.api("/app/installations/" + strconv.FormatInt(installationID, 10) + "/access_tokens"), auth: jwt,
		ok: []int{http.StatusCreated}, out: &out}); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", errors.New("github create_installation_token: empty token")
	}
	if out.ExpiresAt.IsZero() {
		// GitHub documents a 1-hour lifetime.
		out.ExpiresAt = now.Add(time.Hour)
	}
	c.mu.Lock()
	c.tokens[installationID] = cachedToken{token: out.Token, expiry: out.ExpiresAt}
	c.mu.Unlock()
	return out.Token, nil
}

func (c *Client) dropToken(installationID int64, rejectedToken string) {
	c.mu.Lock()
	if cached, ok := c.tokens[installationID]; ok && cached.token == rejectedToken {
		delete(c.tokens, installationID)
	}
	c.mu.Unlock()
}

// installationRequest sends a request with the installation token.
func (c *Client) installationRequest(ctx context.Context, installationID int64, r request) (http.Header, error) {
	token, err := c.InstallationToken(ctx, installationID)
	if err != nil {
		return nil, err
	}
	r.auth = token
	r.installationID = installationID
	return c.do(ctx, r)
}

// RunnerGroup is a self-hosted runner group of an organization.
type RunnerGroup struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Visibility string `json:"visibility"`
	Default    bool   `json:"default"`
}

// maxListPages is the number of requests that a paginated list makes.
const maxListPages = 50

// errListIncomplete reports a list whose last permitted page was full while
// the reported total count exceeded the collected items. The caller must not
// treat the collected prefix as the whole list: a missing installation or
// runner group would look absent.
func errListIncomplete(op string, collected int) error {
	return fmt.Errorf("github %s: pagination limit of %d pages reached with %d items collected and more reported", op, maxListPages, collected)
}

func orgPath(org string) string { return "/orgs/" + url.PathEscape(org) + "/actions" }

// RunnerGroups lists the runner groups of the installation's organization.
func (c *Client) RunnerGroups(ctx context.Context, installationID int64, org string) ([]RunnerGroup, error) {
	var all []RunnerGroup
	for page := 1; page <= maxListPages; page++ {
		var out struct {
			TotalCount   int           `json:"total_count"`
			RunnerGroups []RunnerGroup `json:"runner_groups"`
		}
		q := url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}}
		if _, err := c.installationRequest(ctx, installationID, request{op: "list_runner_groups", method: http.MethodGet,
			url: c.api(orgPath(org) + "/runner-groups?" + q.Encode()), ok: []int{http.StatusOK}, out: &out}); err != nil {
			return nil, err
		}
		all = append(all, out.RunnerGroups...)
		if len(out.RunnerGroups) < 100 || len(all) >= out.TotalCount {
			return all, nil
		}
	}
	return nil, errListIncomplete("list_runner_groups", len(all))
}

// Runner is a self-hosted runner of an organization.
type Runner struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	RunnerGroupID int64  `json:"runner_group_id"`
	Status        string `json:"status"`
	Busy          bool   `json:"busy"`
	Ephemeral     bool   `json:"ephemeral"`
}

// JITConfig is the answer of GenerateJITConfig. EncodedJITConfig is a
// secret: pass it only to the runner and never store or log it.
type JITConfig struct {
	Runner           Runner `json:"runner"`
	EncodedJITConfig string `json:"encoded_jit_config"`
}

// ErrRunnerNameTaken is the 409 answer of GenerateJITConfig. GitHub does
// not document the cause of 409; a runner with the same name is the likely
// one.
var ErrRunnerNameTaken = errors.New("github refused the JIT configuration with 409 (a runner with the name may exist)")

// GenerateJITConfig creates a JIT runner configuration with
// POST /orgs/{org}/actions/runners/generate-jitconfig.
func (c *Client) GenerateJITConfig(ctx context.Context, installationID int64, org, name string, runnerGroupID int64, labels []string) (*JITConfig, error) {
	var out JITConfig
	_, err := c.installationRequest(ctx, installationID, request{op: "generate_jitconfig", method: http.MethodPost,
		url:  c.api(orgPath(org) + "/runners/generate-jitconfig"),
		body: map[string]any{"name": name, "runner_group_id": runnerGroupID, "labels": labels},
		ok:   []int{http.StatusCreated}, out: &out})
	if StatusOf(err) == http.StatusConflict {
		return nil, ErrRunnerNameTaken
	}
	if err != nil {
		return nil, err
	}
	if out.EncodedJITConfig == "" || out.Runner.ID == 0 {
		return nil, errors.New("github generate_jitconfig: incomplete response")
	}
	return &out, nil
}

// FindRunner returns the runner of the organization with the exact name,
// or nil.
func (c *Client) FindRunner(ctx context.Context, installationID int64, org, name string) (*Runner, error) {
	var out struct {
		Runners []Runner `json:"runners"`
	}
	q := url.Values{"name": {name}, "per_page": {"100"}}
	if _, err := c.installationRequest(ctx, installationID, request{op: "list_runners", method: http.MethodGet,
		url: c.api(orgPath(org) + "/runners?" + q.Encode()), ok: []int{http.StatusOK}, out: &out}); err != nil {
		return nil, err
	}
	for i := range out.Runners {
		if out.Runners[i].Name == name {
			return &out.Runners[i], nil
		}
	}
	return nil, nil
}

// maxRunnerListPages bounds ListRunners. GitHub returns at most 100 runners per page.
const maxRunnerListPages = 100

// ListRunners lists every runner of the installation's organization. It
// returns an error unless it read the whole listing, so a caller can treat the
// absence of an ID in the result as complete. The listing is whole only when
// it holds at least as many runners as the total_count of its last page.
func (c *Client) ListRunners(ctx context.Context, installationID int64, org string) ([]Runner, error) {
	var all []Runner
	for page := 1; page <= maxRunnerListPages; page++ {
		var out struct {
			TotalCount *int     `json:"total_count"`
			Runners    []Runner `json:"runners"`
		}
		q := url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}}
		if _, err := c.installationRequest(ctx, installationID, request{op: "list_runners", method: http.MethodGet,
			url: c.api(orgPath(org) + "/runners?" + q.Encode()), ok: []int{http.StatusOK}, out: &out}); err != nil {
			return nil, err
		}
		if out.TotalCount == nil {
			return nil, errors.New("github list_runners: the response has no total_count")
		}
		all = append(all, out.Runners...)
		if len(all) >= *out.TotalCount {
			return all, nil
		}
		if len(out.Runners) < 100 {
			return nil, fmt.Errorf("github list_runners: incomplete listing: %d of %d reported runners on %d pages", len(all), *out.TotalCount, page)
		}
	}
	return nil, errors.New("github list_runners: the organization has more runners than SandRun lists")
}

// GetRunner reads one runner of the organization with
// GET /orgs/{org}/actions/runners/{runner_id}, including its documented busy
// flag. It returns nil with a nil error when GitHub answers 404. A 404 proves
// absence only under the login that GitHub currently gives the organization:
// the former login of a renamed organization answers 404 as well.
func (c *Client) GetRunner(ctx context.Context, installationID int64, org string, runnerID int64) (*Runner, error) {
	const op = "get_runner"
	var out Runner
	_, err := c.installationRequest(ctx, installationID, request{op: op, method: http.MethodGet,
		url: c.api(orgPath(org) + "/runners/" + strconv.FormatInt(runnerID, 10)), ok: []int{http.StatusOK}, out: &out})
	var apiErr *Error
	if errors.As(err, &apiErr) && apiErr.Op == op && apiErr.Status == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if out.ID != runnerID {
		return nil, errors.New("github get_runner: response identifies another runner")
	}
	return &out, nil
}

// RunnerExists checks whether GitHub has the specified registration under the
// organization login. A false answer proves absence only under the login that
// GitHub currently gives the organization: the former login of a renamed
// organization answers 404 as well.
func (c *Client) RunnerExists(ctx context.Context, installationID int64, org string, runnerID int64) (bool, error) {
	runner, err := c.GetRunner(ctx, installationID, org, runnerID)
	return runner != nil, err
}

const deleteRunnerOp = "delete_runner"

// RunnerDeletionStatus returns the HTTP status of a runner DELETE error, or 0.
func RunnerDeletionStatus(err error) int {
	var apiErr *Error
	if errors.As(err, &apiErr) && apiErr.Op == deleteRunnerOp {
		return apiErr.Status
	}
	return 0
}

// ErrRunnerNotFound is the answer of DeleteRunner when the runner DELETE gets
// 404. The organization login of the request can be a former login of a renamed
// organization, or the response can hide an access state, so the answer does
// not prove that the registration is absent. The caller confirms absence under
// the current login of the installation.
var ErrRunnerNotFound = errors.New("github answered 404 for the runner removal")

// DeleteRunner removes a runner registration. A 404 from the runner DELETE
// returns ErrRunnerNotFound. A 422 from the runner DELETE returns ErrRunnerRefused.
func (c *Client) DeleteRunner(ctx context.Context, installationID int64, org string, runnerID int64) error {
	_, err := c.installationRequest(ctx, installationID, request{op: deleteRunnerOp, method: http.MethodDelete,
		url: c.api(orgPath(org) + "/runners/" + strconv.FormatInt(runnerID, 10)), ok: []int{http.StatusNoContent}})
	switch RunnerDeletionStatus(err) {
	case http.StatusNotFound:
		return ErrRunnerNotFound
	case http.StatusUnprocessableEntity:
		return ErrRunnerRefused
	}
	return err
}

// ErrBadCode is the answer of ExchangeCode for a code that GitHub does not
// accept (expired, used or of another app).
var ErrBadCode = errors.New("github rejected the OAuth code")

// ExchangeCode exchanges an OAuth code of the installation callback for a
// user access token. The caller discards the token after its check.
func (c *Client) ExchangeCode(ctx context.Context, code string) (string, error) {
	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	form := url.Values{"client_id": {c.cfg.ClientID}, "client_secret": {c.cfg.ClientSecret}, "code": {code}}
	if _, err := c.do(ctx, request{op: "exchange_oauth_code", method: http.MethodPost, url: c.cfg.WebOrigin + "/login/oauth/access_token",
		form: form, ok: []int{http.StatusOK}, out: &out}); err != nil {
		return "", err
	}
	if out.AccessToken == "" {
		// GitHub answers an invalid code with 200 and an `error` field (for
		// example bad_verification_code); the web flow error names are not
		// documented, so any answer without a token counts as a bad code.
		c.logger.WarnContext(ctx, "github_api_error", slog.String("op", "exchange_oauth_code"), slog.Int("status", http.StatusOK), slog.String("oauth_error", safeCode(out.Error)))
		return "", ErrBadCode
	}
	return out.AccessToken, nil
}

// safeCode keeps a short identifier-like error code for the log.
func safeCode(s string) string {
	if len(s) > 64 {
		return "other"
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c == '_' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9') {
			return "other"
		}
	}
	return s
}

// Account is the account of an installation.
type Account struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Type  string `json:"type"`
}

// Installation is an installation as GET /user/installations and the
// installation webhook report it.
type Installation struct {
	ID          int64   `json:"id"`
	AppID       int64   `json:"app_id"`
	Account     Account `json:"account"`
	TargetType  string  `json:"target_type"`
	SuspendedAt *string `json:"suspended_at"`
}

// IsOrganization reports an installation on an organization account.
// GitHub's example payload pairs account.type "User" with target_type
// "Organization", so SandRun requires both fields to say Organization.
func (i Installation) IsOrganization() bool {
	return i.TargetType == "Organization" && i.Account.Type == "Organization"
}

// UserInstallations lists the installations of the app that the user
// access token can access.
func (c *Client) UserInstallations(ctx context.Context, userToken string) ([]Installation, error) {
	var all []Installation
	for page := 1; page <= maxListPages; page++ {
		var out struct {
			TotalCount    int            `json:"total_count"`
			Installations []Installation `json:"installations"`
		}
		q := url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}}
		if _, err := c.do(ctx, request{op: "list_user_installations", method: http.MethodGet, url: c.api("/user/installations?" + q.Encode()),
			auth: userToken, ok: []int{http.StatusOK}, out: &out}); err != nil {
			return nil, err
		}
		all = append(all, out.Installations...)
		if len(out.Installations) < 100 || len(all) >= out.TotalCount {
			return all, nil
		}
	}
	return nil, errListIncomplete("list_user_installations", len(all))
}

// CheckOrganizationAdmin returns nil only when GitHub accepts the user access
// token on GET /orgs/{org}/actions/runners, which GitHub documents for users
// with admin access to the organization. A user access token has no more than
// the permissions of both the user and the app, and the "Self-hosted runners"
// permission of the app covers this read. GitHub does not document the status
// of a refusal, so the caller classifies the *Error.
func (c *Client) CheckOrganizationAdmin(ctx context.Context, userToken, org string) error {
	const op = "check_organization_admin"
	var out struct {
		TotalCount *int `json:"total_count"`
	}
	if _, err := c.do(ctx, request{op: op, method: http.MethodGet, url: c.api(orgPath(org) + "/runners?per_page=1"),
		auth: userToken, ok: []int{http.StatusOK}, out: &out}); err != nil {
		return err
	}
	// Only a runner listing is a positive answer.
	if out.TotalCount == nil {
		c.logger.WarnContext(ctx, "github_api_error", slog.String("op", op), slog.Int("status", http.StatusOK), slog.String("error", "invalid response body"))
		return errors.New("github check_organization_admin: the response has no total_count")
	}
	return nil
}

// InstallURL returns the installation page of the app with the state.
func (c *Client) InstallURL(state string) string {
	return c.cfg.WebOrigin + "/apps/" + url.PathEscape(c.cfg.Slug) + "/installations/new?" + url.Values{"state": {state}}.Encode()
}

// Delivery is one delivery of the app webhook.
type Delivery struct {
	ID          int64     `json:"id"`
	GUID        string    `json:"guid"`
	DeliveredAt time.Time `json:"delivered_at"`
	Redelivery  bool      `json:"redelivery"`
	Status      string    `json:"status"`
	StatusCode  int       `json:"status_code"`
	Event       string    `json:"event"`
}

// Succeeded reports a delivery that the receiver answered with 2xx (status
// "OK" in GitHub's list).
func (d Delivery) Succeeded() bool {
	return d.Status == "OK" || (d.StatusCode >= 200 && d.StatusCode < 300)
}

// ListDeliveries lists app webhook attempts of all statuses at or after since.
// It follows the Link cursor from GET /app/hook/deliveries until the listing
// ends or a page contains an older attempt. GitHub lists the newest attempts
// first, although its documentation does not specify that order. It returns no
// attempts unless every page that it requests is a JSON array.
func (c *Client) ListDeliveries(ctx context.Context, since time.Time) ([]Delivery, error) {
	jwt, err := c.AppJWT()
	if err != nil {
		return nil, err
	}
	next := c.api("/app/hook/deliveries?" + url.Values{"per_page": {"100"}}.Encode())
	var out []Delivery
	visited := make(map[string]struct{})
	for next != "" {
		if _, seen := visited[next]; seen {
			return nil, errors.New("github list_hook_deliveries: pagination cycle")
		}
		visited[next] = struct{}{}
		var items []Delivery
		h, err := c.do(ctx, request{op: "list_hook_deliveries", method: http.MethodGet, url: next, auth: jwt, ok: []int{http.StatusOK}, out: &items})
		if err != nil {
			return nil, err
		}
		// JSON null decodes without an error and leaves the slice nil, while []
		// makes an empty slice. A null page says nothing about the attempts, so
		// the earlier pages are not the whole scan.
		if items == nil {
			c.logger.WarnContext(ctx, "github_api_error", slog.String("op", "list_hook_deliveries"), slog.Int("status", http.StatusOK), slog.String("error", "invalid response body"))
			return nil, errors.New("github list_hook_deliveries: invalid response body")
		}
		done := false
		for _, d := range items {
			if d.DeliveredAt.Before(since) {
				done = true
				continue
			}
			out = append(out, d)
		}
		if done {
			break
		}
		next = nextLink(strings.Join(h.Values("Link"), ","))
		if next != "" && !strings.HasPrefix(next, c.cfg.APIOrigin+"/") {
			// Follow only links of the configured API origin.
			next = ""
		}
	}
	return out, nil
}

// nextLink returns the rel="next" URL of a Link header value (RFC 8288
// section 3). A comma separates link-values only outside the angle-bracketed
// target and outside quoted parameter values, because RFC 3986 permits a
// literal comma in a URI query and a quoted parameter such as
// title="Earlier, page" can contain one. The target is returned exactly as
// the server wrote it, without decoding or re-encoding.
func nextLink(header string) string {
	for _, value := range splitOutside(header, ',') {
		value = strings.TrimSpace(value)
		if !strings.HasPrefix(value, "<") {
			continue
		}
		end := strings.IndexByte(value, '>')
		if end < 0 {
			continue
		}
		target := value[1:end]
		for _, param := range splitOutside(value[end+1:], ';') {
			name, rel, ok := strings.Cut(param, "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(name), "rel") {
				continue
			}
			rel = strings.TrimSpace(rel)
			if len(rel) >= 2 && rel[0] == '"' && rel[len(rel)-1] == '"' {
				rel = rel[1 : len(rel)-1]
			}
			for _, relation := range strings.Fields(rel) {
				if strings.EqualFold(relation, "next") {
					return target
				}
			}
		}
	}
	return ""
}

// splitOutside splits s at every sep that is neither inside an angle-bracketed
// URI reference nor inside a quoted string. A backslash escapes the next
// character inside a quoted string.
func splitOutside(s string, sep byte) []string {
	var parts []string
	start := 0
	inAngle, inQuote := false, false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case inQuote:
			if c == '\\' {
				i++
			} else if c == '"' {
				inQuote = false
			}
		case inAngle:
			if c == '>' {
				inAngle = false
			}
		case c == '"':
			inQuote = true
		case c == '<':
			inAngle = true
		case c == sep:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}

// Redeliver asks GitHub to deliver a delivery again with
// POST /app/hook/deliveries/{id}/attempts. GitHub redelivers only
// deliveries of the past 3 days.
func (c *Client) Redeliver(ctx context.Context, deliveryID int64) error {
	jwt, err := c.AppJWT()
	if err != nil {
		return err
	}
	_, err = c.do(ctx, request{op: "redeliver_hook_delivery", method: http.MethodPost,
		url: c.api("/app/hook/deliveries/" + strconv.FormatInt(deliveryID, 10) + "/attempts"), auth: jwt, ok: []int{http.StatusAccepted}})
	return err
}

// SignaturePrefix is the prefix of X-Hub-Signature-256.
const SignaturePrefix = "sha256="

// Sign returns the X-Hub-Signature-256 value of body.
func Sign(secret, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return SignaturePrefix + hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature checks X-Hub-Signature-256 (sha256= and the lowercase hex
// HMAC-SHA256 of the raw body) in constant time.
func VerifySignature(secret, body []byte, header string) bool {
	got, ok := strings.CutPrefix(header, SignaturePrefix)
	if !ok || len(got) != sha256.Size*2 {
		return false
	}
	want := Sign(secret, body)[len(SignaturePrefix):]
	return hmac.Equal([]byte(strings.ToLower(got)), []byte(want))
}
