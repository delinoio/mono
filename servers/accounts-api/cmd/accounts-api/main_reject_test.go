// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/server"
)

// These tests send raw bytes that net/http rejects before it calls the handler
// to a server built by newServer and served by serve, and check the
// http_request_rejected record next to the unchanged response.

// rejectedRecords decodes the http_request_rejected records among the JSON log
// lines.
func rejectedRecords(t *testing.T, logs *syncBuffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line is not JSON: %q: %v", line, err)
		}
		if record["msg"] == "http_request_rejected" {
			records = append(records, record)
		}
	}
	return records
}

// assertRejectedRecord checks the shape of a http_request_rejected record: exactly
// the keys the contract lists plus the standard time, level and msg (so no
// request data such as a path, method, header or request line), and a
// non-negative duration.
func assertRejectedRecord(t *testing.T, record map[string]any, reason server.RejectionReason, status int) {
	t.Helper()
	if record["level"] != "INFO" || record["reason"] != string(reason) || record["status"] != float64(status) {
		t.Errorf("record = %v, want an INFO http_request_rejected with reason %q and status %d", record, reason, status)
	}
	if _, err := rejectedDurationMS(record); err != nil {
		t.Errorf("%v", err)
	}
	if got, want := slices.Sorted(maps.Keys(record)), []string{"duration_ms", "level", "msg", "reason", "status", "time"}; !slices.Equal(got, want) {
		t.Errorf("record keys = %v, want %v: %v", got, want, record)
	}
}

// rejectedDurationMS returns the duration_ms of a http_request_rejected record,
// or an error when the field is missing, null, not a number or negative, so a
// malformed record is reported instead of panicking on a type assertion.
func rejectedDurationMS(record map[string]any) (float64, error) {
	raw, present := record["duration_ms"]
	if !present {
		return 0, errors.New("duration_ms is missing, want a non-negative number")
	}
	duration, ok := raw.(float64)
	if !ok {
		return 0, fmt.Errorf("duration_ms = %v (%T), want a non-negative number", raw, raw)
	}
	if duration < 0 {
		return 0, fmt.Errorf("duration_ms = %v, want a non-negative number", duration)
	}
	return duration, nil
}

// requireRejectedDurationAtLeast stops the calling test with the original
// fixture error when the record has no valid duration_ms, and otherwise checks
// that the duration is at least the given fraction of the timeout.
func requireRejectedDurationAtLeast(t *testing.T, record map[string]any, timeout time.Duration, fraction float64) {
	t.Helper()
	duration, err := rejectedDurationMS(record)
	if err != nil {
		t.Fatalf("%v: %v", err, record)
	}
	if duration < float64(timeout.Milliseconds())*fraction {
		t.Errorf("duration_ms = %v, want about the %v timeout", duration, timeout)
	}
}

