// SPDX-License-Identifier: FSL-1.1-ALv2

// Package directory reads Logto user profiles through the Logto Management
// API with the machine-to-machine credential of accounts-api. It is used only
// for the primary email of the caller of AcceptInvitation and
// InviteOrganizationMember, the display names of ListMembers and the primary
// email of each billing notification recipient
// (docs/servers-accounts-api-foundation.md, Authentication and the Delivery
// bullet of the billing notification contract).
package directory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/delinoio/mono/servers/internal/weborigin"
)

// ErrUserNotFound is returned for a user ID that Logto does not know.
var ErrUserNotFound = errors.New("logto user not found")

// User is the part of a Logto user profile that accounts-api reads.
type User struct {
	// PrimaryEmail is empty when the user has no primary email.
	PrimaryEmail string
	// EmailVerified is true when Logto holds a verified primary email address.
	EmailVerified bool
	// Name is the display name; empty when the user has none.
	Name string
	// Username is the Logto username; empty when the user has none.
	Username string
	// Avatar is the Logto avatar URL; empty when the user has none.
	Avatar string
	// CreatedAt is the Logto account creation time when reported.
	CreatedAt time.Time
}

// Directory reads Logto users.
type Directory interface {
	// User returns the profile of the Logto user ID. It returns
	// ErrUserNotFound for an unknown user and another error when Logto is
	// unavailable.
	User(ctx context.Context, userID string) (User, error)
}

// UserDeleter deletes a user from the Logto tenant. It is a separate
// interface so test stubs that only read profiles stay compatible.
type UserDeleter interface {
	DeleteUser(ctx context.Context, userID string) error
}

// DeleteUser asks the directory to confirm deletion. A directory that only
// reads profiles cannot confirm that a user has been deleted.
func DeleteUser(ctx context.Context, dir Directory, userID string) error {
	deleter, ok := dir.(UserDeleter)
	if !ok {
		return errors.New("logto user deletion is unavailable")
	}
	return deleter.DeleteUser(ctx, userID)
}

// LogtoConfig configures the Management API client.
type LogtoConfig struct {
	// Endpoint is the Logto endpoint that serves the Management API of the
	// tenant: `https://<tenant-id>.logto.app` on Logto Cloud, or the core
	// endpoint of a self-hosted Logto. The client gets its token from
	// `<Endpoint>/oidc/token` and calls `<Endpoint>/api/users/{id}`.
	Endpoint string
	// Resource is the API resource indicator of the Management API, which the
	// token request names with the scope `all`. Empty selects
	// `<Endpoint>/api`, the indicator on Logto Cloud. A self-hosted Logto uses
	// `https://default.logto.app/api` for its default tenant instead.
	Resource     string
	ClientID     string
	ClientSecret string
	Client       *http.Client
	Now          func() time.Time
	Logger       *slog.Logger
}

// tokenRefreshMargin renews the Management API token this long before it
// expires.
const tokenRefreshMargin = time.Minute

// maxResponseBytes bounds Logto responses.
const maxResponseBytes = 1 << 20

