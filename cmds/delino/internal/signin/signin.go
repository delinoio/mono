// SPDX-License-Identifier: Apache-2.0

// Package signin owns the one sign-in that every delino command shares. A
// user signs in once with the Logto device authorization flow, and each
// service then gets its own access token from the shared refresh token.
//
// Logto rotates the refresh token on every use and revokes the whole sign-in
// when a spent one returns. Exactly one process at a time therefore spends the
// refresh token: it holds the refresh lock of the credential store from the
// read of the token to the write of its replacement, and every other process
// then uses the stored result.
//
// Tokens are secrets: errors and logs never contain them. The owning contract
// is docs/cmds-delino-cli-foundation.md.
package signin

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/delinoio/mono/cmds/internal/credstore"
	"github.com/delinoio/mono/internal/logto"
)

// Program is the name of the command, which messages and paths use.
const Program = "delino"

// Environment variables of the shared sign-in.
const (
	EnvConfigDir     = "DELINO_CONFIG_DIR"
	EnvLogtoEndpoint = "DELINO_LOGTO_ENDPOINT"
	EnvLogtoAppID    = "DELINO_LOGTO_APP_ID"
	// EnvLoginStore selects where login keeps the refresh token. Use "file" on
	// a host where the keychain is present but locked, such as in a scheduled
	// job.
	EnvLoginStore = "DELINO_LOGIN_STORE"
)

// Service is one API that the sign-in covers.
type Service struct {
	// Name is the command name of the service.
	Name string
	// Resource is the Logto API resource indicator of its API.
	Resource string
	// Scope is the scope that the API requires in a user access token.
	Scope string
	// EnvAPIKey is the variable of a credential that replaces the sign-in for
	// the commands of this service.
	EnvAPIKey string
}

// OwnSand is the OwnSand API.
var OwnSand = Service{Name: "ownsand", Resource: "https://ownsand.api.delino.io", Scope: "ownsand:use", EnvAPIKey: "OWNSAND_API_KEY"}

// SandRun is the SandRun API.
var SandRun = Service{Name: "sandrun", Resource: "https://sandrun.api.delino.io", Scope: "sandrun:use", EnvAPIKey: "SANDRUN_API_KEY"}

// SandCrew is the SandCrew API.
var SandCrew = Service{Name: "sandcrew", Resource: "https://sandcrew.api.delino.io", Scope: "sandcrew:use", EnvAPIKey: "SANDCREW_API_KEY"}

// SandFlow is the SandFlow API.
var SandFlow = Service{Name: "sandflow", Resource: "https://sandflow.api.delino.io", Scope: "sandflow:use", EnvAPIKey: "SANDFLOW_API_KEY"}

// Services are the services that a new sign-in requests.
var Services = []Service{OwnSand, SandRun, SandCrew, SandFlow}

const (
	// refreshMargin renews an access token this long before it expires.
	refreshMargin = time.Minute
	// exchangeTimeout bounds one token request. The request does not end with
	// the caller, because its result can be the only copy of the new refresh
	// token.
	exchangeTimeout = 30 * time.Second
	// refreshLockWait is longer than one token request of another process,
	// its keychain call and its write.
	refreshLockWait = 60 * time.Second
	// DrainTimeout is the wait of a command at its exit for a token request
	// that its caller has left.
	DrainTimeout = 10 * time.Second
)

var (
	// ErrNotSignedIn reports that there is no stored sign-in.
	ErrNotSignedIn = errors.New("not signed in: run 'delino login'")
	// ErrRemoved reports that the user signed out while the command ran.
	ErrRemoved = errors.New("the stored credentials were removed (signed out); run 'delino login' to sign in again")
	// ErrReplaced reports that the user signed in again while the command ran.
	ErrReplaced = errors.New("the stored credentials were replaced (signed in again); run the command again to load them")

	errInvalidFile = errors.New("the credential file is not valid; run 'delino logout' and 'delino login'")
	errNoKeychain  = errors.New("cannot read the OS keychain; unlock it, or sign in again with " + EnvLoginStore + "=file")
	// errNoEntry reports that the keychain answered and holds no token for the
	// sign-in, so that a later read cannot succeed either. It reads as
	// errNoKeychain.
	errNoEntry = fmt.Errorf("%w", errNoKeychain)
)

// NotRevoked describes a logout without a confirmed revocation.
const NotRevoked = "the sign-in is deleted from this computer, but the sign-in service did not confirm the revocation"

// Options configure a Client.
type Options struct {
	// LookupEnv reads environment variables; nil means os.LookupEnv.
	LookupEnv func(string) (string, bool)
	// HTTPClient overrides the HTTP client of Logto (tests).
	HTTPClient *http.Client
	// Logger receives debug records; nil discards them.
	Logger *slog.Logger
	// PublicationWaitLimit overrides credstore.WaitLimit for publication
	// attempts (tests). Zero uses credstore.WaitLimit.
	PublicationWaitLimit time.Duration
}

// Client signs in, signs out and issues access tokens.
type Client struct {
	opts Options

	mu sync.Mutex
	// unsettled counts token requests that have spent a refresh token and not
	// yet stored its result in a pending publication. idle is closed when it
	// returns to zero and exists while it is positive.
	unsettled int
	idle      chan struct{}
	// requests tracks running token request goroutines. Drain stops waiting once
	// a request result is recoverable; tests wait here before ending a test so
	// its background publication does not overlap another test's seams.
	requests sync.WaitGroup
	// draining prevents a refresh from entering spending after Drain reported
	// that the client is safe to exit.
	draining bool
	// beforeStartSpend runs before a refresh spends its token. Tests set it
	// through BeforeClientSpend to hold the transition into spending.
	// Production leaves it nil.
	beforeStartSpend func()
	// publicationWait bounds one pending-publication attempt.
	publicationWait time.Duration
}

func (c *Client) runBeforeStartSpend() {
	c.mu.Lock()
	hook := c.beforeStartSpend
	c.mu.Unlock()
	if hook != nil {
		hook()
	}
}