func TestRejectedDurationMS(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		record  map[string]any
		want    float64
		wantErr bool
	}{
		{name: "valid", record: map[string]any{"duration_ms": float64(42)}, want: 42},
		{name: "zero", record: map[string]any{"duration_ms": float64(0)}, want: 0},
		{name: "missing", record: map[string]any{}, wantErr: true},
		{name: "null", record: map[string]any{"duration_ms": nil}, wantErr: true},
		{name: "string", record: map[string]any{"duration_ms": "42"}, wantErr: true},
		{name: "negative", record: map[string]any{"duration_ms": float64(-1)}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := rejectedDurationMS(tt.record)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Fatalf("rejectedDurationMS(%v) = %v, %v; want %v, error=%v", tt.record, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

// startRejectLogServer serves newServer's production construction on a
// loopback listener with the header read and idle timeouts shrunk, so the tests
// can observe both timeouts.
func startRejectLogServer(t *testing.T, headerTimeout, idleTimeout time.Duration) (string, *syncBuffer, <-chan struct{}) {
	t.Helper()
	addr, logs, _, _, terminal := startRejectLogServerTerminal(t, headerTimeout, idleTimeout, nil)
	return addr, logs, terminal
}

// terminalWaitLimit bounds the wait for the terminal ConnState callback of a
// connection. A healthy server reports it within milliseconds.
const terminalWaitLimit = 5 * time.Second

// watchConnTerminal wraps srv.ConnState so that the returned channel receives
// one value each time the production hook has finished handling the terminal
// state of a connection: http.StateClosed, or http.StateHijacked for a
// connection that a handler took over (a hijacked connection never reaches
// StateClosed). The silent header read timeout is logged from that hook, and
// the client can see the connection close before the hook ran, so a test that
// counts or rules out records waits on the channel instead of sleeping. Call it
// before any other wrapper of srv.ConnState, so the signal follows the
// production hook.
func watchConnTerminal(srv *http.Server) <-chan struct{} {
	terminal := make(chan struct{}, 16)
	productionConnState := srv.ConnState
	srv.ConnState = func(conn net.Conn, state http.ConnState) {
		productionConnState(conn, state)
		if state == http.StateClosed || state == http.StateHijacked {
			select {
			case terminal <- struct{}{}:
			default:
			}
		}
	}
	return terminal
}

// waitConnTerminal fails the test unless the terminal ConnState callback of a
// connection finished within terminalWaitLimit.
func waitConnTerminal(t *testing.T, terminal <-chan struct{}) {
	t.Helper()
	select {
	case <-terminal:
	case <-time.After(terminalWaitLimit):
		t.Fatalf("server did not finish the terminal ConnState callback (StateClosed or StateHijacked) within %v", terminalWaitLimit)
	}
}

// startRejectLogServerWithShutdown lets the test configure the server and wrap
// its listener before serving. It returns the shutdown trigger and serve result.
func startRejectLogServerWithShutdown(t *testing.T, headerTimeout, idleTimeout time.Duration, configure func(*http.Server, net.Listener) net.Listener) (string, *syncBuffer, context.CancelFunc, <-chan error) {
	t.Helper()
	addr, logs, cancel, done, _ := startRejectLogServerTerminal(t, headerTimeout, idleTimeout, configure)
	return addr, logs, cancel, done
}

// startRejectLogServerTerminal is startRejectLogServerWithShutdown and also
// returns the channel of watchConnTerminal. The configure hook sees the server
// with that wrapper already installed.
func startRejectLogServerTerminal(t *testing.T, headerTimeout, idleTimeout time.Duration, configure func(*http.Server, net.Listener) net.Listener) (string, *syncBuffer, context.CancelFunc, <-chan error, <-chan struct{}) {
	t.Helper()
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	srv := newServer(server.NewHandler(logger), logger)
	srv.ReadHeaderTimeout = headerTimeout
	srv.IdleTimeout = idleTimeout
	terminal := watchConnTerminal(srv)

	listener := newTestListener(t)
	if configure != nil {
		listener = configure(srv, listener)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- serve(ctx, noStop, srv, listener, logger, time.Second)
	}()
	t.Cleanup(func() { stopServe(t, cancel, done, listener) })
	return listener.Addr().String(), logs, cancel, done, terminal
}

func TestNewServerLogsRequestsRejectedBeforeTheHandler(t *testing.T) {
	for _, tc := range []struct {
		name       string
		request    string
		wantStatus int
		wantReason server.RejectionReason
		// wantPrefix is the start of the response of net/http, which the
		// observer must leave unchanged.
		wantPrefix string
	}{
		{"malformed request line", "GARBAGE\r\n\r\n", 400, server.RejectionMalformedRequest, "HTTP/1.1 400 Bad Request\r\nContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\n\r\n400 Bad Request"},
		{"missing Host header", "GET /healthz HTTP/1.1\r\n\r\n", 400, server.RejectionMalformedRequest, "HTTP/1.1 400 Bad Request: missing required Host header\r\n"},
		{"invalid header name", "GET /healthz HTTP/1.1\r\nHost: test\r\nBad Header: x\r\n\r\n", 400, server.RejectionMalformedRequest, "HTTP/1.1 400 Bad Request: invalid header name\r\n"},
		{"leading blank line", "\r\n\r\nGET /healthz HTTP/1.1\r\nHost: test\r\n\r\n", 400, server.RejectionMalformedRequest, "HTTP/1.1 400 Bad Request\r\n"},
		{"oversized head", "GET /healthz HTTP/1.1\r\nHost: test\r\nX-Fill: " + strings.Repeat("a", server.MaxHeaderBytes+8192) + "\r\n\r\n", 431, server.RejectionHeaderTooLarge, "HTTP/1.1 431 Request Header Fields Too Large\r\n"},
		{"unsupported transfer encoding", "POST /healthz HTTP/1.1\r\nHost: test\r\nTransfer-Encoding: gzip\r\n\r\n", 501, server.RejectionUnsupportedTransferEncoding, "HTTP/1.1 501 Not Implemented\r\nContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\n\r\nUnsupported transfer encoding"},
		{"unsupported protocol version", "GET /healthz HTTP/2.0\r\nHost: test\r\n\r\n", 505, server.RejectionUnsupportedProtocolVersion, "HTTP/1.1 505 HTTP Version Not Supported: unsupported protocol version\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr, logs := startRequestLogServer(t)
			conn := dialRaw(t, addr)
			// The server may close while the client is still writing.
			go func() { _, _ = io.WriteString(conn, tc.request) }()
			response := readUntilClosed(t, conn)
			if !strings.HasPrefix(response, tc.wantPrefix) {
				t.Errorf("response = %.200q, want the unchanged net/http response starting %q", response, tc.wantPrefix)
			}
			if got := statusOf(t, response); got != tc.wantStatus {
				t.Errorf("status = %d, want %d", got, tc.wantStatus)
			}

			records := rejectedRecords(t, logs)
			if len(records) != 1 {
				t.Fatalf("got %d http_request_rejected records, want exactly 1: %s", len(records), logs.String())
			}
			assertRejectedRecord(t, records[0], tc.wantReason, tc.wantStatus)
			if records := requestRecords(t, logs); len(records) != 0 {
				t.Errorf("http_request records = %v, want none for a request that never reached the handler", records)
			}
			for _, secret := range []string{"Bad Header", "GARBAGE", "X-Fill", "gzip"} {
				if strings.Contains(logs.String(), secret) {
					t.Errorf("logs contain %q: %s", secret, logs.String())
				}
			}
		})
	}
}

func TestNewServerLogsHeaderReadTimeout(t *testing.T) {
	const headerTimeout = 200 * time.Millisecond
	const waitLimit = 5 * time.Second
	for _, tc := range []struct {
		name string
		// send is written before the connection stalls.
		send string
	}{
		{"connection that sends nothing", ""},
		{"partial request head", "GET /healthz HTTP/1.1\r\nHost: test\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr, logs, observed := startReadDeadlineServer(t, headerTimeout, readTimeout)
			terminal := observed.terminal
			conn := dialRaw(t, addr)
			if tc.send != "" {
				if _, err := io.WriteString(conn, tc.send); err != nil {
					t.Fatalf("write: %v", err)
				}
			}
			initial, timeout := observed.assertReadTimeout(t, waitLimit, headerTimeout/2)
			if !timeout.deadline.Equal(initial.deadline) {
				t.Errorf("server read timed out against deadline %v, want the header deadline %v", timeout.deadline, initial.deadline)
			}
			_, response := expectClosedWithin(t, conn, waitLimit)
			if response != "" {
				t.Errorf("response = %q, want none: net/http closes without a response", response)
			}

			records := waitForRejectedRecords(t, logs, terminal)
			if len(records) != 1 {
				t.Fatalf("got %d http_request_rejected records, want exactly 1: %s", len(records), logs.String())
			}
			assertRejectedRecord(t, records[0], server.RejectionHeaderReadTimeout, 0)
			requireRejectedDurationAtLeast(t, records[0], headerTimeout, 0.5)
			if records := requestRecords(t, logs); len(records) != 0 {
				t.Errorf("http_request records = %v, want none", records)
			}
		})
	}
}

// netHTTPBadRequest is the whole response that net/http writes for a request
// head it cannot parse.
const netHTTPBadRequest = "HTTP/1.1 400 Bad Request\r\nContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\n\r\n400 Bad Request"

// TestNewServerLogsTheOutcomeOfAHeaderReadTimeout checks the log against the
// client's response. net/http can detect a malformed line after the deadline,
// even when the client stalled at a line boundary.
func TestNewServerLogsTheOutcomeOfAHeaderReadTimeout(t *testing.T) {
	const headerTimeout = 200 * time.Millisecond
	for _, tc := range []struct {
		name string
		// send is written before the connection stalls.
		send string
		// wantBadRequest reports that net/http answers with a 400; otherwise it
		// closes the connection without a response.
		wantBadRequest bool
	}{
		{"request line cut inside the target", "GET /hea", true},
		{"request line cut inside the method", "GE", true},
		{"request line cut inside the version", "GET / HTTP/1.", true},
		{"request line with a lone CR", "GET / HTTP/1.1\r", true},
		{"header name cut", "GET / HTTP/1.1\r\nHost: test\r\nUser-Ag", true},
		{"header line with a lone CR", "GET / HTTP/1.1\r\nHost: test\r\nX: y\r", true},
		{"colon without a name", "GET / HTTP/1.1\r\nHost: test\r\n:", true},
		{"empty line with a lone CR", "GET / HTTP/1.1\r\nHost: test\r\n\r", true},
		{"complete request line", "GET / HTTP/1.1", false},
		{"line boundary after a malformed header", "GET /healthz HTTP/1.1\r\nHost: test\r\nX-Test: bad\x01value\r\n", true},
		{"line boundary after a header", "GET / HTTP/1.1\r\nHost: test\r\n", false},
		{"valid header line without its end", "GET / HTTP/1.1\r\nHost: test\r\nX: y", false},
		{"nothing sent", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr, logs, terminal := startRejectLogServer(t, headerTimeout, time.Minute)
			conn := dialRaw(t, addr)
			if tc.send != "" {
				if _, err := io.WriteString(conn, tc.send); err != nil {
					t.Fatalf("write: %v", err)
				}
			}
			_, response := expectClosedWithin(t, conn, 5*time.Second)
			records := waitForRejectedRecords(t, logs, terminal)
			if len(records) != 1 {
				t.Fatalf("got %d http_request_rejected records, want exactly 1: %s", len(records), logs.String())
			}
			if tc.wantBadRequest {
				if response != netHTTPBadRequest {
					t.Errorf("response = %q, want the unchanged net/http 400", response)
				}
				assertRejectedRecord(t, records[0], server.RejectionMalformedRequest, http.StatusBadRequest)
			} else {
				if response != "" {
					t.Errorf("response = %q, want none: net/http closes without a response", response)
				}
				assertRejectedRecord(t, records[0], server.RejectionHeaderReadTimeout, 0)
			}
			// The request starts with its first byte, or with the connection when
			// nothing was sent, so the record measures about the timeout.
			requireRejectedDurationAtLeast(t, records[0], headerTimeout, 0.5)
			if records := requestRecords(t, logs); len(records) != 0 {
				t.Errorf("http_request records = %v, want none", records)
			}
		})
	}
}

