// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/secrets"
)

type probeTestTransport func(*http.Request) (*http.Response, error)

func (f probeTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHealthProbeDeadlines(t *testing.T) { //nolint:paralleltest // Changes the environment and default HTTP transport.
	const (
		providerURL = "https://provider.example.test"
		failures    = 3
	)
	t.Setenv("SECRET_STORES", `[{"Workspace":"w","Ref":"read","Purpose":"provider","Origin":"https://provider.example.test","Backend":"vault","Secret":"source","TokenEnv":"PROBE_TEST_STORE_TOKEN","Endpoint":"https://store.example.test","Mount":"kv","Field":"key"}]`)
	t.Setenv("PROBE_TEST_STORE_TOKEN", "fixture-store-token")

	for _, tc := range []struct {
		name                        string
		storeDelay, providerDelay   time.Duration
		probes, successes, timeouts int
		storeOK                     bool
	}{
		{name: "slow lookup with healthy provider", storeDelay: 8 * time.Second, providerDelay: 3 * time.Second, probes: failures, successes: failures, storeOK: true},
		{name: "provider deadline", providerDelay: 11 * time.Second, probes: 1, timeouts: 1, storeOK: true},
		{name: "store deadline", storeDelay: 11 * time.Second, probes: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := gateway{db: jobsDatabase(t), key: make([]byte, 32)}
			c := routing.Candidate{Namespace: "w", Provider: "up", Model: "m", Key: "k"}
			value, err := secrets.Seal(g.key, c.Namespace, c.Key, providerURL, "", "read")
			if err != nil {
				t.Fatal(err)
			}
			g.must(t, func(s *state) {
				sp := s.space(c.Namespace)
				sp.Config.Providers = map[string]provider{"up": {Name: "up", BaseURL: providerURL, RequiresKey: true, Operations: []string{"/v1/models"}}}
				sp.Config.Aliases = map[string]alias{"a": {Name: "a", Routes: []route{{Provider: c.Provider, Model: c.Model, Key: c.Key}}}}
				sp.Config.Health = routing.HealthConfig{ProbeInterval: time.Nanosecond, Failures: failures}
				sp.Credentials[c.Key] = credential{Name: c.Key, Provider: c.Provider, Value: value}
			})

			var lookups, requests int
			old := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = old })
			http.DefaultTransport = probeTestTransport(func(r *http.Request) (*http.Response, error) {
				var delay time.Duration
				var body string
				switch r.URL.String() {
				case "https://store.example.test/v1/kv/data/source":
					lookups++
					delay, body = tc.storeDelay, `{"data":{"data":{"key":"fixture-provider-key"}}}`
				case providerURL + "/v1/models":
					requests++
					if r.Header.Get("Authorization") != "Bearer fixture-provider-key" {
						t.Error("provider request did not use the resolved key")
					}
					delay, body = tc.providerDelay, `{"data":[{"id":"m"}]}`
				default:
					return nil, fmt.Errorf("unexpected probe fixture request: %s", r.URL)
				}
				select {
				case <-r.Context().Done():
					return nil, r.Context().Err()
				case <-time.After(delay):
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
				}
			})
			synctest.Test(t, func(t *testing.T) {
				for range tc.probes {
					if err := g.probe(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
			})

			wantAttempts := tc.successes + tc.timeouts
			if lookups != tc.probes || requests != wantAttempts {
				t.Errorf("got %d lookups and %d provider requests, want %d and %d", lookups, requests, tc.probes, wantAttempts)
			}
			if err := g.db.View(t.Context(), func(s *state) error {
				h := s.Routing.Health(c)
				if h.Attempts != int64(wantAttempts) || h.Successes != int64(tc.successes) || h.Timeouts != int64(tc.timeouts) || h.Unhealthy {
					t.Errorf("unexpected provider health: %+v", h)
				}
				status := s.Spaces[c.Namespace].Credentials[c.Key].Status
				if status.LastAttempt.IsZero() || status.Verified != tc.storeOK {
					t.Errorf("unexpected secret refresh status: %+v", status)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
