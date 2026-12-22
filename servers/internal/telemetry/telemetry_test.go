// SPDX-License-Identifier: FSL-1.1-ALv2

package telemetry

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/protobuf/proto"
)

// clearResourceEnv isolates the SDK resource detector, which reads the process
// environment directly.
func clearResourceEnv(t *testing.T) {
	t.Helper()
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
}

func noEnv(string) (string, bool) { return "", false }

// otlpFixtureEnv is the environment lookup of the OTLP fixtures. It reads only
// the OpenTelemetry variables from the real environment and reports every other
// variable as absent, so that an inherited error-reporting or profiling setting,
// valid or malformed, cannot make New fail or start another telemetry backend.
// The error-reporting and profiling fixtures configure their own lookup.
func otlpFixtureEnv(name string) (string, bool) {
	if !strings.HasPrefix(name, "OTEL_") {
		return "", false
	}
	return os.LookupEnv(name)
}

// pinSDKTiming sets the SDK export intervals and timeouts of an export fixture,
// so that inherited values cannot export before Shutdown or expire an export
// before it reaches the fixture collector.
func pinSDKTiming(t *testing.T) {
	t.Helper()
	t.Setenv("OTEL_METRIC_EXPORT_INTERVAL", "3600000")
	t.Setenv("OTEL_METRIC_EXPORT_TIMEOUT", "30000")
	t.Setenv("OTEL_BLRP_SCHEDULE_DELAY", "3600000")
	t.Setenv("OTEL_BLRP_EXPORT_TIMEOUT", "30000")
}

func scrape(t *testing.T, tel *Telemetry) string {
	t.Helper()
	srv := httptest.NewServer(tel.MetricsHandler(nil))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics = %d", resp.StatusCode)
	}
	return string(body)
}

func TestNewRejectsInvalidResourceAssignments(t *testing.T) {
	const (
		escapeError = "OTEL_RESOURCE_ATTRIBUTES contains invalid percent encoding"
		keyError    = "OTEL_RESOURCE_ATTRIBUTES contains an empty attribute key"
		utf8Error   = "OTEL_RESOURCE_ATTRIBUTES contains a value that is not valid UTF-8"
	)
	// The exact error texts also show that no part of the setting is reported.
	for _, tc := range []struct {
		name, attributes, wantError string
	}{
		{name: "invalid escape", attributes: "deployment.environment=qa%ZZ", wantError: escapeError},
		{name: "incomplete escape", attributes: "deployment.environment=qa%", wantError: escapeError},
		{name: "empty key", attributes: "=blue", wantError: keyError},
		{name: "empty key after valid pair", attributes: "deployment.environment=qa,=blue", wantError: keyError},
		{name: "whitespace key after valid pair", attributes: "deployment.environment=qa,   =blue", wantError: keyError},
		{name: "invalid UTF-8", attributes: "deployment.environment=qa%FF", wantError: utf8Error},
		{name: "unescaped invalid UTF-8", attributes: "deployment.environment=qa\xff", wantError: utf8Error},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearResourceEnv(t)
			t.Setenv(envResourceAttributes, tc.attributes)
			// The Windows environment is UTF-16. A byte that is not valid
			// UTF-8 becomes U+FFFD there, so a process cannot receive it.
			if os.Getenv(envResourceAttributes) != tc.attributes {
				t.Skip("the process environment cannot hold this value")
			}
			tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: io.Discard, LookupEnv: noEnv})
			if tel != nil {
				_ = tel.Shutdown(t.Context())
				t.Error("New returned telemetry for an invalid resource setting")
			}
			if err == nil || err.Error() != tc.wantError {
				t.Errorf("New error = %v, want %q", err, tc.wantError)
			}
		})
	}
}

func TestNewPreservesPartialResourceErrorForMissingAssignment(t *testing.T) {
	clearResourceEnv(t)
	t.Setenv(envResourceAttributes, "deployment.environment=invalid_fixture,broken")
	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: io.Discard, LookupEnv: noEnv})
	if tel != nil {
		_ = tel.Shutdown(t.Context())
		t.Error("New returned telemetry for a partial resource")
	}
	if !errors.Is(err, resource.ErrPartialResource) {
		t.Errorf("New error = %v, want %v", err, resource.ErrPartialResource)
	}
}

func TestPrometheusResourceAttributes(t *testing.T) {
	const encoded = "service.name=resource-name,deployment.environment= qa%2Cblue%3D1%25+canary "
	for _, tc := range []struct {
		name, attributes, serviceOverride string
		wantLabels                        map[string]string
	}{
		{name: "default", wantLabels: map[string]string{"service_name": "test-api"}},
		{
			name:       "resource service name",
			attributes: encoded,
			wantLabels: map[string]string{"service_name": "resource-name", "deployment_environment": "qa,blue=1%+canary"},
		},
		{
			name:            "explicit service name",
			attributes:      encoded,
			serviceOverride: "override-name",
			wantLabels:      map[string]string{"service_name": "override-name", "deployment_environment": "qa,blue=1%+canary"},
		},
		{
			name:       "percent-encoded Unicode value",
			attributes: "deployment.environment=%ED%92%88%EC%A7%88%20%F0%9F%A7%AA",
			wantLabels: map[string]string{"service_name": "test-api", "deployment_environment": "\ud488\uc9c8 \U0001f9ea"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envResourceAttributes, tc.attributes)
			t.Setenv("OTEL_SERVICE_NAME", tc.serviceOverride)
			ctx := t.Context()
			tel, err := New(ctx, Options{ServiceName: "test-api", Stdout: io.Discard, LookupEnv: noEnv})
			if err != nil {
				t.Fatal(err)
			}
			defer tel.Shutdown(ctx)
			counter, err := tel.MeterProvider.Meter("test").Int64Counter("test_events")
			if err != nil {
				t.Fatal(err)
			}
			counter.Add(ctx, 1)
			if err := checkTargetInfoLabels(scrape(t, tel), tc.wantLabels); err != nil {
				t.Error(err)
			}
		})
	}
}

// checkTargetInfoLabels parses a text exposition and checks exact label names
// and values of its target_info sample. A substring search would accept a
// prefixed label name.
func checkTargetInfoLabels(exposition string, want map[string]string) error {
	parser := expfmt.NewTextParser(model.LegacyValidation)
	families, err := parser.TextToMetricFamilies(strings.NewReader(exposition))
	if err != nil {
		return fmt.Errorf("parse exposition: %w", err)
	}
	family := families["target_info"]
	if family == nil || len(family.GetMetric()) != 1 {
		return errors.New("want one target_info sample")
	}
	got := map[string]string{}
	for _, label := range family.GetMetric()[0].GetLabel() {
		got[label.GetName()] = label.GetValue()
	}
	var errs []error
	for name, value := range want {
		if actual, ok := got[name]; !ok || actual != value {
			errs = append(errs, fmt.Errorf("target_info label %s = %q (present: %t), want %q", name, actual, ok, value))
		}
	}
	return errors.Join(errs...)
}