// TestNewServerLogsTheBadRequestAfterAHeaderTimeoutOnAKeepAliveConnection is the
// same stall after an answered request on the same connection.
func TestNewServerLogsTheBadRequestAfterAHeaderTimeoutOnAKeepAliveConnection(t *testing.T) {
	const headerTimeout = 200 * time.Millisecond
	addr, logs, terminal := startRejectLogServer(t, headerTimeout, time.Minute)
	conn := dialRaw(t, addr)
	reader := bufio.NewReader(conn)
	if _, err := io.WriteString(conn, "GET /healthz HTTP/1.1\r\nHost: test\r\n\r\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if status, _ := readResponse(t, conn, reader); status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if _, err := io.WriteString(conn, "GET /hea"); err != nil {
		t.Fatalf("write: %v", err)
	}
	rest, err := io.ReadAll(reader)
	if err != nil || string(rest) != netHTTPBadRequest {
		t.Fatalf("read = %q, %v; want the net/http 400", rest, err)
	}
	records := waitForRejectedRecords(t, logs, terminal)
	if len(records) != 1 {
		t.Fatalf("got %d http_request_rejected records, want exactly 1: %s", len(records), logs.String())
	}
	assertRejectedRecord(t, records[0], server.RejectionMalformedRequest, http.StatusBadRequest)
	if requests := requestRecords(t, logs); len(requests) != 1 {
		t.Errorf("got %d http_request records, want exactly 1 for the answered request: %s", len(requests), logs.String())
	}
}

