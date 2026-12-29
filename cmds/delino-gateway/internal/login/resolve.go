// SPDX-License-Identifier: Apache-2.0

package login

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/delinoio/mono/internal/logto"
)

const (
	// DefaultURL is the installation on this computer.
	DefaultURL = "http://127.0.0.1:8080"
	// CloudURL is Delino Gateway Cloud.
	CloudURL = "https://gateway.api.delino.io"
	// CloudResource is the Logto API resource of Gateway Cloud.
	CloudResource = "https://gateway.api.delino.io"

	refreshTimeout = 45 * time.Second
	refreshMargin  = time.Minute
)

var errCloudSignIn = errors.New("the saved Cloud login cannot be renewed. Run delino-gateway cloud login --save")

// RefreshInterrupted reports the signal received while finishing a refresh.
// The CLI can restore signal termination after it reports the cancellation.
type RefreshInterrupted struct {
	Signal os.Signal
}

func (e *RefreshInterrupted) Error() string { return context.Canceled.Error() }

func (e *RefreshInterrupted) Unwrap() error { return context.Canceled }

// Source tells where the token of a connection comes from.
type Source string

const (
	None        Source = "none"
	Environment Source = "environment"
	Saved       Source = "saved"
)

// Request holds the explicit choices of one command. Leave a field empty when
// the user did not set it on the command line.
type Request struct {
	Kind           Kind
	URL, Workspace string
}

// Connection is what a command needs to call a server. Token is empty when the
// user is not signed in, and Source is then None. Never print or log Token.
type Connection struct {
	Kind                  Kind
	URL, Token, Workspace string
	Source                Source
	// The remaining fields come from a saved login only. ExpiresAt is zero when
	// the expiry is unknown. A login that Renews gets a new token by itself.
	Account, AccountID string
	ExpiresAt          time.Time
	Renews             bool
}

// Resolver keeps unsaved rotations in memory for one command. Use its zero
// value and serialize calls that share it.
type Resolver struct {
	unsaved map[string]savedSecret
}