func TestCheckTargetInfoLabels(t *testing.T) {
	want := map[string]string{"service_name": "test-api", "deployment_environment": "qa"}
	for _, tc := range []struct {
		name, labels string
		wantOK       bool
	}{
		{name: "exact", labels: `service_name="test-api",deployment_environment="qa"`, wantOK: true},
		{name: "prefixed service name", labels: `previous_service_name="test-api",deployment_environment="qa"`},
		{name: "prefixed environment", labels: `service_name="test-api",previous_deployment_environment="qa"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkTargetInfoLabels("# TYPE target_info gauge\ntarget_info{"+tc.labels+"} 1\n", want)
			if (err == nil) != tc.wantOK {
				t.Errorf("checkTargetInfoLabels(%s) = %v, want success %t", tc.labels, err, tc.wantOK)
			}
		})
	}
}

// checkPrometheusFamilies parses a text exposition and checks the exact
// families that TestPrometheusNames records. A substring search would accept a
// prefixed name or a changed type.
func checkPrometheusFamilies(exposition string) error {
	parser := expfmt.NewTextParser(model.LegacyValidation)
	families, err := parser.TextToMetricFamilies(strings.NewReader(exposition))
	if err != nil {
		return fmt.Errorf("parse exposition: %w", err)
	}
	var errs []error
	if f := families["test_events_total"]; f == nil {
		errs = append(errs, errors.New("no test_events_total family"))
	} else {
		if got := f.GetType().String(); got != "COUNTER" {
			errs = append(errs, fmt.Errorf("test_events_total type = %s, want COUNTER", got))
		}
		if got := f.GetHelp(); got != "Events." {
			errs = append(errs, fmt.Errorf("test_events_total help = %q, want %q", got, "Events."))
		}
		if m := f.GetMetric(); len(m) != 1 || len(m[0].GetLabel()) != 1 ||
			m[0].GetLabel()[0].GetName() != "kind" || m[0].GetLabel()[0].GetValue() != "a" ||
			m[0].GetCounter().GetValue() != 2 {
			errs = append(errs, fmt.Errorf("test_events_total samples = %v, want kind=\"a\" with value 2", m))
		}
	}
	if f := families["test_lag_seconds"]; f == nil {
		errs = append(errs, errors.New("no test_lag_seconds family"))
	} else if got := f.GetType().String(); got != "GAUGE" {
		errs = append(errs, fmt.Errorf("test_lag_seconds type = %s, want GAUGE", got))
	} else if m := f.GetMetric(); len(m) != 1 || len(m[0].GetLabel()) != 0 || m[0].GetGauge().GetValue() != 1.5 {
		errs = append(errs, fmt.Errorf("test_lag_seconds samples = %v, want one unlabeled value 1.5", m))
	}
	return errors.Join(errs...)
}

func TestCheckPrometheusFamilies(t *testing.T) {
	const counter = "# HELP test_events_total Events.\n# TYPE test_events_total counter\ntest_events_total{kind=\"a\"} 2\n"
	for _, tc := range []struct {
		name  string
		gauge string
		want  string
	}{
		{name: "expected", gauge: "# TYPE test_lag_seconds gauge\ntest_lag_seconds 1.5\n"},
		{
			name:  "prefixed gauge name",
			gauge: "# TYPE prefixed_test_lag_seconds gauge\nprefixed_test_lag_seconds 1.5\n",
			want:  "no test_lag_seconds family",
		},
		{
			name:  "different gauge type",
			gauge: "# TYPE test_lag_seconds counter\ntest_lag_seconds 1.5\n",
			want:  "test_lag_seconds type = COUNTER, want GAUGE",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkPrometheusFamilies(counter + tc.gauge)
			var got string
			if err != nil {
				got = err.Error()
			}
			if got != tc.want {
				t.Errorf("checkPrometheusFamilies = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestPrometheusNames checks that the exposition keeps Prometheus names: a
// _total suffix on counters, a unit suffix, no scope labels, and the Go
// runtime metrics.
func TestPrometheusNames(t *testing.T) {
	clearResourceEnv(t)
	ctx := context.Background()
	var out bytes.Buffer
	tel, err := New(ctx, Options{ServiceName: "test-api", Stdout: &out, LookupEnv: noEnv})
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Shutdown(ctx)
	if tel.MetricsExport || tel.LogsExport {
		t.Fatalf("export on without an endpoint: metrics %v, logs %v", tel.MetricsExport, tel.LogsExport)
	}
	meter := tel.MeterProvider.Meter("test")
	counter, _ := meter.Int64Counter("test_events", metric.WithDescription("Events."))
	counter.Add(ctx, 2, metric.WithAttributes(attribute.String("kind", "a")))
	gauge, _ := meter.Float64Gauge("test_lag", metric.WithUnit("s"))
	gauge.Record(ctx, 1.5)

	body := scrape(t, tel)
	if err := checkPrometheusFamilies(body); err != nil {
		t.Errorf("%v:\n%s", err, body)
	}
	if !strings.Contains(body, "go_goroutine_count") {
		t.Errorf("metrics lack go_goroutine_count:\n%s", body)
	}
	if strings.Contains(body, "otel_scope_name") {
		t.Errorf("metrics have scope labels:\n%s", body)
	}

	health := httptest.NewServer(tel.MetricsHandler(nil))
	defer health.Close()
	resp, err := http.Get(health.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("/healthz = %d, want 404", resp.StatusCode)
	}

	tel.Logger.Debug("hidden")
	tel.Logger.Info("shown", slog.String("k", "v"))
	if strings.Contains(out.String(), "hidden") || !strings.Contains(out.String(), `"msg":"shown","k":"v"`) {
		t.Errorf("stdout = %s", out.String())
	}
}

// otlpServer records the OTLP/HTTP requests it receives.
type otlpServer struct {
	metricsPath   string
	logsPath      string
	mu            sync.Mutex
	paths         []string
	headers       []http.Header
	logs          []string
	metrics       []*colmetricspb.ExportMetricsServiceRequest
	requestErrors []error
}

func (s *otlpServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paths = append(s.paths, r.URL.Path)
	s.headers = append(s.headers, r.Header.Clone())

	var body io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			s.rejectRequest(w, r.URL.Path, fmt.Errorf("open gzip body: %w", err))
			return
		}
		defer zr.Close()
		body = zr
	}
	data, err := io.ReadAll(body)
	if err != nil {
		s.rejectRequest(w, r.URL.Path, fmt.Errorf("read body: %w", err))
		return
	}

	switch r.URL.Path {
	case cmp.Or(s.metricsPath, "/v1/metrics"):
		req := new(colmetricspb.ExportMetricsServiceRequest)
		if err := proto.Unmarshal(data, req); err != nil {
			s.rejectRequest(w, r.URL.Path, fmt.Errorf("decode metrics: %w", err))
			return
		}
		s.metrics = append(s.metrics, req)
	case cmp.Or(s.logsPath, "/v1/logs"):
		var req collogspb.ExportLogsServiceRequest
		if err := proto.Unmarshal(data, &req); err == nil {
			for _, rl := range req.ResourceLogs {
				for _, sl := range rl.ScopeLogs {
					for _, lr := range sl.LogRecords {
						s.logs = append(s.logs, lr.Body.GetStringValue())
					}
				}
			}
		}
	}
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(http.StatusOK)
}

func (s *otlpServer) rejectRequest(w http.ResponseWriter, path string, err error) {
	s.requestErrors = append(s.requestErrors, fmt.Errorf("%s: %w", path, err))
	http.Error(w, err.Error(), http.StatusBadRequest)
}

// assertTestCounter requires the caller to hold s.mu.
func (s *otlpServer) assertTestCounter(t *testing.T) {
	t.Helper()
	for _, err := range s.requestErrors {
		t.Errorf("OTLP collector: %v", err)
	}
	for _, req := range s.metrics {
		for _, resource := range req.GetResourceMetrics() {
			for _, scope := range resource.GetScopeMetrics() {
				if scope.GetScope().GetName() != "test" {
					continue
				}
				for _, metric := range scope.GetMetrics() {
					sum := metric.GetSum()
					if metric.GetName() != "test_events" || !sum.GetIsMonotonic() {
						continue
					}
					for _, point := range sum.GetDataPoints() {
						if value, ok := point.GetValue().(*metricspb.NumberDataPoint_AsInt); ok && value.AsInt == 1 {
							return
						}
					}
				}
			}
		}
	}
	t.Error("OTLP metrics lack a monotonic sum test_events in scope test with integer value 1")
}

// TestOTLPExport checks that OTEL_EXPORTER_OTLP_ENDPOINT turns on the export
// of metrics and of the log records at or above the logger level.
func TestOTLPExport(t *testing.T) {
	clearResourceEnv(t)
	clearOTLPEnv(t)
	pinSDKTiming(t)
	ctx := context.Background()
	collector := &otlpServer{}
	srv := httptest.NewServer(collector)
	defer srv.Close()
	t.Setenv(EnvOTLPEndpoint, srv.URL)

	var out bytes.Buffer
	tel, err := New(ctx, Options{ServiceName: "test-api", Stdout: &out, Level: slog.LevelInfo, LookupEnv: otlpFixtureEnv})
	if err != nil {
		t.Fatal(err)
	}
	if !tel.MetricsExport || !tel.LogsExport {
		t.Fatalf("export off with an endpoint: metrics %v, logs %v", tel.MetricsExport, tel.LogsExport)
	}
	counter, _ := tel.MeterProvider.Meter("test").Int64Counter("test_events")
	counter.Add(ctx, 1)
	tel.Logger.Debug("hidden")
	tel.Logger.Info("exported")
	if err := tel.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	collector.mu.Lock()
	defer collector.mu.Unlock()
	if !slices.Contains(collector.paths, "/v1/metrics") || !slices.Contains(collector.paths, "/v1/logs") {
		t.Errorf("OTLP paths = %v", collector.paths)
	}
	if !slices.Contains(collector.logs, "exported") || slices.Contains(collector.logs, "hidden") {
		t.Errorf("exported log bodies = %v", collector.logs)
	}
	if !strings.Contains(out.String(), "exported") {
		t.Errorf("stdout = %s", out.String())
	}
	collector.assertTestCounter(t)
}

func TestOTLPLogEndpointWhitespace(t *testing.T) {
	const padding = " \t\n\v\f\r"
	for _, tc := range []struct {
		name        string
		genericEnv  string
		logsEnv     string
		genericLogs string
		overrideLog string
	}{
		{
			name:        "clean generic",
			genericEnv:  "{generic}/ingest",
			genericLogs: "/ingest/v1/logs",
		},
		{
			name:        "padded generic",
			genericEnv:  padding + "{generic}/discard/%2E%2E/ingest//" + padding,
			genericLogs: "/ingest/v1/logs",
		},
		{
			name:        "trailing padding",
			genericEnv:  "{generic}/ingest ",
			genericLogs: "/ingest/v1/logs",
		},
		{
			name:        "clean override with padded generic",
			genericEnv:  padding + "{generic}/ingest" + padding,
			logsEnv:     "{logs}/exact%2Flogs//../",
			overrideLog: "/exact/logs//../",
		},
		{
			name:        "padded override",
			genericEnv:  "{generic}/ingest",
			logsEnv:     padding + "{logs}/exact%2Flogs//../" + padding,
			overrideLog: "/exact/logs//../",
		},
		{
			name:        "padded pathless override",
			genericEnv:  "{generic}/ingest",
			logsEnv:     padding + "{logs}" + padding,
			overrideLog: "/",
		},
		{
			name:        "blank override falls back to generic",
			genericEnv:  "{generic}/ingest",
			logsEnv:     padding,
			genericLogs: "/ingest/v1/logs",
		},
		{
			name:        "malformed override falls back to clean generic",
			genericEnv:  "{generic}/ingest",
			logsEnv:     padding + "http://%" + padding,
			genericLogs: "/ingest/v1/logs",
		},
		{
			name:        "malformed override falls back to padded generic",
			genericEnv:  padding + "{generic}/ingest/" + padding,
			logsEnv:     "http://%",
			genericLogs: "/ingest/v1/logs",
		},
		{
			name:        "padded malformed override falls back to padded generic",
			genericEnv:  padding + "{generic}/ingest/" + padding,
			logsEnv:     padding + "http://%" + padding,
			genericLogs: "/ingest/v1/logs",
		},
		{
			name:        "out of range port override falls back to generic",
			genericEnv:  "{generic}/ingest",
			logsEnv:     "http://127.0.0.1:65536/v1/logs",
			genericLogs: "/ingest/v1/logs",
		},
		{
			name:        "padded out of range port override falls back to generic",
			genericEnv:  "{generic}/ingest",
			logsEnv:     padding + "http://127.0.0.1:65536/v1/logs" + padding,
			genericLogs: "/ingest/v1/logs",
		},
		{
			name:        "port zero override falls back to generic",
			genericEnv:  "{generic}/ingest",
			logsEnv:     "http://127.0.0.1:0/v1/logs",
			genericLogs: "/ingest/v1/logs",
		},
		{
			name:        "padded port zero override falls back to padded generic",
			genericEnv:  padding + "{generic}/ingest/" + padding,
			logsEnv:     padding + "https://127.0.0.1:0" + padding,
			genericLogs: "/ingest/v1/logs",
		},
		{name: "empty endpoints"},
		{name: "blank endpoints", genericEnv: padding, logsEnv: padding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearOTLPEnv(t)
			t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
			t.Setenv("OTEL_SERVICE_NAME", "")
			pinSDKTiming(t)
			t.Setenv("OTEL_EXPORTER_OTLP_LOGS_HEADERS", "X-Test-Endpoint=logs")
			t.Setenv("OTEL_EXPORTER_OTLP_LOGS_COMPRESSION", "gzip")

			const metricsPath = "/ingest/v1/metrics"
			generic := &otlpServer{metricsPath: metricsPath, logsPath: tc.genericLogs}
			override := &otlpServer{logsPath: tc.overrideLog}
			genericSrv := httptest.NewServer(generic)
			defer genericSrv.Close()
			overrideSrv := httptest.NewServer(override)
			defer overrideSrv.Close()
			urls := strings.NewReplacer("{generic}", genericSrv.URL, "{logs}", overrideSrv.URL)
			t.Setenv(EnvOTLPEndpoint, urls.Replace(tc.genericEnv))
			t.Setenv(EnvOTLPLogsEndpoint, urls.Replace(tc.logsEnv))

			ctx := context.Background()
			var out bytes.Buffer
			tel, err := New(ctx, Options{ServiceName: "test-api", Stdout: &out, Level: slog.LevelInfo, LookupEnv: otlpFixtureEnv})
			if err != nil {
				t.Fatal(err)
			}
			wantMetrics := strings.Contains(tc.genericEnv, "{generic}")
			wantLogs := tc.genericLogs != "" || tc.overrideLog != ""
			if tel.MetricsExport != wantMetrics || tel.LogsExport != wantLogs {
				t.Errorf("export flags = metrics %v, logs %v, want metrics %v, logs %v",
					tel.MetricsExport, tel.LogsExport, wantMetrics, wantLogs)
			}
			counter, _ := tel.MeterProvider.Meter("test").Int64Counter("test_events")
			counter.Add(ctx, 1)
			tel.Logger.Debug("hidden")
			tel.Logger.Info("exported")
			shutdownCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			if err := tel.Shutdown(shutdownCtx); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), `"level":"INFO","msg":"exported"`) || strings.Contains(out.String(), `"msg":"hidden"`) {
				t.Errorf("stdout = %s", out.String())
			}

			generic.mu.Lock()
			defer generic.mu.Unlock()
			override.mu.Lock()
			defer override.mu.Unlock()
			var genericPaths []string
			if wantMetrics {
				genericPaths = append(genericPaths, metricsPath)
				generic.assertTestCounter(t)
			}
			if tc.genericLogs != "" {
				genericPaths = append(genericPaths, tc.genericLogs)
			}
			assertOTLPCollectorLogs(t, generic, genericPaths, tc.genericLogs)
			var overridePaths []string
			if tc.overrideLog != "" {
				overridePaths = append(overridePaths, tc.overrideLog)
			}
			assertOTLPCollectorLogs(t, override, overridePaths, tc.overrideLog)
		})
	}
}

// assertOTLPCollectorLogs requires the caller to hold collector.mu.
func assertOTLPCollectorLogs(t *testing.T, collector *otlpServer, paths []string, logPath string) {
	t.Helper()
	for _, err := range collector.requestErrors {
		t.Errorf("OTLP collector: %v", err)
	}
	if got := len(collector.paths); got != len(paths) {
		t.Errorf("OTLP paths = %v, want %v", collector.paths, paths)
	}
	for _, path := range paths {
		if !slices.Contains(collector.paths, path) {
			t.Errorf("OTLP paths = %v, missing %q", collector.paths, path)
		}
	}
	var bodies []string
	if logPath != "" {
		bodies = []string{"exported"}
		if i := slices.Index(collector.paths, logPath); i >= 0 {
			headers := collector.headers[i]
			if headers.Get("X-Test-Endpoint") != "logs" || headers.Get("Content-Encoding") != "gzip" {
				t.Error("OTLP log request is missing its configured header or gzip encoding")
			}
		}
	}
	if !slices.Equal(collector.logs, bodies) {
		t.Errorf("exported log bodies = %v, want %v", collector.logs, bodies)
	}
}

// otlpEnvPrefix is the common prefix of every OTLP exporter environment
// variable that the SDK reads.
const otlpEnvPrefix = "OTEL_EXPORTER_OTLP_"

// isOTLPEnvName reports whether the environment variable name is an OTLP
// exporter setting. Windows environment names are case-insensitive, so a
// parent process can legitimately export "otel_exporter_otlp_metrics_endpoint"
// and the SDK still resolves it; every other OS matches case-sensitively.
func isOTLPEnvName(goos, name string) bool {
	if goos == "windows" {
		return len(name) >= len(otlpEnvPrefix) && strings.EqualFold(name[:len(otlpEnvPrefix)], otlpEnvPrefix)
	}
	return strings.HasPrefix(name, otlpEnvPrefix)
}

// clearOTLPEnv removes every OTEL_EXPORTER_OTLP_* variable of the parent
// process for the duration of the test, so that inherited signal-specific
// endpoints, headers, compression and certificates cannot redirect or alter
// the export to the fixture collector. On Windows the match ignores case.
// t.Setenv records the original value and restores it, under the original
// spelling taken from os.Environ, when the test ends.
func clearOTLPEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if isOTLPEnvName(runtime.GOOS, name) {
			t.Setenv(name, "")
			os.Unsetenv(name)
		}
	}
}

func TestIsOTLPEnvName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		goos, name string
		want       bool
	}{
		{"linux", "OTEL_EXPORTER_OTLP_ENDPOINT", true},
		{"linux", "otel_exporter_otlp_endpoint", false},
		{"darwin", "Otel_Exporter_Otlp_Metrics_Endpoint", false},
		{"windows", "OTEL_EXPORTER_OTLP_ENDPOINT", true},
		{"windows", "otel_exporter_otlp_metrics_endpoint", true},
		{"windows", "Otel_Exporter_Otlp_Headers", true},
		{"windows", "OTEL_EXPORTER_OTL", false},
		{"windows", "OTEL_SERVICE_NAME", false},
		{"windows", "", false},
	}
	for _, tt := range tests {
		if got := isOTLPEnvName(tt.goos, tt.name); got != tt.want {
			t.Errorf("isOTLPEnvName(%q, %q) = %v, want %v", tt.goos, tt.name, got, tt.want)
		}
	}
}

// TestClearOTLPEnvCaseVariantWindows checks on Windows that a case-variant
// signal-specific endpoint inherited from the parent cannot redirect the
// export away from the fixture collector.
func TestClearOTLPEnvCaseVariantWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("case-insensitive environment names are Windows-specific")
	}
	const variant = "otel_exporter_otlp_metrics_endpoint"
	decoy := &otlpServer{}
	decoySrv := httptest.NewServer(decoy)
	defer decoySrv.Close()
	decoyURL := decoySrv.URL + "/v1/metrics"

	t.Run("export", func(t *testing.T) {
		clearResourceEnv(t)
		t.Setenv(variant, decoyURL)
		clearOTLPEnv(t)
		pinSDKTiming(t)
		if v, ok := os.LookupEnv(variant); ok {
			t.Fatalf("case-variant %s survived clearOTLPEnv with value %q", variant, v)
		}
		collector := &otlpServer{}
		srv := httptest.NewServer(collector)
		defer srv.Close()
		t.Setenv(EnvOTLPMetricsEndpoint, srv.URL+"/v1/metrics")
		tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: io.Discard, Level: slog.LevelInfo, LookupEnv: otlpFixtureEnv})
		if err != nil {
			t.Fatal(err)
		}
		counter, _ := tel.MeterProvider.Meter("test").Int64Counter("test_events")
		counter.Add(t.Context(), 1)
		if err := tel.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
		collector.mu.Lock()
		defer collector.mu.Unlock()
		if !slices.Contains(collector.paths, "/v1/metrics") {
			t.Errorf("intended collector paths = %v, want /v1/metrics", collector.paths)
		}
	})

	decoy.mu.Lock()
	defer decoy.mu.Unlock()
	if len(decoy.paths) != 0 {
		t.Errorf("decoy collector received requests %v, want none", decoy.paths)
	}
}

// TestClearOTLPEnvRestoresOriginalSpellingWindows checks on Windows that
// cleanup puts back the variable under its original spelling and value.
func TestClearOTLPEnvRestoresOriginalSpellingWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("case-insensitive environment names are Windows-specific")
	}
	const variant = "Otel_Exporter_Otlp_Headers"
	const value = "x-test=1"
	t.Setenv(variant, value)
	t.Run("clear", func(t *testing.T) {
		clearOTLPEnv(t)
		if _, ok := os.LookupEnv(variant); ok {
			t.Fatalf("%s survived clearOTLPEnv", variant)
		}
	})
	if got := os.Getenv(variant); got != value {
		t.Errorf("%s = %q after cleanup, want %q", variant, got, value)
	}
	found := false
	for _, kv := range os.Environ() {
		if kv == variant+"="+value {
			found = true
		}
	}
	if !found {
		t.Errorf("os.Environ lacks %s=%s after cleanup", variant, value)
	}
}

// shutdownCollector records the first OTLP request and holds it until the
// client cancels or the test opens the response gate.
func shutdownCollector(t *testing.T, path string, handler http.Handler) (string, <-chan struct{}, func()) {
	t.Helper()
	arrived := make(chan struct{})
	released := make(chan struct{})
	recordArrival := sync.OnceFunc(func() { close(arrived) })
	release := sync.OnceFunc(func() { close(released) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		recordArrival()
		select {
		case <-r.Context().Done():
		case <-released:
			if handler != nil {
				handler.ServeHTTP(w, r)
			}
		}
	}))
	t.Cleanup(func() {
		release()
		srv.Close()
	})
	return srv.URL + path, arrived, release
}

// Failures of the shutdown fixture itself, as opposed to the errors that the
// shutdown under test returns.
var (
	errFixtureArrival  = errors.New("OTLP shutdown requests did not both arrive in time")
	errFixtureStuck    = errors.New("shutdown did not return before the fixture deadline")
	errFixtureTeardown = errors.New("shutdown did not return during fixture teardown")
)

// shutdownFixture is one bounded run of a shutdown against two collectors.
type shutdownFixture struct {
	shutdown       func(context.Context) error
	metricsArrived <-chan struct{}
	logsArrived    <-chan struct{}
	releaseMetrics func()
	releaseLogs    func()
	// releaseLogsOnArrival lets the log collector respond after both requests
	// arrive.
	releaseLogsOnArrival bool

	arrivalTimeout  time.Duration
	shutdownTimeout time.Duration
	// completionGrace is how long past the shutdown deadline, and how long in
	// teardown, the fixture waits for shutdown to return. It does not depend on
	// the shutdown honoring its context.
	completionGrace time.Duration
}

// run returns the error of the shutdown and, separately, the failure of the
// fixture. Every wait is bounded, so a shutdown that never returns cannot hold
// up the test. Teardown cancels the shutdown context and releases both
// collectors.
func (f shutdownFixture) run(parent context.Context) (shutdownErr, fixtureErr error) {
	start := time.Now()
	ctx, cancel := context.WithDeadline(parent, start.Add(f.shutdownTimeout))
	arrivalDeadline := start.Add(f.arrivalTimeout)
	arrivalTimer := time.NewTimer(time.Until(arrivalDeadline))
	defer arrivalTimer.Stop()
	// Buffered, so that a shutdown that returns late does not block.
	result := make(chan error, 1)
	go func() { result <- f.shutdown(ctx) }()
	returned := false
	defer func() {
		cancel()
		f.releaseMetrics()
		f.releaseLogs()
		if returned {
			return
		}
		select {
		case shutdownErr = <-result:
		case <-time.After(f.completionGrace):
			fixtureErr = errors.Join(fixtureErr, fmt.Errorf("%w: still running after %v", errFixtureTeardown, f.completionGrace))
		}
	}()

	metricsArrived, logsArrived := f.metricsArrived, f.logsArrived
	for metricsArrived != nil || logsArrived != nil {
		select {
		case <-metricsArrived:
			metricsArrived = nil
		case <-logsArrived:
			logsArrived = nil
		case <-arrivalTimer.C:
			return nil, fmt.Errorf("%w: waited %v (metrics arrived: %t, logs arrived: %t)",
				errFixtureArrival, f.arrivalTimeout, metricsArrived == nil, logsArrived == nil)
		}
	}
	// A ready arrival channel can win the select after the timer fires.
	if !time.Now().Before(arrivalDeadline) {
		return nil, fmt.Errorf("%w: both arrived after %v", errFixtureArrival, f.arrivalTimeout)
	}
	if f.releaseLogsOnArrival {
		f.releaseLogs()
	}
	limit := f.shutdownTimeout + f.completionGrace
	select {
	case shutdownErr = <-result:
		returned = true
	case <-time.After(time.Until(start.Add(limit))):
		return nil, fmt.Errorf("%w: still running %v after the start with a %v deadline", errFixtureStuck, limit, f.shutdownTimeout)
	}
	if elapsed := time.Since(start); elapsed > limit {
		fixtureErr = fmt.Errorf("%w: took %v with a %v deadline", errFixtureStuck, elapsed, f.shutdownTimeout)
	}
	return shutdownErr, fixtureErr
}

// shutdownWithCollectors holds both responses while it checks for concurrent
// export. After both requests arrive, it lets a healthy log collector respond.
func shutdownWithCollectors(t *testing.T, logHandler http.Handler) error {
	t.Helper()
	const (
		arrivalTimeout  = time.Second
		shutdownTimeout = 2 * time.Second
	)

	clearResourceEnv(t)
	clearOTLPEnv(t)
	// Keep the single log record and metric data queued until Shutdown.
	t.Setenv("OTEL_METRIC_EXPORT_INTERVAL", "3600000")
	t.Setenv("OTEL_BLRP_SCHEDULE_DELAY", "3600000")
	t.Setenv("OTEL_BLRP_MAX_QUEUE_SIZE", "2048")
	t.Setenv("OTEL_BLRP_MAX_EXPORT_BATCH_SIZE", "512")
	// The five-second export timeouts leave the shutdown context in control.
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "5000")
	t.Setenv("OTEL_METRIC_EXPORT_TIMEOUT", "5000")
	t.Setenv("OTEL_BLRP_EXPORT_TIMEOUT", "5000")

	metricsURL, metricsArrived, releaseMetrics := shutdownCollector(t, "/v1/metrics", nil)
	logsURL, logsArrived, releaseLogs := shutdownCollector(t, "/v1/logs", logHandler)
	t.Setenv(EnvOTLPMetricsEndpoint, metricsURL)
	t.Setenv(EnvOTLPLogsEndpoint, logsURL)

	ctx := t.Context()
	tel, err := New(ctx, Options{ServiceName: "test-api", Stdout: io.Discard, Level: slog.LevelInfo, LookupEnv: otlpFixtureEnv})
	if err != nil {
		t.Fatal(err)
	}
	counter, _ := tel.MeterProvider.Meter("test").Int64Counter("test_events")
	counter.Add(ctx, 1)
	tel.Logger.Info("queued")

	err, fixtureErr := shutdownFixture{
		shutdown:             tel.Shutdown,
		metricsArrived:       metricsArrived,
		logsArrived:          logsArrived,
		releaseMetrics:       releaseMetrics,
		releaseLogs:          releaseLogs,
		releaseLogsOnArrival: logHandler != nil,
		arrivalTimeout:       arrivalTimeout,
		shutdownTimeout:      shutdownTimeout,
		completionGrace:      2 * time.Second,
	}.run(ctx)
	if fixtureErr != nil {
		t.Fatal(fixtureErr)
	}
	return err
}

// TestShutdownFixtureBoundsStuckShutdown checks that the fixture diagnoses a
// shutdown that ignores its context, both when the collector requests arrive
// and when they do not.
func TestShutdownFixtureBoundsStuckShutdown(t *testing.T) {
	arrived := make(chan struct{})
	close(arrived)
	for _, tc := range []struct {
		name    string
		arrived <-chan struct{}
		want    error
	}{
		{"after arrival", arrived, errFixtureStuck},
		{"after arrival timeout", nil, errFixtureArrival},
	} {
		t.Run(tc.name, func(t *testing.T) {
			unblock := make(chan struct{})
			t.Cleanup(func() { close(unblock) })
			// A nil channel would count as already arrived, so the missing
			// request is a channel that never closes.
			requests := tc.arrived
			if requests == nil {
				requests = make(chan struct{})
			}
			var shutdownCtx context.Context
			started := make(chan struct{})
			var metricsReleased, logsReleased bool
			_, fixtureErr := shutdownFixture{
				shutdown: func(ctx context.Context) error {
					shutdownCtx = ctx
					close(started)
					<-unblock
					return nil
				},
				metricsArrived:  requests,
				logsArrived:     requests,
				releaseMetrics:  func() { metricsReleased = true },
				releaseLogs:     func() { logsReleased = true },
				arrivalTimeout:  100 * time.Millisecond,
				shutdownTimeout: 200 * time.Millisecond,
				completionGrace: 100 * time.Millisecond,
			}.run(t.Context())
			if !errors.Is(fixtureErr, tc.want) || !errors.Is(fixtureErr, errFixtureTeardown) {
				t.Errorf("fixture error = %v, want %q and %q", fixtureErr, tc.want, errFixtureTeardown)
			}
			if !metricsReleased || !logsReleased {
				t.Errorf("released: metrics %t, logs %t", metricsReleased, logsReleased)
			}
			<-started
			if shutdownCtx.Err() == nil {
				t.Error("the shutdown context is still live after the fixture returned")
			}
		})
	}
}

// TestShutdownFlushesLogsWhileMetricsExportStalls checks that a metrics
// collector that never answers does not use up the shutdown deadline before
// the log export starts: both exports run in parallel under the one deadline.
func TestShutdownFlushesLogsWhileMetricsExportStalls(t *testing.T) {
	logCollector := &otlpServer{}
	err := shutdownWithCollectors(t, logCollector)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Shutdown error = %v, want a deadline error from the stalled metrics export", err)
	}
	logCollector.mu.Lock()
	defer logCollector.mu.Unlock()
	if !slices.Contains(logCollector.logs, "queued") {
		t.Errorf("the log collector received %v, want the queued record", logCollector.logs)
	}
}

// TestShutdownReportsBothExportErrors checks that Shutdown joins the errors of
// the metrics and the log export when both collectors stall.
func TestShutdownReportsBothExportErrors(t *testing.T) {
	err := shutdownWithCollectors(t, nil)
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok || len(joined.Unwrap()) != 2 {
		t.Fatalf("Shutdown error = %v, want the errors of both providers joined", err)
	}
	for _, e := range joined.Unwrap() {
		if !errors.Is(e, context.DeadlineExceeded) {
			t.Errorf("joined error %v is not a deadline error", e)
		}
	}
}

// failingMetricExporter is a metric exporter whose Shutdown returns err.
type failingMetricExporter struct{ err error }

func (failingMetricExporter) Temporality(k sdkmetric.InstrumentKind) metricdata.Temporality {
	return sdkmetric.DefaultTemporalitySelector(k)
}

func (failingMetricExporter) Aggregation(k sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.DefaultAggregationSelector(k)
}
func (failingMetricExporter) Export(context.Context, *metricdata.ResourceMetrics) error { return nil }
func (failingMetricExporter) ForceFlush(context.Context) error                          { return nil }
func (e failingMetricExporter) Shutdown(context.Context) error                          { return e.err }

// failingLogProcessor is a log processor whose Shutdown returns err.
type failingLogProcessor struct{ err error }

func (failingLogProcessor) Enabled(context.Context, sdklog.EnabledParameters) bool { return true }
func (failingLogProcessor) OnEmit(context.Context, *sdklog.Record) error           { return nil }
func (failingLogProcessor) ForceFlush(context.Context) error                       { return nil }
func (p failingLogProcessor) Shutdown(context.Context) error                       { return p.err }

// missingExportErrors returns an error when err does not wrap both exporter
// failures, in any order.
func missingExportErrors(err, metricsErr, logsErr error) error {
	if !errors.Is(err, metricsErr) || !errors.Is(err, logsErr) {
		return fmt.Errorf("Shutdown error = %v, want both %q and %q", err, metricsErr, logsErr)
	}
	return nil
}

// TestShutdownReportsDistinctExportErrors checks that the failure of each
// provider reaches the joined error, which the shared deadline error of
// TestShutdownReportsBothExportErrors cannot tell apart.
func TestShutdownReportsDistinctExportErrors(t *testing.T) {
	metricsErr := errors.New("synthetic metrics export failure")
	logsErr := errors.New("synthetic logs export failure")
	tel := &Telemetry{
		meterProvider: sdkmetric.NewMeterProvider(sdkmetric.WithReader(
			sdkmetric.NewPeriodicReader(failingMetricExporter{err: metricsErr}))),
		loggerProvider: sdklog.NewLoggerProvider(sdklog.WithProcessor(failingLogProcessor{err: logsErr})),
		failureLogger:  slog.New(slog.DiscardHandler),
	}
	if err := missingExportErrors(tel.Shutdown(t.Context()), metricsErr, logsErr); err != nil {
		t.Error(err)
	}
	// The assertion rejects one failure that appears twice.
	for _, duplicate := range []error{metricsErr, logsErr} {
		if missingExportErrors(errors.Join(duplicate, duplicate), metricsErr, logsErr) == nil {
			t.Errorf("the assertion accepts %q twice", duplicate)
		}
	}
}

// stalledWriter is a diagnostic writer whose Write blocks until release is
// closed. entered receives a value when a Write starts.
type stalledWriter struct {
	entered chan struct{}
	release chan struct{}
}

func (w stalledWriter) Write(p []byte) (int, error) {
	select {
	case w.entered <- struct{}{}:
	default:
	}
	<-w.release
	return len(p), nil
}

// TestShutdownReturnsWhileFailureDiagnosticStalls checks that a standard output
// that takes no more data does not hold Shutdown after its context ends, and
// that Shutdown still returns the exporter error.
func TestShutdownReturnsWhileFailureDiagnosticStalls(t *testing.T) {
	writer := stalledWriter{entered: make(chan struct{}, 1), release: make(chan struct{})}
	t.Cleanup(func() { close(writer.release) })
	metricsErr := errors.New("synthetic metrics export failure")
	tel := &Telemetry{
		meterProvider: sdkmetric.NewMeterProvider(sdkmetric.WithReader(
			sdkmetric.NewPeriodicReader(failingMetricExporter{err: metricsErr}))),
		failureLogger: slog.New(slog.NewJSONHandler(writer, nil)),
	}

	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- tel.Shutdown(ctx) }()
	select {
	case err := <-done:
		if !errors.Is(err, metricsErr) {
			t.Errorf("Shutdown error = %v, want %q", err, metricsErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown waited for the stalled diagnostic writer")
	}
	select {
	case <-writer.entered:
	case <-time.After(5 * time.Second):
		t.Error("Shutdown never wrote its failure diagnostic")
	}
}

// slowWriter is a diagnostic writer that responds after a short delay.
type slowWriter struct{ out *bytes.Buffer }

func (w slowWriter) Write(p []byte) (int, error) {
	time.Sleep(20 * time.Millisecond)
	return w.out.Write(p)
}

// TestShutdownReportsFailureAfterContextEnds checks that a shutdown that ran out
// of time still writes its classified failure record before it returns.
func TestShutdownReportsFailureAfterContextEnds(t *testing.T) {
	// A loaded machine must not end the wait before the writer responds.
	previous := failureReportGrace
	failureReportGrace = 5 * time.Second
	t.Cleanup(func() { failureReportGrace = previous })

	// The error wraps the deadline error, so that the class is the same whether
	// or not the provider shutdown ends before Shutdown sees the done context.
	metricsErr := fmt.Errorf("synthetic metrics export failure: %w", context.DeadlineExceeded)
	var out bytes.Buffer
	tel := &Telemetry{
		meterProvider: sdkmetric.NewMeterProvider(sdkmetric.WithReader(
			sdkmetric.NewPeriodicReader(failingMetricExporter{err: metricsErr}))),
		failureLogger: slog.New(slog.NewJSONHandler(slowWriter{out: &out}, nil)),
	}

	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if err := tel.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Shutdown error = %v, want a deadline error", err)
	}
	var record map[string]string
	if err := json.Unmarshal(out.Bytes(), &record); err != nil {
		t.Fatalf("failure diagnostic %q: %v", out.String(), err)
	}
	if record["msg"] != "telemetry_shutdown_failed" || record["error_class"] != string(failureDeadlineExceeded) {
		t.Errorf("failure diagnostic = %v", record)
	}
}

// TestShutdownWithoutLogExport checks that Shutdown works when only metrics
// are exported, so that there is no logger provider.
func TestShutdownWithoutLogExport(t *testing.T) {
	clearResourceEnv(t)
	clearOTLPEnv(t)
	pinSDKTiming(t)
	ctx := context.Background()
	collector := &otlpServer{}
	srv := httptest.NewServer(collector)
	defer srv.Close()
	t.Setenv(EnvOTLPMetricsEndpoint, srv.URL+"/v1/metrics") // signal-specific endpoints are used as given

	tel, err := New(ctx, Options{ServiceName: "test-api", Stdout: io.Discard, Level: slog.LevelInfo, LookupEnv: otlpFixtureEnv})
	if err != nil {
		t.Fatal(err)
	}
	if !tel.MetricsExport || tel.LogsExport {
		t.Fatalf("export: metrics %v, logs %v", tel.MetricsExport, tel.LogsExport)
	}
	counter, _ := tel.MeterProvider.Meter("test").Int64Counter("test_events")
	counter.Add(ctx, 1)
	if err := tel.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	if !slices.Contains(collector.paths, "/v1/metrics") || slices.Contains(collector.paths, "/v1/logs") {
		t.Errorf("OTLP paths = %v", collector.paths)
	}
	collector.assertTestCounter(t)
}

// captureStderr redirects os.Stderr and the output of the standard logger to a
// file until the test ends, and returns a function that reads what they
// received. The standard logger keeps the file that os.Stderr held at process
// start, so it needs its own redirect.
func captureStderr(t *testing.T) func() string {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	stderr, logOutput := os.Stderr, log.Writer()
	os.Stderr = file
	log.SetOutput(file)
	t.Cleanup(func() {
		os.Stderr = stderr
		log.SetOutput(logOutput)
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	})
	return func() string {
		data, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
}

// checkNoFailureDiagnostics returns an error when output holds a failure record
// of this package or any of the collector details.
func checkNoFailureDiagnostics(output string, collectorDetails ...string) error {
	for _, s := range append([]string{"telemetry_export_failed", "telemetry_shutdown_failed"}, collectorDetails...) {
		if strings.Contains(output, s) {
			return fmt.Errorf("output contains %q: %q", s, output)
		}
	}
	return nil
}

func TestCheckNoFailureDiagnostics(t *testing.T) {
	const marker = "collector_diagnostic_marker"
	for _, tc := range []struct {
		output string
		reject bool
	}{
		{output: ""},
		{output: "unrelated warning\n"},
		{output: `{"level":"ERROR","msg":"telemetry_export_failed","error_class":"canceled"}`, reject: true},
		{output: `{"level":"ERROR","msg":"telemetry_shutdown_failed","error_class":"unclassified"}`, reject: true},
		{output: "2026/01/01 00:00:00 " + marker + ": 401 Unauthorized\n", reject: true},
	} {
		if err := checkNoFailureDiagnostics(tc.output, marker); (err != nil) != tc.reject {
			t.Errorf("checkNoFailureDiagnostics(%q) = %v, want rejection %t", tc.output, err, tc.reject)
		}
	}
}

func TestFailureDiagnosticsStayOnStdout(t *testing.T) {
	clearResourceEnv(t)
	clearOTLPEnv(t)
	pinSDKTiming(t)
	const marker = "collector_diagnostic_marker"
	collector := &otlpServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/metrics" {
			http.Error(w, marker, http.StatusBadRequest)
			return
		}
		collector.ServeHTTP(w, r)
	}))
	defer srv.Close()
	t.Setenv(EnvOTLPEndpoint, srv.URL)

	// Restore the error route on cleanup. Restoring only the handler seen before
	// would leave this test's writer as the SDK default handler's delegate when
	// this test is the first in the process to install a handler.
	var out bytes.Buffer
	t.Cleanup(func() {
		// This cleanup runs after the one of isolateErrorRoute.
		before := out.Len()
		var sink bytes.Buffer
		log.SetOutput(&sink)
		defer log.SetOutput(os.Stderr)
		otel.Handle(errors.New("after_fixture_cleanup"))
		if out.Len() != before {
			t.Errorf("an SDK error after the fixture cleanup reached the fixture writer: %q", out.String()[before:])
		}
	})
	isolateErrorRoute(t)
	// Before New, so that a logger that New builds on stderr writes to the file.
	stderr := captureStderr(t)
	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: &out, LookupEnv: otlpFixtureEnv})
	if err != nil {
		t.Fatal(err)
	}

	type diagnostic struct {
		event, class string
	}
	var want []diagnostic
	for _, tc := range []struct {
		err   error
		class string
	}{
		{errors.New(marker + ": 401 Unauthorized"), "unclassified"},
		{fmt.Errorf("%s: %w", marker, context.DeadlineExceeded), "deadline_exceeded"},
		{errors.Join(errors.New(marker), context.Canceled), "canceled"},
		{&url.Error{Op: "Post", URL: srv.URL, Err: errors.New(marker)}, "transport"},
	} {
		otel.Handle(tc.err)
		want = append(want, diagnostic{"telemetry_export_failed", tc.class})
	}

	tel.Logger.Info("application_record")
	ctx, cancel := context.WithTimeout(t.Context(), ShutdownTimeout)
	defer cancel()
	if err := tel.Shutdown(ctx); err == nil || !strings.Contains(err.Error(), marker) {
		t.Error("Shutdown did not return the original provider error")
	}
	want = append(want, diagnostic{"telemetry_shutdown_failed", "unclassified"})

	if err := checkNoFailureDiagnostics(stderr(), marker, srv.URL); err != nil {
		t.Errorf("stderr: %v", err)
	}

	var got []diagnostic
	for line := range strings.Lines(out.String()) {
		if strings.Contains(line, marker) || strings.Contains(line, srv.URL) {
			t.Error("stdout contains a collector diagnostic or endpoint")
		}
		var record map[string]string
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		event := record["msg"]
		if !strings.HasPrefix(event, "telemetry_") {
			continue
		}
		if record["time"] == "" || record["level"] != "ERROR" || len(record) != 4 {
			t.Errorf("unexpected fields in telemetry diagnostic: %v", record)
		}
		got = append(got, diagnostic{event, record["error_class"]})
	}
	if !slices.Equal(got, want) {
		t.Errorf("failure diagnostics = %v, want %v", got, want)
	}

	collector.mu.Lock()
	defer collector.mu.Unlock()
	if !slices.Equal(collector.logs, []string{"application_record"}) {
		t.Errorf("OTLP log bodies = %v, want only the application record", collector.logs)
	}
}

// TestOTLPExportIgnoresInheritedSettings checks that OTLP settings that the
// test process inherits (signal-specific endpoints, generic and
// signal-specific headers and compression) cannot redirect or alter the export
// of the fixture tests. The requests reach only the fixture collector, with
// no inherited headers or compression.
func TestOTLPExportIgnoresInheritedSettings(t *testing.T) {
	clearResourceEnv(t)
	alternate := &otlpServer{}
	altSrv := httptest.NewServer(alternate)
	defer altSrv.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", altSrv.URL+"/v1/metrics")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", altSrv.URL+"/v1/logs")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "X-Inherited=generic")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_HEADERS", "X-Inherited=metrics")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_HEADERS", "X-Inherited=logs")
	t.Setenv("OTEL_EXPORTER_OTLP_COMPRESSION", "gzip")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_COMPRESSION", "gzip")
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_COMPRESSION", "gzip")
	// A malformed inherited DSN must neither fail New nor enable error reports.
	t.Setenv(EnvSentryDSN, "not-a-dsn")
	// A valid inherited profiling address must not start a profiler.
	t.Setenv(EnvPyroscopeServerAddress, altSrv.URL)
	clearOTLPEnv(t)
	pinSDKTiming(t)

	ctx := context.Background()
	collector := &otlpServer{}
	srv := httptest.NewServer(collector)
	defer srv.Close()
	t.Setenv(EnvOTLPEndpoint, srv.URL)

	tel, err := New(ctx, Options{ServiceName: "test-api", Stdout: io.Discard, Level: slog.LevelInfo, LookupEnv: otlpFixtureEnv})
	if err != nil {
		t.Fatal(err)
	}
	if tel.ErrorReports {
		t.Error("ErrorReports = true with an inherited SENTRY_DSN, want false")
	}
	if tel.Profiling {
		t.Error("Profiling = true with an inherited PYROSCOPE_SERVER_ADDRESS, want false")
	}
	counter, _ := tel.MeterProvider.Meter("test").Int64Counter("test_events")
	counter.Add(ctx, 1)
	tel.Logger.Info("exported")
	if err := tel.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	alternate.mu.Lock()
	if len(alternate.paths) != 0 {
		t.Errorf("the alternate collector received %v, want no request", alternate.paths)
	}
	alternate.mu.Unlock()
	collector.mu.Lock()
	defer collector.mu.Unlock()
	if !slices.Contains(collector.paths, "/v1/metrics") || !slices.Contains(collector.paths, "/v1/logs") {
		t.Errorf("OTLP paths = %v", collector.paths)
	}
	for i, h := range collector.headers {
		if v := h.Get("X-Inherited"); v != "" {
			t.Errorf("request %d to %s carries the inherited header X-Inherited=%s", i, collector.paths[i], v)
		}
		if encoding := h.Get("Content-Encoding"); encoding != "" {
			t.Errorf("request %d to %s has Content-Encoding %q, want empty", i, collector.paths[i], encoding)
		}
	}
	if !slices.Contains(collector.logs, "exported") {
		t.Errorf("exported log bodies = %v, want the application record", collector.logs)
	}
	collector.assertTestCounter(t)
}

func TestParseLogEndpointPort(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		endpoint string
		valid    bool
	}{
		{"http://collector:1/v1/logs", true},
		{"http://collector:4318/v1/logs", true},
		{"https://collector:65535", true},
		{"http://collector:00080", true},
		{"http://collector:/v1/logs", true},
		{"http://collector/v1/logs", true},
		{"http://[::1]:4318/v1/logs", true},
		{"http://collector:0/v1/logs", false},
		{"http://collector:00000", false},
		{"http://collector:65536/v1/logs", false},
		{"http://[::1]:65536/v1/logs", false},
		{"http://collector:99999999999999999999", false},
		{"http://collector:abc", false},
		{"ftp://collector:4318", false},
		{"http://:4318", false},
	} {
		if got := parseLogEndpoint(tc.endpoint) != nil; got != tc.valid {
			t.Errorf("parseLogEndpoint(%q) valid = %v, want %v", tc.endpoint, got, tc.valid)
		}
	}
}

// TestFailedNewBoundsExporterCleanup checks that a metrics collector that never
// answers cannot hold up a failed New past the cleanup budget, and that the
// caller still receives the setup error.
func TestFailedNewBoundsExporterCleanup(t *testing.T) {
	clearResourceEnv(t)
	clearSentryEnv(t)
	clearOTLPEnv(t)
	isolateErrorRoute(t)
	// Keep the periodic export out of the way. The final export at shutdown
	// then stalls until the five-second export timeout, far past the budget.
	t.Setenv("OTEL_METRIC_EXPORT_INTERVAL", "3600000")
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "5000")
	t.Setenv("OTEL_METRIC_EXPORT_TIMEOUT", "5000")
	metricsURL, arrived, _ := shutdownCollector(t, "/v1/metrics", nil)
	t.Setenv(EnvOTLPMetricsEndpoint, metricsURL)

	const budget = 300 * time.Millisecond
	previous := setupCleanupTimeout
	setupCleanupTimeout = budget
	t.Cleanup(func() { setupCleanupTimeout = previous })

	lookup := func(name string) (string, bool) {
		if name == EnvSentryDSN {
			return "not a dsn", true
		}
		return otlpFixtureEnv(name)
	}
	start := time.Now()
	tel, err := New(context.Background(), Options{ServiceName: "test-api", Stdout: io.Discard, LookupEnv: lookup})
	elapsed := time.Since(start)
	if tel != nil || err == nil || !strings.Contains(err.Error(), EnvSentryDSN) {
		t.Fatalf("New = %v, %v; want the invalid DSN error", tel, err)
	}
	if elapsed > 2*time.Second {
		t.Errorf("failed New took %v, want a return near the %v cleanup budget", elapsed, budget)
	}
	// The cleanup did try the final export, so the test exercised the stall.
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Error("the metrics collector never received the final export of the cleanup")
	}
}

// TestConcurrentShutdownHonorsEachCallersDeadline checks that a Shutdown call
// with a short deadline returns without waiting for the export of a first call
// that has a longer deadline, and that the first call still finishes.
func TestConcurrentShutdownHonorsEachCallersDeadline(t *testing.T) {
	clearResourceEnv(t)
	clearOTLPEnv(t)
	isolateErrorRoute(t)
	t.Setenv("OTEL_METRIC_EXPORT_INTERVAL", "3600000")
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "20000")
	t.Setenv("OTEL_METRIC_EXPORT_TIMEOUT", "20000")
	collector := &otlpServer{}
	metricsURL, arrived, release := shutdownCollector(t, "/v1/metrics", collector)
	t.Setenv(EnvOTLPMetricsEndpoint, metricsURL)

	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: io.Discard, Level: slog.LevelInfo, LookupEnv: otlpFixtureEnv})
	if err != nil {
		t.Fatal(err)
	}
	counter, _ := tel.MeterProvider.Meter("test").Int64Counter("test_events")
	counter.Add(t.Context(), 1)

	longCtx, cancelLong := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancelLong()
	firstDone := make(chan error, 1)
	go func() { firstDone <- tel.Shutdown(longCtx) }()
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the export of the first Shutdown never reached the collector")
	}

	const shortTimeout = 100 * time.Millisecond
	shortCtx, cancelShort := context.WithTimeout(t.Context(), shortTimeout)
	defer cancelShort()
	start := time.Now()
	err = tel.Shutdown(shortCtx)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("second Shutdown took %v, want a return near its %v deadline", elapsed, shortTimeout)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("second Shutdown error = %v, want its own deadline error", err)
	}

	// The first call is still in progress and finishes once the collector answers.
	select {
	case err := <-firstDone:
		t.Fatalf("first Shutdown returned early with %v", err)
	default:
	}
	release()
	select {
	case err := <-firstDone:
		if err != nil {
			t.Errorf("first Shutdown error = %v, want success after the collector answered", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("first Shutdown did not finish after the collector answered")
	}
	collector.assertTestCounter(t)
}
