// SPDX-License-Identifier: FSL-1.1-ALv2

package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func newTestHandler(t *testing.T) (http.Handler, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	return NewHandler(logger), &logs
}

// decodeRecords parses every JSON log line written to logs.
func decodeRecords(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatalf("decode log record %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

func TestHealthz(t *testing.T) {
	handler, logs := newTestHandler(t)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	var body healthResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Status != "ok" {
		t.Errorf("status field = %q, want ok", body.Status)
	}

	records := decodeRecords(t, logs)
	if len(records) != 1 {
		t.Fatalf("got %d log records, want exactly 1: %v", len(records), records)
	}
	record := records[0]
	if record["msg"] != "http_request" || record["path"] != "/healthz" || record["status"] != float64(http.StatusOK) {
		t.Errorf("unexpected request log: %v", record)
	}
}

func TestUnknownRouteAndMethod(t *testing.T) {
	handler, _ := newTestHandler(t)
	for _, tc := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/missing", http.StatusNotFound},
		{http.MethodPost, "/healthz", http.StatusMethodNotAllowed},
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(tc.method, tc.path, nil))
		if recorder.Code != tc.want {
			t.Errorf("%s %s status = %d, want %d", tc.method, tc.path, recorder.Code, tc.want)
		}
	}
}

// fixtureRequestTimeout bounds one request of a fixture client against a
// loopback server, from the dial to the end of the body read. http.DefaultClient
// has no deadline, so a response that is never completed would stall a test
// before it reaches waitLogged and its teardown.
const fixtureRequestTimeout = 10 * time.Second

var fixtureClient = &http.Client{Timeout: fixtureRequestTimeout}

// fixtureLimits bounds the waits of the request-log fixture.
type fixtureLimits struct {
	request time.Duration // one GET, from the dial to the end of the body read
	log     time.Duration // the wait for the request logger after the client is done
	stop    time.Duration // the wait for the handler to return at teardown
}

var defaultFixtureLimits = fixtureLimits{request: fixtureRequestTimeout, log: 10 * time.Second, stop: 10 * time.Second}

// fixtureReporter is the part of *testing.T that the request-log fixture reports
// its own failures through, so that a test can record them.
type fixtureReporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// failOnTimeout fails the test when err is the fixture deadline. The tests that
// expect an aborted connection accept any client or body read error, so without
// this check a response that is only left incomplete would satisfy them.
func failOnTimeout(report fixtureReporter, timeout time.Duration, err error) {
	report.Helper()
	if isTimeout(err) {
		report.Errorf("the response did not complete within %v: %v", timeout, err)
	}
}

func isTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// TestFixtureRequestDeadlineCoversHeadersAndBody pins that the deadline of an
// http.Client ends both a request without response headers and a body read that
// never completes, and that failOnTimeout can tell either from an abort.
func TestFixtureRequestDeadlineCoversHeadersAndBody(t *testing.T) {
	if fixtureClient.Timeout <= 0 {
		t.Fatalf("fixtureClient.Timeout = %v, want a positive deadline", fixtureClient.Timeout)
	}
	for _, tc := range []struct {
		name  string
		flush bool
	}{
		{"no response headers", false},
		{"incomplete body", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.flush {
					flushOrPanic(w)
				}
				<-r.Context().Done()
			}))
			defer ts.Close()

			client := &http.Client{Timeout: 100 * time.Millisecond}
			resp, err := client.Get(ts.URL)
			if err == nil {
				_, err = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
			if !isTimeout(err) {
				t.Errorf("error = %v, want a timeout", err)
			}
		})
	}
}

// serveWithHandler runs handler behind the request logger on a real HTTP
// server and returns the client-observed status and the logged status.
func serveWithHandler(t *testing.T, handler http.HandlerFunc) (clientStatus int, loggedStatus float64, record map[string]any) {
	t.Helper()
	clientErr, clientStatus, records := serveRequest(t, handler)
	if clientErr != nil {
		t.Fatalf("request: %v", clientErr)
	}
	if len(records) != 1 {
		t.Fatalf("got %d log records, want exactly 1: %v", len(records), records)
	}
	record = records[0]
	status, _ := record["status"].(float64)
	return clientStatus, status, record
}

func TestRequestLogRecordsFirstCommittedStatus(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		want    int
	}{
		{"double WriteHeader", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			w.WriteHeader(http.StatusOK)
		}, http.StatusInternalServerError},
		{"body only", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("hello"))
		}, http.StatusOK},
		{"body then error header", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("hello"))
			w.WriteHeader(http.StatusInternalServerError)
		}, http.StatusOK},
		{"informational then final", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			w.WriteHeader(http.StatusOK)
		}, http.StatusOK},
		{"no writes", func(http.ResponseWriter, *http.Request) {}, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, logged, record := serveWithHandler(t, tc.handler)
			if client != tc.want {
				t.Errorf("client status = %d, want %d", client, tc.want)
			}
			if logged != float64(tc.want) {
				t.Errorf("logged status = %v, want %d (record %v)", logged, tc.want, record)
			}
		})
	}
}

