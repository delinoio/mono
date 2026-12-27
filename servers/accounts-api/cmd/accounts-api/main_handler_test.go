// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/accounts-api/internal/config"
	"github.com/delinoio/mono/servers/accounts-api/internal/db"
)

// TestNewHandlerServesTheBillingServices checks the production wiring
// without a database: the services are mounted behind authentication and
// CORS, the Polar webhook checks signatures, /metrics is not public and
// /healthz still answers. It runs with an empty PostgreSQL environment and
// with a caller whose PGSSLROOTCERT names a missing CA file.
func TestNewHandlerServesTheBillingServices(t *testing.T) {
	for _, tc := range []struct {
		name string
		// callerRootCert is the PGSSLROOTCERT of the calling environment. An
		// empty value leaves the variable unset.
		callerRootCert string
	}{
		{name: "empty PostgreSQL environment"},
		{name: "missing CA file in the caller environment", callerRootCert: "/nonexistent/accounts-api-handler-test/ca.pem"},
	} {
		// Not parallel: t.Setenv changes the environment of the whole process,
		// and Go rejects it in a parallel test or subtest.
		t.Run(tc.name, func(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv.
			if tc.callerRootCert != "" {
				t.Setenv(envPGSSLRootCert, tc.callerRootCert)
			}
			isolatePGEnv(t)
			testNewHandlerServesTheBillingServices(t)
		})
	}
}

// Environment variables that make pgx read a connection service profile or a
// TLS root certificate while it parses even a literal fixture URL.
const envPGSSLRootCert = "PGSSLROOTCERT"

// isolatePGEnv hides the caller's PostgreSQL service profile and TLS root
// certificate from pgx. A stale service name or a missing CA file would make
// db.Open fail before the handler is built, which hides what the test checks.
// pgx treats an empty value as unset, and t.Setenv restores the variables when
// the test ends. envPGService and envPGServiceFile come from main_run_test.go.
func isolatePGEnv(t *testing.T) {
	t.Helper()
	t.Setenv(envPGService, "")
	t.Setenv(envPGServiceFile, "")
	t.Setenv(envPGSSLRootCert, "")
}

func testNewHandlerServesTheBillingServices(t *testing.T) {
	t.Helper()
	cfg, err := config.Load(func(name string) (string, bool) {
		value, ok := map[string]string{
			config.EnvDatabaseURL:                "postgres://user@127.0.0.1:1/none",
			config.EnvLogtoIssuer:                "http://127.0.0.1:1/oidc",
			config.EnvLogtoManagementEndpoint:    "http://127.0.0.1:1",
			config.EnvLogtoM2MClientID:           "m2m",
			config.EnvLogtoM2MClientSecret:       "secret",
			config.EnvResendAPIKey:               "re_test",
			config.EnvEmailFrom:                  "billing@delino.io",
			config.EnvPolarEnvironment:           "sandbox",
			config.EnvPolarAccessToken:           "polar_oat_test",
			config.EnvPolarWebhookSecret:         "whsec_dGVzdC13ZWJob29rLXNlY3JldC0wMTIzNDU2Nzg5",
			config.EnvPolarSubscriptionProductID: "00000000-0000-4000-8000-00000000000a",
			config.EnvPolarTopUpProductID:        "00000000-0000-4000-8000-00000000000b",
		}[name]
		return value, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(context.Background(), cfg.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	handler, _, err := newHandler(cfg, database, slog.New(slog.NewJSONHandler(io.Discard, nil)), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	defer srv.Close()

	client := accountsv1connect.NewBillingAccountServiceClient(http.DefaultClient, srv.URL)
	_, err = client.ListBillingAccounts(context.Background(), connect.NewRequest(&accountsv1.ListBillingAccountsRequest{}))
	if connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("ListBillingAccounts without a token: %v, want unauthenticated", err)
	}
	credit := accountsv1connect.NewCreditServiceClient(http.DefaultClient, srv.URL)
	_, err = credit.GetBalance(context.Background(), connect.NewRequest(&accountsv1.GetBalanceRequest{}))
	if connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("GetBalance without a token: %v, want unauthenticated", err)
	}

	// The Polar webhook rejects an unsigned delivery before it reads the
	// database, and the public handler never serves the metrics.
	resp, err := http.Post(srv.URL+"/webhooks/polar", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unsigned webhook status %d, want 401", resp.StatusCode)
	}
	resp, err = http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("public /metrics status %d, want 404", resp.StatusCode)
	}

	req, _ := http.NewRequest(http.MethodOptions, srv.URL+accountsv1connect.BillingAccountServiceGetBillingAccountProcedure, nil)
	req.Header.Set("Origin", config.DefaultWebOrigin)
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Origin") != config.DefaultWebOrigin {
		t.Fatalf("preflight from the web origin: %d %v", resp.StatusCode, resp.Header)
	}

	resp, err = http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz status %d", resp.StatusCode)
	}
}
