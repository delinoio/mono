// SPDX-License-Identifier: FSL-1.1-ALv2

package logtojwt

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

const (
	testIssuer   = "https://issuer.example/oidc"
	testAudience = "https://api.example"
)

func newEdKey(t *testing.T, kid string) jose.JSONWebKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return jose.JSONWebKey{Key: key, KeyID: kid, Use: "sig"}
}

func testClaims(now time.Time) jwt.Claims {
	return jwt.Claims{
		Issuer: testIssuer, Subject: "user", Audience: jwt.Audience{testAudience},
		Expiry: jwt.NewNumericDate(now.Add(time.Hour)),
	}
}

func signToken(t *testing.T, alg jose.SignatureAlgorithm, key jose.JSONWebKey, typ string, claims any) string {
	t.Helper()
	opts := (&jose.SignerOptions{}).WithType(jose.ContentType(typ))
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: key}, opts)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func assertReason(t *testing.T, err error, want RejectReason, cause error) {
	t.Helper()
	var invalid *InvalidTokenError
	if !errors.As(err, &invalid) || invalid.Reason != want {
		t.Fatalf("validation = %v, want rejection %q", err, want)
	}
	if cause != nil && !errors.Is(err, cause) {
		t.Fatalf("validation cause = %v, want %v", errors.Unwrap(invalid), cause)
	}
}

func TestValidateRejectionReasons(t *testing.T) {
	t.Parallel()
	key := newEdKey(t, "key")
	f := newCacheFixture(t, key.Public())
	v := NewValidator(f.config)
	other := newEdKey(t, key.KeyID)
	unknown := newEdKey(t, "unknown")
	valid := testClaims(f.now)
	validateOK(t, v, t.Context(), signToken(t, jose.EdDSA, key, "at+jwt", valid))
	cases := []struct {
		name string
		raw  string
		want RejectReason
	}{
		{"malformed", "not-a-jwt", RejectMalformed},
		{"token type", signToken(t, jose.EdDSA, key, "JWT", valid), RejectTokenType},
		{"unknown key", signToken(t, jose.EdDSA, unknown, "at+jwt", valid), RejectUnknownKey},
		{"signature", signToken(t, jose.EdDSA, other, "at+jwt", valid), RejectSignature},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := v.Validate(t.Context(), tc.raw)
			assertReason(t, err, tc.want, nil)
		})
	}

	for _, tc := range []struct {
		name   string
		mutate func(*jwt.Claims)
	}{
		{"missing expiration", func(c *jwt.Claims) { c.Expiry = nil }},
		{"empty subject", func(c *jwt.Claims) { c.Subject = "" }},
		{"issuer", func(c *jwt.Claims) { c.Issuer = "https://other.example" }},
		{"audience", func(c *jwt.Claims) { c.Audience = jwt.Audience{"https://other.example"} }},
		{"expired", func(c *jwt.Claims) { c.Expiry = jwt.NewNumericDate(f.now.Add(-31 * time.Second)) }},
		{"not yet valid", func(c *jwt.Claims) { c.NotBefore = jwt.NewNumericDate(f.now.Add(31 * time.Second)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := valid
			tc.mutate(&claims)
			raw := signToken(t, jose.EdDSA, key, "at+jwt", claims)
			_, err := v.Validate(t.Context(), raw)
			assertReason(t, err, RejectClaims, nil)
		})
	}

	valid.Expiry = jwt.NewNumericDate(f.now.Add(-30 * time.Second))
	valid.NotBefore = jwt.NewNumericDate(f.now.Add(30 * time.Second))
	validateOK(t, v, t.Context(), signToken(t, jose.EdDSA, key, "application/at+jwt", valid))
	assertRequests(t, f, 1)
}

func TestValidateAlgorithmFamilies(t *testing.T) {
	t.Parallel()
	ec, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ecKey := jose.JSONWebKey{Key: ec, KeyID: "ec"}
	rsKey := jose.JSONWebKey{Key: rsaKey, KeyID: "rsa"}
	edKey := newEdKey(t, "ed")
	f := newCacheFixture(t, ecKey.Public(), rsKey.Public(), edKey.Public())
	v := NewValidator(f.config)

	for _, tc := range []struct {
		alg jose.SignatureAlgorithm
		key jose.JSONWebKey
	}{
		{jose.ES384, ecKey}, {jose.RS256, rsKey}, {jose.PS256, rsKey}, {jose.EdDSA, edKey},
	} {
		t.Run(string(tc.alg), func(t *testing.T) {
			raw := signToken(t, tc.alg, tc.key, "at+jwt", testClaims(f.now))
			validateOK(t, v, t.Context(), raw)
		})
	}
	assertRequests(t, f, 1)
}