// decodeSingleJSON reads the whole bounded body and decodes exactly one JSON
// value from it. It fails when the body errors before EOF (for example a
// truncated transfer), when it is longer than maxResponseBytes (one extra byte
// is read to detect this), or when anything other than JSON whitespace follows
// the value.
func decodeSingleJSON(r io.Reader, v any) error {
	data, err := io.ReadAll(io.LimitReader(r, maxResponseBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxResponseBytes {
		return errors.New("response exceeds the size bound")
	}
	// json.Unmarshal rejects trailing non-whitespace data.
	return json.Unmarshal(data, v)
}

// tokenFetchTimeout bounds one token request. The request is detached from
// the cancellation of the caller that started it, so this timeout is its only
// bound.
const tokenFetchTimeout = 10 * time.Second

// Logto is the Management API client.
type Logto struct {
	cfg LogtoConfig

	// mu guards accessToken, expiresAt and inflight. It is held only for
	// memory access, never across a network call or logging.
	mu          sync.Mutex
	accessToken string
	expiresAt   time.Time

	// inflight is the token refresh that is running, or nil. It is guarded
	// by mu. Callers that need a token while it is set join it and share its
	// result, also when it fails, so that a burst of lookups sends one token
	// request and not one request per caller.
	inflight *tokenRefresh

	// beforeRefreshWait is a test seam. When it is not nil, token calls it
	// after a caller joined a refresh and released mu, and before the caller
	// waits for the result. It is set before the first call and never
	// changed afterwards, so it needs no lock. Only tests set it, through
	// export_test.go. Production code leaves it nil.
	beforeRefreshWait func(ctx context.Context, done <-chan struct{})
}

// tokenRefresh is one token request that every caller of a burst shares.
type tokenRefresh struct {
	// done is closed after token and err are set.
	done  chan struct{}
	token string
	err   error
	// waiters counts the callers that started or joined the refresh. It is
	// guarded by Logto.mu and read by tests only.
	waiters int
}

// NewLogto returns a Management API client. It fetches no token until the
// first call.
func NewLogto(cfg LogtoConfig) *Logto {
	cfg.Endpoint = strings.TrimRight(cfg.Endpoint, "/")
	if cfg.Resource == "" {
		cfg.Resource = cfg.Endpoint + "/api"
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Client == nil {
		cfg.Client = newDefaultHTTPClient(cfg.Endpoint, cfg.Logger)
	}
	return &Logto{cfg: cfg}
}

// defaultRequestTimeout is the timeout of the HTTP client that NewLogto
// creates when the caller supplies none.
const defaultRequestTimeout = 10 * time.Second

// maxRedirects is the redirect limit of the default policy of net/http.
const maxRedirects = 10

// newDefaultHTTPClient returns the client that NewLogto uses when the caller
// supplies none. The token and profile requests send the client secret and
// the access token to the configured Management endpoint only, so the client
// refuses a redirect to another origin (scheme, host name or effective port)
// instead of forwarding the request. The default redirect policy of net/http
// drops the Authorization header on a redirect to another host or port, but
// it keeps the header on a redirect to a subdomain of the host and repeats
// the request body of a 307 or 308 redirect.
//
// A caller that supplies its own Client in LogtoConfig keeps that client and
// its redirect policy unchanged; production supplies none.
//
// The client has its own transport, a clone of http.DefaultTransport, so its
// connection pool is not shared with other code in the process. The shared
// pool is closed by any caller of http.DefaultTransport.CloseIdleConnections,
// which httptest.Server.Close also calls; that call breaks a request that is
// in the middle of a redirect chain with "CloseIdleConnections called".
func newDefaultHTTPClient(endpoint string, logger *slog.Logger) *http.Client {
	client := &http.Client{Timeout: defaultRequestTimeout, CheckRedirect: sameOriginRedirect(endpoint, logger)}
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		client.Transport = base.Clone()
	}
	return client
}

// sameOriginRedirect returns a redirect policy that allows a redirect only
// when its URL has the scheme, host name and effective port of the configured
// endpoint, and keeps the limit of 10 redirects of the default policy. It
// compares every hop with the endpoint, not only with the previous hop. A
// refused redirect returns http.ErrUseLastResponse, so the caller receives
// the 3xx response and reports its fixed status error, and neither the error
// nor the log record names the redirect target. An endpoint that does not
// parse refuses every redirect.
func sameOriginRedirect(endpoint string, logger *slog.Logger) func(*http.Request, []*http.Request) error {
	origin, err := url.Parse(endpoint)
	if err != nil || origin.Hostname() == "" {
		origin = nil
	}
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		if origin == nil || !weborigin.SameOrigin(origin, req.URL) {
			status := 0
			if req.Response != nil {
				status = req.Response.StatusCode
			}
			logger.Warn("logto_management_redirect_refused", slog.Int("status", status))
			return http.ErrUseLastResponse
		}
		return nil
	}
}

// maxTokenLifetimeSeconds is the largest expires_in value whose conversion to
// a time.Duration does not overflow.
const maxTokenLifetimeSeconds = int64(math.MaxInt64 / int64(time.Second))

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
}

