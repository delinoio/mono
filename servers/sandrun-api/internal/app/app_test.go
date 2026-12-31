// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/internal/usage"
	"github.com/delinoio/mono/servers/sandrun-api/internal/secrets"
)

func newTestApp(t *testing.T, ext Extension) (*App, error) {
	t.Helper()
	key, err := secrets.GenerateKey("k1")
	if err != nil {
		t.Fatal(err)
	}
	ring, err := secrets.NewKeyring(key)
	if err != nil {
		t.Fatal(err)
	}
	return newDirectoryApp(Options{Secrets: ring, Extensions: []Extension{ext}})
}

func TestNewRejectsBadExtensionRoutes(t *testing.T) {
	t.Parallel()
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	tests := []struct {
		name     string
		patterns []string
	}{
		{"reserved healthz", []string{"GET /healthz"}},
		{"reserved head healthz", []string{"HEAD /healthz"}},
		{"repeated pattern", []string{"POST /hooks/a", "POST /hooks/a"}},
		{"conflicting pattern", []string{"/hooks/{id}", "/hooks/{name}"}},
		{"invalid pattern", []string{"GET"}},
		{"host healthz", []string{"GET example.com/healthz"}},
		{"host head healthz", []string{"HEAD example.com/healthz"}},
		{"host catch-all", []string{"example.com/"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a, err := newTestApp(t, func(r *Registry) error {
				for _, p := range tt.patterns {
					r.Handle(p, noop)
				}
				return nil
			})
			if err == nil || a != nil {
				t.Fatalf("New = %v, %v; want a route assembly error", a, err)
			}
			if !strings.Contains(err.Error(), tt.patterns[len(tt.patterns)-1]) {
				t.Fatalf("error %q does not name the pattern", err)
			}
		})
	}
}

func TestNewKeepsValidRoutesAndHealthz(t *testing.T) {
	t.Parallel()
	a, err := newTestApp(t, func(r *Registry) error {
		r.Handle("POST /hooks/a", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusAccepted)
		}))
		r.Handle("GET api.example.com/hooks/a", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/hooks/a", nil))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("extension route = %d", rec.Code)
	}
	hostReq := httptest.NewRequest(http.MethodGet, "/hooks/a", nil)
	hostReq.Host = "api.example.com"
	rec = httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, hostReq)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("host-qualified extension route = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"status":"ok"}` {
		t.Fatalf("healthz = %d %q", rec.Code, rec.Body.String())
	}
}

// These tests exercise routing and lease shutdown without product requests.
func newDirectoryApp(o Options) (*App, error) {
	o.Directory = productaccess.New("", "", "", "", accounts.Product_PRODUCT_SANDRUN)
	o.Billing = usage.New("", "", "", "", accounts.ServiceId_SERVICE_ID_SANDRUN, accounts.Meter_METER_SANDRUN_CI_JOB)
	o.SandCrewClientID = "crew"
	return New(o)
}

func TestNewRejectsMissingAccounts(t *testing.T) {
	t.Parallel()
	if _, err := New(Options{}); err == nil || !strings.Contains(err.Error(), "Accounts") {
		t.Fatalf("missing Accounts dependencies: %v", err)
	}
}
