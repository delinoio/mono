// SPDX-License-Identifier: FSL-1.1-ALv2

package app_test

import (
	"io"
	"log/slog"
	"net/http"
	"testing"

	"go.opentelemetry.io/otel/trace"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/internal/requesttrace/requesttracetest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
)

// TestRequestSpans checks the spans of the production handler. Neither request
// reaches the database.
func TestRequestSpans(t *testing.T) { //nolint:paralleltest // Not parallel: requesttracetest.Check changes the process environment.
	status := requesttracetest.Check(t, "ownsand-api", ownsandv1connect.OrganizationServiceListOrganizationsProcedure,
		func(provider trace.TracerProvider) http.Handler {
			a, err := app.New(app.Options{
				Directory:       productaccess.New("", "", "", "", accounts.Product_PRODUCT_OWNSAND),
				UsageClient:     accountsv1connect.NewUsageServiceClient(http.DefaultClient, "http://localhost"),
				SandRunClientID: "run",
				Logger:          slog.New(slog.NewJSONHandler(io.Discard, nil)), TracerProvider: provider,
			})
			if err != nil {
				t.Fatal(err)
			}
			return a.Handler()
		})
	if status != http.StatusUnauthorized {
		t.Errorf("status of the call = %d, want 401", status)
	}
}

func TestNewRejectsMissingAccounts(t *testing.T) {
	t.Parallel()
	if _, err := app.New(app.Options{}); err == nil {
		t.Fatal("started without Accounts dependencies")
	}
}
