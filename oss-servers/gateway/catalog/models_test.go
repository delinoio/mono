// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceFieldsAndHistory(t *testing.T) {
	t.Parallel()
	var state State
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	updates := []Update{{ID: "m", InputUSD: "0.00000013", Features: []string{"images"}}}
	if err := state.Sync("w", "p", updates, now); err != nil {
		t.Fatal(err)
	}
	model, ok := state.Lookup("w", "p", "m")
	if !ok || model.OutputUSD != "" || len(model.History) != 1 {
		t.Fatalf("missing price: %+v", model)
	}
	if _, ok := state.Lookup("other", "p", "m"); ok {
		t.Fatal("cross-workspace access")
	}
	_, err := state.Execute("w", "model.set", json.RawMessage(`{"Provider":"p","ID":"m","OutputUSD":"0","Context":4096}`), now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	updates[0].InputUSD = "0.00000027"
	updates[0].Features = nil
	later := now.Add(2 * time.Hour)
	if err := state.Sync("w", "p", updates, later); err != nil {
		t.Fatal(err)
	}
	// Round-trip the public state exactly as the transaction store would.
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var restored State
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	m, _ := restored.Lookup("w", "p", "m")
	if len(m.History) != 3 || m.History[1].InputUSD != "0.00000013" || m.OutputUSD != "0" || m.Context != 4096 || m.Features != nil || m.Fields["Context"].Source != Manual || m.Fields["InputUSD"].Source != Provider || !m.Fields["InputUSD"].RefreshedAt.Equal(later) {
		t.Fatalf("unexpected metadata: %+v", m)
	}
	if err := restored.Sync("w", "p", updates, later.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	m, _ = restored.Lookup("w", "p", "m")
	if len(m.History) != 3 {
		t.Fatal("duplicate price history")
	}
}

func TestFailureRetainsLastSuccessfulSnapshot(t *testing.T) {
	t.Parallel()
	var s State
	now := time.Now()
	valid := []Update{{ID: "old", InputUSD: "1"}}
	if err := s.Sync("w", "p", valid, now); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]Update{nil, {{ID: "new"}, {ID: "new"}}, {{ID: "old", InputUSD: "2"}, {ID: "other", OutputUSD: "-1"}}} {
		if err := s.Sync("w", "p", bad, now.Add(time.Hour)); err == nil {
			t.Fatal("accepted invalid page")
		}
		m, _ := s.Lookup("w", "p", "old")
		if !m.Stale || m.InputUSD != "1" {
			t.Fatalf("lost original snapshot: %+v", m)
		}
		if _, ok := s.Lookup("w", "p", "new"); ok {
			t.Fatal("partial write")
		}
		status, err := s.Execute("w", "model.status", json.RawMessage(`{"Provider":"p"}`), now)
		if err != nil || !status.(SyncStatus).LastSuccess.Equal(now) || !status.(SyncStatus).Failed {
			t.Fatal(status, err)
		}
	}
	if err := s.Sync("w", "p", []Update{}, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	m, _ := s.Lookup("w", "p", "old")
	if !m.Stale {
		t.Fatal("absent model available")
	}
	if err := s.Sync("w", "p", valid, now.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	m, _ = s.Lookup("w", "p", "old")
	if m.Stale {
		t.Fatal("model did not recover")
	}
}

func TestComparisonAndRetirement(t *testing.T) {
	t.Parallel()
	var s State
	now := time.Now()
	retirement := now.Add(72 * time.Hour)
	if err := s.Sync("w", "p", []Update{{ID: "m1", RetiresAt: &retirement, Replacement: "m2"}, {ID: "m2"}}, now); err != nil {
		t.Fatal(err)
	}
	models, err := s.Execute("w", "model.retirements", json.RawMessage(`{"Days":4}`), now)
	if err != nil || len(models.([]Model)) != 1 || models.([]Model)[0].Replacement != "m2" {
		t.Fatal(models, err)
	}
	compare := json.RawMessage(`{"Models":[{"Provider":"p","ID":"m2"},{"Provider":"p","ID":"m1"}]}`)
	models, err = s.Execute("w", "model.compare", compare, now)
	if err != nil || models.([]Model)[0].ID != "m2" {
		t.Fatal(models, err)
	}
	if _, err = s.Execute("other", "model.compare", compare, now); err != ErrUnavailable {
		t.Fatal("leaked other workspace")
	}
}

func TestFetch(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer fixture" {
				t.Error("missing authentication")
			}
			io.WriteString(w, `{"data":[{"id":"m","pricing":{"prompt":"-1","completion":"0"},"expiration_date":"2030-01-03","context_length":4096,"supported_parameters":["tools"],"architecture":{"input_modalities":["image"]}}]}`)
		case "/redirect/v1/models":
			http.Redirect(w, r, "/v1/models", http.StatusFound)
		case "/partial/v1/models":
			io.WriteString(w, `{"data":[],"has_more":true}`)
		default:
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, "sensitive upstream diagnostic")
		}
	}))
	defer server.Close()
	for _, suffix := range []string{"", "/v1/"} {
		page, err := Fetch(t.Context(), server.Client(), server.URL+suffix, "fixture")
		if err != nil || len(page) != 1 {
			t.Fatal(page, err)
		}
		m := page[0]
		if m.ID != "m" || m.InputUSD != "" || m.OutputUSD != "0" || m.Context != 4096 || !slices.Equal(m.Features, []string{"streaming", "tools", "images"}) || m.RetiresAt == nil {
			t.Fatalf("invalid page: %+v", m)
		}
	}
	for _, suffix := range []string{"/redirect", "/partial", "/unavailable"} {
		if _, err := Fetch(t.Context(), server.Client(), server.URL+suffix, "fixture"); err != ErrUnavailable {
			t.Fatal("unexpected fetch result", err)
		}
	}
	if _, err := Fetch(t.Context(), nil, "http://example.org", "fixture"); err != ErrInvalid {
		t.Fatal("accepted cleartext credential")
	}
}

