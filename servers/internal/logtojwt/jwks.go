// SPDX-License-Identifier: FSL-1.1-ALv2

package logtojwt

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"golang.org/x/sync/singleflight"
)

const (
	refreshInterval = 10 * time.Minute
	minRefresh      = time.Minute
	fetchTimeout    = 10 * time.Second
	maxJWKSBytes    = 1 << 20
	refreshKey      = "jwks"
)

var (
	errUnknownKeyID      = errors.New("unknown key id")
	errKeySetUnavailable = &keySetLoadError{}
	errJWKSTooLarge      = errors.New("jwks response too large")
)

type keySetLoadError struct{ cause error }

func (e *keySetLoadError) Error() string { return "key set unavailable" }
func (e *keySetLoadError) Unwrap() error { return e.cause }

// fetchErrorKind is the stable classification that the JWKS fetch failure
// record logs instead of the error text. Request errors carry the configured
// key set URL, including any query values, and file errors carry the path, so
// the record never contains the error text.
type fetchErrorKind string

const (
	fetchErrorTimeout  fetchErrorKind = "timeout"
	fetchErrorCanceled fetchErrorKind = "canceled"
	fetchErrorDial     fetchErrorKind = "dial"
	fetchErrorTLS      fetchErrorKind = "tls"
	fetchErrorStatus   fetchErrorKind = "status"
	fetchErrorRead     fetchErrorKind = "read"
	fetchErrorRequest  fetchErrorKind = "request"
	fetchErrorTooLarge fetchErrorKind = "too_large"
	fetchErrorFile     fetchErrorKind = "file"
	fetchErrorOther    fetchErrorKind = "other"
)

// jwksStatusError reports an HTTP response status other than 200.
type jwksStatusError struct{ Status int }

func (e *jwksStatusError) Error() string { return fmt.Sprintf("jwks status %d", e.Status) }

// stageError marks the fetch stage that failed without changing the error
// text or the error chain that callers inspect.
type stageError struct {
	kind fetchErrorKind
	err  error
}

func (e *stageError) Error() string { return e.err.Error() }
func (e *stageError) Unwrap() error { return e.err }

// classifyFetchError returns the classification and the HTTP status, which
// is zero when the failure has no status.
func classifyFetchError(err error) (fetchErrorKind, int) {
	var statusErr *jwksStatusError
	if errors.As(err, &statusErr) {
		return fetchErrorStatus, statusErr.Status
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fetchErrorTimeout, 0
	case errors.Is(err, context.Canceled):
		return fetchErrorCanceled, 0
	case errors.Is(err, errJWKSTooLarge):
		return fetchErrorTooLarge, 0
	}
	var (
		pathErr    *fs.PathError
		dnsErr     *net.DNSError
		opErr      *net.OpError
		netErr     net.Error
		verifyErr  *tls.CertificateVerificationError
		unknownCA  x509.UnknownAuthorityError
		hostErr    x509.HostnameError
		invalidErr x509.CertificateInvalidError
		recordErr  tls.RecordHeaderError
		stageErr   *stageError
	)
	switch {
	case errors.As(err, &pathErr):
		return fetchErrorFile, 0
	case errors.As(err, &verifyErr), errors.As(err, &unknownCA), errors.As(err, &hostErr),
		errors.As(err, &invalidErr), errors.As(err, &recordErr):
		return fetchErrorTLS, 0
	case errors.As(err, &netErr) && netErr.Timeout():
		return fetchErrorTimeout, 0
	case errors.As(err, &dnsErr):
		return fetchErrorDial, 0
	case errors.As(err, &opErr) && opErr.Op == "dial":
		return fetchErrorDial, 0
	case errors.As(err, &stageErr):
		return stageErr.kind, 0
	}
	return fetchErrorOther, 0
}

