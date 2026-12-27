// SPDX-License-Identifier: FSL-1.1-ALv2

package app_test

import (
	"io"
	"log/slog"
	"net/http"
	"testing"

	"go.opentelemetry.io/otel/trace"

	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/requesttrace/requesttracetest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
)

// TestRequestSpans checks the spans of the production handler. Neither request
// reaches the database.
func TestRequestSpans(t *testing.T) {
	status := requesttracetest.Check(t, "ownsand-api", ownsandv1connect.OrganizationServiceListOrganizationsProcedure,
		func(provider trace.TracerProvider) http.Handler {
			a, err := app.New(app.Options{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), TracerProvider: provider})
			if err != nil {
				t.Fatal(err)
			}
			return a.Handler()
		})
	if status != http.StatusUnauthorized {
		t.Errorf("status of the call = %d, want 401", status)
	}
}
