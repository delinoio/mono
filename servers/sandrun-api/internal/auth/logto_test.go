// SPDX-License-Identifier: FSL-1.1-ALv2

package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

type tokenFactory struct {
	key    *ecdsa.PrivateKey
	kid    string
	issuer string
}

func (f tokenFactory) sign(t *testing.T, typ string, claims map[string]any) string {
	t.Helper()
	opts := (&jose.SignerOptions{}).WithHeader("kid", f.kid)
	if typ != "" {
		opts = opts.WithType(jose.ContentType(typ))
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES384, Key: f.key}, opts)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (f tokenFactory) jwks(t *testing.T) []byte {
	t.Helper()
	set := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &f.key.PublicKey, KeyID: f.kid, Algorithm: string(jose.ES384), Use: "sig"}}}
	b, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLogtoValidator(t *testing.T) {
	t.Parallel()
	key, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	f := tokenFactory{key: key, kid: "k1", issuer: "https://tenant.logto.app/oidc"}
	var fetches atomic.Int32
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		_, _ = w.Write(f.jwks(t))
	}))
	defer jwks.Close()
	now := time.Now()
	v := NewLogtoValidator(LogtoConfig{Issuer: f.issuer, Audience: "https://sandrun.api.delino.io", JWKSURL: jwks.URL, Now: func() time.Time { return now }})
	base := func() map[string]any {
		return map[string]any{
			"iss": f.issuer, "aud": "https://sandrun.api.delino.io", "sub": "user-1", "client_id": "app-1",
			"exp": now.Add(time.Hour).Unix(), "iat": now.Unix(), "scope": "openid " + RequiredScope,
		}
	}
	ctx := context.Background()
	validated, err := v.Validate(ctx, f.sign(t, "at+jwt", base()))
	if err != nil || validated.Subject != "user-1" {
		t.Fatalf("valid token: %q %v", validated.Subject, err)
	}
	machine := base()
	machine["sub"] = "app-1"
	machine["scope"] = "other " + DelegatedScope
	delegated, err := v.Validate(ctx, f.sign(t, "at+jwt", machine))
	if err != nil || !delegated.MachineToMachine() || delegated.ClientID != "app-1" {
		t.Fatalf("delegated token: %+v %v", delegated, err)
	}
	for _, typ := range []string{"JWT", "application/at+jwt", "AT+JWT"} {
		if _, err := v.Validate(ctx, f.sign(t, typ, machine)); err != ErrInvalidToken {
			t.Errorf("machine typ %q: %v, want ErrInvalidToken", typ, err)
		}
	}
	cases := map[string]func(c map[string]any) (string, map[string]any){
		"id token type":  func(c map[string]any) (string, map[string]any) { return "JWT", c },
		"wrong audience": func(c map[string]any) (string, map[string]any) { c["aud"] = "app-1"; return "at+jwt", c },
		"wrong issuer":   func(c map[string]any) (string, map[string]any) { c["iss"] = "https://evil/oidc"; return "at+jwt", c },
		"expired": func(c map[string]any) (string, map[string]any) {
			c["exp"] = now.Add(-time.Hour).Unix()
			return "at+jwt", c
		},
		"no expiry":               func(c map[string]any) (string, map[string]any) { delete(c, "exp"); return "at+jwt", c },
		"missing scope":           func(c map[string]any) (string, map[string]any) { c["scope"] = "openid"; return "at+jwt", c },
		"delegated scope on user": func(c map[string]any) (string, map[string]any) { c["scope"] = DelegatedScope; return "at+jwt", c },
		"delegated scope substring": func(c map[string]any) (string, map[string]any) {
			c["sub"] = "app-1"
			c["scope"] = DelegatedScope + "x"
			return "at+jwt", c
		},
		"machine without delegated scope": func(c map[string]any) (string, map[string]any) { c["sub"] = "app-1"; return "at+jwt", c },
		"empty subject":                   func(c map[string]any) (string, map[string]any) { c["sub"] = ""; return "at+jwt", c },
		"not yet valid": func(c map[string]any) (string, map[string]any) {
			c["nbf"] = now.Add(time.Hour).Unix()
			return "at+jwt", c
		},
		"scope as substring":  func(c map[string]any) (string, map[string]any) { c["scope"] = RequiredScope + "x"; return "at+jwt", c },
		"application at+jwt ": func(c map[string]any) (string, map[string]any) { return "application/at+jwt", c },
	}
	for name, mutate := range cases {
		typ, claims := mutate(base())
		_, err := v.Validate(ctx, f.sign(t, typ, claims))
		if name == "application at+jwt " {
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			continue
		}
		if err != ErrInvalidToken {
			t.Fatalf("%s: error = %v, want ErrInvalidToken", name, err)
		}
	}
	// A token signed by another key with the same kid is rejected.
	otherKey, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	forged := tokenFactory{key: otherKey, kid: "k1", issuer: f.issuer}
	if _, err := v.Validate(ctx, forged.sign(t, "at+jwt", base())); err == nil {
		t.Fatal("forged token accepted")
	}
	// Garbage and an unsigned token.
	if _, err := v.Validate(ctx, "a.b.c"); err == nil {
		t.Fatal("garbage accepted")
	}
	if fetches.Load() != 1 {
		t.Fatalf("jwks fetched %d times", fetches.Load())
	}
}

