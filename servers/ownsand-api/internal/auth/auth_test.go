// SPDX-License-Identifier: FSL-1.1-ALv2

package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/delinoio/mono/go/uuidv7"
)

func TestSecrets(t *testing.T) {
	t.Parallel()
	for _, kind := range []SecretKind{SecretAPIKey, SecretEnrollmentToken, SecretInvitation, SecretDeviceSession} {
		s, err := NewSecret(kind)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(s.Value, kind.Prefix()) || len(s.Value) != 4+43 {
			t.Fatalf("%v: shape of %d bytes", kind, len(s.Value))
		}
		if ClassifySecret(s.Value) != kind || !WellFormed(kind, s.Value) {
			t.Fatalf("%v: not recognized", kind)
		}
		if !HashEqual(s.Hash, HashSecret(s.Value)) || s.DisplayPrefix != s.Value[:8] {
			t.Fatalf("%v: hash or prefix mismatch", kind)
		}
	}
	if ClassifySecret("eyJhbGciOi") != SecretUnknown {
		t.Fatal("a JWT is not an OwnSand secret")
	}
}

func TestWellFormedRejectsNoncanonicalShapes(t *testing.T) {
	t.Parallel()
	// The last of the 43 characters carries 4 significant bits and 2 trailing
	// bits, so only characters whose low 2 bits are zero are canonical there.
	body := strings.Repeat("A", 42)
	for _, kind := range []SecretKind{SecretAPIKey, SecretEnrollmentToken, SecretInvitation, SecretDeviceSession} {
		prefix := kind.Prefix()
		valid := prefix + body + "A"
		if !WellFormed(kind, valid) {
			t.Fatalf("%v: canonical value rejected", kind)
		}
		for _, other := range []SecretKind{SecretAPIKey, SecretEnrollmentToken, SecretInvitation, SecretDeviceSession} {
			if other != kind && WellFormed(other, valid) {
				t.Fatalf("%v: value of kind %v accepted", other, kind)
			}
		}
		cases := map[string]string{
			"empty":                     "",
			"prefix only":               prefix,
			"too short":                 prefix + body,
			"too long":                  prefix + body + "AA",
			"unknown prefix":            "osx_" + body + "A",
			"missing prefix":            body + "AAAA",
			"uppercase prefix":          strings.ToUpper(prefix) + body + "A",
			"padding":                   prefix + body + "=",
			"padded canonical length":   prefix + body[:41] + "AA=",
			"standard alphabet plus":    prefix + body + "+",
			"standard alphabet slash":   prefix + body + "/",
			"trailing newline":          prefix + body + "\n",
			"trailing carriage return":  prefix + body + "\r",
			"embedded newline":          prefix + body[:20] + "\n" + body[21:] + "A",
			"newline pair in short":     prefix + body[:40] + "\r\n" + "A",
			"newline after short body":  prefix + body[:41] + "A\n",
			"space":                     prefix + body + " ",
			"non-ASCII byte":            prefix + body + "\u00e9",
			"NUL byte":                  prefix + body + "\x00",
			"non-canonical trailing":    prefix + body + "B",
			"non-canonical trailing 9":  prefix + body + "9",
			"non-canonical trailing -":  prefix + body + "-",
			"non-canonical trailing _":  prefix + body + "_",
			"multibyte padded in range": prefix + body[:40] + "é" + "A",
		}
		for name, value := range cases {
			if WellFormed(kind, value) {
				t.Errorf("%v: %s accepted: %q", kind, name, value)
			}
		}
	}
	if WellFormed(SecretUnknown, "AAAA"+body+"A") {
		t.Fatal("unknown kind accepted")
	}
}

func TestWellFormedAcceptsEveryAlphabetByte(t *testing.T) {
	t.Parallel()
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	// Canonical final characters have zero trailing bits: index % 4 == 0.
	for i := 0; i < 64; i++ {
		for _, pos := range []int{0, 20, 41} {
			body := []byte(strings.Repeat("A", 42))
			body[pos] = alphabet[i]
			if !WellFormed(SecretAPIKey, "osk_"+string(body)+"A") {
				t.Fatalf("alphabet byte %q at %d rejected", alphabet[i], pos)
			}
		}
		final := "osk_" + strings.Repeat("A", 42) + string(alphabet[i])
		if got, want := WellFormed(SecretAPIKey, final), i%4 == 0; got != want {
			t.Fatalf("final character %q: WellFormed = %v, want %v", alphabet[i], got, want)
		}
	}
}