// New returns a client of the sign-in of the current user.
func New(o Options) *Client {
	if o.LookupEnv == nil {
		o.LookupEnv = os.LookupEnv
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.PublicationWaitLimit <= 0 {
		o.PublicationWaitLimit = credstore.WaitLimit
	}
	return &Client{opts: o, publicationWait: o.PublicationWaitLimit}
}

func (c *Client) getenv(k string) string {
	v, _ := c.opts.LookupEnv(k)
	return v
}

// ConfigDir returns the configuration directory of the delino command.
func ConfigDir(lookupEnv func(string) (string, bool)) (string, error) {
	if dir, _ := lookupEnv(EnvConfigDir); dir != "" {
		return dir, nil
	}
	return credstore.DefaultDir(Program)
}

func (c *Client) store() (credstore.Store, error) {
	dir, err := ConfigDir(c.opts.LookupEnv)
	if err != nil {
		return credstore.Store{}, err
	}
	return credstore.Store{Dir: dir}, nil
}

// config returns the Logto settings of the environment.
func (c *Client) config() logto.Config {
	cfg := logto.Config{
		Endpoint:   c.getenv(EnvLogtoEndpoint),
		AppID:      c.getenv(EnvLogtoAppID),
		HTTPClient: c.opts.HTTPClient,
	}
	for _, s := range Services {
		cfg.Resources = append(cfg.Resources, s.Resource)
		cfg.Scopes = append(cfg.Scopes, s.Scope)
	}
	return cfg
}

const recordVersion = 1

// record is the credential file.
type record struct {
	Version int `json:"version"`
	// SessionID identifies one sign-in. Refreshes keep it, so a command can
	// tell that a newer sign-in replaced its session.
	SessionID string `json:"session_id"`
	// LogtoEndpoint and AppID issued the tokens. Only that tenant receives the
	// refresh token again, whatever the current environment says.
	LogtoEndpoint string    `json:"logto_endpoint"`
	AppID         string    `json:"app_id"`
	UserID        string    `json:"user_id,omitempty"`
	SignedInAt    time.Time `json:"signed_in_at,omitzero"`
	// Resources are the API resources that the sign-in covers.
	Resources []string `json:"resources"`
	// KeychainEntry names the keychain entry of the refresh token. Each write
	// uses a new random name, so a call that the keychain finishes too late
	// cannot change a newer token. When it is empty, RefreshToken holds it.
	KeychainEntry string `json:"keychain_entry,omitempty"`
	RefreshToken  string `json:"refresh_token,omitempty"`
	// RefreshID identifies one refresh result. Each refresh writes a new ID,
	// even when the service keeps the refresh token, so a pending publication
	// can tell whether its result is already stored. It is empty for old files.
	RefreshID    string                 `json:"refresh_id,omitempty"`
	AccessTokens map[string]accessToken `json:"access_tokens,omitempty"`
}

type accessToken struct {
	Token  string    `json:"token"`
	Expiry time.Time `json:"expiry"`
}

func (t accessToken) fresh() bool {
	return t.Token != "" && time.Until(t.Expiry) > refreshMargin
}

// pendingVersion is the format version of a pending publication file.
const pendingVersion = 1

// pendingPublication is a refreshed credential that has not reached the
// credential file yet. A later command publishes it under the store lock only
// when the stored sign-in still has the expected session and refresh token.
type pendingPublication struct {
	Version               int     `json:"version"`
	SessionID             string  `json:"session_id"`
	ExpectedKeychainEntry string  `json:"expected_keychain_entry,omitempty"`
	ExpectedRefreshToken  string  `json:"expected_refresh_token,omitempty"`
	ExpectedRefreshID     string  `json:"expected_refresh_id,omitempty"`
	PreviousKeychainEntry string  `json:"previous_keychain_entry,omitempty"`
	Record                *record `json:"record"`
}

func (r *record) storage() Storage {
	if r.KeychainEntry != "" {
		return Keychain
	}
	return File
}

func (r *record) refreshToken() (string, error) {
	if r.KeychainEntry == "" {
		if r.RefreshToken == "" {
			return "", errInvalidFile
		}
		return r.RefreshToken, nil
	}
	token, err := getKeychain(r.KeychainEntry)
	if errors.Is(err, keyring.ErrNotFound) || (err == nil && token == "") {
		return "", errNoEntry
	}
	if err != nil {
		return "", errNoKeychain
	}
	return token, nil
}

// load reads the record. The wait for the store lock ends at the deadline of
// ctx or at the store wait limit, whichever comes first.
func load(ctx context.Context, st credstore.Store) (*record, error) {
	deadline := time.Now().Add(credstore.WaitLimit)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	b, err := st.Load(ctx, deadline)
	if err != nil {
		return nil, err
	}
	var r *record
	// Do not include the parser error. It can quote the file.
	if json.Unmarshal(b, &r) != nil || r == nil || r.Version != recordVersion || r.SessionID == "" {
		return nil, errInvalidFile
	}
	return r, nil
}

// sealRefresh stores refreshToken in r with the given storage and returns the
// keychain entry of the previous generation that the caller deletes after the
// record is stored. It prefers the given storage and falls back to the file
// when the keychain refuses. When ctx ends before the keychain call finishes,
// it removes the new keychain entry and returns the context error.
func (c *Client) sealRefresh(ctx context.Context, st credstore.Store, r *record, refreshToken string, storage Storage) (string, error) {
	previous := r.KeychainEntry
	r.KeychainEntry, r.RefreshToken = "", refreshToken
	r.RefreshID = rand.Text()
	if storage == Keychain {
		entry := rand.Text()
		err := setKeychain(ctx, entry, refreshToken)
		canceled := ctx.Err() != nil
		if err == nil {
			r.KeychainEntry, r.RefreshToken = entry, ""
		} else if !canceled {
			c.opts.Logger.Debug("the OS keychain refused the sign-in; the credential file holds it", "path", st.Path())
		}
		// A refused call can still have stored the token. After a cancellation,
		// do not wait again for a keychain that does not answer: setKeychain
		// then deletes the entry.
		if err != nil && !(canceled && errors.Is(err, errKeychainBusy)) {
			_ = deleteKeychain(entry)
		}
	}
	// The keychain can wait for a person, who can cancel meanwhile.
	if err := ctx.Err(); err != nil {
		if r.KeychainEntry != "" {
			_ = deleteKeychain(r.KeychainEntry)
		}
		c.opts.Logger.Debug("the sign-in was canceled before it was stored", "path", st.Path())
		return "", err
	}
	return previous, nil
}

// save stores r with the refresh token and reports its place. It prefers the
// given storage and falls back to the file when the keychain refuses. The
// caller holds the refresh lock. When the save ends before it starts a
// replacement, save removes the new keychain entry. When a delayed save may
// have committed, save reconciles the stored generation and keeps the new
// entry. A caller that spent a refresh token must pass a context that does not
// end.
func (c *Client) save(ctx context.Context, st credstore.Store, r *record, refreshToken string, storage Storage) error {
	previous, err := c.sealRefresh(ctx, st, r, refreshToken, storage)
	if err != nil {
		return err
	}
	b, marshalErr := json.Marshal(r)
	if marshalErr != nil {
		if r.KeychainEntry != "" {
			_ = deleteKeychain(r.KeychainEntry)
		}
		return marshalErr
	}
	err = st.SaveContext(ctx, b)
	if err != nil {
		if errors.Is(err, credstore.ErrNotWritten) {
			if r.KeychainEntry != "" {
				_ = deleteKeychain(r.KeychainEntry)
			}
			return err
		}
		// A timed-out save can have committed its rename before the caller
		// stopped waiting. Reconcile the stored generation before deciding
		// that the new keychain entry is unused.
		if stored, loadErr := load(context.Background(), st); loadErr == nil && samePublicationRecord(stored, r) {
			c.opts.Logger.Debug("delino login found the committed credential after a delayed save", "path", st.Path())
			err = nil
		} else if publicationOutcomeUncertain(err) {
			// The write may still commit or may already have committed after
			// the read. Keep the new entry for a later retry.
			c.opts.Logger.Debug("delino login kept the new keychain entry after an uncertain save", "path", st.Path(), "error", err)
			return err
		} else {
			if r.KeychainEntry != "" {
				_ = deleteKeychain(r.KeychainEntry)
			}
			return err
		}
	}
	if previous != "" {
		// The old entry is unreachable now. It must not outlive the token, but
		// a locked keychain cannot stop the new one.
		_ = deleteKeychain(previous)
	}
	return nil
}

// samePublicationRecord reports whether cur holds the generation of r.
func samePublicationRecord(cur, want *record) bool {
	return cur != nil && want != nil &&
		cur.Version == want.Version &&
		cur.SessionID == want.SessionID &&
		cur.KeychainEntry == want.KeychainEntry &&
		cur.RefreshToken == want.RefreshToken &&
		cur.RefreshID == want.RefreshID
}

// publicationOutcomeUncertain reports whether a save error can follow a
// committed replacement (a timeout can arrive before the worker reports it).
func publicationOutcomeUncertain(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, credstore.ErrLockTimeout)
}

