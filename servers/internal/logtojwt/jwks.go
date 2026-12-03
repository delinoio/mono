// SPDX-License-Identifier: FSL-1.1-ALv2

package logtojwt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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
	errUnknownKeyID = errors.New("unknown key id")
	errJWKSTooLarge = errors.New("jwks response too large")
)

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
		v.mu.Unlock()
		return nil, errUnknownKeyID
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
		if outcome.Err != nil {
			return nil, outcome.Err
		}
		return nil, errUnknownKeyID
	}
}

func (v *Validator) coolingLocked(now time.Time) bool {
	return !v.attemptedAt.IsZero() && now.Sub(v.attemptedAt) < minRefresh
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
			v.mu.Unlock()
			return nil, errUnknownKeyID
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
		v.fetching = false
		v.mu.Unlock()
		return nil, err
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
		v.cfg.Logger.Warn("logto_jwks_fetch_failed", slog.Any("error", err))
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
		return nil, err
	}
	resp, err := v.cfg.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks status %d", resp.StatusCode)
	}
	// Read one byte past the cap so an oversized body fails instead of being
	// silently truncated into a document that can still parse.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxJWKSBytes {
		return nil, errJWKSTooLarge
	}
	return body, nil
}
