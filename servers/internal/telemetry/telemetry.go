// SPDX-License-Identifier: FSL-1.1-ALv2

// Package telemetry sets up the OpenTelemetry SDK for a server: a meter
// provider, the Go runtime metrics, a Prometheus exposition handler for the
// internal metrics listener and a structured logger. When the standard
// OpenTelemetry environment variables configure an OTLP endpoint, it also
// exports metrics and log records over OTLP/HTTP (for example to Grafana
// Cloud). Without an OTLP endpoint, nothing leaves the process.
//
// The rule that metrics, logs and traces use the OpenTelemetry SDK is in
// docs/repository-defaults.md (Repository-Wide Rules).
package telemetry

import (
	"context"
	"errors"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	otelprometheus "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
)

// Environment variables that turn on OTLP export. The OTLP exporters also
// read the standard OTEL_EXPORTER_OTLP_* variables for headers, compression
// and timeout. See
// https://opentelemetry.io/docs/specs/otel/protocol/exporter/.
const (
	EnvOTLPEndpoint        = "OTEL_EXPORTER_OTLP_ENDPOINT"
	EnvOTLPMetricsEndpoint = "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT"
	EnvOTLPLogsEndpoint    = "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"
)

const envResourceAttributes = "OTEL_RESOURCE_ATTRIBUTES"

// Options configure New.
type Options struct {
	// ServiceName is the default service.name resource attribute.
	// OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES override it.
	ServiceName string
	// Level is the minimum level of the logger, for both standard output and
	// OTLP export.
	Level slog.Leveler
	// Stdout receives the JSON log records. Nil selects os.Stdout.
	Stdout io.Writer
	// LookupEnv reads the variables that turn on OTLP export. Nil selects
	// os.LookupEnv.
	LookupEnv func(string) (string, bool)
}

// Telemetry is the OpenTelemetry SDK state of one server process.
type Telemetry struct {
	// MeterProvider creates the meters of the server metrics.
	MeterProvider metric.MeterProvider
	// Logger writes JSON records to standard output and, when OTLP log
	// export is on, also sends them to the OpenTelemetry SDK.
	Logger *slog.Logger
	// MetricsExport and LogsExport tell whether OTLP export is on.
	MetricsExport bool
	LogsExport    bool

	registry       *prometheus.Registry
	meterProvider  *sdkmetric.MeterProvider
	loggerProvider *sdklog.LoggerProvider
	failureLogger  *slog.Logger
}

// New sets up the OpenTelemetry SDK. Call Shutdown before the process exits
// to flush OTLP export.
func New(ctx context.Context, opts Options) (*Telemetry, error) {
	lookup := opts.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	level := opts.Level
	if level == nil {
		level = slog.LevelInfo
	}

	// The SDK retains values with invalid escapes and reports the decode error
	// through its global error handler. Validate values before resource detection
	// so startup can fail without logging any part of the setting. The SDK
	// still decodes valid values and reports entries that have no assignment.
	// Remove this check when the SDK returns decode errors without the input.
	attrs := strings.TrimSpace(os.Getenv(envResourceAttributes))
	for entry := range strings.SplitSeq(attrs, ",") {
		_, value, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		if _, err := url.PathUnescape(strings.TrimSpace(value)); err != nil {
			return nil, errors.New(envResourceAttributes + " contains invalid percent encoding")
		}
	}

	// The service name comes first so that OTEL_SERVICE_NAME and
	// OTEL_RESOURCE_ATTRIBUTES, which WithFromEnv reads, override it.
	res, err := resource.New(ctx,
		resource.WithAttributes(semconv.ServiceName(opts.ServiceName)),
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
	)
	if err != nil {
		return nil, err
	}

	stdoutHandler := slog.NewJSONHandler(stdout, &slog.HandlerOptions{Level: level})
	failureLogger := slog.New(stdoutHandler)
	t := &Telemetry{
		registry:      prometheus.NewRegistry(),
		MetricsExport: envSet(lookup, EnvOTLPEndpoint) || envSet(lookup, EnvOTLPMetricsEndpoint),
		LogsExport:    envSet(lookup, EnvOTLPEndpoint) || envSet(lookup, EnvOTLPLogsEndpoint),
		failureLogger: failureLogger,
	}

	// The Prometheus exporter keeps the metric names that the internal
	// listener served before the move to the OpenTelemetry SDK: it adds the
	// _total suffix to counters and the unit suffix (for example _seconds),
	// and the scope labels are left out so that every series keeps its label
	// set.
	promExporter, err := otelprometheus.New(otelprometheus.WithRegisterer(t.registry), otelprometheus.WithoutScopeInfo())
	if err != nil {
		return nil, err
	}
	// Keep SDK failures on stdout so a failed export cannot trigger another
	// export. Install the handler before either exporter can report failures.
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		logFailure(failureLogger, "telemetry_export_failed", err)
	}))
	meterOpts := []sdkmetric.Option{sdkmetric.WithResource(res), sdkmetric.WithReader(promExporter)}
	if t.MetricsExport {
		exp, err := otlpmetrichttp.New(ctx)
		if err != nil {
			return nil, err
		}
		meterOpts = append(meterOpts, sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exp)))
	}
	t.meterProvider = sdkmetric.NewMeterProvider(meterOpts...)
	t.MeterProvider = t.meterProvider
	if err := runtime.Start(runtime.WithMeterProvider(t.meterProvider)); err != nil {
		_ = t.meterProvider.Shutdown(ctx)
		return nil, err
	}

	handler := slog.Handler(stdoutHandler)
	if t.LogsExport {
		exp, err := otlploghttp.New(ctx, normalizedLogEndpointOptions()...)
		if err != nil {
			_ = t.meterProvider.Shutdown(ctx)
			return nil, err
		}
		t.loggerProvider = sdklog.NewLoggerProvider(sdklog.WithResource(res), sdklog.WithProcessor(sdklog.NewBatchProcessor(exp)))
		bridge := otelslog.NewHandler(opts.ServiceName, otelslog.WithLoggerProvider(t.loggerProvider))
		handler = slog.NewMultiHandler(handler, &levelHandler{Handler: bridge, level: level})
	}
	t.Logger = slog.New(handler)
	return t, nil
}