// publicationContext bounds the immediate publication attempt. A deadline of
// the caller bounds the attempt too, so a bounded wait ends at its deadline
// while the store lock is held. An early cancellation does not stop the
// publication of a refresh that already spent its token; Client.Drain bounds
// the process exit instead.
func publicationContext(ctx context.Context) context.Context {
	if errors.Is(ctx.Err(), context.Canceled) {
		return context.WithoutCancel(ctx)
	}
	return ctx
}

// contextEnded returns the caller's context error, including an absolute
// deadline that passed before ctx.Err reports it.
func contextEnded(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d, ok := ctx.Deadline(); ok && !time.Now().Before(d) {
		return context.DeadlineExceeded
	}
	return nil
}

// sameGeneration reports whether cur still holds the generation of the stored
// sign-in that pub refreshed. The keychain comparison uses the entry name,
// which is unique for each refresh token write and needs no keychain call under
// the store lock.
func sameGeneration(cur *record, pub *pendingPublication) bool {
	if cur.KeychainEntry != pub.ExpectedKeychainEntry ||
		cur.RefreshID != pub.ExpectedRefreshID {
		return false
	}
	return cur.RefreshToken == pub.ExpectedRefreshToken
}

// pendingPublications reads pending publications. It is a test seam: tests
// replace it to make a publication scan fail. Production code never reassigns
// it, so the behavior is the same as calling st.PendingPublicationsUntil.
var pendingPublications = func(ctx context.Context, st credstore.Store, deadline time.Time) ([]credstore.PendingPublication, error) {
	return st.PendingPublicationsUntil(ctx, deadline)
}

// removePending removes one pending publication after applyPendingLocked
// processed it. It is a test seam: tests wrap it to observe a cleanup failure.
// Production code never reassigns it, so the behavior is the same as calling
// st.RemovePending directly.
var removePending = func(st credstore.Store, name string) error { return st.RemovePending(name) }

// publicationDeadline bounds one publication pass: the caller's deadline or the
// store wait limit, whichever comes first.
func (c *Client) publicationDeadline(ctx context.Context) time.Time {
	wait := c.publicationWait
	if wait <= 0 {
		wait = credstore.WaitLimit
	}
	deadline := time.Now().Add(wait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	return deadline
}

// pendingDeadlineError reports a finished caller context, an elapsed caller
// deadline, or the store wait deadline. The caller deadline wins when both
// elapsed.
func pendingDeadlineError(ctx context.Context, deadline time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d, ok := ctx.Deadline(); ok && !time.Now().Before(d) {
		return context.DeadlineExceeded
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return credstore.ErrLockTimeout
	}
	return nil
}

// removePendingUntil removes a pending publication and stops waiting at ctx or
// deadline. When it reports an error the file may still be present, so a later
// pass can retry the removal.
func removePendingUntil(ctx context.Context, deadline time.Time, st credstore.Store, name string) error {
	return removePendingUntilWith(ctx, deadline, st, name, removePending)
}

func removePendingUntilWith(ctx context.Context, deadline time.Time, st credstore.Store, name string, removeFn func(credstore.Store, string) error) error {
	if err := pendingDeadlineError(ctx, deadline); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- removeFn(st, name) }()
	var expired <-chan time.Time
	if !deadline.IsZero() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return pendingDeadlineError(ctx, deadline)
		}
		timer := time.NewTimer(remaining)
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case err := <-done:
		if err != nil {
			return err
		}
		return pendingDeadlineError(ctx, deadline)
	case <-ctx.Done():
		return ctx.Err()
	case <-expired:
		return pendingDeadlineError(ctx, deadline)
	}
}

// alreadyPublished reports whether cur already holds the result of pub. A
// process can store the result and stop before it removes the pending file.
// The stored record then references the publication's keychain entry, so a
// replay must keep that entry. The RefreshID is required so a refresh that kept
// the same refresh token is not mistaken for an already stored result.
func alreadyPublished(cur *record, pub *pendingPublication) bool {
	return pub.Record.RefreshID != "" &&
		cur.SessionID == pub.SessionID &&
		cur.KeychainEntry == pub.Record.KeychainEntry &&
		cur.RefreshToken == pub.Record.RefreshToken &&
		cur.RefreshID == pub.Record.RefreshID
}