// BaseURL validates a server address and returns its canonical form. A saved
// login matches only this exact form.
func BaseURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("use a gateway URL without credentials, query or fragment")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return "", errors.New("use HTTPS or a local HTTP URL with a loopback IP address")
	}
	u.Host = strings.ToLower(u.Host)
	if port := map[string]string{"https": ":443", "http": ":80"}[u.Scheme]; u.Port() != "" {
		u.Host = strings.TrimSuffix(u.Host, port)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// DefaultInstallationURL selects an installation address without reading or
// refreshing a saved credential. A caller that needs a token still uses Resolve.
func DefaultInstallationURL(ctx context.Context) (string, error) {
	var resolver Resolver
	c, err := resolver.resolveConnection(ctx, Request{Kind: Installation}, true)
	return c.URL, err
}

// Resolve selects the server, token and workspace of a command. Flags win over
// environment variables, and those win over a saved login. A token from the
// environment never uses a saved server or workspace. A saved token goes only
// to the server that it was saved for. An expired Cloud token is refreshed.
func Resolve(ctx context.Context, q Request) (Connection, error) {
	var resolver Resolver
	return resolver.Resolve(ctx, q)
}

// Resolve selects a connection and keeps any unsaved rotation for later calls.
func (resolver *Resolver) Resolve(ctx context.Context, q Request) (Connection, error) {
	return resolver.resolveConnection(ctx, q, false)
}

func (resolver *Resolver) resolveConnection(ctx context.Context, q Request, addressOnly bool) (Connection, error) {
	c := Connection{Kind: q.Kind, URL: q.URL, Workspace: q.Workspace, Source: None}
	fallback := CloudURL
	if q.Kind == Cloud {
		c.Token = os.Getenv("DELINO_GATEWAY_CLOUD_TOKEN")
	} else {
		q.Kind, fallback = Installation, DefaultURL
		c.Token = os.Getenv("DELINO_GATEWAY_TOKEN")
		if c.URL == "" {
			c.URL = os.Getenv("DELINO_GATEWAY_URL")
		}
		if c.Workspace == "" {
			c.Workspace = os.Getenv("DELINO_GATEWAY_WORKSPACE")
		}
	}
	if c.URL != "" {
		var err error
		if c.URL, err = BaseURL(c.URL); err != nil {
			return Connection{}, err
		}
	}
	if c.Token != "" {
		c.Source = Environment
	} else if err := resolver.load(ctx, &c, q.Kind, addressOnly); err != nil {
		return Connection{}, err
	}
	if c.URL == "" {
		c.URL = fallback
	}
	return c, nil
}

func (resolver *Resolver) load(ctx context.Context, c *Connection, kind Kind, addressOnly bool) error {
	s, err := Open()
	if errors.Is(err, errNoDirectory) {
		return nil
	}
	if err != nil {
		return err
	}
	x, err := s.readUnlocked(ctx)
	if err != nil {
		return err
	}
	r, err := x.find(kind, c.URL)
	if errors.Is(err, ErrNotSaved) {
		return nil
	}
	if addressOnly {
		c.URL = r.URL
		return nil
	}
	secret, err := r.secret()
	if err != nil && !errors.Is(err, errKeychainMissing) {
		return err
	}
	key := r.Login.key()
	unsaved := resolver.unsaved[key]
	var resolved bool
	if err == nil {
		if secret, resolved, err = unsaved.selectSecret(r.Login, secret, time.Now()); err != nil {
			return err
		}
	}
	if !resolved && (err != nil || secret.refreshDue(time.Now())) {
		// A concurrent writer can replace the index or keychain entry.
		// Check the current credential again under the lock before refreshing.
		if r, secret, err = s.refresh(ctx, r.Login, unsaved); err != nil {
			return err
		}
	}
	if secret.unsavedFrom != nil {
		if resolver.unsaved == nil {
			resolver.unsaved = make(map[string]savedSecret)
		}
		resolver.unsaved[key] = secret
	}
	if !time.Now().Before(secret.ExpiresAt) {
		if secret.refreshBlocked || secret.unsavedFrom != nil {
			return errCloudSignIn
		}
		if !secret.ExpiresAt.IsZero() {
			return errors.New("the saved login expired. Sign in again with --save")
		}
	}
	if secret.unsavedFrom == nil && !secret.refreshBlocked {
		delete(resolver.unsaved, key)
	}
	c.URL, c.Token, c.Source = r.URL, secret.Token, Saved
	c.Account, c.AccountID = r.Account, r.AccountID
	c.ExpiresAt, c.Renews = secret.ExpiresAt, secret.RefreshToken != "" && !secret.refreshBlocked
	if c.Workspace == "" {
		c.Workspace = r.Workspace
	}
	return nil
}

// refreshDue reports when to re-read the login under the refresh lock. For a
// blocked refresh, the access token stays usable until its actual expiry.
func (s savedSecret) refreshDue(now time.Time) bool {
	if s.refreshBlocked {
		return !now.Before(s.ExpiresAt)
	}
	return s.RefreshToken != "" && !now.Before(s.ExpiresAt.Add(-refreshMargin))
}

// selectSecret distinguishes the store left by a failed write from credentials
// subsequently saved with the same refresh token. It reports whether either
// case resolved the lookup without another exchange.
func (s savedSecret) selectSecret(l Login, stored savedSecret, now time.Time) (savedSecret, bool, error) {
	previous := s.unsavedFrom
	if previous == nil || stored.refreshBlocked || previous.secret.RefreshToken != stored.RefreshToken {
		return stored, false, nil
	}
	if stored.Token != "" && stored.ExpiresAt.After(now) &&
		(stored.Token != previous.secret.Token || stored.ExpiresAt.After(previous.secret.ExpiresAt)) {
		return stored, true, nil
	}
	if previous.login != l || stored.Token != previous.secret.Token || !stored.ExpiresAt.Equal(previous.secret.ExpiresAt) {
		return savedSecret{}, false, errCloudSignIn
	}
	return s, true, nil
}

// ValidateCloudLogto checks that the Logto tenant and application are set and
// that the endpoint can receive Gateway Cloud credentials.
func ValidateCloudLogto(cfg logto.Config) error {
	if cfg.Validate() != nil {
		return errors.New("set a valid DELINO_GATEWAY_LOGTO_ENDPOINT and DELINO_GATEWAY_LOGTO_APP_ID")
	}
	if _, err := BaseURL(cfg.Endpoint); err != nil {
		return errors.New("set DELINO_GATEWAY_LOGTO_ENDPOINT to HTTPS or local HTTP with a loopback IP address, without credentials, query or fragment")
	}
	return nil
}

func (l Login) logto() logto.Config {
	return logto.Config{Endpoint: l.LogtoEndpoint, AppID: l.LogtoAppID, Resource: l.Resource}
}

// refresh replaces an expired token. Logto rotates the refresh token and can
// revoke the whole grant when a spent one returns. The lock therefore covers
// the reload, the exchange and the write, so exactly one process spends each
// refresh token and all others adopt its result.
func (s *Store) refresh(ctx context.Context, l Login, unsaved savedSecret) (updated record, resolved savedSecret, refreshErr error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return record{}, savedSecret{}, err
	}
	defer unlock()
	x, err := s.read()
	if err != nil {
		return record{}, savedSecret{}, err
	}
	r, err := x.find(l.Kind, l.URL)
	if err != nil {
		return record{}, savedSecret{}, errors.New("the saved login was removed. Sign in again with --save")
	}
	secret, err := r.secret()
	if err != nil {
		return r, secret, err
	}
	// Recheck under the lock before sending a refresh token.
	now := time.Now()
	secret, resolvedLookup, err := unsaved.selectSecret(r.Login, secret, now)
	if err != nil || resolvedLookup || !secret.refreshDue(now) || secret.refreshBlocked {
		return r, secret, err
	}
	// Finish saving any rotation even for commands that normally exit on a
	// signal. Stop listening before checking for an interrupt so no later
	// signal can enter this channel after the check.
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt, syscall.SIGTERM)
	defer func() {
		signal.Stop(interrupt)
		select {
		case sig := <-interrupt:
			updated, resolved, refreshErr = record{}, savedSecret{}, &RefreshInterrupted{Signal: sig}
		default:
		}
	}()
	// The request also outlives cancellation of the caller's context.
	call, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshTimeout)
	defer cancel()
	token, err := r.logto().Refresh(call, secret.RefreshToken)
	if err != nil {
		var rejected *logto.Error
		if errors.As(err, &rejected) && (rejected.Code() == logto.InvalidGrant || rejected.Status == 400 || rejected.Status == 401) {
			return record{}, savedSecret{}, errors.New("the saved Cloud login is no longer valid. Run delino-gateway cloud login --save")
		}
		return record{}, savedSecret{}, errors.New("cannot refresh the saved Cloud login. Check the connection to the sign-in service and try again")
	}
	previous := secret.Secret
	secret.Secret = CloudSecret(token, previous.RefreshToken)
	previousStorage := r.secretStorage()
	storage, err := s.put(x, r.Login, secret.Secret, previousStorage)
	if err != nil {
		slog.Warn("could not save the refreshed Cloud login. Run delino-gateway cloud login --save to renew it", "path", s.Path())
		secret.RefreshToken = ""
		secret.unsavedFrom = &refreshSource{login: r.Login, secret: previous}
	} else if storage != previousStorage {
		slog.Warn("the OS keychain refused the refreshed login. It is now in a file that only your user can read", "path", s.Path())
	}
	return r, secret, nil
}

// CloudSecret converts a token response. Logto can omit an unchanged refresh
// token, so the caller supplies the one that it sent.
func CloudSecret(token *logto.Token, sent string) Secret {
	secret := Secret{Token: token.AccessToken, RefreshToken: token.RefreshToken, ExpiresAt: time.Now().Add(time.Duration(token.ExpiresIn) * time.Second).UTC()}
	if secret.RefreshToken == "" {
		secret.RefreshToken = sent
	}
	return secret
}

// RevokeCloud ends the Logto grant of a saved Cloud login.
func RevokeCloud(ctx context.Context, l Login, secret Secret) error {
	if secret.RefreshToken == "" {
		return errors.New("this login has no refresh token")
	}
	cfg := l.logto()
	if err := ValidateCloudLogto(cfg); err != nil {
		return err
	}
	return cfg.Revoke(ctx, secret.RefreshToken)
}
