// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/delinoio/mono/servers/internal/telemetry"
)

// TestMetricsServer checks that the internal listener serves only
// GET /metrics from the OpenTelemetry meter provider.
func TestMetricsServer(t *testing.T) {
	// The SDK reads resource settings from the process environment.
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	t.Setenv("OTEL_SERVICE_NAME", "")

	ctx := context.Background()
	tel, err := telemetry.New(ctx, telemetry.Options{
		ServiceName: "ownsand-api",
		Stdout:      io.Discard,
		LookupEnv:   func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Shutdown(ctx)
	g, err := tel.MeterProvider.Meter("test").Int64Gauge("ownsand_test_gauge")
	if err != nil {
		t.Fatal(err)
	}
	g.Record(ctx, 3)
	srv := httptest.NewServer(newMetricsServer(tel, slog.New(slog.NewJSONHandler(io.Discard, nil))).Handler)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("metrics status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if err := checkMetricsSample(resp.Body, "ownsand_test_gauge 3"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/healthz", "/delino.ownsand.v1.OrganizationService/ListOrganizations"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: %d", path, resp.StatusCode)
		}
	}
}

// checkMetricsSample reads the whole scrape body and reports a read error
// before it examines the samples, so a truncated response cannot pass.
func checkMetricsSample(body io.Reader, want string) error {
	data, err := io.ReadAll(body)
	if err != nil {
		return fmt.Errorf("read metrics response: %w", err)
	}
	if !slices.Contains(strings.Split(string(data), "\n"), want) {
		return fmt.Errorf("metrics response lacks sample %q:\n%s", want, data)
	}
	return nil
}