// token returns a cached Management API access token or fetches a new one.
// Concurrent callers share one refresh and its result, the error of a failed
// refresh included. A caller whose context ends while it waits for the
// refresh returns the context error, also when the refresh finishes at the
// same time; the refresh itself keeps running for the other callers. A caller
// that needs a token after a failed refresh has ended
// starts a new one.
func (l *Logto) token(ctx context.Context) (string, error) {
	l.mu.Lock()
	if l.accessToken != "" && l.cfg.Now().Before(l.expiresAt.Add(-tokenRefreshMargin)) {
		token := l.accessToken
		l.mu.Unlock()
		return token, nil
	}
	refresh := l.inflight
	if refresh == nil {
		if err := ctx.Err(); err != nil {
			l.mu.Unlock()
			return "", err
		}
		refresh = &tokenRefresh{done: make(chan struct{})}
		l.inflight = refresh
		go l.runRefresh(context.WithoutCancel(ctx), refresh)
	}
	refresh.waiters++
	l.mu.Unlock()

	if l.beforeRefreshWait != nil {
		l.beforeRefreshWait(ctx, refresh.done)
	}
	select {
	case <-refresh.done:
		// When both channels are ready, select picks one at random. A caller
		// whose context has ended must still see its own context error and
		// not the result that the other callers share.
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return refresh.token, refresh.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// runRefresh fetches a token for every caller that waits on refresh and
// publishes the result. The refresh serves every waiting caller, so the
// cancellation of the caller that started it must not abort it (the caller
// passes a context detached from its cancellation); only the timeout bounds
// it.
func (l *Logto) runRefresh(ctx context.Context, refresh *tokenRefresh) {
	ctx, cancel := context.WithTimeout(ctx, tokenFetchTimeout)
	defer cancel()
	// RFC 6749 section 5.1 measures expires_in from the time that Logto
	// generates the response, which is after this reading and before the
	// response arrives. Counting from this reading keeps the deadline
	// conservative: the delay of the response and of its decoding cannot
	// extend the reuse of the token beyond the refresh margin.
	issuedAt := l.cfg.Now()
	body, err := l.fetchToken(ctx)
	l.mu.Lock()
	if err == nil {
		l.accessToken = body.AccessToken
		l.expiresAt = issuedAt.Add(time.Duration(body.ExpiresIn) * time.Second)
	}
	refresh.token, refresh.err = body.AccessToken, err
	// Retire the refresh before any lookup can see the new cache entry.
	// A retry that evicts that entry must not join the completed refresh.
	l.inflight = nil
	l.mu.Unlock()
	close(refresh.done)
	if err == nil {
		l.cfg.Logger.Info("logto_management_token_loaded", slog.Int64("expires_in_s", body.ExpiresIn))
	}
}

// fetchToken requests and decodes a new access token.
func (l *Logto) fetchToken(ctx context.Context) (tokenResponse, error) {
	form := url.Values{
		"grant_type": {"client_credentials"},
		"resource":   {l.cfg.Resource},
		"scope":      {"all"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.cfg.Endpoint+"/oidc/token", strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, err
	}
	req.SetBasicAuth(url.QueryEscape(l.cfg.ClientID), url.QueryEscape(l.cfg.ClientSecret))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := l.cfg.Client.Do(req)
	if err != nil {
		return tokenResponse{}, fmt.Errorf("logto token request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// The body can echo request details; it is not logged.
		return tokenResponse{}, fmt.Errorf("logto token status %d", resp.StatusCode)
	}
	var body tokenResponse
	if err := decodeSingleJSON(resp.Body, &body); err != nil || body.AccessToken == "" {
		return tokenResponse{}, errors.New("logto token response is not valid")
	}
	// A lifetime that is not positive, or whose time.Duration overflows, would
	// cache a token with a wrong expiry. Reject it before anything is cached.
	if body.ExpiresIn <= 0 || body.ExpiresIn > maxTokenLifetimeSeconds {
		return tokenResponse{}, errors.New("logto token response is not valid")
	}
	return body, nil
}

// invalidate drops a token that Logto rejected.
func (l *Logto) invalidate(token string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.accessToken == token {
		l.accessToken = ""
	}
}

type userResponse struct {
	PrimaryEmail *string `json:"primaryEmail"`
	Name         *string `json:"name"`
	Username     *string `json:"username"`
	Avatar       *string `json:"avatar"`
	CreatedAt    *int64  `json:"createdAt"`
}

// logtoUserNotFound confirms that Logto reported a missing user. A proxy can
// also return HTTP 404, so the status alone cannot confirm absence.
func logtoUserNotFound(r io.Reader) bool {
	var body json.RawMessage
	if err := decodeSingleJSON(r, &body); err != nil || !utf8.Valid(body) {
		return false
	}
	// Inspect each member of the validated JSON object so a second code
	// cannot overwrite the first one.
	decoder := json.NewDecoder(bytes.NewReader(body))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return false
	}
	var found bool
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return false
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return false
		}
		if key != "code" {
			continue
		}
		var code string
		if found || json.Unmarshal(value, &code) != nil || code != "entity.not_found" {
			return false
		}
		found = true
	}
	return found
}

// User implements Directory. It evicts rejected tokens and retries once.
func (l *Logto) User(ctx context.Context, userID string) (User, error) {
	if userID == "" {
		return User{}, ErrUserNotFound
	}
	for attempt := 0; ; attempt++ {
		token, err := l.token(ctx)
		if err != nil {
			return User{}, err
		}
		user, status, err := l.getUser(ctx, token, userID)
		if status == http.StatusUnauthorized {
			l.invalidate(token)
			if attempt == 0 {
				continue
			}
		}
		return user, err
	}
}

func (l *Logto) getUser(ctx context.Context, token, userID string) (User, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.cfg.Endpoint+"/api/users/"+url.PathEscape(userID), nil)
	if err != nil {
		return User{}, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := l.cfg.Client.Do(req)
	if err != nil {
		return User{}, 0, fmt.Errorf("logto user request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound && logtoUserNotFound(resp.Body) {
			return User{}, resp.StatusCode, ErrUserNotFound
		}
		return User{}, resp.StatusCode, fmt.Errorf("logto user status %d", resp.StatusCode)
	}
	var body *userResponse
	if err := decodeSingleJSON(resp.Body, &body); err != nil || body == nil {
		return User{}, resp.StatusCode, errors.New("logto user response is not valid")
	}
	var user User
	if body.PrimaryEmail != nil {
		user.PrimaryEmail = *body.PrimaryEmail
		user.EmailVerified = user.PrimaryEmail != ""
	}
	if body.Name != nil {
		user.Name = *body.Name
	}
	if body.Username != nil {
		user.Username = *body.Username
	}
	if body.Avatar != nil {
		user.Avatar = *body.Avatar
	}
	if body.CreatedAt != nil && *body.CreatedAt > 0 {
		user.CreatedAt = time.UnixMilli(*body.CreatedAt).UTC()
	}
	return user, resp.StatusCode, nil
}

// DeleteUser implements UserDeleter. Confirmed absence counts as deleted so
// retries after a local rollback complete idempotently.
func (l *Logto) DeleteUser(ctx context.Context, userID string) error {
	if userID == "" {
		return nil
	}
	for attempt := 0; ; attempt++ {
		token, err := l.token(ctx)
		if err != nil {
			return err
		}
		status, err := l.deleteUser(ctx, token, userID)
		if status == http.StatusUnauthorized {
			l.invalidate(token)
			if attempt == 0 {
				continue
			}
		}
		return err
	}
}

func (l *Logto) deleteUser(ctx context.Context, token, userID string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, l.cfg.Endpoint+"/api/users/"+url.PathEscape(userID), nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := l.cfg.Client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("logto delete user request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		if logtoUserNotFound(resp.Body) {
			return resp.StatusCode, nil
		}
	} else {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent {
			return resp.StatusCode, nil
		}
	}
	return resp.StatusCode, fmt.Errorf("logto delete user status %d", resp.StatusCode)
}