// validPendingPublication reports whether pub has a readable version and
// names the record of its own session. An invalid publication is discarded
// without touching any keychain entry it names.
func validPendingPublication(pub *pendingPublication) bool {
	return pub.Version == pendingVersion && pub.SessionID != "" && pub.Record != nil &&
		pub.Record.Version == recordVersion && pub.Record.SessionID == pub.SessionID
}

// pendingCleanup is the cleanup of one processed pending publication. Its file
// stays in place until every keychain entry named here is deleted.
type pendingCleanup struct {
	name    string
	entries []string
}

// pendingCleanupError reports that the credential file is up to date but the
// obsolete keychain entries or pending files could not be removed. A later
// command retries the cleanup; publishing and login do not treat it as a
// publication failure. Logout reports it as an incomplete logout.
type pendingCleanupError struct {
	err error
}

func (e *pendingCleanupError) Error() string { return e.err.Error() }
func (e *pendingCleanupError) Unwrap() error { return e.err }

func isPendingCleanupError(err error) bool {
	var cleanupErr *pendingCleanupError
	return errors.As(err, &cleanupErr)
}

// pendingCleanupOps holds the calls of one cleanup pass. Background cleanup
// captures them when it starts so test hooks that are later restored do not
// race the running goroutine.
type pendingCleanupOps struct {
	deleteEntry   func(context.Context, time.Time, string) error
	removePending func(credstore.Store, string) error
}

func defaultPendingCleanupOps() pendingCleanupOps {
	return pendingCleanupOps{
		deleteEntry: deleteKeychainUntil,
		removePending: func(st credstore.Store, name string) error {
			return removePending(st, name)
		},
	}
}

var backgroundCleanupWG sync.WaitGroup

// applyPendingLocked publishes the pending refresh results in order. The
// caller holds the refresh lock. It takes the store lock through Update and
// writes a pending record only when the stored sign-in still has its session
// and the generation that its refresh spent. Otherwise it leaves the stored
// state intact and discards the pending record. A pending record that the
// stored sign-in already holds is removed without changing the stored state.
// Obsolete keychain entries are deleted after the store lock is released only
// when the stored sign-in does not reference them. A pending file whose keychain
// cleanup fails stays for a later pass. The returned error reports incomplete
// cleanup; publication can still have reached the credential file.
func (c *Client) applyPendingLocked(ctx context.Context, st credstore.Store) error {
	return c.applyPendingLockedMode(ctx, st, false)
}

// applyPendingForRefreshLocked publishes pending publications under the store
// lock and removes pending files that need no keychain cleanup before the
// refresh continues. Obsolete keychain cleanup runs in the background; its
// pending file stays until that cleanup succeeds, so a stalled keychain does
// not consume the refresh deadline.
func (c *Client) applyPendingForRefreshLocked(ctx context.Context, st credstore.Store) error {
	return c.applyPendingLockedMode(ctx, st, true)
}

func (c *Client) applyPendingLockedMode(ctx context.Context, st credstore.Store, deferKeychainCleanup bool) error {
	deadline := c.publicationDeadline(ctx)
	pending, err := pendingPublications(ctx, st, deadline)
	if err != nil || len(pending) == 0 {
		return err
	}
	var cleanups []pendingCleanup
	var activeEntry string
	err = st.Update(ctx, deadline, func(current []byte, exists bool) ([]byte, bool, error) {
		var cur *record
		if exists {
			var stored record
			if json.Unmarshal(current, &stored) == nil && stored.Version == recordVersion && stored.SessionID != "" {
				cur = &stored
			}
		}
		var out []byte
		write := false
		for _, file := range pending {
			cl := pendingCleanup{name: file.Name}
			var pub pendingPublication
			if json.Unmarshal(file.Content, &pub) != nil || !validPendingPublication(&pub) {
				// An invalid or unknown pending file is discarded. Do not
				// include its content, which can hold tokens.
				cleanups = append(cleanups, cl)
				continue
			}
			switch {
			case cur != nil && alreadyPublished(cur, &pub):
				// A previous process stored this result and stopped before it
				// removed the pending file. Keep the entry that the stored
				// record references and finish the superseded cleanup.
				if pub.PreviousKeychainEntry != "" && pub.PreviousKeychainEntry != pub.Record.KeychainEntry {
					cl.entries = append(cl.entries, pub.PreviousKeychainEntry)
				}
			case cur != nil && cur.SessionID == pub.SessionID && sameGeneration(cur, &pub):
				b, err := json.Marshal(pub.Record)
				if err != nil {
					return nil, false, err
				}
				out, write = b, true
				cur = pub.Record
				if pub.PreviousKeychainEntry != "" && pub.PreviousKeychainEntry != pub.Record.KeychainEntry {
					cl.entries = append(cl.entries, pub.PreviousKeychainEntry)
				}
			default:
				// Keep any entry that the stored sign-in still references.
				// Everything else in the discarded publication is superseded.
				if pub.Record.KeychainEntry != "" && pub.Record.KeychainEntry != pub.PreviousKeychainEntry &&
					(cur == nil || cur.KeychainEntry != pub.Record.KeychainEntry) {
					cl.entries = append(cl.entries, pub.Record.KeychainEntry)
				}
				if pub.PreviousKeychainEntry != "" && pub.PreviousKeychainEntry != pub.Record.KeychainEntry &&
					(cur == nil || cur.KeychainEntry != pub.PreviousKeychainEntry) {
					cl.entries = append(cl.entries, pub.PreviousKeychainEntry)
				}
			}
			cleanups = append(cleanups, cl)
		}
		activeEntry = ""
		if cur != nil {
			activeEntry = cur.KeychainEntry
		}
		return out, write, nil
	})
	if err != nil {
		return err
	}
	if err := pendingDeadlineError(ctx, deadline); err != nil {
		return &pendingCleanupError{err: err}
	}
	if deferKeychainCleanup {
		return c.cleanupPendingAfterRefresh(ctx, st, deadline, cleanups, activeEntry)
	}
	return c.cleanupPending(ctx, st, deadline, cleanups, activeEntry, defaultPendingCleanupOps())
}