func TestStatusRecorderWroteHeader(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(*statusRecorder)
		want bool
	}{
		{"untouched", func(*statusRecorder) {}, false},
		{"informational", func(r *statusRecorder) { r.WriteHeader(http.StatusEarlyHints) }, false},
		{"switching protocols", func(r *statusRecorder) { r.WriteHeader(http.StatusSwitchingProtocols) }, true},
		{"final", func(r *statusRecorder) { r.WriteHeader(http.StatusNoContent) }, true},
		{"implicit write", func(r *statusRecorder) { _, _ = r.Write([]byte("x")) }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &statusRecorder{ResponseWriter: httptest.NewRecorder(), status: http.StatusOK}
			tc.do(r)
			if r.wroteHeader != tc.want {
				t.Errorf("wroteHeader = %v, want %v", r.wroteHeader, tc.want)
			}
		})
	}
}

// invalidStatusHandler returns a handler that writes a status code that
// net/http rejects. net/http commits only 100..999 and panics on any other
// code before it writes a response, so the client never receives the code.
func invalidStatusHandler(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
	}
}

// TestStatusRecorderInvalidStatusCodes checks that a status code that net/http
// rejects with a panic is never recorded as committed, while valid codes keep
// their recorded status. The inner writer is plainWriter because
// httptest.ResponseRecorder also panics on an invalid code, which would hide
// the recorder state under test.
func TestStatusRecorderInvalidStatusCodes(t *testing.T) {
	for _, tc := range []struct {
		code       int
		wantWrote  bool
		wantStatus int
	}{
		{0, false, http.StatusOK},
		{99, false, http.StatusOK},
		{-1, false, http.StatusOK},
		{1000, false, http.StatusOK},
		{99999, false, http.StatusOK},
		{http.StatusContinue, false, http.StatusOK},
		{199, false, http.StatusOK},
		{http.StatusSwitchingProtocols, true, http.StatusSwitchingProtocols},
		{http.StatusOK, true, http.StatusOK},
		{600, true, 600},
		{999, true, 999},
	} {
		t.Run(fmt.Sprint(tc.code), func(t *testing.T) {
			r := &statusRecorder{ResponseWriter: plainWriter{header: http.Header{}}, status: http.StatusOK}
			r.WriteHeader(tc.code)
			if r.wroteHeader != tc.wantWrote || r.status != tc.wantStatus {
				t.Errorf("status = %d, wroteHeader = %v, want %d, %v", r.status, r.wroteHeader, tc.wantStatus, tc.wantWrote)
			}
		})
	}
}

// startLoggedServer starts a real HTTP server that serves one request with
// handler behind the request logger and writes the logs to the returned buffer.
// The returned channel is closed once the logger has finished its request, which
// is after its deferred record is written even when the handler panics (the outer
// defer runs after the logger's own, while the panic unwinds). net/http's own
// panic trace is discarded to keep test output quiet.
//
// Tests must wait on the channel before they read the buffer. httptest.Server's
// Close waits only for connections that are still tracked, and a hijacked
// connection leaves that set at once, so Close does not order the deferred log
// write before the read of the shared buffer for a hijacking handler.
//
// stop cancels the context of the request and closes the server. It waits at
// most stopTimeout for the handler to return, also for a hijacked connection,
// and reports through report when it does not. Only the first call has an
// effect, and calls must not be concurrent. Defer it instead of ts.Close, which
// waits for the handler without a bound.
func startLoggedServer(report fixtureReporter, stopTimeout time.Duration, handler http.HandlerFunc) (ts *httptest.Server, logs *bytes.Buffer, logged <-chan struct{}, stop func()) {
	logs = &bytes.Buffer{}
	entered := make(chan struct{})
	done := make(chan struct{})
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	logging := logRequests(logger, handler)
	ts = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		defer close(done)
		logging.ServeHTTP(w, r)
	}))
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	// A closed client connection does not cancel the context of a hijacked
	// request, so teardown cancels the base context of every request.
	base, cancel := context.WithCancel(context.Background())
	ts.Config.BaseContext = func(net.Listener) context.Context { return base }
	ts.Start()
	// A flag instead of sync.Once keeps standard library frames out of the
	// location of the report.
	stopped := false
	stop = func() {
		report.Helper()
		if stopped {
			return
		}
		stopped = true
		cancel()
		returned := make(chan struct{})
		go func() {
			defer close(returned)
			ts.Close()
			select {
			case <-entered:
				<-done
			default:
			}
		}()
		select {
		case <-returned:
		case <-time.After(stopTimeout):
			report.Errorf("request-log fixture: the handler did not return within %v after teardown canceled its context", stopTimeout)
		}
	}
	return ts, logs, done, stop
}

