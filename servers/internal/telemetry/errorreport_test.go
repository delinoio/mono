// SPDX-License-Identifier: FSL-1.1-ALv2

package telemetry

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// glitchTipServer records the events of the envelopes that the Sentry SDK
// sends.
type glitchTipServer struct {
	mu     sync.Mutex
	status int
	paths  []string
	events []map[string]any
}

func (s *glitchTipServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paths = append(s.paths, r.URL.Path)
	// An envelope is an envelope header line followed by pairs of an item
	// header line and an item payload line.
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(nil, 1<<20)
	scanner.Scan()
	for scanner.Scan() {
		var header struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(scanner.Bytes(), &header)
		if !scanner.Scan() {
			break
		}
		if header.Type != "event" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &event); err == nil {
			s.events = append(s.events, event)
		}
	}
	if s.status != 0 {
		http.Error(w, "glitchtip_diagnostic_marker", s.status)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// clearSentryEnv isolates the Sentry SDK, which reads SENTRY_ENVIRONMENT,
// SENTRY_RELEASE and SENTRYGODEBUG from the process environment. A set release
// also keeps the SDK from running git describe to find one. The debug options
// httpdump and httptrace of SENTRYGODEBUG replace the repository transport.
func clearSentryEnv(t *testing.T) {
	t.Helper()
	t.Setenv("SENTRYGODEBUG", "")
	t.Setenv("SENTRY_ENVIRONMENT", "")
	t.Setenv("SENTRY_RELEASE", "test-release")
}

func dsnEnv(dsn string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		if name == EnvSentryDSN {
			return dsn, true
		}
		return "", false
	}
}

// fixtureDSN returns a DSN of project 42 on srv.
func fixtureDSN(srv *httptest.Server) string {
	return strings.Replace(srv.URL, "http://", "http://publickey@", 1) + "/42"
}

func TestErrorReportsOffWithoutDSN(t *testing.T) { //nolint:paralleltest // Not parallel: clearResourceEnv changes the process environment.
	clearResourceEnv(t)
	clearOTLPEnv(t)
	clearSentryEnv(t)
	for _, value := range []string{"", " \t"} {
		tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: io.Discard, LookupEnv: dsnEnv(value)})
		if err != nil {
			t.Fatal(err)
		}
		if tel.ErrorReports {
			t.Errorf("SENTRY_DSN %q turned error reports on", value)
		}
		tel.Logger.Error("application_failed")
		if err := tel.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNewRejectsInvalidDSN(t *testing.T) { //nolint:paralleltest // Not parallel: clearResourceEnv changes the process environment.
	clearResourceEnv(t)
	clearOTLPEnv(t)
	clearSentryEnv(t)
	const dsn = "ftp://secret_marker@glitchtip.invalid/42"
	_, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: io.Discard, LookupEnv: dsnEnv(dsn)})
	if err == nil {
		t.Fatal("New accepted an invalid DSN")
	}
	if err.Error() != "SENTRY_DSN is not a valid DSN" {
		t.Errorf("error = %q", err)
	}
}

func TestErrorReportsSendErrorRecords(t *testing.T) {
	clearResourceEnv(t)
	clearOTLPEnv(t)
	clearSentryEnv(t)
	t.Setenv("SENTRY_ENVIRONMENT", "test")
	collector := &glitchTipServer{}
	srv := httptest.NewServer(collector)
	defer srv.Close()

	var out bytes.Buffer
	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: &out, LookupEnv: dsnEnv(" " + fixtureDSN(srv) + "\n")})
	if err != nil {
		t.Fatal(err)
	}
	if !tel.ErrorReports {
		t.Fatal("error reports are off")
	}
	logger := tel.Logger.With(slog.String("component", "billing")).WithGroup("request")
	logger.Info("request_served")
	logger.Warn("request_slow")
	logger.Error("request_failed",
		slog.Int("attempt", 3),
		slog.Bool("retry", false),
		slog.Any("error", errors.New("database unavailable")),
		slog.Group("peer", slog.String("region", "eu")),
	)
	tel.Logger.With(slog.Any("error", errors.New("bound failure"))).WithGroup("job").Error("job_failed", slog.Any("cause", errors.New("record failure")))
	tel.Logger.Log(t.Context(), slog.LevelError+4, "server_exited")
	ctx, cancel := context.WithTimeout(t.Context(), ShutdownTimeout)
	defer cancel()
	if err := tel.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	collector.mu.Lock()
	defer collector.mu.Unlock()
	for _, p := range collector.paths {
		if p != "/api/42/envelope/" {
			t.Errorf("request path = %q", p)
		}
	}
	if len(collector.events) != 3 {
		t.Fatalf("events = %v, want 3", collector.events)
	}
	byMessage := map[string]map[string]any{}
	for _, e := range collector.events {
		byMessage[e["message"].(string)] = e
	}

	failed := byMessage["request_failed"]
	if failed == nil {
		t.Fatalf("no request_failed event in %v", collector.events)
	}
	if failed["level"] != "error" || failed["logger"] != "test-api" || failed["environment"] != "test" || failed["release"] != "test-release" {
		t.Errorf("event fields: level %v, logger %v, environment %v, release %v", failed["level"], failed["logger"], failed["environment"], failed["release"])
	}
	if fp, _ := json.Marshal(failed["fingerprint"]); string(fp) != `["request_failed"]` {
		t.Errorf("fingerprint = %s", fp)
	}
	contexts, _ := failed["contexts"].(map[string]any)
	attrs, _ := json.Marshal(contexts[reportAttributesContext])
	const wantAttrs = `{"component":"billing","request.attempt":3,"request.error":"database unavailable","request.peer.region":"eu","request.retry":false}`
	if string(attrs) != wantAttrs {
		t.Errorf("attributes = %s, want %s", attrs, wantAttrs)
	}
	exception, _ := json.Marshal(failed["exception"])
	if !strings.Contains(string(exception), `"value":"database unavailable"`) {
		t.Errorf("exception = %s", exception)
	}

	// An error bound with Logger.With comes before the record attributes,
	// so it is the exception.
	jobFailed, _ := json.Marshal(byMessage["job_failed"]["exception"])
	if !strings.Contains(string(jobFailed), `"value":"bound failure"`) {
		t.Errorf("job_failed exception = %s", jobFailed)
	}

	exited := byMessage["server_exited"]
	if exited == nil || exited["level"] != "fatal" {
		t.Errorf("server_exited event = %v", exited)
	}
	if _, ok := exited["exception"]; ok {
		t.Errorf("server_exited has an exception without an error attribute: %v", exited["exception"])
	}

	// Standard output keeps every record at or above the level.
	for _, msg := range []string{"request_served", "request_slow", "request_failed", "server_exited"} {
		if !strings.Contains(out.String(), `"msg":"`+msg+`"`) {
			t.Errorf("stdout has no %s record", msg)
		}
	}
}

