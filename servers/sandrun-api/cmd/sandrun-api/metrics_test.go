// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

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
		ServiceName: "sandrun-api",
		Stdout:      io.Discard,
		LookupEnv:   func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Shutdown(ctx)
	g, err := tel.MeterProvider.Meter("test").Int64Gauge("sandrun_test_gauge")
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
	if err := checkMetricsSample(resp.Body, "sandrun_test_gauge 3"); err != nil {
		t.Fatal(err)
	}
	// Only GET is routed; any other method on /metrics is a 405 that
	// advertises GET (and HEAD, which the Go mux adds for GET patterns).
	postResp, err := http.Post(srv.URL+"/metrics", "text/plain", strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /metrics status = %d, want %d", postResp.StatusCode, http.StatusMethodNotAllowed)
	}
	if allow := postResp.Header.Get("Allow"); !strings.Contains(allow, http.MethodGet) {
		t.Fatalf("POST /metrics Allow = %q, want it to list %s", allow, http.MethodGet)
	}
	for _, path := range []string{"/", "/healthz", "/delino.sandrun.v1.OrganizationService/ListOrganizations"} {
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

func TestMetricsServerSample(t *testing.T) {
	const want = "sandrun_test_gauge 3"
	for _, value := range []string{"3", "30", "3.5"} {
		t.Run(value, func(t *testing.T) {
			body := strings.NewReader("# TYPE sandrun_test_gauge gauge\nsandrun_test_gauge " + value + "\n")
			err := checkMetricsSample(body, want)
			if (err == nil) != (value == "3") {
				t.Fatalf("checkMetricsSample for gauge value %s returned %v", value, err)
			}
		})
	}

	t.Run("read error", func(t *testing.T) {
		body := io.MultiReader(strings.NewReader(want+"\n"), iotest.ErrReader(io.ErrUnexpectedEOF))
		if err := checkMetricsSample(body, want); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("checkMetricsSample returned %v, want %v", err, io.ErrUnexpectedEOF)
		}
	})
}
