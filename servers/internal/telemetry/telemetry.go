// SPDX-License-Identifier: FSL-1.1-ALv2

// Package telemetry sets up the OpenTelemetry SDK for a server: a meter
// provider, the Go runtime metrics, a Prometheus exposition handler for the
// internal metrics listener and a structured logger. When the standard
// OpenTelemetry environment variables configure an OTLP endpoint, it also
// exports metrics, log records and traces over OTLP/HTTP (for example to
// self-hosted Grafana). The trace export needs spans, which a server creates
// with servers/internal/requesttrace. When SENTRY_DSN is set, it also sends error-level log records to
// GlitchTip through the Sentry SDK (errorreport.go). When
// PYROSCOPE_SERVER_ADDRESS is set, it also pushes continuous profiles to
// Grafana Pyroscope (profiling.go). Without an OTLP endpoint, a DSN and a
// Pyroscope address, nothing leaves the process.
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
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	otelprometheus "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

// Environment variables that turn on OTLP export. The OTLP exporters also
// read the standard OTEL_EXPORTER_OTLP_* variables for headers, compression
// and timeout. See
// https://opentelemetry.io/docs/specs/otel/protocol/exporter/.
const (
	EnvOTLPEndpoint        = "OTEL_EXPORTER_OTLP_ENDPOINT"
	EnvOTLPMetricsEndpoint = "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT"
	EnvOTLPLogsEndpoint    = "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"
	EnvOTLPTracesEndpoint  = "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"
)

const envResourceAttributes = "OTEL_RESOURCE_ATTRIBUTES"

// EnvSentryDSN holds the DSN of the GlitchTip project that receives the
// error reports. GlitchTip accepts the Sentry SDK and its DSN format. An empty
// value turns error reports off.
const EnvSentryDSN = "SENTRY_DSN"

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
	// LookupEnv reads the variables that turn on OTLP export, error reports
	// and continuous profiling. Nil selects os.LookupEnv.
	LookupEnv func(string) (string, bool)
}