// TestNewServerLogsOneHeaderTimeoutForAPartialLineDuringShutdown stalls a
// connection inside a malformed partial line and starts the shutdown. net/http
// sends no response during a shutdown, whatever the line is, so the log holds
// one header read timeout without a response.
func TestNewServerLogsOneHeaderTimeoutForAPartialLineDuringShutdown(t *testing.T) {
	const prefix = "GET /hea"
	const guardTimeout = 5 * time.Second
	readBlocked := make(chan struct{})
	releaseRead := make(chan struct{})
	unblockRead := sync.OnceFunc(func() { close(releaseRead) })
	defer unblockRead()
	connClosed := make(chan struct{})

	// The header deadline must outlast the test guards. Only the shutdown
	// callback releases the read on the success path.
	addr, logs, shutdown, serveDone := startRejectLogServerWithShutdown(t, time.Minute, time.Minute, func(srv *http.Server, listener net.Listener) net.Listener {
		srv.RegisterOnShutdown(unblockRead)
		connState := srv.ConnState
		srv.ConnState = func(conn net.Conn, state http.ConnState) {
			connState(conn, state)
			if state == http.StateClosed {
				close(connClosed)
			}
		}
		return shutdownHeaderListener{Listener: listener, prefixLen: len(prefix), readBlocked: readBlocked, releaseRead: releaseRead}
	})
	conn := dialRaw(t, addr)
	if err := conn.SetDeadline(time.Now().Add(guardTimeout)); err != nil {
		t.Fatalf("set client deadline: %v", err)
	}
	if _, err := io.WriteString(conn, prefix); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case <-readBlocked:
	case <-time.After(guardTimeout):
		t.Fatal("server did not request more bytes after reading the partial line")
	}
	shutdown()

	response, err := io.ReadAll(conn)
	if err != nil || len(response) != 0 {
		t.Errorf("read = %q, %v; want a silent EOF during shutdown", response, err)
	}
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("shutdown failed: %v", err)
		}
	case <-time.After(guardTimeout):
		t.Fatal("shutdown did not complete")
	}
	// The client can see EOF before ConnState finishes writing the log.
	select {
	case <-connClosed:
	case <-time.After(guardTimeout):
		t.Fatal("connection close callback did not complete")
	}
	records := rejectedRecords(t, logs)
	if len(records) != 1 {
		t.Fatalf("got %d http_request_rejected records, want exactly 1: %s", len(records), logs.String())
	}
	assertRejectedRecord(t, records[0], server.RejectionHeaderReadTimeout, 0)
}