// waitLogged waits at most timeout for the request logger to write its record,
// then stops the fixture server. When the logger does not finish, it reports the
// failure and returns false; the log buffer must not be read then.
func waitLogged(report fixtureReporter, timeout time.Duration, logged <-chan struct{}, stop func()) bool {
	report.Helper()
	select {
	case <-logged:
	case <-time.After(timeout):
		report.Errorf("request-log fixture: the request logger did not finish the request within %v", timeout)
		return false
	}
	stop()
	return true
}

// loggedExchange is what one GET against a request-log fixture server observed.
type loggedExchange struct {
	clientErr    error
	clientStatus int
	bodyErr      error
	clientBody   int64
	records      []map[string]any
}

// exchangeLogged sends one GET to handler behind the request logger on a real
// HTTP server and, with readBody, reads the response body. Every wait is bounded
// by limits and its failure goes to report. ok is false, and records are not
// decoded, when the request logger did not finish.
func exchangeLogged(t *testing.T, report fixtureReporter, limits fixtureLimits, readBody bool, handler http.HandlerFunc) (exchange loggedExchange, ok bool) {
	t.Helper()
	ts, logs, logged, stop := startLoggedServer(report, limits.stop, handler)
	defer stop()

	client := &http.Client{Timeout: limits.request}
	resp, err := client.Get(ts.URL + "/probe")
	failOnTimeout(report, limits.request, err)
	exchange.clientErr = err
	if err == nil {
		exchange.clientStatus = resp.StatusCode
		if readBody {
			exchange.clientBody, exchange.bodyErr = io.Copy(io.Discard, resp.Body)
			failOnTimeout(report, limits.request, exchange.bodyErr)
		}
		resp.Body.Close()
	}
	if !waitLogged(report, limits.log, logged, stop) {
		return exchange, false
	}
	exchange.records = decodeRecords(t, logs)
	return exchange, true
}

// serveRequest sends one GET to handler behind the request logger on a real
// HTTP server and returns the client error (nil when a response arrived), the
// client-observed status (0 on error) and the decoded log records.
func serveRequest(t *testing.T, handler http.HandlerFunc) (clientErr error, clientStatus int, records []map[string]any) {
	t.Helper()
	exchange, ok := exchangeLogged(t, t, defaultFixtureLimits, false, handler)
	if !ok {
		t.FailNow()
	}
	return exchange.clientErr, exchange.clientStatus, exchange.records
}

// recordingReporter records the fixture failures instead of failing a test.
type recordingReporter struct{ failures []string }

func (*recordingReporter) Helper() {}

func (r *recordingReporter) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

// TestRequestLogFixtureBoundsStalledHandlers pins that a handler that stalls
// before the response headers or after a flush makes the fixture report a
// failure and return, that teardown cancels the handler context, and that a
// handler that still does not return is reported.
func TestRequestLogFixtureBoundsStalledHandlers(t *testing.T) {
	const (
		requestLimit = 500 * time.Millisecond
		short        = 100 * time.Millisecond
		// long is a limit that a case expects not to reach.
		long = 10 * time.Second

		requestFailure = "the response did not complete within"
		logFailure     = "the request logger did not finish the request"
		stopFailure    = "the handler did not return within"
	)
	// Each of these runs before the stall and returns what the handler runs
	// when it ends.
	noResponse := func(http.ResponseWriter) func() { return func() {} }
	flush := func(w http.ResponseWriter) func() {
		flushOrPanic(w)
		return func() {}
	}
	hijack := func(w http.ResponseWriter) func() {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			panic(err)
		}
		return func() { _ = conn.Close() }
	}
	for _, tc := range []struct {
		name          string
		respond       func(http.ResponseWriter) (end func())
		ignoresCancel bool
		logLimit      time.Duration
		stopLimit     time.Duration
		want          []string
	}{
		{"before headers", noResponse, false, long, long, []string{requestFailure}},
		{"after flush", flush, false, long, long, []string{requestFailure}},
		{"before headers, ignores cancellation", noResponse, true, short, short, []string{requestFailure, logFailure, stopFailure}},
		{"after flush, ignores cancellation", flush, true, short, short, []string{requestFailure, logFailure, stopFailure}},
		// Only teardown ends the context of a hijacked request.
		{"hijacked, canceled by teardown", hijack, false, short, long, []string{requestFailure, logFailure}},
		// The server no longer tracks a hijacked connection.
		{"hijacked, ignores cancellation", hijack, true, short, short, []string{requestFailure, logFailure, stopFailure}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			exited := make(chan struct{})
			t.Cleanup(func() {
				close(release)
				select {
				case <-exited:
				case <-time.After(long):
					t.Errorf("the handler did not end within %v after its release", long)
				}
			})
			handler := func(w http.ResponseWriter, r *http.Request) {
				defer close(exited)
				end := tc.respond(w)
				defer end()
				canceled := r.Context().Done()
				if tc.ignoresCancel {
					canceled = nil
				}
				select {
				case <-canceled:
				case <-release:
				}
			}

			report := &recordingReporter{}
			limits := fixtureLimits{request: requestLimit, log: tc.logLimit, stop: tc.stopLimit}
			returned := make(chan struct{})
			go func() {
				defer close(returned)
				exchangeLogged(t, report, limits, true, handler)
			}()
			select {
			case <-returned:
			case <-time.After(long):
				t.Fatalf("the fixture did not return within %v", long)
			}

			matches := func(failure, want string) bool { return strings.Contains(failure, want) }
			if !slices.EqualFunc(report.failures, tc.want, matches) {
				t.Errorf("failures = %q, want one containing each of %q", report.failures, tc.want)
			}
			if !slices.Contains(tc.want, stopFailure) {
				select {
				case <-exited:
				default:
					t.Error("teardown returned while the handler was still running")
				}
			}
		})
	}
}

