// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	console "github.com/delinoio/mono/apps/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
)

func TestInstallationRejectsIncompleteState(t *testing.T) {
	t.Parallel()
	var s state
	if err := validateStoredState(&s); err != nil {
		t.Fatal(err)
	}
	sp := s.space("w")
	sp.Credentials = map[string]credential{"key": {Owner: "owner", Attestation: &attestation{At: time.Now()}}}
	if validateStoredState(&s) == nil {
		t.Fatal("used attestation as registration")
	}
	sp.Credentials["key"] = credential{Owner: "owner", Registered: time.Now()}
	if err := validateStoredState(&s); err != nil {
		t.Fatal(err)
	}
	s.Monitor.Workspaces = map[string]*monitor.Workspace{"w": {Config: monitor.Config{Rules: []monitor.Rule{{Name: "limits", Kind: monitor.Budget, Threshold: 80, Metric: "invalid"}}}}}
	if validateStoredState(&s) == nil {
		t.Fatal("accepted an unknown metric")
	}
}

func TestStandaloneSandbox(t *testing.T) {
	t.Parallel()
	handler := (&gateway{}).handler(console.Handler())
	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/v1/models", http.StatusUnauthorized},
		{"/v1/files/file-example/content", http.StatusUnauthorized},
		{"/v1", http.StatusTemporaryRedirect},
		{"/unrecognized-api", http.StatusNotFound},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.status || w.Header().Get("Content-Security-Policy") != "sandbox" {
			t.Errorf("GET %s returned status %d and CSP %q", tc.path, w.Code, w.Header().Values("Content-Security-Policy"))
		}
	}
}

func TestPublicStatusAvailabilityPrecision(t *testing.T) {
	t.Parallel()
	const workspace = "tenant"
	now := time.Date(2026, time.December, 19, 13, 23, 0, 0, time.UTC)
	days := map[string]*monitor.Stats{
		"2026-12-13": {Count: 12_345, Errors: 7},
		"2026-12-14": {Count: 1_000_000, Errors: 1},
		"2026-12-15": {Count: 4, Errors: 3},
		"2026-12-16": {Count: math.MaxInt64, Errors: 1},
		"2026-12-17": {Count: 10_000, Errors: 16},
		"2026-12-18": {Count: 10},
		"2026-12-19": {Count: 10, Errors: 10},
		"2026-12-20": {},
	}
	g := gateway{db: jobsDatabase(t)}
	if err := g.db.Update(t.Context(), func(s *state) error {
		cfg := []byte(`{"Publish":[{"Provider":"upstream","Model":"model","Label":"Assistant","Fields":["availability"]}]}`)
		if _, err := s.Monitor.Execute(workspace, "monitor.configure", cfg, now); err != nil {
			return err
		}
		s.Monitor.Observe(monitor.Sample{Workspace: workspace, Provider: "upstream", Model: "model"}, now)
		for _, service := range s.Monitor.Workspaces[workspace].Services {
			service.Days = days
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	g.handler(console.Handler()).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/status", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /status returned %d", w.Code)
	}
	var public []struct {
		Availability map[string]json.Number
	}
	if err := json.Unmarshal(w.Body.Bytes(), &public); err != nil {
		t.Fatal(err)
	}
	want := map[string]json.Number{
		"2026-12-13": "99.94",
		"2026-12-14": "99.99",
		"2026-12-15": "25",
		"2026-12-16": "99.99",
		"2026-12-17": "99.84",
		"2026-12-18": "100",
		"2026-12-19": "0",
	}
	if len(public) != 1 || !maps.Equal(public[0].Availability, want) {
		t.Errorf("public availability = %v, want %v", public, want)
	}
	if err := g.db.View(t.Context(), func(s *state) error {
		result, err := s.Monitor.Execute(workspace, "status.get", nil, now)
		if err != nil {
			return err
		}
		private := result.([]monitor.Status)
		if len(private) != 1 {
			t.Fatalf("private status = %v, want one service", private)
		}
		wantAvailability := make(map[string]float64, len(want))
		for day, stats := range days {
			if got := private[0].Days[day]; got == nil || *got != *stats {
				t.Errorf("stored stats for %s = %v, want %v", day, got, stats)
			}
			if stats.Count > 0 {
				wantAvailability[day] = 100 * (1 - float64(stats.Errors)/float64(stats.Count))
			}
		}
		if !maps.Equal(private[0].Availability, wantAvailability) {
			t.Errorf("private availability = %v, want %v", private[0].Availability, wantAvailability)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