func TestNonces(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_800_000_000, 0)
	clock := func() time.Time { return now }
	key := []byte(strings.Repeat("k", 32))
	issuer := NewNonceIssuer(key, nil, clock)
	device, _ := uuidv7.NewString()
	other, _ := uuidv7.NewString()
	nonce, expiry, err := issuer.Issue(device)
	if err != nil || !expiry.Equal(now.Add(NonceLifetime)) {
		t.Fatalf("issue: %v %v", expiry, err)
	}
	if _, err := issuer.Check(device, nonce); err != nil {
		t.Fatalf("check: %v", err)
	}
	if _, err := issuer.Check(other, nonce); err == nil {
		t.Fatal("nonce accepted for another device")
	}
	tampered := append([]byte(nil), nonce...)
	tampered[20] ^= 1
	if _, err := issuer.Check(device, tampered); err == nil {
		t.Fatal("tampered nonce accepted")
	}
	// Rotation: the new key accepts nonces of the previous key.
	rotated := NewNonceIssuer([]byte(strings.Repeat("n", 32)), key, clock)
	if _, err := rotated.Check(device, nonce); err != nil {
		t.Fatalf("previous key: %v", err)
	}
	if _, err := NewNonceIssuer([]byte(strings.Repeat("n", 32)), nil, clock).Check(device, nonce); err == nil {
		t.Fatal("nonce of an unknown key accepted")
	}
	now = now.Add(NonceLifetime)
	if _, err := issuer.Check(device, nonce); err == nil {
		t.Fatal("expired nonce accepted")
	}
}