// TestRequestLogDurationIsMeasured checks that duration_ms of the http_request
// record measures the request. Test requests normally finish in well under one
// millisecond, which logs as 0, so a handler that sleeps gives the field a
// value that a constant or a negated duration cannot match. The lower bound
// cannot fail under load: time.Since never reports less than the sleep. The
// upper bound only catches a unit error.
func TestRequestLogDurationIsMeasured(t *testing.T) {
	const (
		handlerDelay        = 20 * time.Millisecond
		maxPlausibleSeconds = 5
	)
	_, _, records := serveRequest(t, func(http.ResponseWriter, *http.Request) {
		time.Sleep(handlerDelay)
	})
	if len(records) != 1 {
		t.Fatalf("got %d log records, want exactly 1: %v", len(records), records)
	}
	record := records[0]
	if record["msg"] != "http_request" {
		t.Fatalf("unexpected request log: %v", record)
	}
	duration, ok := record["duration_ms"].(float64)
	if !ok {
		t.Fatalf("duration_ms = %v, want a number", record["duration_ms"])
	}
	if want := float64(handlerDelay.Milliseconds()); duration < want {
		t.Errorf("duration_ms = %v, want at least %v", duration, want)
	}
	if want := float64(maxPlausibleSeconds * time.Second.Milliseconds()); duration > want {
		t.Errorf("duration_ms = %v, want at most %v", duration, want)
	}
}

