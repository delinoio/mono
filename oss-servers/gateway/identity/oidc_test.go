// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

func TestOIDCBinding(t *testing.T) {
	t.Parallel()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		issuer := "https://" + r.Host
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": issuer + "/keys"})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, Use: "sig", Algorithm: "RS256"}}})
	})
	peer := httptest.NewTLSServer(mux)
	defer peer.Close()
	ctx := oidc.ClientContext(t.Context(), peer.Client())
	verifier, err := NewVerifier(ctx, peer.URL, "delino-gateway")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, nil)
	if err != nil {
		t.Fatal(err)
	}
	issue := func(audience string, verified bool) string {
		t.Helper()
		claims := map[string]any{"iss": peer.URL, "aud": audience, "sub": "person", "exp": time.Now().Add(time.Minute).Unix(), "email": email, "email_verified": verified}
		token, err := jwt.Signed(signer).Claims(claims).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	for _, token := range []string{issue("other", true), issue("delino-gateway", false)} {
		if _, err := verifier.Verify(ctx, token); !errors.Is(err, ErrUnauthenticated) {
			t.Fatal("invalid claims accepted")
		}
	}
	verified, err := verifier.Verify(ctx, issue("delino-gateway", true))
	if err != nil {
		t.Fatal(err)
	}
	s, owner := setup(t)
	if _, err := s.OIDC("", verified, time.Now()); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("implicit account linking")
	}
	if _, err := s.OIDC(owner.Actor, verified, time.Now()); err != nil {
		t.Fatal(err)
	}
	session, err := s.OIDC("", verified, time.Now())
	if err != nil || session.Actor != owner.Actor {
		t.Fatal("linked identity failed")
	}
	if _, err := s.OIDC("", verified, verified.expiry); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("expired identity accepted")
	}
	verified.subject = "a different person"
	if _, err := s.OIDC("", verified, time.Now()); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("email granted access for other subject")
	}
}