func TestDeviceSignature(t *testing.T) {
	t.Parallel()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	nonce := []byte("nonce")
	sig := ed25519.Sign(priv, append([]byte(PurposeAuthenticate), nonce...))
	if !VerifyDeviceSignature(pub, PurposeAuthenticate, nonce, sig) {
		t.Fatal("valid signature rejected")
	}
	if VerifyDeviceSignature(pub, PurposeConfirmRemoval, nonce, sig) {
		t.Fatal("signature accepted for another purpose")
	}
	if VerifyDeviceSignature(pub[:5], PurposeAuthenticate, nonce, sig) {
		t.Fatal("short key accepted")
	}
}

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
	v := NewLogtoValidator(LogtoConfig{Issuer: f.issuer, Audience: "https://ownsand.api.delino.io", JWKSURL: jwks.URL, Now: func() time.Time { return now }})
	base := func() map[string]any {
		return map[string]any{
			"iss": f.issuer, "aud": "https://ownsand.api.delino.io", "sub": "user-1", "client_id": "app-1",
			"exp": now.Add(time.Hour).Unix(), "iat": now.Unix(), "scope": "openid " + RequiredScope,
		}
	}
	ctx := context.Background()
	machine := base()
	machine["scope"] = "ownsand:run-sandboxes"
	if err := v.ValidateManaged(ctx, f.sign(t, "at+jwt", machine), "app-1"); err == nil {
		t.Fatal("user token accepted as machine")
	}
	machine["sub"] = "app-1"
	raw := f.sign(t, "at+jwt", machine)
	if err := v.ValidateManaged(ctx, raw, "app-1"); err != nil {
		t.Fatal(err)
	}
	if err := v.ValidateManaged(ctx, raw, "another"); err == nil {
		t.Fatal("wrong machine accepted")
	}
	if _, err := v.Validate(ctx, raw); err == nil {
		t.Fatal("machine token accepted for direct access")
	}
	if _, err := v.ValidateDelegated(ctx, raw); err == nil {
		t.Fatal("accepted managed scope for delegation")
	}
	if _, err := v.ValidateDelegated(ctx, f.sign(t, "at+jwt", base())); !errors.Is(err, ErrUserToken) {
		t.Fatal(err)
	}
	machine["scope"] = "openid " + DelegatedScope
	if client, err := v.ValidateDelegated(ctx, f.sign(t, "at+jwt", machine)); err != nil || client != "app-1" {
		t.Fatal(client, err)
	}
	wrongAudience := base()
	wrongAudience["sub"] = "app-1"
	wrongAudience["scope"] = DelegatedScope
	wrongAudience["aud"] = "https://sandrun.api.delino.io"
	if _, err := v.ValidateDelegated(ctx, f.sign(t, "at+jwt", wrongAudience)); err == nil {
		t.Fatal("accepted another audience")
	}
	machine["scope"] = RequiredScope
	if err := v.ValidateManaged(ctx, f.sign(t, "at+jwt", machine), "app-1"); err == nil {
		t.Fatal("user scope accepted as machine")
	}
	sub, err := v.Validate(ctx, f.sign(t, "at+jwt", base()))
	if err != nil || sub != "user-1" {
		t.Fatalf("valid token: %q %v", sub, err)
	}
	cases := map[string]func(c map[string]any) (string, map[string]any){
		"id token type":  func(c map[string]any) (string, map[string]any) { return "JWT", c },
		"wrong audience": func(c map[string]any) (string, map[string]any) { c["aud"] = "app-1"; return "at+jwt", c },
		"wrong issuer":   func(c map[string]any) (string, map[string]any) { c["iss"] = "https://evil/oidc"; return "at+jwt", c },
		"expired": func(c map[string]any) (string, map[string]any) {
			c["exp"] = now.Add(-time.Hour).Unix()
			return "at+jwt", c
		},
		"no expiry":          func(c map[string]any) (string, map[string]any) { delete(c, "exp"); return "at+jwt", c },
		"missing scope":      func(c map[string]any) (string, map[string]any) { c["scope"] = "openid"; return "at+jwt", c },
		"machine to machine": func(c map[string]any) (string, map[string]any) { c["sub"] = "app-1"; return "at+jwt", c },
		"empty subject":      func(c map[string]any) (string, map[string]any) { c["sub"] = ""; return "at+jwt", c },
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
		if !errors.Is(err, ErrInvalidToken) {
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
	v := NewLogtoValidator(LogtoConfig{Issuer: f.issuer, Audience: "https://ownsand.api.delino.io", JWKSFile: path})
	token := f.sign(t, "at+jwt", map[string]any{
		"iss": f.issuer, "aud": []string{"https://ownsand.api.delino.io"}, "sub": "e2e-user",
		"exp": time.Now().Add(time.Hour).Unix(), "scope": RequiredScope,
	})
	if sub, err := v.Validate(context.Background(), token); err != nil || sub != "e2e-user" {
		t.Fatalf("file jwks: %q %v", sub, err)
	}
}

// lookupWaitTimeout bounds every wait on the delayed key lookup fixture. It is
// a failure deadline, not a pacing delay: a passing run never waits for it.
const lookupWaitTimeout = 10 * time.Second

// observedContext signals when Validate reaches the select on the shared key
// fetch, which is the only place that asks the caller context for Done.
type observedContext struct {
	context.Context
	waiting chan struct{}
}

func observe(ctx context.Context) observedContext {
	return observedContext{Context: ctx, waiting: make(chan struct{})}
}

func (c observedContext) Done() <-chan struct{} {
	close(c.waiting)
	return c.Context.Done()
}

// expiringContext ends with context.DeadlineExceeded only when the test closes
// done, so its deadline cannot pass before the caller is waiting.
type expiringContext struct {
	context.Context
	done chan struct{}
}

func (c expiringContext) Done() <-chan struct{} { return c.done }

func (c expiringContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// awaitStage waits for signal. It fails the test if the call that must produce
// the signal returns first, or if the signal does not arrive in time.
func awaitStage(t *testing.T, stage string, signal <-chan struct{}, result <-chan error) {
	t.Helper()
	select {
	case <-signal:
	case err := <-result:
		t.Fatalf("%s: call returned early: %v", stage, err)
	case <-time.After(lookupWaitTimeout):
		t.Fatalf("%s: timed out", stage)
	}
}

// awaitResult returns the result of a call, or fails the test if the call does
// not return in time.
func awaitResult(t *testing.T, caller string, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(lookupWaitTimeout):
		t.Fatalf("%s: timed out waiting for the result", caller)
		return nil
	}
}

// delayedJWKS serves the key set after release closes and reports each
// request on arrived.
func delayedJWKS(t *testing.T, f tokenFactory) (url string, arrived <-chan struct{}, release func()) {
	t.Helper()
	gate := make(chan struct{})
	seen := make(chan struct{}, 16)
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- struct{}{}
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write(f.jwks(t))
	}))
	rel := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(func() {
		rel()
		closed := make(chan struct{})
		go func() { srv.Close(); close(closed) }()
		select {
		case <-closed:
		case <-time.After(lookupWaitTimeout):
			t.Error("key server: timed out closing")
		}
	})
	return srv.URL, seen, rel
}