// shutdownHeaderListener wraps the loopback connection before serve adds the
// rejection observer. Only the shutdown test uses this listener.
type shutdownHeaderListener struct {
	net.Listener
	prefixLen   int
	readBlocked chan<- struct{}
	releaseRead <-chan struct{}
}

func (l shutdownHeaderListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &shutdownHeaderConn{Conn: conn, remaining: l.prefixLen, readBlocked: l.readBlocked, releaseRead: l.releaseRead}, nil
}

type shutdownHeaderConn struct {
	net.Conn
	remaining   int
	readBlocked chan<- struct{}
	releaseRead <-chan struct{}
}

func (c *shutdownHeaderConn) Read(p []byte) (int, error) {
	if c.remaining > 0 {
		n, err := c.Conn.Read(p[:min(len(p), c.remaining)])
		c.remaining -= n
		return n, err
	}
	if c.readBlocked != nil {
		close(c.readBlocked)
		c.readBlocked = nil
		<-c.releaseRead
		// Expire the TCP deadline directly. The observer excludes past
		// deadlines it sees because net/http uses those to interrupt reads.
		if err := c.Conn.SetReadDeadline(time.Now().Add(-time.Second)); err != nil {
			return 0, err
		}
	}
	return c.Conn.Read(p)
}

// waitForRejectedRecords returns the http_request_rejected records once the
// terminal ConnState callback of the connection finished. A silent header read
// timeout is logged when the close hook runs, which can be a moment after the
// client sees the connection close. After the hook returned, the connection
// cannot log another record, so the result is complete without a timing grace.
func waitForRejectedRecords(t *testing.T, logs *syncBuffer, terminal <-chan struct{}) []map[string]any {
	t.Helper()
	waitConnTerminal(t, terminal)
	return rejectedRecords(t, logs)
}