// TestRequestLogOnPanic checks the status and bytes of the record of a handler
// that panics, together with what the client received. bytes counts the body
// bytes net/http accepted from the handler, not what reached the client:
// net/http buffers the response (a 2048-byte buffer in front of the chunked
// writer) and discards the buffered part when the handler panics, so the
// logged count exceeds wantClientBody for bytes that were still buffered. The
// client body is read with serveCommittedRequest, so a flushed part that
// reached the client before the abort is counted.
func TestRequestLogOnPanic(t *testing.T) {
	for _, tc := range []struct {
		name           string
		handler        http.HandlerFunc
		wantStatus     int
		wantBytes      int
		wantClientBody int
		// wantClientStatus is the status the client received: zero when the
		// connection closes before any final response, so the GET itself fails.
		wantClientStatus int
	}{
		{"before any write", func(http.ResponseWriter, *http.Request) {
			panic("boom")
		}, http.StatusInternalServerError, 0, 0, 0},
		{"after committed status", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusAccepted)
			panic("boom")
		}, http.StatusAccepted, 0, 0, 0},
		{"after body write", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("partial"))
			panic("boom")
		}, http.StatusOK, len("partial"), 0, 0},
		{"after body write and flush", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("partial"))
			flushOrPanic(w)
			panic("boom")
		}, http.StatusOK, len("partial"), len("partial"), http.StatusOK},
		{"flush then more body", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("partial"))
			flushOrPanic(w)
			_, _ = w.Write([]byte("abc"))
			panic("boom")
		}, http.StatusOK, len("partial") + len("abc"), len("partial"), http.StatusOK},
		{"full buffer plus one byte", func(w http.ResponseWriter, _ *http.Request) {
			// The first write fills the 2048-byte net/http buffer exactly. The
			// second write forces net/http to send that buffer and keep the one
			// new byte buffered, which the panic then discards.
			_, _ = w.Write(bytes.Repeat([]byte("x"), 2048))
			_, _ = w.Write([]byte("y"))
			panic("boom")
		}, http.StatusOK, 2049, 2048, http.StatusOK},
		{"invalid status 0", invalidStatusHandler(0), http.StatusInternalServerError, 0, 0, 0},
		{"invalid status 99", invalidStatusHandler(99), http.StatusInternalServerError, 0, 0, 0},
		{"invalid status -1", invalidStatusHandler(-1), http.StatusInternalServerError, 0, 0, 0},
		{"invalid status 1000", invalidStatusHandler(1000), http.StatusInternalServerError, 0, 0, 0},
		{"invalid status 99999", invalidStatusHandler(99999), http.StatusInternalServerError, 0, 0, 0},
		{"abort handler", func(http.ResponseWriter, *http.Request) {
			panic(http.ErrAbortHandler)
		}, http.StatusInternalServerError, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clientErr, clientStatus, bodyErr, clientBody, records := serveCommittedRequest(t, tc.handler)
			// net/http recovers the re-raised panic by closing the connection.
			// Without a flushed header the GET fails with a transport error and
			// the client has no status. With one, the GET succeeds with that
			// status and the body read fails. The phases are told apart by which
			// error is set and by the status, not by the platform-specific text
			// of the error.
			if clientStatus != tc.wantClientStatus {
				t.Errorf("client status = %d, want %d", clientStatus, tc.wantClientStatus)
			}
			if tc.wantClientStatus == 0 {
				if clientErr == nil {
					t.Errorf("client error = nil, want the aborted connection to fail the GET before any response (body error = %v)", bodyErr)
				}
			} else {
				if clientErr != nil {
					t.Errorf("client error = %v, want a response with status %d", clientErr, tc.wantClientStatus)
				}
				if bodyErr == nil {
					t.Errorf("body read error = nil, want an error from the aborted connection")
				}
			}
			if clientBody != int64(tc.wantClientBody) {
				t.Errorf("client received %d body bytes, want %d", clientBody, tc.wantClientBody)
			}
			if len(records) != 1 {
				t.Fatalf("got %d log records, want exactly 1: %v", len(records), records)
			}
			record := records[0]
			if record["msg"] != "http_request" || record["method"] != http.MethodGet || record["path"] != "/probe" {
				t.Errorf("unexpected request log: %v", record)
			}
			if record["status"] != float64(tc.wantStatus) {
				t.Errorf("logged status = %v, want %d", record["status"], tc.wantStatus)
			}
			if record["bytes"] != float64(tc.wantBytes) {
				t.Errorf("logged bytes = %v, want %d (client received %d)", record["bytes"], tc.wantBytes, clientBody)
			}
			if duration, ok := record["duration_ms"].(float64); !ok || duration < 0 {
				t.Errorf("duration_ms = %v, want a non-negative number", record["duration_ms"])
			}
		})
	}
}

// flushOrPanic flushes the response and panics when the flush fails, so a
// handler that cannot flush fails the test instead of passing silently.
func flushOrPanic(w http.ResponseWriter) {
	if err := http.NewResponseController(w).Flush(); err != nil {
		panic(err)
	}
}

// serveCommittedRequest is like serveRequest, but it also reads the response
// body, so a handler that commits a response and then panics is observed as the
// client sees it: a response with a status followed by a body read error.
// clientBody is the number of body bytes the client read before the read ended.
func serveCommittedRequest(t *testing.T, handler http.HandlerFunc) (clientErr error, clientStatus int, bodyErr error, clientBody int64, records []map[string]any) {
	t.Helper()
	exchange, ok := exchangeLogged(t, t, defaultFixtureLimits, true, handler)
	if !ok {
		t.FailNow()
	}
	return exchange.clientErr, exchange.clientStatus, exchange.bodyErr, exchange.clientBody, exchange.records
}

// hijackingHandler returns a handler that takes over the connection, writes
// response as raw bytes when it is not empty, and then returns or panics. The
// handler owns the hijacked connection, which neither net/http nor the test
// server closes, so it defers the close to cover every return and panic.
func hijackingHandler(response string, panics bool) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			panic(err)
		}
		defer func() { _ = conn.Close() }()
		if response != "" {
			if _, err := io.WriteString(conn, response); err != nil {
				panic(err)
			}
		}
		if panics {
			panic("boom")
		}
	}
}

// failingConn is a connection whose writes fail with writeErr. It counts the
// calls to Close and implements no other method of net.Conn.
type failingConn struct {
	net.Conn
	writeErr error
	closes   int
}

func (c *failingConn) Write([]byte) (int, error) { return 0, c.writeErr }

func (c *failingConn) Close() error {
	c.closes++
	return nil
}

// hijackableWriter is a response writer that hands conn to a handler that
// hijacks it.
type hijackableWriter struct {
	plainWriter
	conn net.Conn
}

func (w hijackableWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, nil, nil
}