func TestLogtoValidatorCallerContextEndsDuringKeyLookup(t *testing.T) {
	t.Parallel()
	key, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	f := tokenFactory{key: key, kid: "k1", issuer: "https://tenant.logto.app/oidc"}
	now := time.Now()
	token := f.sign(t, "at+jwt", map[string]any{
		"iss": f.issuer, "aud": "https://ownsand.api.delino.io", "sub": "user-1", "client_id": "app-1",
		"exp": now.Add(time.Hour).Unix(), "iat": now.Unix(), "scope": "openid " + RequiredScope,
	})
	url, arrived, release := delayedJWKS(t, f)
	v := NewLogtoValidator(LogtoConfig{Issuer: f.issuer, Audience: "https://ownsand.api.delino.io", JWKSURL: url, Now: func() time.Time { return now }})

	validate := func(ctx context.Context) <-chan error {
		result := make(chan error, 1)
		go func() {
			sub, err := v.Validate(ctx, token)
			if err == nil && sub != "user-1" {
				err = errors.New("unexpected subject " + sub)
			}
			result <- err
		}()
		return result
	}

	live := validate(context.Background())
	awaitStage(t, "shared key fetch start", arrived, live)

	canceled, cancel := context.WithCancel(context.Background())
	defer cancel()
	canceledWaiter := observe(canceled)
	canceledResult := validate(canceledWaiter)
	expired := expiringContext{Context: context.Background(), done: make(chan struct{})}
	expiredWaiter := observe(expired)
	expiredResult := validate(expiredWaiter)
	awaitStage(t, "canceled caller wait", canceledWaiter.waiting, canceledResult)
	awaitStage(t, "expired caller wait", expiredWaiter.waiting, expiredResult)

	cancel()
	if err := awaitResult(t, "canceled caller", canceledResult); !errors.Is(err, context.Canceled) || errors.Is(err, ErrInvalidToken) {
		t.Fatalf("canceled caller: error = %v, want context.Canceled", err)
	}
	close(expired.done)
	if err := awaitResult(t, "expired caller", expiredResult); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expired caller: error = %v, want context.DeadlineExceeded", err)
	}
	// A caller that is already canceled never starts a fetch of its own.
	if err := awaitResult(t, "already canceled caller", validate(canceled)); !errors.Is(err, context.Canceled) {
		t.Fatalf("already canceled caller: error = %v", err)
	}
	// The third waiter still gets its answer from the shared fetch.
	release()
	if err := awaitResult(t, "live waiter", live); err != nil {
		t.Fatalf("live waiter: %v", err)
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
	v := NewLogtoValidator(LogtoConfig{Issuer: f.issuer, Audience: "https://ownsand.api.delino.io", JWKSURL: srv.URL, Now: func() time.Time { return now }})
	token := f.sign(t, "at+jwt", map[string]any{
		"iss": f.issuer, "aud": "https://ownsand.api.delino.io", "sub": "user-1", "client_id": "app-1",
		"exp": now.Add(time.Hour).Unix(), "scope": RequiredScope,
	})
	if _, err := v.Validate(context.Background(), token); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("error = %v, want ErrInvalidToken", err)
	}
}