// Fake is an in-memory Directory for tests.
type Fake struct {
	mu      sync.Mutex
	users   map[string]User
	deleted map[string]bool
	// Err, when set, is returned by every call.
	Err error
	// DeleteErr, when set, is returned by DeleteUser.
	DeleteErr error
	// onUser, when set, runs at the start of every User call, outside the
	// lock. Tests use it to move time or hold locks during a lookup.
	onUser func()
	// onDeleteUser, when set, runs at the start of every DeleteUser call,
	// outside the lock. If it returns an error, DeleteUser returns that error.
	onDeleteUser func(context.Context, string) error
}

// NewFake returns an empty fake directory.
func NewFake() *Fake { return &Fake{users: map[string]User{}, deleted: map[string]bool{}} }

// SetOnDeleteUser registers fn to run at the start of every DeleteUser call;
// nil removes it.
func (f *Fake) SetOnDeleteUser(fn func(context.Context, string) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onDeleteUser = fn
}

// DeleteUser implements UserDeleter.
func (f *Fake) DeleteUser(ctx context.Context, userID string) error {
	f.mu.Lock()
	hook := f.onDeleteUser
	f.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, userID); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.DeleteErr != nil {
		return f.DeleteErr
	}
	if f.Err != nil {
		return f.Err
	}
	delete(f.users, userID)
	f.deleted[userID] = true
	return nil
}

// Deleted reports whether DeleteUser deleted userID.
func (f *Fake) Deleted(userID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deleted[userID]
}

// Set stores the profile of a user.
func (f *Fake) Set(userID string, user User) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[userID] = user
}

// SetErr makes every call fail with err; nil restores normal answers.
func (f *Fake) SetErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Err = err
}

// SetOnUser registers fn to run at the start of every User call; nil removes
// it. It lets tests change the world while a lookup is in flight.
func (f *Fake) SetOnUser(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onUser = fn
}

// User implements Directory.
func (f *Fake) User(_ context.Context, userID string) (User, error) {
	f.mu.Lock()
	hook := f.onUser
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Err != nil {
		return User{}, f.Err
	}
	user, ok := f.users[userID]
	if !ok {
		return User{}, ErrUserNotFound
	}
	return user, nil
}
