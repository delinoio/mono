// SPDX-License-Identifier: FSL-1.1-ALv2

package telemetry

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"runtime/pprof"
	"strings"
	"sync"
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

// clearSentryEnv isolates the Sentry SDK, which reads SENTRY_ENVIRONMENT and
// SENTRY_RELEASE from the process environment. A set release also keeps the
// SDK from running git describe to find one.
func clearSentryEnv(t *testing.T) {
	t.Helper()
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

func TestErrorReportsOffWithoutDSN(t *testing.T) {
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

func TestNewRejectsInvalidDSN(t *testing.T) {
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

func TestErrorReportAttributePathsStayDistinct(t *testing.T) {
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
func TestErrorReportValuesMatchStdout(t *testing.T) {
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
	got := reportValue(slog.TimeValue(time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)))
	if want := "!ERROR:time.Time year outside of range [0,9999]"; got != want {
		t.Errorf("value = %#v, want %q", got, want)
	}
}

// TestErrorReportsFollowLogLevel checks that a minimum level above error also
// applies to the error reports.
func TestErrorReportsFollowLogLevel(t *testing.T) {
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

// TestErrorReportFailuresStayOnStdout checks that a rejected error report is
// recorded on standard output without the response or the DSN, and that the
// failure record does not cause another report.
func TestErrorReportFailuresStayOnStdout(t *testing.T) {
	clearResourceEnv(t)
	clearOTLPEnv(t)
	clearSentryEnv(t)
	collector := &glitchTipServer{status: http.StatusInternalServerError}
	srv := httptest.NewServer(collector)
	defer srv.Close()

	var out bytes.Buffer
	tel, err := New(t.Context(), Options{ServiceName: "test-api", Stdout: &out, LookupEnv: dsnEnv(fixtureDSN(srv))})
	if err != nil {
		t.Fatal(err)
	}
	tel.Logger.Error("request_failed")
	ctx, cancel := context.WithTimeout(t.Context(), ShutdownTimeout)
	defer cancel()
	_ = tel.Shutdown(ctx)

	var failures int
	for line := range strings.Lines(out.String()) {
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
func TestErrorReportsGroupHTTPPanics(t *testing.T) {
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

func TestCloseReportClientStopsClientWhenFlushTimesOut(t *testing.T) {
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

	client, err := newReportClient(fixtureDSN(srv), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	client.CaptureMessage("stalled_delivery", nil, nil)

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = closeReportClient(ctx, client)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("closeReportClient error = %v, want the deadline error", err)
	}
	// While the delivery stalls, Client.Close waits for its own flush and
	// scheduler timeouts, five seconds each. The caller must not wait for them.
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("closeReportClient took %v, want a return near the 200ms deadline", elapsed)
	}
	// Let the stalled delivery end. The client must then stop: without the
	// Close call its scheduler goroutine runs for the life of the process.
	release()
	waitForGoroutines(t, reportSchedulerWorker, baseline)
}

func TestCloseReportClientStopsClientAfterFlush(t *testing.T) {
	clearSentryEnv(t)
	baseline := countGoroutines(reportSchedulerWorker)
	collector := &glitchTipServer{}
	srv := httptest.NewServer(collector)
	defer srv.Close()

	client, err := newReportClient(fixtureDSN(srv), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	client.CaptureMessage("delivered", nil, nil)
	if err := closeReportClient(t.Context(), client); err != nil {
		t.Fatalf("closeReportClient error = %v", err)
	}
	collector.mu.Lock()
	events := len(collector.events)
	collector.mu.Unlock()
	if events != 1 {
		t.Errorf("delivered events = %d, want 1", events)
	}
	waitForGoroutines(t, reportSchedulerWorker, baseline)
}