// key returns cached keys immediately. Callers with an uncached key can stop
// waiting for the shared fetch when their own context ends.
func (v *Validator) key(ctx context.Context, kid string) (*jose.JSONWebKey, error) {
	v.mu.Lock()
	now := v.cfg.Now()
	cooling := v.coolingLocked(now)
	stale := v.fetchedAt.IsZero() || now.Sub(v.fetchedAt) > refreshInterval
	if key := v.findLocked(kid); key != nil {
		if stale && !cooling && !v.fetching && ctx.Err() == nil {
			v.refresh(ctx)
		}
		v.mu.Unlock()
		return key, nil
	}
	if err := ctx.Err(); err != nil {
		v.mu.Unlock()
		return nil, err
	}
	if cooling && !v.fetching {
		err := v.cooldownErrorLocked()
		v.mu.Unlock()
		return nil, err
	}
	result := v.refresh(ctx)
	v.mu.Unlock()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case outcome := <-result:
		v.mu.Lock()
		key := v.findLocked(kid)
		v.mu.Unlock()
		if key != nil {
			return key, nil
		}
		// The select picks at random when the caller context and the shared
		// result are both ready. A caller whose context ended did not present
		// a rejected credential, so report its own context error and not the
		// shared fetch failure.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if outcome.Err != nil {
			return nil, outcome.Err
		}
		return nil, errUnknownKeyID
	}
}

func (v *Validator) coolingLocked(now time.Time) bool {
	return !v.attemptedAt.IsZero() && now.Sub(v.attemptedAt) < minRefresh
}

func (v *Validator) cooldownErrorLocked() error {
	if v.lastLoadFailed {
		return errKeySetUnavailable
	}
	return errUnknownKeyID
}

func (v *Validator) findLocked(kid string) *jose.JSONWebKey {
	for i := range v.keys.Keys {
		key := &v.keys.Keys[i]
		if key.KeyID == kid && key.IsPublic() && (key.Use == "" || key.Use == "sig") {
			return key
		}
	}
	return nil
}

func (v *Validator) refresh(ctx context.Context) <-chan singleflight.Result {
	return v.refreshes.DoChan(refreshKey, func() (any, error) {
		v.mu.Lock()
		// A fetch can finish after a caller decides to refresh and before
		// singleflight runs this function. Recheck the cooldown here.
		now := v.cfg.Now()
		if v.coolingLocked(now) {
			err := v.cooldownErrorLocked()
			v.mu.Unlock()
			return nil, err
		}
		v.attemptedAt = now
		v.fetching = true
		v.mu.Unlock()

		keys, err := v.load(ctx)
		v.mu.Lock()
		if err == nil {
			v.keys = keys
			v.fetchedAt = v.cfg.Now()
		}
		v.lastLoadFailed = err != nil
		v.fetching = false
		v.mu.Unlock()
		if err != nil {
			return nil, &keySetLoadError{cause: err}
		}
		return nil, nil
	})
}

func (v *Validator) load(ctx context.Context) (jose.JSONWebKeySet, error) {
	var body []byte
	var err error
	if v.cfg.JWKSFile != "" {
		body, err = os.ReadFile(v.cfg.JWKSFile)
	} else {
		body, err = v.fetch(ctx)
	}
	if err != nil {
		// Log only the classification and the HTTP status. The error text can
		// contain the configured URL with its query values or the file path.
		kind, status := classifyFetchError(err)
		attrs := []any{slog.String("kind", string(kind))}
		if status != 0 {
			attrs = append(attrs, slog.Int("status", status))
		}
		v.cfg.Logger.Warn("logto_jwks_fetch_failed", attrs...)
		return jose.JSONWebKeySet{}, err
	}

	var keys jose.JSONWebKeySet
	err = json.Unmarshal(body, &keys)
	if err != nil {
		// A decoder error can contain values from the key set.
		err = errors.New("invalid JWKS JSON")
	} else if keys.Keys == nil {
		// Missing or null keys are invalid. An empty array clears the cache.
		err = errors.New("jwks requires a keys array")
	}
	if err != nil {
		v.cfg.Logger.Warn("logto_jwks_parse_failed", slog.Any("error", err))
		return jose.JSONWebKeySet{}, err
	}
	v.cfg.Logger.Info("logto_jwks_loaded", slog.Int("keys", len(keys.Keys)))
	return keys, nil
}

func (v *Validator) fetch(ctx context.Context) ([]byte, error) {
	// The fetch serves every waiter and continues after the starter leaves.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), v.fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.cfg.JWKSURL, nil)
	if err != nil {
		return nil, &stageError{kind: fetchErrorRequest, err: err}
	}
	resp, err := v.cfg.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &jwksStatusError{Status: resp.StatusCode}
	}
	// Read one byte past the cap so an oversized body fails instead of being
	// silently truncated into a document that can still parse.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSBytes+1))
	if err != nil {
		return nil, &stageError{kind: fetchErrorRead, err: err}
	}
	if len(body) > maxJWKSBytes {
		return nil, errJWKSTooLarge
	}
	return body, nil
}