func (c *Client) cleanupPendingAfterRefresh(ctx context.Context, st credstore.Store, deadline time.Time, cleanups []pendingCleanup, activeEntry string) error {
	var immediate, deferred []pendingCleanup
	for _, cl := range cleanups {
		needsDelete := false
		for _, entry := range cl.entries {
			if entry != "" && entry != activeEntry {
				needsDelete = true
				break
			}
		}
		if needsDelete {
			deferred = append(deferred, cl)
		} else {
			immediate = append(immediate, cl)
		}
	}
	ops := defaultPendingCleanupOps()
	var errs []error
	for _, cl := range immediate {
		if err := removePendingUntilWith(ctx, deadline, st, cl.name, ops.removePending); err != nil {
			errs = append(errs, fmt.Errorf("remove pending publication: %w", err))
		}
	}
	if len(deferred) > 0 {
		c.startBackgroundCleanup(st, deferred, activeEntry)
	}
	if joined := errors.Join(errs...); joined != nil {
		return &pendingCleanupError{err: joined}
	}
	return nil
}

func (c *Client) startBackgroundCleanup(st credstore.Store, cleanups []pendingCleanup, activeEntry string) {
	deleteFn := keyringDelete
	wait := keychainWait
	removeFn := removePending
	backgroundCleanupWG.Add(1)
	go func() {
		defer backgroundCleanupWG.Done()
		ops := pendingCleanupOps{
			deleteEntry: func(ctx context.Context, deadline time.Time, entry string) error {
				return deleteKeychainUntilWith(ctx, deadline, entry, deleteFn, wait)
			},
			removePending: removeFn,
		}
		ctx, cancel := context.WithTimeout(context.Background(), credstore.WaitLimit)
		defer cancel()
		deadline, _ := ctx.Deadline()
		if err := c.cleanupPending(ctx, st, deadline, cleanups, activeEntry, ops); err != nil {
			c.opts.Logger.Debug("delino deferred obsolete credential cleanup", "path", st.Path(), "error", err)
		}
	}()
}

func (c *Client) cleanupPending(ctx context.Context, st credstore.Store, deadline time.Time, cleanups []pendingCleanup, activeEntry string, ops pendingCleanupOps) error {
	seen := make(map[string]struct{}, len(cleanups))
	failedEntries := make(map[string]struct{})
	var errs []error
	for _, cl := range cleanups {
		for _, entry := range cl.entries {
			if entry == "" || entry == activeEntry {
				continue
			}
			if _, ok := seen[entry]; ok {
				continue
			}
			seen[entry] = struct{}{}
			// An old or discarded entry is unreachable now. It must not outlive
			// the token, but a locked keychain cannot stop the publication or
			// its caller's deadline.
			if err := ops.deleteEntry(ctx, deadline, entry); err != nil {
				failedEntries[entry] = struct{}{}
				errs = append(errs, fmt.Errorf("delete obsolete keychain entry: %w", err))
			}
		}
	}
	for _, cl := range cleanups {
		keep := false
		for _, entry := range cl.entries {
			if _, ok := failedEntries[entry]; ok {
				keep = true
				break
			}
		}
		if keep {
			continue
		}
		if err := removePendingUntilWith(ctx, deadline, st, cl.name, ops.removePending); err != nil {
			errs = append(errs, fmt.Errorf("remove pending publication: %w", err))
		}
	}
	if joined := errors.Join(errs...); joined != nil {
		return &pendingCleanupError{err: joined}
	}
	return nil
}

func (c *Client) lockRefresh(ctx context.Context, st credstore.Store) (func(), error) {
	unlock, err := st.LockRefresh(ctx, time.Now().Add(refreshLockWait))
	if errors.Is(err, credstore.ErrLockTimeout) {
		return nil, errors.New("another process holds the stored credentials; try again")
	}
	return unlock, err
}

// Session is the public part of a stored sign-in.
type Session struct {
	UserID        string
	LogtoEndpoint string
	SignedInAt    time.Time
	// Services are the names of the services that the sign-in covers.
	Services []string
	Storage  Storage
	// Path is the credential file.
	Path string
}

func (r *record) session(st credstore.Store) Session {
	s := Session{UserID: r.UserID, LogtoEndpoint: r.LogtoEndpoint, SignedInAt: r.SignedInAt, Storage: r.storage(), Path: st.Path()}
	for _, svc := range Services {
		if slices.Contains(r.Resources, svc.Resource) {
			s.Services = append(s.Services, svc.Name)
		}
	}
	return s
}

// Login runs the device authorization flow and stores the sign-in. prompt
// shows the verification address and the user code; when it fails, Login sends
// no token request. pollInterval overrides the minimum interval of the token
// requests (tests).
func (c *Client) Login(ctx context.Context, prompt func(url, code string) error, pollInterval time.Duration) (Session, error) {
	storage := Keychain
	switch v := Storage(c.getenv(EnvLoginStore)); v {
	case "":
	case Keychain, File:
		storage = v
	default:
		return Session{}, fmt.Errorf("%s must be keychain or file", EnvLoginStore)
	}
	cfg := c.config()
	if err := cfg.Validate(); err != nil {
		if errors.Is(err, logto.ErrMissingConfig) {
			return Session{}, fmt.Errorf("%w (%s and %s)", err, EnvLogtoEndpoint, EnvLogtoAppID)
		}
		return Session{}, err
	}
	st, err := c.store()
	if err != nil {
		return Session{}, err
	}
	da, err := cfg.StartDeviceAuthorization(ctx)
	if err != nil {
		return Session{}, err
	}
	// The verification URL and the user code are not secrets of the session.
	// The device code is, and nothing prints it.
	url := da.VerificationURIComplete
	if url == "" {
		url = da.VerificationURI
	}
	if err := prompt(url, da.UserCode); err != nil {
		return Session{}, fmt.Errorf("write the sign-in instructions: %w", err)
	}
	tok, err := cfg.PollToken(ctx, da, pollInterval)
	if err != nil {
		return Session{}, err
	}
	if tok.RefreshToken == "" {
		return Session{}, errors.New("the sign-in service returned no refresh token; the application must allow offline_access")
	}
	r := &record{
		Version: recordVersion, SessionID: rand.Text(),
		LogtoEndpoint: cfg.Endpoint, AppID: cfg.AppID,
		UserID: subject(tok.IDToken), SignedInAt: time.Now().UTC().Truncate(time.Second),
		Resources: cfg.Resources,
	}
	unlock, err := c.lockRefresh(ctx, st)
	if err != nil {
		return Session{}, err
	}
	defer unlock()
	if err := c.applyPendingLocked(ctx, st); err != nil {
		if !isPendingCleanupError(err) {
			return Session{}, err
		}
		c.opts.Logger.Debug("delino deferred obsolete credential cleanup", "path", st.Path(), "error", err)
	}
	// Take over the keychain entry of the previous sign-in, so that save
	// deletes it. An unreadable file has none that can be found.
	old, err := load(ctx, st)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return Session{}, ctxErr
	}
	if err == nil {
		r.KeychainEntry = old.KeychainEntry
	}
	// A canceled login does not revoke its new token. Logto uses one grant for
	// all sign-ins of a browser session to an application, and a revocation
	// ends the whole grant, so it could also end the previous sign-in.
	if err := c.save(ctx, st, r, tok.RefreshToken, storage); err != nil {
		return Session{}, err
	}
	c.opts.Logger.Debug("delino login stored the credentials", "path", st.Path(), "storage", string(r.storage()))
	return r.session(st), nil
}

