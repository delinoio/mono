// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"io"
	"log/slog"
	"net/http"
	"testing"

	"go.opentelemetry.io/otel/trace"

	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/internal/requesttrace/requesttracetest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/secrets"
)

// TestRequestSpans checks the spans of the production handler. Neither request
// reaches the database.
func TestRequestSpans(t *testing.T) { //nolint:paralleltest // Not parallel: requesttracetest.Check changes the process environment.
	key, err := secrets.GenerateKey("k1")
	if err != nil {
		t.Fatal(err)
	}
	ring, err := secrets.NewKeyring(key)
	if err != nil {
		t.Fatal(err)
	}
	status := requesttracetest.Check(t, "sandrun-api", sandrunv1connect.OrganizationServiceListOrganizationsProcedure,
		func(provider trace.TracerProvider) http.Handler {
			a, err := newDirectoryApp(Options{Secrets: ring, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), TracerProvider: provider})
			if err != nil {
				t.Fatal(err)
			}
			return a.Handler()
		})
	if status != http.StatusUnauthorized {
		t.Errorf("status of the call = %d, want 401", status)
	}
}