// Telemetry is the OpenTelemetry SDK state of one server process.
type Telemetry struct {
	// MeterProvider creates the meters of the server metrics.
	MeterProvider metric.MeterProvider
	// Logger writes JSON records to standard output and, when OTLP log
	// export is on, also sends them to the OpenTelemetry SDK.
	Logger *slog.Logger
	// TracerProvider creates the tracers of the server spans and exports them
	// over OTLP. It is nil when trace export is off.
	TracerProvider trace.TracerProvider
	// MetricsExport, LogsExport and TracesExport tell whether OTLP export of
	// the signal is on.
	MetricsExport bool
	LogsExport    bool
	TracesExport  bool
	// ErrorReports tells whether error-level log records go to GlitchTip.
	ErrorReports bool
	// Profiling tells whether continuous profiles go to Grafana Pyroscope.
	Profiling bool

	registry       *prometheus.Registry
	meterProvider  *sdkmetric.MeterProvider
	loggerProvider *sdklog.LoggerProvider
	tracerProvider *sdktrace.TracerProvider
	reporter       *errorReporter
	profiler       *profilerStopper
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
	// Validate the profiling variables before anything starts, so that an
	// invalid value needs no cleanup.
	profiling, profilingOn, err := readProfilingConfig(lookup)
	if err != nil {
		return nil, err
	}

	// The SDK retains values with invalid escapes and reports the decode error
	// through its global error handler. It also silently drops an attribute with
	// an empty key, and it keeps a value that decodes to invalid UTF-8, which
	// makes the Prometheus exporter drop the whole target_info series. Validate
	// assignments before resource detection so startup can fail without logging
	// any part of the setting. The SDK still decodes valid values and reports
	// entries that have no assignment. Remove this check when the SDK returns
	// these errors without the input.
	attrs := strings.TrimSpace(os.Getenv(envResourceAttributes))
	for entry := range strings.SplitSeq(attrs, ",") {
		key, value, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		if strings.TrimSpace(key) == "" {
			return nil, errors.New(envResourceAttributes + " contains an empty attribute key")
		}
		decoded, err := url.PathUnescape(strings.TrimSpace(value))
		if err != nil {
			return nil, errors.New(envResourceAttributes + " contains invalid percent encoding")
		}
		if !utf8.ValidString(decoded) {
			return nil, errors.New(envResourceAttributes + " contains a value that is not valid UTF-8")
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
		TracesExport:  envSet(lookup, EnvOTLPEndpoint) || envSet(lookup, EnvOTLPTracesEndpoint),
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
	// export. Route them before either exporter can report failures. A failed
	// setup undoes the route, so that later SDK errors go where they went before
	// this call.
	undoRoute := sdkErrors.use(failureLogger)
	succeeded := false
	defer func() {
		if !succeeded {
			// Clean up before the route is undone, so that the cleanup reports to
			// the same writer as the failed setup. The setup error stays the
			// result: the cleanup error is dropped.
			t.abort(ctx)
			undoRoute()
		}
	}()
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
		return nil, err
	}

	handler := slog.Handler(stdoutHandler)
	if t.LogsExport {
		exp, err := otlploghttp.New(ctx, normalizedLogEndpointOptions()...)
		if err != nil {
			return nil, err
		}
		t.loggerProvider = sdklog.NewLoggerProvider(sdklog.WithResource(res), sdklog.WithProcessor(sdklog.NewBatchProcessor(exp)))
		bridge := otelslog.NewHandler(opts.ServiceName, otelslog.WithLoggerProvider(t.loggerProvider))
		handler = slog.NewMultiHandler(handler, &levelHandler{Handler: bridge, level: level})
	}

	// The trace exporter trims the endpoint values itself and falls back to the
	// generic endpoint when the signal-specific value is not a URL, so it needs
	// no counterpart of normalizedLogEndpointOptions. The sampler is the SDK
	// default, which OTEL_TRACES_SAMPLER changes: it follows the sampling
	// decision of an incoming parent and samples every other request.
	if t.TracesExport {
		exp, err := otlptracehttp.New(ctx)
		if err != nil {
			return nil, err
		}
		t.tracerProvider = sdktrace.NewTracerProvider(sdktrace.WithResource(res), sdktrace.WithBatcher(exp))
		t.TracerProvider = t.tracerProvider
	}

	if dsn, _ := lookup(EnvSentryDSN); strings.TrimSpace(dsn) != "" {
		reporter, err := newErrorReporter(strings.TrimSpace(dsn), failureLogger)
		if err != nil {
			return nil, err
		}
		t.reporter = reporter
		t.ErrorReports = true
		handler = slog.NewMultiHandler(handler, newErrorReportHandler(reporter, opts.ServiceName, level))
	}
	t.Logger = slog.New(handler)

	if profilingOn {
		// Use the resolved service.name, so that OTEL_SERVICE_NAME and
		// OTEL_RESOURCE_ATTRIBUTES name the profiles like the other signals.
		serviceName := opts.ServiceName
		if v, ok := res.Set().Value(semconv.ServiceNameKey); ok {
			serviceName = v.AsString()
		}
		profiler, err := startProfiler(profiling, serviceName, failureLogger)
		if err != nil {
			return nil, err
		}
		t.profiler = newProfilerStopper(profiler)
		t.Profiling = true
	}
	succeeded = true
	return t, nil
}

// setupCleanupTimeout bounds the cleanup of a New call that fails after it
// started exporters. The caller of New often passes a context without a
// deadline, and a periodic reader exports one last time when it shuts down, so
// a collector that does not answer could otherwise hold the setup error for the
// export timeout of the SDK. It is a variable so that tests can shorten it.
var setupCleanupTimeout = ShutdownTimeout

// abort stops what a failed New call started, within setupCleanupTimeout or
// the deadline of ctx if that is earlier. It drops the errors of the cleanup:
// the caller needs the setup error. Work that does not finish in time goes on
// in the background until the SDK ends it.
func (t *Telemetry) abort(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, setupCleanupTimeout)
	defer cancel()
	var wg sync.WaitGroup
	if t.meterProvider != nil {
		wg.Go(func() { _ = awaitShutdown(ctx, t.meterProvider.Shutdown) })
	}
	if t.loggerProvider != nil {
		wg.Go(func() { _ = awaitShutdown(ctx, t.loggerProvider.Shutdown) })
	}
	if t.tracerProvider != nil {
		wg.Go(func() { _ = awaitShutdown(ctx, t.tracerProvider.Shutdown) })
	}
	if t.reporter != nil {
		wg.Go(func() { _ = t.reporter.shutdown(ctx) })
	}
	wg.Wait()
}

// awaitShutdown runs shutdown with ctx and returns when it ends or when ctx is
// done, whichever comes first. A shutdown that is still running when ctx is
// done goes on in its own goroutine and its result is dropped.
func awaitShutdown(ctx context.Context, shutdown func(context.Context) error) error {
	done := make(chan error, 1)
	go func() { done <- shutdown(ctx) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		select {
		case err := <-done:
			return err
		default:
			return ctx.Err()
		}
	}
}

// MetricsHandler serves GET /metrics in the Prometheus text format. Mount it
// only on the internal metrics listener. A non-nil errorLog receives
// exposition errors.
func (t *Telemetry) MetricsHandler(errorLog *log.Logger) http.Handler {
	opts := promhttp.HandlerOpts{}
	if errorLog != nil {
		opts.ErrorLog = errorLog
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(t.registry, opts))
	return mux
}