// captureReportAttributes logs records through a logger with error reports and
// returns, by message, the log_attributes context of each report and the record
// on standard output.
func captureReportAttributes(t *testing.T, log func(*slog.Logger)) (reported, stdout map[string]map[string]any) {
	t.Helper()
	clearResourceEnv(t)
	clearOTLPEnv(t)
	clearSentryEnv(t)
	collector := &glitchTipServer{}
	srv := httptest.NewServer(collector)
	t.Cleanup(srv.Close)

	var out bytes.Buffer
	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: &out, LookupEnv: dsnEnv(fixtureDSN(srv))})
	if err != nil {
		t.Fatal(err)
	}
	log(tel.Logger)
	ctx, cancel := context.WithTimeout(t.Context(), ShutdownTimeout)
	defer cancel()
	if err := tel.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	stdout = map[string]map[string]any{}
	for line := range strings.Lines(out.String()) {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		stdout[record["msg"].(string)] = record
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	reported = map[string]map[string]any{}
	for _, e := range collector.events {
		contexts, _ := e["contexts"].(map[string]any)
		attrs, _ := contexts[reportAttributesContext].(map[string]any)
		reported[e["message"].(string)] = attrs
	}
	return reported, stdout
}

func TestErrorReportAttributePathsStayDistinct(t *testing.T) { //nolint:paralleltest // Not parallel: captureReportAttributes changes the process environment.
	reported, _ := captureReportAttributes(t, func(logger *slog.Logger) {
		logger.Error("dotted_key",
			slog.Int("request.attempt", 1),
			slog.Group("request", slog.Int("attempt", 2)),
		)
		logger.Error("dotted_group",
			slog.Group("a.b", slog.Int("c", 1)),
			slog.Group("a", slog.Group("b", slog.Int("c", 2))),
			slog.Group("a", slog.Int("b.c", 3)),
			slog.Group(`a\`, slog.Int("b.c", 4)),
			slog.Int(`a\.b.c`, 5),
		)
		logger.With(slog.Int("job.id", 1)).WithGroup("job.id").Error("bound", slog.Int("x.y", 2))
	})
	for message, want := range map[string]map[string]any{
		"dotted_key": {`request\.attempt`: 1.0, "request.attempt": 2.0},
		"dotted_group": {
			`a\.b.c`: 1.0, "a.b.c": 2.0, `a.b\.c`: 3.0, `a\\.b\.c`: 4.0, `a\\\.b\.c`: 5.0,
		},
		"bound": {`job\.id`: 1.0, `job\.id.x\.y`: 2.0},
	} {
		if got := reported[message]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s attributes = %v, want %v", message, got, want)
		}
	}
}

type reportPoint struct {
	Name  string  `json:"name"`
	Score float64 `json:"score"`
}

type panickingMarshaler struct{}

func (panickingMarshaler) MarshalJSON() ([]byte, error) { panic("marshal panic") }

type nilMarshaler struct{ text string }

func (m *nilMarshaler) MarshalJSON() ([]byte, error) { return json.Marshal(m.text) }

// TestErrorReportValuesMatchStdout compares the values of one report with the
// values of the same record on standard output.
func TestErrorReportValuesMatchStdout(t *testing.T) { //nolint:paralleltest // Not parallel: captureReportAttributes changes the process environment.
	at := time.Date(2026, 3, 4, 5, 6, 7, 890000000, time.FixedZone("", 9*60*60))
	attrs := []slog.Attr{
		slog.String("text", "<a&b>"),
		slog.Duration("elapsed", 250*time.Millisecond),
		slog.Time("at", at),
		slog.Any("list", []int{2, 3}),
		slog.Any("table", map[string]int{"eu": 1}),
		slog.Any("point", reportPoint{Name: "<p>", Score: 1.5}),
		slog.Any("times", []time.Time{at}),
		slog.Any("bytes", []byte("abc")),
		slog.Any("address", netip.MustParseAddr("192.0.2.1")),
		slog.Any("nothing", nil),
		slog.Float64("finite", 0.25),
		slog.Float64("nan", math.NaN()),
		slog.Float64("positive_infinity", math.Inf(1)),
		slog.Float64("negative_infinity", math.Inf(-1)),
		slog.Any("nan_list", []float64{1, math.NaN()}),
		slog.Any("nan_table", map[string]float64{"ratio": math.Inf(1)}),
		slog.Any("nan_point", reportPoint{Name: "p", Score: math.NaN()}),
		slog.Any("channel", make(chan int)),
		slog.Any("panic", panickingMarshaler{}),
		slog.Any("nil_pointer", (*nilMarshaler)(nil)),
		slog.Int("attempt", 3),
		slog.Any("error", errors.New("database unavailable")),
	}
	reported, stdout := captureReportAttributes(t, func(logger *slog.Logger) {
		logger.LogAttrs(t.Context(), slog.LevelError, "typed_values", attrs...)
		logger.With(slog.Any("point", reportPoint{Name: "bound"}), slog.Float64("nan", math.NaN())).Error("bound_values")
	})

	for message, want := range map[string]int{"typed_values": len(attrs), "bound_values": 2} {
		got := reported[message]
		if len(got) != want {
			t.Fatalf("%s attributes = %v, want %d", message, got, want)
		}
		for key, value := range got {
			if !reflect.DeepEqual(value, stdout[message][key]) {
				t.Errorf("%s attribute %q = %#v, stdout has %#v", message, key, value, stdout[message][key])
			}
		}
	}
	got := reported["typed_values"]
	for key, want := range map[string]any{
		"elapsed": 250000000.0,
		"at":      "2026-03-04T05:06:07.89+09:00",
		"list":    []any{2.0, 3.0},
		"point":   map[string]any{"name": "<p>", "score": 1.5},
		"finite":  0.25,
		"nan":     "!ERROR:json: unsupported value: NaN",
		"attempt": 3.0,
		"error":   "database unavailable",
	} {
		if !reflect.DeepEqual(got[key], want) {
			t.Errorf("attribute %q = %#v, want %#v", key, got[key], want)
		}
	}
}

// TestReportValueRejectsTimeOutOfRange checks a time whose year has no RFC
// 3339 form.
//
// Workaround: this value does not go through standard output, because the
// log/slog JSON handler of Go 1.26 writes the error string and then also the
// time, and the line is not valid JSON. Go 1.27 returns after the error. When
// the go.mod toolchain is Go 1.27 or later, move this value into
// TestErrorReportValuesMatchStdout and remove this test.
func TestReportValueRejectsTimeOutOfRange(t *testing.T) {
	t.Parallel()
	got := reportValue(slog.TimeValue(time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)))
	if want := "!ERROR:time.Time year outside of range [0,9999]"; got != want {
		t.Errorf("value = %#v, want %q", got, want)
	}
}

// TestErrorReportsFollowLogLevel checks that a minimum level above error also
// applies to the error reports.
func TestErrorReportsFollowLogLevel(t *testing.T) { //nolint:paralleltest // Not parallel: clearResourceEnv changes the process environment.
	clearResourceEnv(t)
	clearOTLPEnv(t)
	clearSentryEnv(t)
	collector := &glitchTipServer{}
	srv := httptest.NewServer(collector)
	defer srv.Close()

	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: io.Discard, Level: slog.LevelError + 4, LookupEnv: dsnEnv(fixtureDSN(srv))})
	if err != nil {
		t.Fatal(err)
	}
	tel.Logger.Error("request_failed")
	if err := tel.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	if len(collector.events) != 0 {
		t.Errorf("events = %v, want none", collector.events)
	}
}

// syncBuffer is the standard output of a fixture whose delivery can still
// write after Shutdown returns, as it does when Shutdown times out.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// shutdownSnapshot shuts tel down and returns the standard output of that
// moment. A fixture must not use the output when Shutdown returns an error.
func shutdownSnapshot(ctx context.Context, tel *Telemetry, out *syncBuffer) (string, error) {
	err := tel.Shutdown(ctx)
	return out.String(), err
}

// TestErrorReportFailuresStayOnStdout checks that a rejected error report is
// recorded on standard output without the response or the DSN, and that the
// failure record does not cause another report.
func TestErrorReportFailuresStayOnStdout(t *testing.T) { //nolint:paralleltest // Not parallel: clearResourceEnv changes the process environment.
	clearResourceEnv(t)
	clearOTLPEnv(t)
	clearSentryEnv(t)
	collector := &glitchTipServer{status: http.StatusInternalServerError}
	srv := httptest.NewServer(collector)
	defer srv.Close()

	out := &syncBuffer{}
	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: out, LookupEnv: dsnEnv(fixtureDSN(srv))})
	if err != nil {
		t.Fatal(err)
	}
	tel.Logger.Error("request_failed")
	ctx, cancel := context.WithTimeout(t.Context(), ShutdownTimeout)
	defer cancel()
	stdout, err := shutdownSnapshot(ctx, tel, out)
	if err != nil {
		t.Fatalf("shutdown error = %v", err)
	}

	var failures int
	for line := range strings.Lines(stdout) {
		if strings.Contains(line, "glitchtip_diagnostic_marker") || strings.Contains(line, "publickey") || strings.Contains(line, srv.URL) {
			t.Errorf("stdout contains a GlitchTip diagnostic or the DSN: %s", line)
		}
		var record map[string]string
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record["msg"] == "telemetry_export_failed" {
			failures++
			if record["error_class"] != "unclassified" || record["level"] != "ERROR" || len(record) != 4 {
				t.Errorf("failure record = %v", record)
			}
		}
	}
	if failures == 0 {
		t.Error("stdout has no telemetry_export_failed record")
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	if len(collector.events) != 1 {
		t.Errorf("events = %d, want only the application record", len(collector.events))
	}
}

// exportFailureClasses returns the error_class of each
// telemetry_export_failed record in stdout.
func exportFailureClasses(t *testing.T, stdout string) []string {
	t.Helper()
	var classes []string
	for line := range strings.Lines(stdout) {
		var record map[string]string
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record["msg"] != "telemetry_export_failed" {
			continue
		}
		if record["level"] != "ERROR" || len(record) != 4 {
			t.Errorf("failure record = %v", record)
		}
		classes = append(classes, record["error_class"])
	}
	return classes
}

// TestErrorReportRedirects checks that only the final response of a delivery
// decides whether it failed.
func TestErrorReportRedirects(t *testing.T) { //nolint:paralleltest // Not parallel: clearSentryEnv changes the process environment.
	clearSentryEnv(t)
	for _, tc := range []struct {
		name string
		// status and location answer the first redirects requests.
		status    int
		location  string
		redirects int
		// final answers the requests after them.
		final    int
		requests int
		want     []string
	}{
		{name: "success", final: http.StatusOK, requests: 1},
		{name: "not modified", final: http.StatusNotModified, requests: 1, want: []string{"unclassified"}},
		{name: "302 without location", status: http.StatusFound, redirects: 1, final: http.StatusOK, requests: 1, want: []string{"unclassified"}},
		{name: "308 without location", status: http.StatusPermanentRedirect, redirects: 1, final: http.StatusOK, requests: 1, want: []string{"unclassified"}},
		{name: "unparsable location", status: http.StatusFound, location: "http://[secret_marker", redirects: 1, final: http.StatusOK, requests: 1, want: []string{"unclassified"}},
		{name: "followed 301", status: http.StatusMovedPermanently, location: "/next", redirects: 1, final: http.StatusOK, requests: 2},
		{name: "followed 302", status: http.StatusFound, location: "/next", redirects: 1, final: http.StatusOK, requests: 2},
		{name: "followed 307", status: http.StatusTemporaryRedirect, location: "/next", redirects: 1, final: http.StatusOK, requests: 2},
		{name: "rejected after redirect", status: http.StatusFound, location: "/next", redirects: 1, final: http.StatusInternalServerError, requests: 2, want: []string{"unclassified"}},
		{name: "last followed redirect", status: http.StatusTemporaryRedirect, location: "/next", redirects: maxReportRequests - 1, final: http.StatusOK, requests: maxReportRequests},
		{name: "redirect limit", status: http.StatusTemporaryRedirect, location: "/next", redirects: maxReportRequests, final: http.StatusOK, requests: maxReportRequests, want: []string{"unclassified"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if int(requests.Add(1)) > tc.redirects {
					w.WriteHeader(tc.final)
					return
				}
				if tc.location != "" {
					w.Header().Set("Location", tc.location)
				}
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()

			out := &syncBuffer{}
			reporter, err := newErrorReporter(fixtureDSN(srv), slog.New(slog.NewJSONHandler(out, nil)))
			if err != nil {
				t.Fatal(err)
			}
			reporter.client.CaptureMessage("redirected_delivery", nil, nil)
			ctx, cancel := context.WithTimeout(t.Context(), ShutdownTimeout)
			defer cancel()
			if err := reporter.shutdown(ctx); err != nil {
				t.Fatalf("shutdown error = %v", err)
			}
			if got := int(requests.Load()); got != tc.requests {
				t.Errorf("requests = %d, want %d", got, tc.requests)
			}
			stdout := out.String()
			if got := exportFailureClasses(t, stdout); !slices.Equal(got, tc.want) {
				t.Errorf("failure classes = %q, want %q", got, tc.want)
			}
			if strings.Contains(stdout, "secret_marker") || strings.Contains(stdout, srv.URL) {
				t.Errorf("stdout contains endpoint details: %s", stdout)
			}
		})
	}
}

// TestReportClientRejectsRedirectWithoutBody checks a 307 answer to a request
// whose body the client cannot send again, so it does not follow the redirect.
func TestReportClientRejectsRedirectWithoutBody(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Location", "/next")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer srv.Close()

	out := &syncBuffer{}
	client := &http.Client{Transport: &reportTransport{base: http.DefaultTransport, delivery: t.Context(), failureLogger: slog.New(slog.NewJSONHandler(out, nil))}}
	// NewRequest sets no GetBody for this reader type.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, io.NopCloser(strings.NewReader("report")))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := requests.Load(); got != 1 {
		t.Errorf("requests = %d, want 1", got)
	}
	if got := exportFailureClasses(t, out.String()); !slices.Equal(got, []string{"unclassified"}) {
		t.Errorf("failure classes = %q", got)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// TestReportClientClassifiesMissingResponses checks the class of a delivery
// that gets an error from the base transport instead of a response.
func TestReportClientClassifiesMissingResponses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"connection", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("secret_marker: connection refused")}, "transport"},
		{"other", errors.New("secret_marker"), "transport"},
		{"deadline", fmt.Errorf("secret_marker: %w", context.DeadlineExceeded), "deadline_exceeded"},
		{"canceled", fmt.Errorf("secret_marker: %w", context.Canceled), "canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := &syncBuffer{}
			rt := &reportTransport{
				base:          roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, tc.err }),
				delivery:      t.Context(),
				failureLogger: slog.New(slog.NewJSONHandler(out, nil)),
			}
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://endpoint.invalid/api/42/envelope/", nil)
			resp, err := rt.RoundTrip(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			if !errors.Is(err, tc.err) {
				t.Errorf("error = %v, want the error of the base transport", err)
			}
			stdout := out.String()
			if got := exportFailureClasses(t, stdout); !slices.Equal(got, []string{tc.want}) {
				t.Errorf("failure classes = %q, want %q", got, tc.want)
			}
			if strings.Contains(stdout, "secret_marker") || strings.Contains(stdout, "endpoint.invalid") {
				t.Errorf("stdout contains error or endpoint details: %s", stdout)
			}
		})
	}
}

func TestReportFingerprint(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		message, want string
	}{
		{"request_failed", "request_failed"},
		{
			"http: panic serving 192.0.2.7:51234: runtime error: index out of range [3] with length 2\ngoroutine 42 [running]:\nnet/http.(*conn).serve.func1()",
			"http: panic serving <addr>: runtime error: index out of range [3] with length 2",
		},
		{
			"http: panic serving [2001:db8::1]:443: boom\ngoroutine 7 [running]:",
			"http: panic serving <addr>: boom",
		},
		{"http: TLS handshake error from 198.51.100.4:6000: EOF", "http: TLS handshake error from <addr>: EOF"},
		{
			"http: panic serving [fe80::1%eth0]:51234: boom\ngoroutine 7 [running]:",
			"http: panic serving <addr>: boom",
		},
		{
			"http: panic serving [fe80::1%eth0]:40000: boom\ngoroutine 8 [running]:",
			"http: panic serving <addr>: boom",
		},
		{"http: TLS handshake error from [fe80::2%en0]:6000: EOF", "http: TLS handshake error from <addr>: EOF"},
	} {
		if got := reportFingerprint(tc.message); got != tc.want {
			t.Errorf("reportFingerprint(%q) = %q, want %q", tc.message, got, tc.want)
		}
	}
}

// TestErrorReportsGroupHTTPPanics checks that two recovered handler panics
// from different connections get the same fingerprint and keep the full
// message.
func TestErrorReportsGroupHTTPPanics(t *testing.T) { //nolint:paralleltest // Not parallel: clearResourceEnv changes the process environment.
	clearResourceEnv(t)
	clearOTLPEnv(t)
	clearSentryEnv(t)
	collector := &glitchTipServer{}
	srv := httptest.NewServer(collector)
	defer srv.Close()

	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: io.Discard, LookupEnv: dsnEnv(fixtureDSN(srv))})
	if err != nil {
		t.Fatal(err)
	}
	errorLog := slog.NewLogLogger(tel.Logger.Handler(), slog.LevelError)
	errorLog.Printf("http: panic serving %v: %v\n%s", "192.0.2.7:51234", "boom", "goroutine 42 [running]:")
	errorLog.Printf("http: panic serving %v: %v\n%s", "192.0.2.8:40000", "boom", "goroutine 43 [running]:")
	ctx, cancel := context.WithTimeout(t.Context(), ShutdownTimeout)
	defer cancel()
	if err := tel.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	collector.mu.Lock()
	defer collector.mu.Unlock()
	if len(collector.events) != 2 {
		t.Fatalf("events = %d, want 2", len(collector.events))
	}
	for _, e := range collector.events {
		if fp, _ := json.Marshal(e["fingerprint"]); string(fp) != `["http: panic serving \u003caddr\u003e: boom"]` {
			t.Errorf("fingerprint = %s", fp)
		}
		if msg, _ := e["message"].(string); !strings.Contains(msg, "goroutine") {
			t.Errorf("message lost the stack: %q", msg)
		}
	}
}

// countGoroutines returns the number of goroutines whose stack holds needle.
func countGoroutines(needle string) int {
	var stacks bytes.Buffer
	_ = pprof.Lookup("goroutine").WriteTo(&stacks, 2)
	var n int
	for stack := range strings.SplitSeq(stacks.String(), "\n\n") {
		if strings.Contains(stack, needle) {
			n++
		}
	}
	return n
}

// reportSchedulerWorker is in the stack of the SDK scheduler goroutine that
// Client.Close ends.
const reportSchedulerWorker = "internal/telemetry.(*Scheduler).run("

func waitForGoroutines(t *testing.T, needle string, want int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for countGoroutines(needle) > want {
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines still run %s, want at most %d", countGoroutines(needle), needle, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCloseReportClientStopsClientWhenFlushTimesOut(t *testing.T) { //nolint:paralleltest // Not parallel: clearSentryEnv changes the process environment.
	clearSentryEnv(t)
	baseline := countGoroutines(reportSchedulerWorker)
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(gate) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-gate
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	defer release()

	reporter, err := newErrorReporter(fixtureDSN(srv), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	reporter.client.CaptureMessage("stalled_delivery", nil, nil)

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = reporter.shutdown(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("shutdown error = %v, want the deadline error", err)
	}
	// Client.Close has its own flush and scheduler timeouts, five seconds
	// each. The caller must not wait for them.
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("shutdown took %v, want a return near the 200ms deadline", elapsed)
	}
	// The client must stop although the collector still holds the request:
	// without the Close call its scheduler goroutine runs for the life of the
	// process.
	waitForGoroutines(t, reportSchedulerWorker, baseline)
}

func TestCloseReportClientStopsClientAfterFlush(t *testing.T) { //nolint:paralleltest // Not parallel: clearSentryEnv changes the process environment.
	clearSentryEnv(t)
	baseline := countGoroutines(reportSchedulerWorker)
	collector := &glitchTipServer{}
	srv := httptest.NewServer(collector)
	defer srv.Close()

	reporter, err := newErrorReporter(fixtureDSN(srv), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	reporter.client.CaptureMessage("delivered", nil, nil)
	if err := reporter.shutdown(t.Context()); err != nil {
		t.Fatalf("shutdown error = %v", err)
	}
	collector.mu.Lock()
	events := len(collector.events)
	collector.mu.Unlock()
	if events != 1 {
		t.Errorf("delivered events = %d, want 1", events)
	}
	waitForGoroutines(t, reportSchedulerWorker, baseline)
}

// reportTransportWorker is in the stack of the SDK transport goroutine that
// sends the report requests.
const reportTransportWorker = "internal/http.(*AsyncTransport).worker("

// holdingCollector records the message of each report and does not finish the
// answer to the first request until release is called or the client cancels
// the request.
type holdingCollector struct {
	// partialBody makes the collector send the response headers and a part of
	// the body before it holds the first request.
	partialBody bool
	// first is closed when the first request arrived, and canceled when the
	// client canceled it.
	first, canceled, gate chan struct{}
	release               func()

	mu       sync.Mutex
	requests int
	events   glitchTipServer
}

func newHoldingCollector(t *testing.T, partialBody bool) (*holdingCollector, *httptest.Server) {
	t.Helper()
	c := &holdingCollector{partialBody: partialBody, first: make(chan struct{}), canceled: make(chan struct{}), gate: make(chan struct{})}
	c.release = sync.OnceFunc(func() { close(c.gate) })
	srv := httptest.NewServer(c)
	// Cleanups run last in, first out: the held handler must end before the
	// server can close.
	t.Cleanup(srv.Close)
	t.Cleanup(c.release)
	return c, srv
}

func (c *holdingCollector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	c.requests++
	first := c.requests == 1
	c.mu.Unlock()
	record := r.Clone(r.Context())
	record.Body = io.NopCloser(bytes.NewReader(body))
	c.events.ServeHTTP(httptest.NewRecorder(), record)
	if !first {
		return
	}
	if c.partialBody {
		_, _ = w.Write([]byte("{"))
		w.(http.Flusher).Flush()
	}
	close(c.first)
	select {
	case <-r.Context().Done():
		close(c.canceled)
	case <-c.gate:
	}
}

// received returns the number of requests and the sorted report messages.
func (c *holdingCollector) received() (int, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events.mu.Lock()
	defer c.events.mu.Unlock()
	var messages []string
	for _, e := range c.events.events {
		message, _ := e["message"].(string)
		messages = append(messages, message)
	}
	slices.Sort(messages)
	return c.requests, messages
}

func waitForSignal(t *testing.T, signal <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// TestShutdownBoundsErrorReportDelivery checks Shutdown against a collector
// that answers and against collectors that do not finish an answer.
func TestShutdownBoundsErrorReportDelivery(t *testing.T) { //nolint:paralleltest // Not parallel: clearResourceEnv changes the process environment.
	deadline := func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, 200*time.Millisecond)
	}
	for _, tc := range []struct {
		name        string
		healthy     bool
		partialBody bool
		context     func(context.Context) (context.Context, context.CancelFunc)
		want        error
	}{
		{name: "healthy collector", healthy: true, context: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, ShutdownTimeout)
		}},
		{name: "stalled request", context: deadline, want: context.DeadlineExceeded},
		{name: "canceled shutdown", context: func(ctx context.Context) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(ctx)
			time.AfterFunc(200*time.Millisecond, cancel)
			return ctx, cancel
		}, want: context.Canceled},
		{name: "stalled response body", partialBody: true, context: deadline, want: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearResourceEnv(t)
			clearOTLPEnv(t)
			clearSentryEnv(t)
			schedulers := countGoroutines(reportSchedulerWorker)
			workers := countGoroutines(reportTransportWorker)
			collector, srv := newHoldingCollector(t, tc.partialBody)
			if tc.healthy {
				collector.release()
			}
			tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: io.Discard, LookupEnv: dsnEnv(fixtureDSN(srv))})
			if err != nil {
				t.Fatal(err)
			}
			retained := tel.Logger
			grouped := tel.Logger.With(slog.String("component", "billing")).WithGroup("request")
			retained.Error("accepted_first")
			waitForSignal(t, collector.first, "the first report request")
			// This report is still in the SDK queue when the delivery stalls.
			retained.Error("accepted_second")

			ctx, cancel := tc.context(t.Context())
			defer cancel()
			start := time.Now()
			err = tel.Shutdown(ctx)
			if !errors.Is(err, tc.want) {
				t.Errorf("Shutdown error = %v, want %v", err, tc.want)
			}
			if elapsed := time.Since(start); elapsed > 3*time.Second {
				t.Errorf("Shutdown took %v", elapsed)
			}
			retained.Error("retained_after_shutdown")
			grouped.Error("grouped_after_shutdown")
			if !tc.healthy {
				waitForSignal(t, collector.canceled, "the cancellation of the report request")
			}
			// Without these goroutines, no other request can follow.
			waitForGoroutines(t, reportSchedulerWorker, schedulers)
			waitForGoroutines(t, reportTransportWorker, workers)

			wantRequests, wantMessages := 1, []string{"accepted_first"}
			if tc.healthy {
				wantRequests, wantMessages = 2, []string{"accepted_first", "accepted_second"}
			}
			requests, messages := collector.received()
			if requests != wantRequests || !slices.Equal(messages, wantMessages) {
				t.Errorf("collector got %d requests with %v, want %d with %v", requests, messages, wantRequests, wantMessages)
			}
		})
	}
}

// flushSignalContext closes waited when something first waits for the context.
// A shutdown of the reporter does that only after it stopped the captures.
type flushSignalContext struct {
	context.Context
	waited chan struct{}
	signal func()
}

func newFlushSignalContext(ctx context.Context) *flushSignalContext {
	waited := make(chan struct{})
	return &flushSignalContext{Context: ctx, waited: waited, signal: sync.OnceFunc(func() { close(waited) })}
}

func (c *flushSignalContext) Done() <-chan struct{} {
	c.signal()
	return c.Context.Done()
}

// TestReporterDropsRecordsAfterShutdownStarts logs through handlers that exist
// before the shutdown while the shutdown still sends the queued reports.
func TestReporterDropsRecordsAfterShutdownStarts(t *testing.T) { //nolint:paralleltest // Not parallel: clearSentryEnv changes the process environment.
	clearSentryEnv(t)
	collector, srv := newHoldingCollector(t, false)
	reporter, err := newErrorReporter(fixtureDSN(srv), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(newErrorReportHandler(reporter, "test-api", slog.LevelError))
	grouped := logger.With(slog.String("component", "billing")).WithGroup("request")
	logger.Error("accepted")
	waitForSignal(t, collector.first, "the first report request")

	timeout, cancel := context.WithTimeout(t.Context(), ShutdownTimeout)
	defer cancel()
	ctx := newFlushSignalContext(timeout)
	done := make(chan error, 1)
	go func() { done <- reporter.shutdown(ctx) }()
	waitForSignal(t, ctx.waited, "the flush")
	logger.Error("logged_during_shutdown")
	grouped.Error("grouped_during_shutdown")
	collector.release()
	if err := <-done; err != nil {
		t.Fatalf("shutdown error = %v", err)
	}
	requests, messages := collector.received()
	if requests != 1 || !slices.Equal(messages, []string{"accepted"}) {
		t.Errorf("collector got %d requests with %v, want only the accepted report", requests, messages)
	}
}

// TestReporterShutdownReportsDeliveryAbortedByAnotherCall checks that a call
// with time left does not report success when another call gave up.
func TestReporterShutdownReportsDeliveryAbortedByAnotherCall(t *testing.T) { //nolint:paralleltest // Not parallel: clearSentryEnv changes the process environment.
	clearSentryEnv(t)
	collector, srv := newHoldingCollector(t, false)
	reporter, err := newErrorReporter(fixtureDSN(srv), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	reporter.client.CaptureMessage("stalled_delivery", nil, nil)
	waitForSignal(t, collector.first, "the first report request")

	long := newFlushSignalContext(t.Context())
	done := make(chan error, 1)
	go func() { done <- reporter.shutdown(long) }()
	waitForSignal(t, long.waited, "the flush")
	short, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := reporter.shutdown(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("short shutdown error = %v, want the deadline error", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("long shutdown error = %v, want the canceled error", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the long shutdown did not return")
	}
}

// nilReceiverError is an error whose Error method panics on a nil receiver.
type nilReceiverError struct{ msg string }

func (e *nilReceiverError) Error() string {
	// Workaround: the panic is explicit, and not the hardware fault of a
	// dereference. On windows/amd64, recovering from a hardware fault can
	// write below the goroutine stack and kill the test process with
	// "exception dispatched below goroutine stack bottom"
	// (https://go.dev/issue/81238). The logger handles both panics the same
	// way. Remove this check when the Go toolchain of go.mod has the fix.
	if e == nil {
		panic("nil receiver")
	}
	return e.msg
}

// wrappingError wraps err and hides its text, so the Sentry SDK reaches the
// Error method of err only while it unwraps the chain.
type wrappingError struct{ err error }

func (e wrappingError) Error() string { return "outer" }
func (e wrappingError) Unwrap() error { return e.err }

// panickingError is an error whose Error method always panics.
type panickingError struct{}

func (panickingError) Error() string { panic("boom in Error") }

func TestErrorReportsSurvivePanickingErrorMethod(t *testing.T) { //nolint:paralleltest // Not parallel: clearResourceEnv changes the process environment.
	clearResourceEnv(t)
	clearOTLPEnv(t)
	clearSentryEnv(t)
	collector := &glitchTipServer{}
	srv := httptest.NewServer(collector)
	defer srv.Close()

	var out bytes.Buffer
	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: &out, LookupEnv: dsnEnv(fixtureDSN(srv))})
	if err != nil {
		t.Fatal(err)
	}
	nilReceiver := (*nilReceiverError)(nil)
	tel.Logger.Error("probe_nil", slog.Any("err", nilReceiver))
	tel.Logger.Error("probe_panic", slog.Any("err", panickingError{}))
	tel.Logger.With(slog.Any("err", panickingError{})).Error("probe_with")
	tel.Logger.Error("probe_second",
		slog.Any("first", errors.New("database unavailable")),
		slog.Any("second", panickingError{}))
	// The panicking error is wrapped, so the SDK reaches it while it unwraps.
	tel.Logger.Error("probe_wrapped", slog.Any("err", wrappingError{err: panickingError{}}))
	ctx, cancel := context.WithTimeout(t.Context(), ShutdownTimeout)
	defer cancel()
	if err := tel.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	stdout := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("stdout line %q: %v", line, err)
		}
		msg, _ := record["msg"].(string)
		if _, seen := stdout[msg]; seen {
			t.Errorf("stdout has more than one %s record", msg)
		}
		text, _ := record["err"].(string)
		if msg == "probe_second" {
			text, _ = record["first"].(string)
		}
		stdout[msg] = text
	}

	collector.mu.Lock()
	defer collector.mu.Unlock()
	if len(collector.events) != 5 {
		t.Fatalf("events = %v, want 5", collector.events)
	}
	for _, event := range collector.events {
		msg, _ := event["message"].(string)
		if fp, _ := json.Marshal(event["fingerprint"]); string(fp) != `["`+msg+`"]` {
			t.Errorf("%s fingerprint = %s", msg, fp)
		}
		values, _ := event["exception"].([]any)
		if len(values) == 0 {
			t.Errorf("%s has no exception: %v", msg, event)
			continue
		}
		first, _ := values[0].(map[string]any)
		got, _ := first["value"].(string)
		want := stdout[msg]
		if got != want {
			t.Errorf("%s exception value = %q, want the standard output text %q", msg, got, want)
		}
	}
	if stdout["probe_panic"] != "!PANIC: boom in Error" {
		t.Errorf("probe_panic err on stdout = %q", stdout["probe_panic"])
	}
	if stdout["probe_nil"] != "<nil>" {
		t.Errorf("probe_nil err on stdout = %q, want <nil>", stdout["probe_nil"])
	}
}

func TestPanickingErrorMethodWithoutDSN(t *testing.T) { //nolint:paralleltest // Not parallel: clearResourceEnv changes the process environment.
	clearResourceEnv(t)
	clearOTLPEnv(t)
	clearSentryEnv(t)
	var out bytes.Buffer
	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: &out, LookupEnv: dsnEnv("")})
	if err != nil {
		t.Fatal(err)
	}
	if tel.ErrorReports {
		t.Fatal("error reports are on without SENTRY_DSN")
	}
	tel.Logger.Error("probe_nil", slog.Any("err", (*nilReceiverError)(nil)))
	if !strings.Contains(out.String(), `"err":"<nil>"`) {
		t.Errorf("stdout = %s", out.String())
	}
}
