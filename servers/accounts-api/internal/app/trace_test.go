// SPDX-License-Identifier: FSL-1.1-ALv2

package app_test

import (
	"io"
	"log/slog"
	"net/http"
	"testing"

	"go.opentelemetry.io/otel/trace"

	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/accounts-api/internal/app"
	"github.com/delinoio/mono/servers/accounts-api/internal/billing"
	"github.com/delinoio/mono/servers/internal/requesttrace/requesttracetest"
)

// TestRequestSpans checks the spans of the production handler. Neither request
// reaches the database.
func TestRequestSpans(t *testing.T) { //nolint:paralleltest // Not parallel: requesttracetest.Check changes the process environment.
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	status := requesttracetest.Check(t, "accounts-api", accountsv1connect.AccountServiceGetProfileProcedure,
		func(provider trace.TracerProvider) http.Handler {
			return app.Handler(app.Options{
				Billing: billing.New(billing.Config{Logger: logger}), Logger: logger, TracerProvider: provider,
			})
		})
	if status != http.StatusUnauthorized {
		t.Errorf("status of the call = %d, want 401", status)
	}
}