// MetricsHandler serves GET /metrics in the Prometheus text format. Mount it
// only on the internal metrics listener. errorLog receives exposition errors.
func (t *Telemetry) MetricsHandler(errorLog *log.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(t.registry, promhttp.HandlerOpts{ErrorLog: errorLog}))
	return mux
}

// Shutdown flushes and stops OTLP export. It returns when ctx is done at the
// latest. The metrics and the log export shut down in parallel under the same
// ctx: run one after the other, a metrics collector that does not answer would
// use up the whole deadline and the queued log records would never be sent.
// Shutdown reports failures on stdout and returns the joined provider errors.
func (t *Telemetry) Shutdown(ctx context.Context) error {
	var metricsErr, logsErr error
	var wg sync.WaitGroup
	wg.Go(func() { metricsErr = t.meterProvider.Shutdown(ctx) })
	if t.loggerProvider != nil {
		wg.Go(func() { logsErr = t.loggerProvider.Shutdown(ctx) })
	}
	wg.Wait()
	err := errors.Join(metricsErr, logsErr)
	logFailure(t.failureLogger, "telemetry_shutdown_failed", err)
	return err
}

type failureClass string

const (
	failureDeadlineExceeded failureClass = "deadline_exceeded"
	failureCanceled         failureClass = "canceled"
	failureTransport        failureClass = "transport"
	failureUnclassified     failureClass = "unclassified"
)

func logFailure(logger *slog.Logger, event string, err error) {
	if err != nil {
		logger.Error(event, slog.String("error_class", string(classifyFailure(err))))
	}
}

func classifyFailure(err error) failureClass {
	var transportErr *url.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return failureDeadlineExceeded
	case errors.Is(err, context.Canceled):
		return failureCanceled
	case errors.As(err, &transportErr):
		return failureTransport
	default:
		// The HTTP exporters put response status and diagnostics in free-form
		// text. Keep those details out of logs.
		return failureUnclassified
	}
}

// ShutdownTimeout is a suitable bound for Shutdown at process exit.
const ShutdownTimeout = 5 * time.Second

func envSet(lookup func(string) (string, bool), name string) bool {
	v, _ := lookup(name)
	return strings.TrimSpace(v) != ""
}

// normalizedLogEndpointOptions works around the log exporter's use of raw
// endpoint values. Use SDK defaults and environment parsing unless trimming
// changes the selected URL or skips a blank logs override. Remove this
// workaround when the SDK trims ASCII whitespace and skips blank overrides.
func normalizedLogEndpointOptions() []otlploghttp.Option {
	const asciiWhitespace = " \t\n\v\f\r"
	rawLogs := os.Getenv(EnvOTLPLogsEndpoint)
	endpoint := strings.Trim(rawLogs, asciiWhitespace)
	signalSpecific := endpoint != ""
	if signalSpecific {
		if endpoint == rawLogs {
			return nil
		}
	} else {
		rawGeneric := os.Getenv(EnvOTLPEndpoint)
		endpoint = strings.Trim(rawGeneric, asciiWhitespace)
		if rawLogs == "" && endpoint == rawGeneric {
			return nil
		}
	}

	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}

	// Match the SDK's environment resolver. The generic base path is joined
	// with the signal suffix, and the signal-specific path is used as parsed.
	exportPath := u.Path
	if !signalSpecific {
		exportPath = path.Join(exportPath, "/v1/logs")
	} else if exportPath == "" {
		exportPath = "/"
	}
	resolved := url.URL{Scheme: u.Scheme, Host: u.Host, Path: exportPath}
	return []otlploghttp.Option{otlploghttp.WithEndpointURL(resolved.String())}
}

// levelHandler drops records below level. The OpenTelemetry log bridge is
// enabled for every level, so without it the bridge would export the debug
// records that LOG_LEVEL turns off for standard output.
type levelHandler struct {
	slog.Handler
	level slog.Leveler
}

func (h *levelHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= h.level.Level() && h.Handler.Enabled(ctx, l)
}

func (h *levelHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &levelHandler{Handler: h.Handler.WithAttrs(attrs), level: h.level}
}

func (h *levelHandler) WithGroup(name string) slog.Handler {
	return &levelHandler{Handler: h.Handler.WithGroup(name), level: h.level}
}