func TestNewServerIdleKeepAliveTimeoutIsNotLogged(t *testing.T) {
	const idleTimeout = 200 * time.Millisecond
	// Measure the idle period on the server through ConnState. The time the
	// client needs to read the response and notice the close depends on
	// scheduling, so it cannot show how long the server kept the connection.
	// The recorded times are read only after closed is closed.
	var idleAt, closedAt time.Time
	closed := make(chan struct{})
	addr, logs, _, _ := startRejectLogServerWithShutdown(t, time.Minute, idleTimeout, func(srv *http.Server, listener net.Listener) net.Listener {
		productionConnState := srv.ConnState
		srv.ConnState = func(conn net.Conn, state http.ConnState) {
			at := time.Now()
			productionConnState(conn, state)
			switch state {
			case http.StateIdle:
				idleAt = at
			case http.StateClosed:
				closedAt = at
				close(closed)
			}
		}
		return listener
	})
	conn := dialRaw(t, addr)
	reader := bufio.NewReader(conn)
	if _, err := io.WriteString(conn, "GET /healthz HTTP/1.1\r\nHost: test\r\n\r\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if status, body := readResponse(t, conn, reader); status != http.StatusOK || body != healthzBody {
		t.Fatalf("healthz = %d %q", status, body)
	}
	// The connection stays open for the next request until IdleTimeout.
	if _, rest := expectClosedWithin(t, conn, 5*time.Second); rest != "" {
		t.Fatalf("the connection sent %q, want a silent close after the idle timeout", rest)
	}
	// The client can see the close before the server runs ConnState.
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not report StateClosed within 5s")
	}
	if idleAt.IsZero() {
		t.Fatal("server did not report StateIdle before StateClosed")
	}
	if elapsed := closedAt.Sub(idleAt); elapsed < idleTimeout/2 {
		t.Fatalf("server closed the idle connection after %v, want at least %v", elapsed, idleTimeout/2)
	}
	if records := rejectedRecords(t, logs); len(records) != 0 {
		t.Errorf("records = %v, want none for an idle keep-alive close", records)
	}
	if records := requestRecords(t, logs); len(records) != 1 {
		t.Errorf("got %d http_request records, want exactly 1: %s", len(records), logs.String())
	}
}

