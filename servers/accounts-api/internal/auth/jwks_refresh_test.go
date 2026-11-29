// SPDX-License-Identifier: FSL-1.1-ALv2

package auth

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

func TestLogtoValidatorJWKSRefreshShape(t *testing.T) {
	t.Parallel()

	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	const kid = "cached"
	healthy, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: pub, KeyID: kid, Use: "sig"},
	}})
	if err != nil {
		t.Fatal(err)
	}

	var body atomic.Pointer[string]
	initial := string(healthy)
	body.Store(&initial)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(*body.Load()))
	}))
	t.Cleanup(server.Close)

	start := time.Unix(1_800_000_000, 0).UTC()
	var elapsed atomic.Int64
	now := func() time.Time { return start.Add(time.Duration(elapsed.Load())) }
	v := NewLogtoValidator(LogtoConfig{JWKSURL: server.URL, Now: now})
	ctx := t.Context()
	if _, err := v.key(ctx, kid); err != nil {
		t.Fatalf("load initial key: %v", err)
	}

	for _, response := range []struct {
		name     string
		body     string
		accepted bool
		wantKey  bool
	}{
		{name: "missing keys", body: `{}`, wantKey: true},
		{name: "null keys", body: `{"keys":null}`, wantKey: true},
		{name: "empty array", body: `{"keys":[]}`, accepted: true},
		{name: "healthy array", body: initial, accepted: true, wantKey: true},
	} {
		body.Store(&response.body)
		elapsed.Add(int64(jwksMinRefresh))
		before := requests.Load()
		// An uncached key triggers a refresh and waits for its result.
		if _, err := v.key(ctx, "unknown"); err == nil {
			t.Fatal("lookup returned a key for an unknown ID")
		}

		wantFetchedAt := start
		if response.accepted {
			wantFetchedAt = now()
		}
		v.mu.Lock()
		fetchedAt, attemptedAt := v.fetchedAt, v.attemptedAt
		v.mu.Unlock()
		if fetchedAt != wantFetchedAt || attemptedAt != now() {
			t.Fatalf("response %s: successful fetch at %v, attempt at %v; want %v and %v",
				response.name, fetchedAt, attemptedAt, wantFetchedAt, now())
		}
		if key, err := v.key(ctx, kid); (key != nil && err == nil) != response.wantKey {
			t.Fatalf("response %s: cached key available = %t, want %t (error: %v)",
				response.name, key != nil && err == nil, response.wantKey, err)
		}
		// An unknown key would fetch again if the previous attempt had not armed the cooldown.
		if _, err := v.key(ctx, "unknown"); err == nil {
			t.Fatal("lookup during cooldown returned a key for an unknown ID")
		}
		if got := requests.Load(); got != before+1 {
			t.Fatalf("response %s: requests = %d, want %d", response.name, got, before+1)
		}
		t.Logf("response %s: cached key available = %t, successful fetch at %v, attempt at %v, requests = %d",
			response.name, response.wantKey, fetchedAt, attemptedAt, before+1)
	}
}
