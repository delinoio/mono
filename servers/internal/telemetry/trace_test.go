// SPDX-License-Identifier: FSL-1.1-ALv2

package telemetry

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"
)

// traceCollector records the paths of the OTLP requests it receives and the
// names and service names of the exported spans.
type traceCollector struct {
	otlpServer
	spans []string
}

func (c *traceCollector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/traces" {
		c.otlpServer.ServeHTTP(w, r)
		return
	}
	data, err := io.ReadAll(r.Body)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.paths = append(c.paths, r.URL.Path)
	var req coltracepb.ExportTraceServiceRequest
	if err == nil {
		err = proto.Unmarshal(data, &req)
	}
	if err != nil {
		c.rejectRequest(w, r.URL.Path, err)
		return
	}
	for _, rs := range req.GetResourceSpans() {
		service := ""
		for _, kv := range rs.GetResource().GetAttributes() {
			if kv.GetKey() == "service.name" {
				service = kv.GetValue().GetStringValue()
			}
		}
		for _, ss := range rs.GetScopeSpans() {
			for _, span := range ss.GetSpans() {
				c.spans = append(c.spans, service+" "+span.GetName())
			}
		}
	}
	w.Header().Set("Content-Type", "application/x-protobuf")
}

// TestOTLPSignalsByEndpoint checks which signals each endpoint variable turns
// on. The trace exporter gets the padded values without a workaround.
func TestOTLPSignalsByEndpoint(t *testing.T) {
	const padding = " \t\r\n"
	for _, tc := range []struct {
		name                  string
		env                   map[string]string
		metrics, logs, traces bool
	}{
		{name: "unset"},
		{name: "generic", env: map[string]string{EnvOTLPEndpoint: "{url}"}, metrics: true, logs: true, traces: true},
		{name: "padded generic", env: map[string]string{EnvOTLPEndpoint: padding + "{url}" + padding}, metrics: true, logs: true, traces: true},
		{name: "traces only", env: map[string]string{EnvOTLPTracesEndpoint: "{url}/v1/traces"}, traces: true},
		{name: "padded traces only", env: map[string]string{EnvOTLPTracesEndpoint: padding + "{url}/v1/traces" + padding}, traces: true},
		{name: "metrics only", env: map[string]string{EnvOTLPMetricsEndpoint: "{url}/v1/metrics"}, metrics: true},
		{name: "logs only", env: map[string]string{EnvOTLPLogsEndpoint: "{url}/v1/logs"}, logs: true},
		{name: "blank traces", env: map[string]string{EnvOTLPTracesEndpoint: padding}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearResourceEnv(t)
			clearOTLPEnv(t)
			pinSDKTiming(t)
			t.Setenv("OTEL_BSP_SCHEDULE_DELAY", "3600000")
			t.Setenv("OTEL_TRACES_SAMPLER", "")
			collector := &traceCollector{}
			srv := httptest.NewServer(collector)
			defer srv.Close()
			for name, value := range tc.env {
				t.Setenv(name, replaceURL(value, srv.URL))
			}

			ctx := t.Context()
			tel, err := New(ctx, Options{ServiceName: "test-api", Stdout: io.Discard, Level: slog.LevelInfo, LookupEnv: otlpFixtureEnv})
			if err != nil {
				t.Fatal(err)
			}
			if tel.MetricsExport != tc.metrics || tel.LogsExport != tc.logs || tel.TracesExport != tc.traces {
				t.Errorf("export: metrics %v, logs %v, traces %v", tel.MetricsExport, tel.LogsExport, tel.TracesExport)
			}
			if (tel.TracerProvider != nil) != tc.traces {
				t.Errorf("TracerProvider = %v, want one only with trace export", tel.TracerProvider)
			}
			counter, _ := tel.MeterProvider.Meter("test").Int64Counter("test_events")
			counter.Add(ctx, 1)
			tel.Logger.Info("exported")
			if tel.TracerProvider != nil {
				_, span := tel.TracerProvider.Tracer("test").Start(ctx, "test_span")
				span.End()
			}
			if err := tel.Shutdown(ctx); err != nil {
				t.Fatal(err)
			}

			collector.mu.Lock()
			defer collector.mu.Unlock()
			for _, err := range collector.requestErrors {
				t.Errorf("OTLP collector: %v", err)
			}
			for path, want := range map[string]bool{"/v1/metrics": tc.metrics, "/v1/logs": tc.logs, "/v1/traces": tc.traces} {
				if got := slices.Contains(collector.paths, path); got != want {
					t.Errorf("request to %s = %v, want %v (paths %v)", path, got, want, collector.paths)
				}
			}
			var spans []string
			if tc.traces {
				spans = []string{"test-api test_span"}
			}
			if !slices.Equal(collector.spans, spans) {
				t.Errorf("spans = %v, want %v", collector.spans, spans)
			}
		})
	}
}

// TestShutdownStalledSignalDoesNotBlockOthers holds one of the three exports
// and checks that the other two still reach their collector within the shared
// deadline.
func TestShutdownStalledSignalDoesNotBlockOthers(t *testing.T) {
	paths := []string{"/v1/metrics", "/v1/logs", "/v1/traces"}
	for _, stalled := range paths {
		t.Run(stalled, func(t *testing.T) {
			clearResourceEnv(t)
			clearOTLPEnv(t)
			pinSDKTiming(t)
			isolateErrorRoute(t)
			t.Setenv("OTEL_BSP_SCHEDULE_DELAY", "3600000")
			t.Setenv("OTEL_BSP_EXPORT_TIMEOUT", "5000")
			t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "5000")
			t.Setenv("OTEL_TRACES_SAMPLER", "")
			collector := &traceCollector{}
			srv := httptest.NewServer(collector)
			defer srv.Close()
			t.Setenv(EnvOTLPEndpoint, srv.URL)
			stalledURL, arrived, _ := shutdownCollector(t, stalled, nil)
			t.Setenv(map[string]string{
				"/v1/metrics": EnvOTLPMetricsEndpoint,
				"/v1/logs":    EnvOTLPLogsEndpoint,
				"/v1/traces":  EnvOTLPTracesEndpoint,
			}[stalled], stalledURL)

			tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: io.Discard, Level: slog.LevelInfo, LookupEnv: otlpFixtureEnv})
			if err != nil {
				t.Fatal(err)
			}
			counter, _ := tel.MeterProvider.Meter("test").Int64Counter("test_events")
			counter.Add(t.Context(), 1)
			tel.Logger.Info("queued")
			_, span := tel.TracerProvider.Tracer("test").Start(t.Context(), "test_span")
			span.End()

			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			start := time.Now()
			err = tel.Shutdown(ctx)
			if elapsed := time.Since(start); elapsed > 3*time.Second {
				t.Errorf("Shutdown took %v with a one second deadline", elapsed)
			}
			if err == nil {
				t.Error("Shutdown error = nil, want the error of the stalled export")
			}
			select {
			case <-arrived:
			default:
				t.Error("the stalled collector received no request")
			}
			collector.mu.Lock()
			defer collector.mu.Unlock()
			for _, path := range paths {
				if path != stalled && !slices.Contains(collector.paths, path) {
					t.Errorf("no request to %s while %s stalled (paths %v)", path, stalled, collector.paths)
				}
			}
		})
	}
}

func replaceURL(value, url string) string { return strings.ReplaceAll(value, "{url}", url) }