func TestParseModelsPartialImageFeatures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		row     string
		want    []string
		partial bool
	}{
		{"image without parameters", `{"id":"m","architecture":{"input_modalities":["text","image"]}}`, []string{"images"}, true},
		{"no image or parameters", `{"id":"m","architecture":{"input_modalities":["text"]}}`, nil, false},
		{"parameters and image", `{"id":"m","supported_parameters":[],"architecture":{"input_modalities":["text","image"]}}`, []string{"streaming", "images"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := parseModels([]byte(`{"data":[` + tc.row + `]}`))
			if err != nil || len(page) != 1 || !slices.Equal(page[0].Features, tc.want) || page[0].FeaturesPartial != tc.partial {
				t.Fatalf("page=%+v err=%v", page, err)
			}
		})
	}
	if _, err := parseModels([]byte(`{"data":[{"id":"m","supported_parameters":"tools","architecture":{"input_modalities":["image"]}}]}`)); err != ErrUnavailable {
		t.Fatalf("malformed parameter list error = %v", err)
	}
}

func TestFetchHosts(t *testing.T) {
	t.Parallel()
	var requests atomic.Int64
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		io.WriteString(w, `{"data":[{"id":"llama3"}]}`)
	})
	fetch := func(t *testing.T, client *http.Client, baseURL string) {
		t.Helper()
		before := requests.Load()
		models, err := Fetch(t.Context(), client, baseURL, "")
		if err != nil || len(models) != 1 || models[0].ID != "llama3" || requests.Load() != before+1 {
			t.Fatal(models, err, requests.Load()-before)
		}
	}
	plain := httptest.NewServer(handler)
	defer plain.Close()
	t.Run("IPv4 loopback", func(t *testing.T) { fetch(t, nil, plain.URL) })
	t.Run("localhost", func(t *testing.T) {
		fetch(t, nil, strings.Replace(plain.URL, "127.0.0.1", "localhost", 1))
	})
	t.Run("IPv6 loopback", func(t *testing.T) {
		listener, err := net.Listen("tcp", "[::1]:0")
		if err != nil {
			t.Skip("IPv6 loopback is unavailable:", err)
		}
		server := httptest.NewUnstartedServer(handler)
		server.Listener.Close()
		server.Listener = listener
		server.Start()
		defer server.Close()
		fetch(t, nil, server.URL)
	})
	t.Run("HTTPS", func(t *testing.T) {
		server := httptest.NewTLSServer(handler)
		defer server.Close()
		fetch(t, server.Client(), server.URL)
	})
	t.Run("remote cleartext", func(t *testing.T) {
		client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			t.Error("sent a request to", r.URL)
			return nil, errors.New("blocked")
		})}
		for _, baseURL := range []string{"http://example.com", "http://localhost.example.com", "http://192.0.2.1:8080", "http://[2001:db8::1]:8080"} {
			if _, err := Fetch(t.Context(), client, baseURL, "fixture"); err != ErrInvalid {
				t.Error(baseURL, err)
			}
		}
	})
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Opt in with go test ./oss-servers/gateway/catalog -run TestPublicModels -args -catalog.live.
// This only exercises public discovery, independently from account acceptance.
var live = flag.Bool("catalog.live", false, "fetch public OpenRouter models")

func TestPublicModels(t *testing.T) {
	t.Parallel()
	if !*live {
		t.Skip("public model discovery is opt-in")
	}
	models, err := Fetch(t.Context(), nil, "https://openrouter.ai/api/v1", "")
	if err != nil || len(models) == 0 {
		t.Fatalf("public discovery returned %d models: %v", len(models), err)
	}
	var s State
	if err := s.Sync("test", "openrouter", models, time.Now()); err != nil {
		t.Fatal(err)
	}
	t.Logf("synchronized %d public model listings", len(models))
}