// Shutdown flushes and stops OTLP export, the error reports and continuous
// profiling. It returns when ctx is done, or at the latest
// failureReportGrace later while it writes its failure record, even while
// another call to Shutdown still holds the SDK shutdown of a provider. The
// metrics, the log export, the trace export, the error reports and the
// profiles shut down in parallel under the same ctx: run one after the other, a collector that does
// not answer would use up the whole deadline and the queued records of the
// others would never be sent. The profiler stops once: a call that overlaps or
// follows another one waits for the same stop. Shutdown reports failures on
// stdout and returns the joined errors.
func (t *Telemetry) Shutdown(ctx context.Context) error {
	var metricsErr, logsErr, tracesErr, reportsErr, profilesErr error
	var wg sync.WaitGroup
	// Workaround for the SDK shutdown: MeterProvider.Shutdown runs its work in a
	// sync.Once, so a second caller waits for the first one to finish, however
	// short the context of the second caller is (go.opentelemetry.io/otel/sdk/metric
	// v1.47.0). Wait for each provider with awaitShutdown, so that a caller
	// returns when its own ctx is done and the shutdown of another caller goes
	// on. Remove this when the SDK honors the context of every caller.
	wg.Go(func() { metricsErr = awaitShutdown(ctx, t.meterProvider.Shutdown) })
	if t.loggerProvider != nil {
		wg.Go(func() { logsErr = awaitShutdown(ctx, t.loggerProvider.Shutdown) })
	}
	if t.tracerProvider != nil {
		wg.Go(func() { tracesErr = awaitShutdown(ctx, t.tracerProvider.Shutdown) })
	}
	if t.reporter != nil {
		wg.Go(func() { reportsErr = t.reporter.shutdown(ctx) })
	}
	if t.profiler != nil {
		wg.Go(func() { profilesErr = t.profiler.stop(ctx) })
	}
	wg.Wait()
	err := errors.Join(metricsErr, logsErr, tracesErr, reportsErr, profilesErr)
	reportShutdownFailure(ctx, t.failureLogger, err)
	return err
}

// failureReportGrace is how long Shutdown still waits for its failure record
// after ctx is done. A shutdown that ran out of time reaches the report with a
// done ctx, and a standard output that responds must still get the record. It
// is a variable so that tests can lengthen it.
var failureReportGrace = 100 * time.Millisecond

// reportShutdownFailure writes the telemetry_shutdown_failed record of err and
// waits for the write until ctx is done, plus failureReportGrace.
//
// Workaround for the diagnostic writer: a write to standard output takes no
// context, so it blocks for as long as nothing reads the output, and a JSON
// handler also holds the lock that serializes its writes. The write therefore
// runs in its own goroutine, which stays blocked until the writer takes the
// record; a process that exits first loses the record. Remove this when the
// writer honors ctx.
func reportShutdownFailure(ctx context.Context, logger *slog.Logger, err error) {
	if err == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		logFailure(logger, "telemetry_shutdown_failed", err)
	}()
	select {
	case <-done:
		return
	case <-ctx.Done():
	}
	select {
	case <-done:
	case <-time.After(failureReportGrace):
	}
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
		logFailureClass(logger, event, classifyFailure(err))
	}
}

func logFailureClass(logger *slog.Logger, event string, class failureClass) {
	logger.Error(event, slog.String("error_class", string(class)))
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
// endpoint values. Remove this workaround when the SDK trims ASCII
// whitespace and falls back to the generic URL for blank or invalid overrides.
func normalizedLogEndpointOptions() []otlploghttp.Option {
	const asciiWhitespace = " \t\n\v\f\r"
	rawLogs := os.Getenv(EnvOTLPLogsEndpoint)
	logs := strings.Trim(rawLogs, asciiWhitespace)
	u := parseLogEndpoint(logs)
	if u != nil {
		if logs == rawLogs {
			return nil
		}
		// The SDK uses the signal-specific path as parsed.
		if u.Path == "" {
			u.Path = "/"
		}
	} else {
		rawGeneric := os.Getenv(EnvOTLPEndpoint)
		generic := strings.Trim(rawGeneric, asciiWhitespace)
		if rawLogs == "" && generic == rawGeneric {
			return nil
		}
		u = parseLogEndpoint(generic)
		if u == nil {
			return nil
		}
		// The SDK appends the signal suffix to the generic base path.
		u.Path = path.Join(u.Path, "/v1/logs")
	}

	resolved := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}
	return []otlploghttp.Option{otlploghttp.WithEndpointURL(resolved.String())}
}

// parseLogEndpoint returns the parsed endpoint, or nil when it is not a usable
// http or https URL. An explicit port must be in 1-65535: port 0 is invalid
// because no collector listens on it. An empty port (a trailing colon) means
// the scheme default and stays valid.
func parseLogEndpoint(endpoint string) *url.URL {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil
		}
	}
	return u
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