// TestHijackingHandlerClosesConnAfterFailedWrite checks that the request-log
// fixture closes its hijacked connection when the raw response write fails.
func TestHijackingHandlerClosesConnAfterFailedWrite(t *testing.T) {
	writeErr := errors.New("write failed")
	conn := &failingConn{writeErr: writeErr}
	handler := hijackingHandler("HTTP/1.1 200 OK\r\n\r\n", false)

	recovered := func() (recovered any) {
		defer func() { recovered = recover() }()
		handler(hijackableWriter{conn: conn}, httptest.NewRequest(http.MethodGet, "/probe", nil))
		return nil
	}()

	if err, ok := recovered.(error); !ok || !errors.Is(err, writeErr) {
		t.Errorf("recovered = %v, want the panic to carry %v", recovered, writeErr)
	}
	if conn.closes != 1 {
		t.Errorf("Close calls = %d, want 1", conn.closes)
	}
}

// TestRequestLogRecordsFlushedAndHijackedStatus checks that a response
// committed through http.ResponseController is logged with the status the
// client received, also when the handler then panics.
func TestRequestLogRecordsFlushedAndHijackedStatus(t *testing.T) {
	for _, tc := range []struct {
		name       string
		handler    http.HandlerFunc
		panics     bool
		wantStatus int
	}{
		{"flush then panic", func(w http.ResponseWriter, _ *http.Request) {
			if err := http.NewResponseController(w).Flush(); err != nil {
				panic(err)
			}
			panic("boom")
		}, true, http.StatusOK},
		{"flush then return", func(w http.ResponseWriter, _ *http.Request) {
			if err := http.NewResponseController(w).Flush(); err != nil {
				panic(err)
			}
		}, false, http.StatusOK},
		{"explicit status, flush, then panic", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
			if err := http.NewResponseController(w).Flush(); err != nil {
				panic(err)
			}
			panic("boom")
		}, true, http.StatusNoContent},
		{"informational, flush, final status, then panic", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			if err := http.NewResponseController(w).Flush(); err != nil {
				panic(err)
			}
			w.WriteHeader(http.StatusOK)
			panic("boom")
		}, true, http.StatusOK},
		{"flusher assertion then panic", func(w http.ResponseWriter, _ *http.Request) {
			flusher, ok := w.(http.Flusher)
			if !ok {
				panic("the response writer is not an http.Flusher")
			}
			flusher.Flush()
			panic("boom")
		}, true, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clientErr, clientStatus, bodyErr, _, records := serveCommittedRequest(t, tc.handler)
			if clientErr != nil {
				t.Fatalf("client error = %v, want a response", clientErr)
			}
			if clientStatus != tc.wantStatus {
				t.Errorf("client status = %d, want %d", clientStatus, tc.wantStatus)
			}
			// net/http aborts the connection after a panic. The client already
			// has the header, so the failure shows up as a body read error.
			if tc.panics && bodyErr == nil && tc.wantStatus != http.StatusNoContent {
				t.Errorf("body read error = nil, want an error from the aborted connection")
			}
			if len(records) != 1 {
				t.Fatalf("got %d log records, want exactly 1: %v", len(records), records)
			}
			if records[0]["status"] != float64(tc.wantStatus) {
				t.Errorf("logged status = %v, want %d (client received %d)", records[0]["status"], tc.wantStatus, clientStatus)
			}
			if _, ok := records[0]["hijacked"]; ok {
				t.Errorf("record has a hijacked field %v, want none for a request that did not hijack", records[0]["hijacked"])
			}
		})
	}

	// A hijack only transfers the connection. The handler decides what, if
	// anything, the client receives, and the recorder cannot observe it, so the
	// log marks the takeover with hijacked, commits no status of its own (in
	// particular not 101) and never substitutes 500 for a later panic. The
	// logged status is the recorder's default of 200 here, which is not a
	// client-observed status for these connections.
	const rawNotFound = "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
	const rawOK = "HTTP/1.1 200 OK\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
	for _, tc := range []struct {
		name         string
		response     string
		panics       bool
		wantClient   int // 0 means a transport error is expected
		wantLogged   int
		wantHijacked bool
	}{
		{"hijack, raw 200 response, then return", rawOK, false, http.StatusOK, http.StatusOK, true},
		{"hijack, raw 404 response, then return", rawNotFound, false, http.StatusNotFound, http.StatusOK, true},
		{"hijack, raw 404 response, then panic", rawNotFound, true, http.StatusNotFound, http.StatusOK, true},
		{"hijack, no response, then panic", "", true, 0, http.StatusOK, true},
		{"hijack, no response, then return", "", false, 0, http.StatusOK, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clientErr, clientStatus, records := serveRequest(t, hijackingHandler(tc.response, tc.panics))
			if tc.wantClient == 0 && clientErr == nil {
				t.Errorf("client status = %d, want a transport error from the closed connection", clientStatus)
			}
			if tc.wantClient != 0 && (clientErr != nil || clientStatus != tc.wantClient) {
				t.Errorf("client status = %d, error = %v, want status %d", clientStatus, clientErr, tc.wantClient)
			}
			if len(records) != 1 {
				t.Fatalf("got %d log records, want exactly 1: %v", len(records), records)
			}
			if records[0]["status"] != float64(tc.wantLogged) {
				t.Errorf("logged status = %v, want %d", records[0]["status"], tc.wantLogged)
			}
			if got, _ := records[0]["hijacked"].(bool); got != tc.wantHijacked {
				t.Errorf("logged hijacked = %v, want %v", records[0]["hijacked"], tc.wantHijacked)
			}
		})
	}
}

