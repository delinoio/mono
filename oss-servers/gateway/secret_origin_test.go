// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Every use of a secret reference checks the approved origin again, so a
// binding that changed after credential.set stops the request before the
// secret store and the provider see it.
func TestSecretReferenceOriginAtUse(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	for name, test := range map[string]struct {
		// origin is the approval at the time of use. The provider's origin
		// replaces "provider".
		origin string
		sent   bool
	}{
		"approved":   {"provider", true},
		"legacy":     {"", false},
		"mismatched": {"https://other.example.test", false},
	} {
		t.Run(name, func(t *testing.T) {
			g, person, token := operationTestDB(t)
			g.idempotencyTTL = time.Hour
			ws := person.Workspace
			var lookups, requests atomic.Int64
			secretStore := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				lookups.Add(1)
				io.WriteString(w, `{"data":{"data":{"key":"fixture-provider-secret"}}}`)
			}))
			defer secretStore.Close()
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Header.Get("Authorization") != "Bearer fixture-provider-secret" {
					t.Error("unexpected provider authentication")
				}
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/v1/models" {
					io.WriteString(w, `{"data":[{"id":"m"}]}`)
					return
				}
				io.WriteString(w, `{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
			}))
			defer up.Close()
			approve := func(origin string) {
				t.Setenv("SECRET_STORES", fmt.Sprintf(`[{"Workspace":%q,"Ref":"read","Purpose":"provider","Origin":%q,"Backend":"vault","Secret":"source","TokenEnv":"STORE_TEST_TOKEN","Endpoint":%q,"Mount":"kv","Field":"key"}]`, ws, origin, secretStore.URL))
			}
			approve(up.URL)
			t.Setenv("STORE_TEST_TOKEN", "store")
			// The secret client has no transport of its own.
			old := http.DefaultTransport
			http.DefaultTransport = secretStore.Client().Transport
			defer func() { http.DefaultTransport = old }()
			g.must(t, func(s *state) {
				now := time.Now().UTC()
				for _, step := range [][2]string{
					{"provider.set", fmt.Sprintf(`{"Name":"p","BaseURL":%q,"RequiresKey":true,"Operations":["/v1/chat/completions","/v1/models"]}`, up.URL+"/v1")},
					{"credential.set", `{"Name":"k","Provider":"p","Ref":"read"}`},
					{"alias.set", `{"Name":"chat","Routes":[{"Provider":"p","Model":"m","Key":"k","Context":2048,"InputUSD":"0.000001","OutputUSD":"0.000001"}]}`},
				} {
					if _, err := g.configure(s, person.Actor, ws, step[0], json.RawMessage(step[1]), now); err != nil {
						t.Fatal(step[0], err)
					}
				}
				sp := s.space(ws)
				sp.Config.Health.ProbeInterval, sp.Config.Health.Failures, sp.Config.Health.Recoveries = 60, 3, 1
			})
			if origin := test.origin; origin != "provider" {
				approve(origin)
			}
			// A failed lookup takes the credential out of selection for a
			// while, so each use starts from a fresh status.
			use := func(kind string, call func()) {
				t.Helper()
				g.must(t, func(s *state) {
					c := s.space(ws).Credentials["k"]
					c.Status.LastAttempt = time.Time{}
					s.space(ws).Credentials["k"] = c
				})
				lookups.Store(0)
				requests.Store(0)
				call()
				want := int64(0)
				if test.sent {
					want = 1
				}
				if lookups.Load() != want || requests.Load() != want {
					t.Errorf("%s: %d secret lookups and %d provider requests, want %d", kind, lookups.Load(), requests.Load(), want)
				}
			}
			use("inference", func() {
				r := httptest.NewRequest(http.MethodPost, chatEndpoint, strings.NewReader(`{"model":"chat","messages":[{"role":"user","content":"ask"}],"max_tokens":8}`))
				r.Header.Set("Authorization", "Bearer "+token)
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				g.infer(w, r)
				if (w.Code == http.StatusOK) != test.sent {
					t.Errorf("status %d: %s", w.Code, w.Body)
				}
			})
			use("manual model sync", func() {
				_, err := g.operation(t.Context(), person.Actor, ws, "model.sync", json.RawMessage(`{"Provider":"p","Key":"k"}`))
				if (err == nil) != test.sent {
					t.Error("sync:", err)
				}
			})
			use("health probe", func() {
				if err := g.probe(t.Context()); err != nil {
					t.Error(err)
				}
			})
		})
	}
}
