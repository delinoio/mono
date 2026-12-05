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
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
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