func TestLogtoValidatorJWKSFile(t *testing.T) {
	t.Parallel()
	key, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	f := tokenFactory{key: key, kid: "test", issuer: "http://127.0.0.1:1/oidc"}
	path := filepath.Join(t.TempDir(), "jwks.json")
	if err := os.WriteFile(path, f.jwks(t), 0o600); err != nil {
		t.Fatal(err)
	}
	v := NewLogtoValidator(LogtoConfig{Issuer: f.issuer, Audience: "https://sandrun.api.delino.io", JWKSFile: path})
	token := f.sign(t, "at+jwt", map[string]any{
		"iss": f.issuer, "aud": []string{"https://sandrun.api.delino.io"}, "sub": "e2e-user",
		"exp": time.Now().Add(time.Hour).Unix(), "scope": RequiredScope,
	})
	if validated, err := v.Validate(context.Background(), token); err != nil || validated.Subject != "e2e-user" {
		t.Fatalf("file jwks: %q %v", validated.Subject, err)
	}
}

// delayedJWKS serves the key set after release closes and reports each
// request on arrived. The requests counter holds every request that reached
// the server, including the ones that are still held at the gate.
func delayedJWKS(t *testing.T, f tokenFactory) (url string, arrived <-chan struct{}, release func(), requests *atomic.Int32) {
	t.Helper()
	gate := make(chan struct{})
	seen := make(chan struct{}, 16)
	requests = new(atomic.Int32)
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		seen <- struct{}{}
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write(f.jwks(t))
	}))
	rel := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(func() { rel(); srv.Close() })
	return srv.URL, seen, rel, requests
}

// keyLookupTimeout bounds every wait on a test signal so a regression fails the
// test instead of hanging it.
const keyLookupTimeout = 10 * time.Second

// receive returns the next value from ch or fails the test when none arrives
// within keyLookupTimeout.
func receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(keyLookupTimeout):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

// observedContext reports on waiting once Validate selects on the context's
// Done channel, which happens after the caller registered with the shared key
// fetch. A context that has not ended yet reports no error.
type observedContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *observedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

// expiringContext behaves like a context whose deadline elapses when the test
// calls expire. The test controls the moment so the deadline cannot pass before
// the caller reaches the shared key fetch, which a wall-clock timeout cannot
// guarantee.
type expiringContext struct {
	observedContext
	done chan struct{}
}

func newExpiringContext() *expiringContext {
	return &expiringContext{
		observedContext: observedContext{Context: context.Background(), waiting: make(chan struct{})},
		done:            make(chan struct{}),
	}
}

func (c *expiringContext) Done() <-chan struct{} {
	c.observedContext.once.Do(func() { close(c.waiting) })
	return c.done
}