// Status returns the stored sign-in, or ErrNotSignedIn. It sends no request.
func (c *Client) Status(ctx context.Context) (Session, error) {
	st, err := c.store()
	if err != nil {
		return Session{}, err
	}
	r, err := load(ctx, st)
	if errors.Is(err, credstore.ErrNotFound) {
		return Session{}, ErrNotSignedIn
	}
	if err != nil {
		return Session{}, err
	}
	return r.session(st), nil
}

// IncompleteLogoutError reports that Logout did not remove or revoke the whole
// sign-in.
type IncompleteLogoutError struct {
	// Left describes what stays.
	Left string
	// Cause is the context error when the caller ended Logout.
	Cause error
}

func (e *IncompleteLogoutError) Error() string { return e.Left }
func (e *IncompleteLogoutError) Unwrap() error { return e.Cause }

// Logout deletes the stored sign-in and then revokes it. It succeeds when
// there is none. revoked is false with a nil error only when Logout sent the
// revocation and Logto did not confirm it.
//
// The sign-in stays when ctx ends before the deletion. It also stays when the
// credential file or the keychain cannot be read, so that a later Logout can
// still revoke it.
//
// After the deletion, Logout returns an IncompleteLogoutError when there is no
// token to revoke, when ctx ends before Logto confirms the revocation or when
// the keychain does not delete the entry.
func (c *Client) Logout(ctx context.Context) (revoked bool, err error) {
	st, err := c.store()
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(st.Path()); errors.Is(err, os.ErrNotExist) {
		deadline := c.publicationDeadline(ctx)
		pending, err := pendingPublications(ctx, st, deadline)
		if err != nil {
			return false, &IncompleteLogoutError{Left: "the logout is not complete: cannot clean up a pending credential publication; run 'delino logout' again", Cause: err}
		}
		if len(pending) == 0 {
			if err := st.RecoverStages(ctx, deadline); err != nil {
				return false, &IncompleteLogoutError{Left: "the logout is not complete: cannot clean up a credential staging file; run 'delino logout' again", Cause: err}
			}
			return true, nil
		}
		unlock, err := c.lockRefresh(ctx, st)
		if err != nil {
			return false, err
		}
		defer unlock()
		if err := c.applyPendingLocked(ctx, st); err != nil {
			return false, &IncompleteLogoutError{Left: "the logout is not complete: cannot clean up a pending credential publication; run 'delino logout' again", Cause: err}
		}
		if err := st.RecoverStages(ctx, deadline); err != nil {
			return false, &IncompleteLogoutError{Left: "the logout is not complete: cannot clean up a credential staging file; run 'delino logout' again", Cause: err}
		}
		return true, nil
	}
	unlock, err := c.lockRefresh(ctx, st)
	if err != nil {
		return false, err
	}
	defer unlock()
	if err := c.applyPendingLocked(ctx, st); err != nil {
		return false, &IncompleteLogoutError{Left: "the logout is not complete: cannot clean up a pending credential publication; run 'delino logout' again", Cause: err}
	}
	if err := st.RecoverStages(ctx, c.publicationDeadline(ctx)); err != nil {
		return false, &IncompleteLogoutError{Left: "the logout is not complete: cannot clean up a credential staging file; run 'delino logout' again", Cause: err}
	}
	r, loadErr := load(ctx, st)
	var token string
	tokenErr := loadErr
	if loadErr == nil {
		token, tokenErr = r.refreshToken()
	}
	// The keychain can wait for a person, who can cancel meanwhile.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return false, ctxErr
	}
	switch {
	case errors.Is(loadErr, credstore.ErrNotFound):
		return true, nil
	case loadErr != nil && !errors.Is(loadErr, errInvalidFile):
		c.opts.Logger.Debug("delino logout cannot read the credential file and keeps the sign-in", "path", st.Path())
		return false, fmt.Errorf("the logout is not complete, the sign-in stays on this computer and no revocation was sent: %w", loadErr)
	case errors.Is(tokenErr, errNoKeychain) && !errors.Is(tokenErr, errNoEntry):
		// A keychain that is locked or busy can answer later. The file is the
		// only reference to the entry, so it must stay.
		c.opts.Logger.Debug("delino logout cannot read the OS keychain and keeps the sign-in", "path", st.Path())
		return false, &IncompleteLogoutError{Left: "the logout is not complete: cannot read the OS keychain, so the sign-in stays on this computer and no revocation was sent; unlock the keychain and run 'delino logout' again, or delete " + st.Path() + " to remove the sign-in without a revocation"}
	}
	// Delete the file first: a failure of the keychain must not keep a usable
	// sign-in on this computer.
	if err := st.Delete(); err != nil {
		return false, err
	}
	// Without a token, no revocation can be sent.
	if tokenErr != nil {
		c.opts.Logger.Debug("delino logout has no refresh token to revoke", "path", st.Path(), "valid_file", loadErr == nil, "missing_keychain_entry", errors.Is(tokenErr, errNoEntry))
		left := "the logout is not complete: the credential file was not valid and is deleted, but no revocation was sent; the OS keychain can still hold an entry of the service " + keychainService + "; unlock the keychain and delete it"
		if errors.Is(tokenErr, errNoEntry) {
			// An entry with an empty value holds nothing to keep.
			_ = deleteKeychain(r.KeychainEntry)
			left = "the logout is not complete: the credential file is deleted, but the OS keychain holds no refresh token for this sign-in, so no revocation was sent"
		}
		return false, &IncompleteLogoutError{Left: left, Cause: ctx.Err()}
	}
	entryLeft := r.KeychainEntry != "" && deleteKeychain(r.KeychainEntry) != nil
	// Revoke also when the entry stays: without the file, a later logout does
	// not find the token again. The keychain deletion can wait for a person,
	// so an interrupt can arrive before the request.
	sent := ctx.Err() == nil
	if sent {
		call, cancel := context.WithTimeout(ctx, exchangeTimeout)
		defer cancel()
		revoked = r.config(c.opts.HTTPClient).Revoke(call, token) == nil
	}
	var ended error
	if !revoked {
		ended = ctx.Err()
	}
	unconfirmed := "the sign-in service did not confirm the revocation"
	if !sent {
		unconfirmed = "no revocation was sent"
	}
	switch {
	case !entryLeft && ended == nil:
		return revoked, nil
	case !entryLeft && !sent:
		return false, &IncompleteLogoutError{Left: "the sign-in is deleted from this computer, but " + unconfirmed, Cause: ended}
	case !entryLeft:
		return false, &IncompleteLogoutError{Left: NotRevoked, Cause: ended}
	case revoked:
		return true, &IncompleteLogoutError{Left: "signed out, but the OS keychain still holds an unused entry of the service " + keychainService + "; unlock the keychain and delete it"}
	default:
		return false, &IncompleteLogoutError{Left: "the credential file is deleted, but " + unconfirmed + " and the OS keychain still holds the refresh token in an entry of the service " + keychainService + "; unlock the keychain and delete it", Cause: ended}
	}
}