// hijackWriter is a response writer whose Hijack succeeds without a real
// connection, so the recorder state after a takeover can be checked directly.
// The embedded recorder keeps Flush available so a flush after the hijack
// reaches the commitStatus guard instead of failing with http.ErrNotSupported.
type hijackWriter struct{ *httptest.ResponseRecorder }

func (hijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) { return nil, nil, nil }

func TestStatusRecorderHijackState(t *testing.T) {
	noop := func(*statusRecorder) {}
	for _, tc := range []struct {
		name       string
		before     func(*statusRecorder) // runs before the hijack
		after      func(*statusRecorder) // runs after the hijack
		wantStatus int
		wantWrote  bool
	}{
		{"hijack commits no status", noop, noop, http.StatusOK, false},
		{"status committed before the hijack is kept", func(r *statusRecorder) {
			r.WriteHeader(http.StatusNoContent)
		}, noop, http.StatusNoContent, true},
		{"WriteHeader after the hijack is ignored", noop, func(r *statusRecorder) {
			r.WriteHeader(http.StatusInternalServerError)
		}, http.StatusOK, false},
		{"Write after the hijack commits nothing", noop, func(r *statusRecorder) {
			_, _ = r.Write([]byte("raw"))
		}, http.StatusOK, false},
		{"flush after the hijack commits nothing", noop, func(r *statusRecorder) {
			_ = r.FlushError()
		}, http.StatusOK, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &statusRecorder{ResponseWriter: hijackWriter{httptest.NewRecorder()}, status: http.StatusOK}
			tc.before(r)
			if _, _, err := r.Hijack(); err != nil {
				t.Fatalf("Hijack error = %v", err)
			}
			if !r.hijacked {
				t.Errorf("hijacked = false, want true")
			}
			tc.after(r)
			if r.status != tc.wantStatus || r.wroteHeader != tc.wantWrote {
				t.Errorf("status = %d, wroteHeader = %v, want %d, %v", r.status, r.wroteHeader, tc.wantStatus, tc.wantWrote)
			}
		})
	}
}

// plainWriter implements only http.ResponseWriter, so neither flushing nor
// hijacking is supported through it.
type plainWriter struct{ header http.Header }

func (w plainWriter) Header() http.Header          { return w.header }
func (plainWriter) Write(body []byte) (int, error) { return len(body), nil }
func (plainWriter) WriteHeader(int)                {}

func TestStatusRecorderFlushAndHijackState(t *testing.T) {
	for _, tc := range []struct {
		name       string
		inner      http.ResponseWriter
		do         func(*statusRecorder) error
		wantErr    bool
		wantStatus int
		wantWrote  bool
	}{
		{"flush", httptest.NewRecorder(), func(r *statusRecorder) error { return r.FlushError() }, false, http.StatusOK, true},
		{"flush after explicit status", httptest.NewRecorder(), func(r *statusRecorder) error {
			r.WriteHeader(http.StatusNoContent)
			return r.FlushError()
		}, false, http.StatusNoContent, true},
		{"flush after informational", httptest.NewRecorder(), func(r *statusRecorder) error {
			r.WriteHeader(http.StatusEarlyHints)
			return r.FlushError()
		}, false, http.StatusOK, true},
		{"legacy flush", httptest.NewRecorder(), func(r *statusRecorder) error { r.Flush(); return nil }, false, http.StatusOK, true},
		{"flush on a writer that cannot flush", plainWriter{header: http.Header{}}, func(r *statusRecorder) error { return r.FlushError() }, true, http.StatusOK, false},
		{"hijack on a writer that cannot hijack", httptest.NewRecorder(), func(r *statusRecorder) error {
			_, _, err := r.Hijack()
			return err
		}, true, http.StatusOK, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &statusRecorder{ResponseWriter: tc.inner, status: http.StatusOK}
			err := tc.do(r)
			if tc.wantErr != (err != nil) {
				t.Errorf("error = %v, want error %v", err, tc.wantErr)
			}
			if tc.wantErr && !errors.Is(err, http.ErrNotSupported) {
				t.Errorf("error = %v, want http.ErrNotSupported", err)
			}
			if r.status != tc.wantStatus || r.wroteHeader != tc.wantWrote {
				t.Errorf("status = %d, wroteHeader = %v, want %d, %v", r.status, r.wroteHeader, tc.wantStatus, tc.wantWrote)
			}
		})
	}
}