func (c *expiringContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (c *expiringContext) expire() { close(c.done) }

// awaitRegistration waits until a caller waits on the shared key fetch. A
// result that arrives first means the caller returned without joining the
// fetch, so the failure names that caller.
func awaitRegistration(t *testing.T, waiting <-chan struct{}, result <-chan error, caller string) {
	t.Helper()
	select {
	case <-waiting:
	case err := <-result:
		t.Fatalf("%s caller returned before it waited on the key fetch: %v", caller, err)
	case <-time.After(keyLookupTimeout):
		t.Fatalf("timed out waiting for the %s caller to wait for the key fetch", caller)
	}
}

func TestLogtoValidatorCallerContextEndsDuringKeyLookup(t *testing.T) {
	t.Parallel()
	key, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	f := tokenFactory{key: key, kid: "k1", issuer: "https://tenant.logto.app/oidc"}
	now := time.Now()
	token := f.sign(t, "at+jwt", map[string]any{
		"iss": f.issuer, "aud": "https://sandrun.api.delino.io", "sub": "user-1", "client_id": "app-1",
		"exp": now.Add(time.Hour).Unix(), "iat": now.Unix(), "scope": "openid " + RequiredScope,
	})
	url, arrived, release, requests := delayedJWKS(t, f)
	v := NewLogtoValidator(LogtoConfig{Issuer: f.issuer, Audience: "https://sandrun.api.delino.io", JWKSURL: url, Now: func() time.Time { return now }})

	cancelCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	canceled := &observedContext{Context: cancelCtx, waiting: make(chan struct{})}
	expired := newExpiringContext()
	live := make(chan error, 1)
	go func() {
		validated, err := v.Validate(context.Background(), token)
		if err == nil && validated.Subject != "user-1" {
			err = errors.New("unexpected subject " + validated.Subject)
		}
		live <- err
	}()
	// The shared fetch is now in flight. The live waiter must not finish first.
	select {
	case <-arrived:
	case err := <-live:
		t.Fatalf("live waiter finished before the key fetch started: %v", err)
	case <-time.After(keyLookupTimeout):
		t.Fatal("timed out waiting for the key fetch to start")
	}
	canceledResult := make(chan error, 1)
	go func() { _, err := v.Validate(canceled, token); canceledResult <- err }()
	expiredResult := make(chan error, 1)
	go func() { _, err := v.Validate(expired, token); expiredResult <- err }()
	// End each caller context only after its caller waits on the shared fetch.
	awaitRegistration(t, canceled.waiting, canceledResult, "canceled")
	awaitRegistration(t, expired.waiting, expiredResult, "expiring")
	cancel()
	if err := receive(t, canceledResult, "the canceled caller"); !errors.Is(err, context.Canceled) || errors.Is(err, ErrInvalidToken) {
		t.Fatalf("canceled caller: error = %v, want context.Canceled", err)
	}
	expired.expire()
	if err := receive(t, expiredResult, "the expiring caller"); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expired caller: error = %v, want context.DeadlineExceeded", err)
	}
	// A caller that is already canceled never starts a fetch of its own. A
	// cold validator proves it, because no earlier fetch can explain a request.
	coldURL, _, _, coldRequests := delayedJWKS(t, f)
	cold := NewLogtoValidator(LogtoConfig{Issuer: f.issuer, Audience: "https://sandrun.api.delino.io", JWKSURL: coldURL, Now: func() time.Time { return now }})
	if _, err := cold.Validate(cancelCtx, token); !errors.Is(err, context.Canceled) || errors.Is(err, ErrInvalidToken) {
		t.Fatalf("already canceled caller on a cold validator: error = %v, want context.Canceled", err)
	}
	if got := coldRequests.Load(); got != 0 {
		t.Fatalf("already canceled caller on a cold validator sent %d key requests, want 0", got)
	}
	// The live waiter is still waiting for the shared fetch.
	select {
	case err := <-live:
		t.Fatalf("live waiter finished before the key fetch was released: %v", err)
	default:
	}
	// The live waiter still gets its answer from the shared fetch.
	release()
	if err := receive(t, live, "the live waiter"); err != nil {
		t.Fatalf("live waiter: %v", err)
	}
	// The live caller and both ending callers shared one key request.
	if got := requests.Load(); got != 1 {
		t.Fatalf("key requests = %d, want 1", got)
	}
}

func TestLogtoValidatorLiveCallerKeepsInvalidTokenOnFetchFailure(t *testing.T) {
	t.Parallel()
	key, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	f := tokenFactory{key: key, kid: "k1", issuer: "https://tenant.logto.app/oidc"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	defer srv.Close()
	now := time.Now()
	v := NewLogtoValidator(LogtoConfig{Issuer: f.issuer, Audience: "https://sandrun.api.delino.io", JWKSURL: srv.URL, Now: func() time.Time { return now }})
	token := f.sign(t, "at+jwt", map[string]any{
		"iss": f.issuer, "aud": "https://sandrun.api.delino.io", "sub": "user-1", "client_id": "app-1",
		"exp": now.Add(time.Hour).Unix(), "scope": RequiredScope,
	})
	if _, err := v.Validate(context.Background(), token); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("error = %v, want ErrInvalidToken", err)
	}
}