func (r *record) config(client *http.Client) logto.Config {
	return logto.Config{Endpoint: r.LogtoEndpoint, AppID: r.AppID, HTTPClient: client}
}

// subject returns the Logto user ID of an ID token that the token endpoint of
// the tenant returned on this connection. It is shown to the user only.
func subject(idToken string) string {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Subject string `json:"sub"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return ""
	}
	return claims.Subject
}

// Source issues the access tokens of one service in one sign-in session.
type Source struct {
	c       *Client
	st      credstore.Store
	service Service
	session string

	mu     sync.Mutex
	cached accessToken
	// stale is set once a read of the store finds that the session was removed
	// or replaced. The source then refuses to use the token that it holds.
	stale error
}

// Source loads the stored sign-in for service. It returns ErrNotSignedIn when
// there is none.
func (c *Client) Source(ctx context.Context, service Service) (*Source, error) {
	st, err := c.store()
	if err != nil {
		return nil, err
	}
	r, err := load(ctx, st)
	if errors.Is(err, credstore.ErrNotFound) {
		return nil, ErrNotSignedIn
	}
	if err != nil {
		return nil, err
	}
	// The tokens belong to the tenant and the application that issued them. A
	// configuration that names others must not use them.
	normalize := func(u string) string { return strings.TrimRight(u, "/") }
	if v := c.getenv(EnvLogtoEndpoint); v != "" && normalize(v) != normalize(r.LogtoEndpoint) {
		return nil, mismatch(EnvLogtoEndpoint)
	}
	if v := c.getenv(EnvLogtoAppID); v != "" && v != r.AppID {
		return nil, mismatch(EnvLogtoAppID)
	}
	if !slices.Contains(r.Resources, service.Resource) {
		return nil, fmt.Errorf("the stored sign-in does not cover %s; run 'delino login' again", service.Name)
	}
	return &Source{c: c, st: st, service: service, session: r.SessionID, cached: r.AccessTokens[service.Resource]}, nil
}

func mismatch(name string) error {
	return fmt.Errorf("the stored credentials were issued for a different %s value; run 'delino login' again", name)
}

// SessionID identifies the sign-in of the source.
func (s *Source) SessionID() string { return s.session }

// load reads the stored sign-in and reports ErrRemoved or ErrReplaced when it
// is not the session of the source anymore.
func (s *Source) load(ctx context.Context) (*record, error) {
	r, err := load(ctx, s.st)
	switch {
	case errors.Is(err, credstore.ErrNotFound):
		err = ErrRemoved
	case err != nil:
		return nil, err
	case r.SessionID != s.session:
		err = ErrReplaced
	default:
		return r, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stale = err
	return nil, err
}

// Token returns an access token for the service. It reads the stored sign-in
// on every call, so that a sign-out or a new sign-in also ends the use of a
// token that is still valid. It returns at the end of ctx
// with the context error. A token request that already runs then finishes in
// the background, because Logto has spent the refresh token; Client.Drain
// waits for it.
func (s *Source) Token(ctx context.Context) (string, error) {
	if err := contextEnded(ctx); err != nil {
		return "", err
	}
	s.mu.Lock()
	cached, stale := s.cached, s.stale
	s.mu.Unlock()
	if stale != nil {
		return "", stale
	}
	if cached.fresh() {
		if _, err := s.load(ctx); err != nil {
			return "", err
		}
		if err := contextEnded(ctx); err != nil {
			return "", err
		}
		return cached.Token, nil
	}
	type result struct {
		token accessToken
		err   error
	}
	done := make(chan result, 1)
	req := s.c.begin()
	go func() {
		defer req.finish()
		token, err := s.exchange(ctx, req)
		if err == nil {
			s.mu.Lock()
			s.cached = token
			s.mu.Unlock()
		}
		done <- result{token, err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-done:
		// The context and the result can be ready at the same time. An
		// absolute deadline also ends the call before ctx.Err reports it.
		if err := contextEnded(ctx); err != nil {
			return "", err
		}
		return r.token.Token, r.err
	}
}

// exchange gets an access token under the refresh lock: the one that another
// process stored meanwhile, or a new one.
func (s *Source) exchange(ctx context.Context, req *tokenRequest) (accessToken, error) {
	none := accessToken{}
	if err := contextEnded(ctx); err != nil {
		return none, err
	}
	unlock, err := s.c.lockRefresh(ctx, s.st)
	if err != nil {
		return none, err
	}
	defer unlock()
	if err := s.c.applyPendingForRefreshLocked(ctx, s.st); err != nil {
		if !isPendingCleanupError(err) {
			return none, err
		}
		s.c.opts.Logger.Debug("delino deferred obsolete credential cleanup", "path", s.st.Path(), "error", err)
	}
	for {
		if err := contextEnded(ctx); err != nil {
			return none, err
		}
		r, err := s.load(ctx)
		if err != nil {
			return none, err
		}
		if t := r.AccessTokens[s.service.Resource]; t.fresh() {
			s.c.opts.Logger.Debug("delino uses the access token that another command stored", "service", s.service.Name)
			return t, nil
		}
		refreshToken, err := r.refreshToken()
		if err != nil {
			return none, err
		}
		if err := contextEnded(ctx); err != nil {
			return none, err
		}
		cfg := r.config(s.c.opts.HTTPClient)
		cfg.Resource = s.service.Resource
		s.c.runBeforeStartSpend()
		// From here on, the refresh token can be spent. The caller cannot end the
		// request, so that the rotated token always reaches the store.
		if err := req.startSpend(ctx); err != nil {
			return none, err
		}
		call, cancel := context.WithTimeout(context.WithoutCancel(ctx), exchangeTimeout)
		tok, err := cfg.Refresh(call, refreshToken)
		cancel()
		if err != nil {
			return none, fmt.Errorf("refresh the sign-in (run 'delino login' again if it was revoked): %w", err)
		}
		t := accessToken{Token: tok.AccessToken, Expiry: time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)}
		if r.AccessTokens == nil {
			r.AccessTokens = map[string]accessToken{}
		}
		r.AccessTokens[s.service.Resource] = t
		if tok.RefreshToken != "" {
			refreshToken = tok.RefreshToken
		}
		// Keep the identifiers of the generation that this refresh spent before
		// sealRefresh replaces them. A later publication compares them with the
		// stored sign-in under the store lock.
		expectedKeychain, expectedRefresh, expectedRefreshID := r.KeychainEntry, r.RefreshToken, r.RefreshID
		storage := r.storage()
		previous, err := s.c.sealRefresh(context.WithoutCancel(ctx), s.st, r, refreshToken, storage)
		if err != nil {
			return none, err
		}
		pub := pendingPublication{
			Version:               pendingVersion,
			SessionID:             r.SessionID,
			ExpectedKeychainEntry: expectedKeychain,
			ExpectedRefreshToken:  expectedRefresh,
			ExpectedRefreshID:     expectedRefreshID,
			PreviousKeychainEntry: previous,
			Record:                r,
		}
		b, err := json.Marshal(pub)
		if err == nil {
			_, err = s.st.SavePending(b)
		}
		if err != nil {
			if r.KeychainEntry != "" {
				_ = deleteKeychain(r.KeychainEntry)
			}
			return none, err
		}
		// The rotated credential is now recoverable from the pending
		// publication. Drain no longer waits for the publication cleanup.
		req.persisted()
		pubErr := s.c.applyPendingForRefreshLocked(publicationContext(ctx), s.st)
		for {
			if pubErr != nil {
				if isPendingCleanupError(pubErr) {
					s.c.opts.Logger.Debug("delino deferred obsolete credential cleanup", "path", s.st.Path(), "error", pubErr)
				} else {
					s.c.opts.Logger.Debug("delino deferred the refreshed credential publication", "path", s.st.Path(), "error", pubErr)
				}
			}
			stored, err := s.load(ctx)
			if err != nil {
				return none, err
			}
			if alreadyPublished(stored, &pub) {
				s.c.opts.Logger.Debug("delino refreshed the access token", "service", s.service.Name)
				return t, nil
			}
			if stored.SessionID == pub.SessionID && sameGeneration(stored, &pub) {
				if errors.Is(pubErr, credstore.ErrLockTimeout) {
					// The store wait limit expired while the caller still has
					// time. Keep the pending publication and retry before a
					// request can use the unpublished credential.
					if err := contextEnded(ctx); err != nil {
						return none, err
					}
					if _, ok := ctx.Deadline(); !ok {
						return none, pubErr
					}
					pubErr = s.c.applyPendingForRefreshLocked(publicationContext(ctx), s.st)
					continue
				}
				// Immediate publication failed for another reason. The stored
				// sign-in still has the session and spent generation of this
				// refresh, and its result is in the pending publication. Do
				// not use it for a removed or replaced sign-in; a later command
				// publishes the pending result.
				s.c.opts.Logger.Debug("delino refreshed the access token", "service", s.service.Name)
				return t, nil
			}
			// Another stored generation took over while this refresh waited. Do
			// not use the discarded token or switch to a removed or replaced
			// session; continue with the stored sign-in.
			s.c.opts.Logger.Debug("delino uses the stored sign-in after a superseded refresh", "service", s.service.Name)
			break
		}
	}
}

// begin records one token request.
func (c *Client) begin() *tokenRequest {
	c.requests.Add(1)
	return &tokenRequest{c: c}
}

// errClientEnding reports that a refresh did not spend its token because
// Drain started the process exit.
var errClientEnding = errors.New("the sign-in client is ending")

// tokenRequest tracks one token request for Drain. A request is unsettled only
// after it spends a refresh token and until its rotated credential is stored in
// a pending publication or the request ends.
type tokenRequest struct {
	c        *Client
	spending bool
}

// startSpend atomically checks that the caller context is live and the client
// is not draining before it marks the request unsettled. Drain takes the same
// lock, so once it reports a safe exit no request can enter spending.
func (r *tokenRequest) startSpend(ctx context.Context) error {
	r.c.mu.Lock()
	defer r.c.mu.Unlock()
	if r.c.draining {
		return errClientEnding
	}
	if err := contextEnded(ctx); err != nil {
		return err
	}
	if r.spending {
		return nil
	}
	r.spending = true
	if r.c.unsettled == 0 {
		r.c.idle = make(chan struct{})
	}
	r.c.unsettled++
	return nil
}

func (r *tokenRequest) persisted() { r.settle() }
func (r *tokenRequest) finish() {
	r.settle()
	r.c.requests.Done()
}

func (r *tokenRequest) settle() {
	r.c.mu.Lock()
	defer r.c.mu.Unlock()
	if !r.spending {
		return
	}
	r.spending = false
	r.c.unsettled--
	if r.c.unsettled == 0 {
		close(r.c.idle)
	}
}

// Drain waits until no token request has spent a refresh token whose rotated
// credential is not yet stored in a pending publication, and reports false
// when the timeout ends first. Call it before the process exits: a request
// whose caller left can hold the only copy of the rotated refresh token. Once
// the pending publication is saved, the result is recoverable and Drain does
// not wait for its publication cleanup.
func (c *Client) Drain(timeout time.Duration) bool {
	c.mu.Lock()
	c.draining = true
	pending, idle := c.unsettled > 0, c.idle
	c.mu.Unlock()
	if !pending {
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-idle:
		return true
	case <-timer.C:
		return false
	}
}