func TestRequestLogRepanicsSamePanicValue(t *testing.T) {
	sentinel := errors.New("sentinel")
	for _, value := range []any{sentinel, http.ErrAbortHandler} {
		var logs bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logs, nil))
		handler := logRequests(logger, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			panic(value)
		}))

		var recovered any
		func() {
			defer func() { recovered = recover() }()
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/probe", nil))
		}()
		if recovered != value {
			t.Errorf("recovered %v, want the original panic value %v", recovered, value)
		}
		if got := len(decodeRecords(t, &logs)); got != 1 {
			t.Errorf("panic %v: got %d log records, want exactly 1", value, got)
		}
	}
}

// TestRequestLogBytesForHead checks that the logged bytes are the body bytes
// transmitted to the client: a HEAD response carries no body, so it logs 0 with
// the same status as the equivalent GET, while GET logs the transmitted length.
func TestRequestLogBytesForHead(t *testing.T) {
	for _, tc := range []struct {
		method         string
		path           string
		wantStatus     int
		wantBytes      float64
		wantBodyLength int
		// wantContentLength is the Content-Length of the representation: the
		// same for HEAD as for the equivalent GET.
		wantContentLength int64
	}{
		{http.MethodGet, "/healthz", http.StatusOK, 16, 16, 16},
		{http.MethodHead, "/healthz", http.StatusOK, 0, 0, 16},
		{http.MethodGet, "/unknown", http.StatusNotFound, 19, 19, 19},
		{http.MethodHead, "/unknown", http.StatusNotFound, 0, 0, 19},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			handler, logs := newTestHandler(t)
			ts := httptest.NewServer(handler)
			defer ts.Close()

			req, err := http.NewRequest(tc.method, ts.URL+tc.path, nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			resp, err := fixtureClient.Do(req)
			if err != nil {
				t.Fatalf("do request: %v", err)
			}
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if resp.StatusCode != tc.wantStatus {
				t.Errorf("client status = %d, want %d", resp.StatusCode, tc.wantStatus)
			}
			if len(body) != tc.wantBodyLength {
				t.Errorf("client body length = %d, want %d", len(body), tc.wantBodyLength)
			}
			// The response headers must be unchanged for HEAD: the same
			// Content-Length as the GET, without a body.
			if tc.method == http.MethodHead && resp.ContentLength != tc.wantContentLength {
				t.Errorf("HEAD Content-Length = %d, want %d (the GET body length)", resp.ContentLength, tc.wantContentLength)
			}
			// Close waits for in-flight handlers, so the record is complete.
			ts.Close()

			records := decodeRecords(t, logs)
			if len(records) != 1 {
				t.Fatalf("got %d log records, want exactly 1: %v", len(records), records)
			}
			record := records[0]
			if record["method"] != tc.method || record["path"] != tc.path {
				t.Errorf("unexpected request log: %v", record)
			}
			if record["status"] != float64(tc.wantStatus) {
				t.Errorf("logged status = %v, want %d", record["status"], tc.wantStatus)
			}
			if record["bytes"] != tc.wantBytes {
				t.Errorf("logged bytes = %v, want %v", record["bytes"], tc.wantBytes)
			}
		})
	}
}

// TestRequestLogBytesCountsAcceptedBytes pins that bytes adds the count n that
// net/http returns from Write, not the length of the slice the handler passed.
// A handler that declares Content-Length: 1 and writes 3 bytes is rejected by
// net/http with http.ErrContentLength and n == 0, so the record logs 0 bytes
// although len(body) is 3. A recorder that added len(body) would log 3.
func TestRequestLogBytesCountsAcceptedBytes(t *testing.T) {
	var (
		wroteN   int
		writeErr error
	)
	handler := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1")
		wroteN, writeErr = w.Write([]byte("abc"))
	}

	_, clientStatus, _, clientBody, records := serveCommittedRequest(t, handler)

	// serveCommittedRequest returns after the log record is complete, so the
	// handler results above are safe to read. The short body ends the client
	// read with an error that this test does not assert on.
	if wroteN != 0 || !errors.Is(writeErr, http.ErrContentLength) {
		t.Errorf("Write returned (%d, %v), want (0, an error wrapping http.ErrContentLength)", wroteN, writeErr)
	}
	if clientStatus != http.StatusOK {
		t.Errorf("client status = %d, want %d", clientStatus, http.StatusOK)
	}
	if clientBody != 0 {
		t.Errorf("client received %d body bytes, want 0", clientBody)
	}
	if len(records) != 1 {
		t.Fatalf("got %d log records, want exactly 1: %v", len(records), records)
	}
	record := records[0]
	if record["msg"] != "http_request" || record["status"] != float64(http.StatusOK) {
		t.Errorf("unexpected request log: %v", record)
	}
	if record["bytes"] != float64(0) {
		t.Errorf("logged bytes = %v, want 0 (net/http accepted none of the 3 bytes)", record["bytes"])
	}
}