func TestNewServerLogsPartialHeadTimeoutAfterKeepAliveRequest(t *testing.T) {
	const headerTimeout = 200 * time.Millisecond
	addr, logs, terminal := startRejectLogServer(t, headerTimeout, time.Minute)
	conn := dialRaw(t, addr)
	reader := bufio.NewReader(conn)
	if _, err := io.WriteString(conn, "GET /healthz HTTP/1.1\r\nHost: test\r\n\r\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if status, _ := readResponse(t, conn, reader); status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if _, err := io.WriteString(conn, "GET /healthz HTTP/1.1\r\nHost: test\r\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if rest, err := io.ReadAll(reader); err != nil || len(rest) != 0 {
		t.Fatalf("read = %q, %v; want a silent close", rest, err)
	}
	records := waitForRejectedRecords(t, logs, terminal)
	if len(records) != 1 {
		t.Fatalf("got %d http_request_rejected records, want exactly 1: %s", len(records), logs.String())
	}
	assertRejectedRecord(t, records[0], server.RejectionHeaderReadTimeout, 0)
	if requests := requestRecords(t, logs); len(requests) != 1 {
		t.Errorf("got %d http_request records, want exactly 1 for the answered request: %s", len(requests), logs.String())
	}
}

// TestNewServerPartialHeadBufferedWithAnAnsweredRequestKeepsItsStart sends a
// complete request and the start of the next head in one write, then the rest
// of its Host header line late in the header read timeout. The server must read
// the late bytes under the header deadline it programmed when net/http started
// to wait for the head (the end of the first response), and the timeout must
// fire against that deadline. A read of the late bytes must not re-arm or
// extend it. The record measures the time since that start, not since the late
// byte.
func TestNewServerPartialHeadBufferedWithAnAnsweredRequestKeepsItsStart(t *testing.T) {
	partialHeadBufferedWithAnAnsweredRequestKeepsItsStartCase(t, nil)
}

// TestNewServerPartialHeadBufferedKeepsItsStartWithALateAbortObserver stalls
// the observer after the TCP setter installed the deadline that net/http
// programs to abort its background read. The aborted read fails before the
// observer records that deadline. The fixture must not report this failure as
// a server read timeout.
func TestNewServerPartialHeadBufferedKeepsItsStartWithALateAbortObserver(t *testing.T) {
	partialHeadBufferedWithAnAnsweredRequestKeepsItsStartCase(t, map[readDeadlinePhase]time.Duration{
		readDeadlinePhaseLater: 200 * time.Millisecond,
	})
}

func partialHeadBufferedWithAnAnsweredRequestKeepsItsStartCase(t *testing.T, pauses map[readDeadlinePhase]time.Duration) {
	t.Helper()
	const headerTimeout = 1500 * time.Millisecond
	const waitLimit = 10 * time.Second
	addr, logs, observed := startReadDeadlineServer(t, headerTimeout, readTimeout)
	for phase, pause := range pauses {
		observed.pauseObserverAfterInstall(phase, pause)
	}
	terminal := observed.terminal
	conn := dialRaw(t, addr)
	reader := bufio.NewReader(conn)
	if _, err := io.WriteString(conn, "GET /healthz HTTP/1.1\r\nHost: test\r\n\r\nGET /healthz HTTP/1.1\r\nHost: te"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if status, _ := readResponse(t, conn, reader); status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	time.Sleep(headerTimeout * 2 / 3)
	// The server programmed the header deadline of the second head before the
	// pause ended, so this is the deadline that the late bytes must not extend.
	headerDeadline := observed.currentDeadline()
	if headerDeadline.IsZero() {
		t.Fatal("server has no header read deadline programmed for the buffered head")
	}
	lateAt := time.Now()
	if _, err := io.WriteString(conn, "st\r\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if rest, err := io.ReadAll(reader); err != nil || len(rest) != 0 {
		t.Fatalf("read = %q, %v; want a silent close", rest, err)
	}
	timeout, err := observed.readTimeoutAfterClose(waitLimit)
	if err != nil {
		t.Fatal(err)
	}
	if reads := observed.readsSince(lateAt); len(reads) == 0 {
		t.Error("server did not read the late bytes")
	} else if !reads[0].deadline.Equal(headerDeadline) {
		t.Errorf("server read the late bytes under deadline %v, want the header deadline %v", reads[0].deadline, headerDeadline)
	}
	if deadlines := observed.deadlinesProgrammedSince(lateAt); len(deadlines) != 0 {
		t.Errorf("server programmed read deadlines %v after the late bytes, want none: the header deadline stays", deadlines)
	}
	if !timeout.deadline.Equal(headerDeadline) {
		t.Errorf("server read timed out against deadline %v, want the header deadline %v", timeout.deadline, headerDeadline)
	}
	if timeout.at.Before(headerDeadline) {
		t.Errorf("server read timed out %v before the header deadline", headerDeadline.Sub(timeout.at))
	}
	records := waitForRejectedRecords(t, logs, terminal)
	if len(records) != 1 {
		t.Fatalf("got %d http_request_rejected records, want exactly 1: %s", len(records), logs.String())
	}
	assertRejectedRecord(t, records[0], server.RejectionHeaderReadTimeout, 0)
	// The late bytes arrived about a third of the timeout before the close.
	requireRejectedDurationAtLeast(t, records[0], headerTimeout, 0.9)
}

func TestNewServerNormalRequestLogsNoRejection(t *testing.T) {
	addr, logs := startRequestLogServer(t)
	response := exchange(t, addr, "GET /healthz HTTP/1.1\r\nHost: test\r\nConnection: close\r\n\r\n")
	if !strings.HasPrefix(response, "HTTP/1.1 200 OK\r\n") {
		t.Fatalf("response = %q", response)
	}
	records := requestRecords(t, logs)
	if len(records) != 1 {
		t.Fatalf("got %d http_request records, want exactly 1: %s", len(records), logs.String())
	}
	assertRequestRecord(t, records[0], "GET", "/healthz", http.StatusOK, len(healthzBody))
	if records := rejectedRecords(t, logs); len(records) != 0 {
		t.Errorf("records = %v, want no rejection for a request the handler answered", records)
	}
}

// TestNewServerHandlerAnswerIsNotARejection checks that a 400 that the handler
// writes (the router rejects the request target "*") is one http_request record
// and no http_request_rejected record.
func TestNewServerHandlerAnswerIsNotARejection(t *testing.T) {
	addr, logs := startRequestLogServer(t)
	response := exchange(t, addr, "GET * HTTP/1.1\r\nHost: test\r\nConnection: close\r\n\r\n")
	if got := statusOf(t, response); got != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 from the router: %q", got, response)
	}
	records := requestRecords(t, logs)
	if len(records) != 1 {
		t.Fatalf("got %d http_request records, want exactly 1: %s", len(records), logs.String())
	}
	assertRequestRecord(t, records[0], "GET", "*", http.StatusBadRequest, 0)
	if records := rejectedRecords(t, logs); len(records) != 0 {
		t.Errorf("records = %v, want none: the handler answered", records)
	}
}

func TestNewServerKeepAliveSequenceEndingInMalformedRequestLogsEveryRequestOnce(t *testing.T) {
	const get = "GET /healthz HTTP/1.1\r\nHost: test\r\n\r\n"
	addr, logs := startRequestLogServer(t)
	response := exchange(t, addr, get+get+"GARBAGE\r\n\r\n")
	if got := strings.Count(response, "HTTP/1.1 200 OK"); got != 2 || !strings.HasSuffix(response, "400 Bad Request") {
		t.Errorf("response = %q, want two 200 responses and then the 400", response)
	}
	requests := requestRecords(t, logs)
	if len(requests) != 2 {
		t.Fatalf("got %d http_request records, want exactly 2: %s", len(requests), logs.String())
	}
	assertRequestRecord(t, requests[0], "GET", "/healthz", http.StatusOK, len(healthzBody))
	assertRequestRecord(t, requests[1], "GET", "/healthz", http.StatusOK, len(healthzBody))
	rejected := rejectedRecords(t, logs)
	if len(rejected) != 1 {
		t.Fatalf("got %d http_request_rejected records, want exactly 1: %s", len(rejected), logs.String())
	}
	assertRejectedRecord(t, rejected[0], server.RejectionMalformedRequest, http.StatusBadRequest)
}

func TestNewServerOversizedHeadAfterBodyLogsRejectionOnce(t *testing.T) {
	addr, logs := startRequestLogServer(t)
	huge := "GET /healthz HTTP/1.1\r\nHost: test\r\nX-Fill: " + strings.Repeat("a", server.MaxHeaderBytes+8192) + "\r\n\r\n"
	conn := dialRaw(t, addr)
	go func() { _, _ = io.WriteString(conn, postWithBody("hello")+huge) }()
	response := readUntilClosed(t, conn)
	if !strings.HasPrefix(response, "HTTP/1.1 405 ") || !strings.Contains(response, "HTTP/1.1 431 ") {
		t.Fatalf("response = %.200q, want a 405 and then the 431", response)
	}
	if requests := requestRecords(t, logs); len(requests) != 1 {
		t.Errorf("got %d http_request records, want exactly 1: %s", len(requests), logs.String())
	}
	rejected := rejectedRecords(t, logs)
	if len(rejected) != 1 {
		t.Fatalf("got %d http_request_rejected records, want exactly 1: %s", len(rejected), logs.String())
	}
	assertRejectedRecord(t, rejected[0], server.RejectionHeaderTooLarge, http.StatusRequestHeaderFieldsTooLarge)
}

// TestNewServerStalledBodyIsNotAHeaderReadTimeout checks that the read timeout
// of a request body, which is not a header timeout, is not logged as one.
func TestNewServerStalledBodyIsNotAHeaderReadTimeout(t *testing.T) {
	addr, logs, terminal := startShortTimeoutServer(t, 300*time.Millisecond)
	conn := dialRaw(t, addr)
	if _, err := io.WriteString(conn, "POST /healthz HTTP/1.1\r\nHost: test\r\nContent-Length: 100\r\n\r\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	expectClosedWithin(t, conn, 5*time.Second)
	waitConnTerminal(t, terminal)
	if records := rejectedRecords(t, logs); len(records) != 0 {
		t.Errorf("records = %v, want none for a stalled request body", records)
	}
}

// TestNewServerHijackedConnectionIsNeverLogged hijacks a connection and lets
// the handler's own read time out, which must not be reported as a header read
// timeout of net/http.
func TestNewServerHijackedConnectionIsNeverLogged(t *testing.T) {
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	hijacked := make(chan error, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			hijacked <- err
			return
		}
		defer conn.Close()
		// The handler owns the connection: its own read timeout, and its own
		// bytes that look like a net/http error response.
		_ = conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		_, err = conn.Read(make([]byte, 1))
		_, _ = io.WriteString(conn, "HTTP/1.1 400 Bad Request\r\nContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\n\r\n400 Bad Request")
		hijacked <- err
	})
	srv := newServer(handler, logger)
	terminal := watchConnTerminal(srv)
	listener := newTestListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, noStop, srv, listener, logger, time.Second) }()
	t.Cleanup(func() { stopServe(t, cancel, done, listener) })

	conn := dialRaw(t, listener.Addr().String())
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: test\r\n\r\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case err := <-hijacked:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("handler read error = %v, want a timeout", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not finish")
	}
	readUntilClosed(t, conn)
	// A hijacked connection reports StateHijacked, never StateClosed.
	waitConnTerminal(t, terminal)
	if records := rejectedRecords(t, logs); len(records) != 0 {
		t.Errorf("records = %v, want none for a hijacked connection", records)
	}
}

func TestNewServerSetsConnState(t *testing.T) {
	if srv := newServer(http.NotFoundHandler(), newTestLogger()); srv.ConnState == nil {
		t.Error("ConnState is nil; a hijacked connection would be reported as a header read timeout and no rejection would be logged after a handler response")
	}
}
