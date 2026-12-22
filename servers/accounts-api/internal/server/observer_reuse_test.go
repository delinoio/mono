// SPDX-License-Identifier: FSL-1.1-ALv2

package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// dialObserved connects to addr with a bounded deadline and closes the
// connection when the test ends.
func dialObserved(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	// A generous bound that only fires when a test is already failing.
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	return conn
}

// TestObserverKeepsObservingWhenOnlyTheCloseFlagIsSet sends a first request
// whose parsed Close flag is true although net/http keeps the connection, and
// then a request that net/http rejects with 417. ReadRequest sets the flag
// from every Connection header value, but net/http decides the reuse of an
// HTTP/1.0 connection from the first value only, so the flag alone must not
// stop the observer: the 417 still gets exactly one http_request record.
func TestObserverKeepsObservingWhenOnlyTheCloseFlagIsSet(t *testing.T) {
	const (
		first = "GET /first HTTP/1.0\r\nHost: t\r\nConnection: keep-alive\r\nConnection: close\r\n\r\n"
		pony  = "GET /missing HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
	)
	addr, logs := serveObserved(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	conn := dialObserved(t, addr)
	if _, err := io.WriteString(conn, first); err != nil {
		t.Fatalf("write first request: %v", err)
	}
	// Wait for the first response before the next request, so that the
	// second one reuses an open connection and is not pipelined.
	head := readResponseHead(t, conn)
	if !strings.Contains(head, " 200 ") || !strings.Contains(strings.ToLower(head), "connection: keep-alive") {
		t.Fatalf("first response = %q, want a 200 that keeps the connection alive", head)
	}
	if _, err := io.WriteString(conn, pony); err != nil {
		t.Fatalf("write second request: %v", err)
	}
	rest := string(readUntilServerClose(t, conn))
	if !strings.Contains(rest, "HTTP/1.1 417 ") || !strings.Contains(rest, "Connection: close") {
		t.Fatalf("second response = %q, want 417 with Connection: close", rest)
	}

	records := methodRecords(t, logs)
	if len(records) != 2 {
		t.Fatalf("http_request records = %+v, want 2: %s", records, logs.String())
	}
	if got := records[0]; got.Method != "GET" || got.Path != "/first" || got.Status != 200 {
		t.Errorf("record 0 = %+v, want GET /first 200", got)
	}
	if got := records[1]; got.Method != "GET" || got.Path != "/missing" || got.Status != 417 || got.Bytes != 0 {
		t.Errorf("record 1 = %+v, want GET /missing 417 with 0 bytes", got)
	}
	if n := countRecords(logs, "http_request_rejected"); n != 0 {
		t.Errorf("http_request_rejected records = %d, want 0: %s", n, logs.String())
	}
}

// headReadTimeout bounds how long the fixture waits for the request bytes that
// it has to deliver to the observer. It only expires when a test is already
// failing or when a control withholds the bytes on purpose.
const headReadTimeout = 5 * time.Second

// headAccumulator wraps the connections that a listener accepts, below the
// observer, so that the first read of a connection returns every byte of the
// pipelined request heads that the fixture sends. A TCP read can return any
// prefix of what the client wrote, and net/http reads one more byte only while
// a handler runs. Without the accumulation the observer may not have queued
// the second head when the first response is written, and the outcome of a
// test depends on the read boundaries of the machine.
//
// The accumulator reads exactly want bytes with a deadline, hands them out in
// the first reads and passes every later read through unchanged. When the
// bytes do not arrive in time it fails the first read with a setup error that
// the test reads through requireComplete: the handler goroutine cannot fail
// the test itself.
type headAccumulator struct {
	want    int
	timeout time.Duration
	// split optionally cuts the underlying reads below the accumulator, to prove
	// that the accumulation does not depend on how the kernel splits the bytes.
	split *firstReadSplit

	mu  sync.Mutex
	err error
}

func newHeadAccumulator(want int, timeout time.Duration) *headAccumulator {
	return &headAccumulator{want: want, timeout: timeout}
}

// wrap accumulates the first read of every connection that listener accepts.
func (a *headAccumulator) wrap(listener net.Listener) net.Listener {
	if a.split != nil {
		listener = a.split.wrap(listener)
	}
	return accumulatingListener{Listener: listener, owner: a}
}

func (a *headAccumulator) setupError() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.err
}

func (a *headAccumulator) fail(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err == nil {
		a.err = err
	}
}

// requireComplete fails the test when the connection did not deliver the whole
// fixture to the accumulator within its timeout.
func (a *headAccumulator) requireComplete(t *testing.T) {
	t.Helper()
	if err := a.setupError(); err != nil {
		t.Fatalf("fixture setup: %v", err)
	}
}

type accumulatingListener struct {
	net.Listener
	owner *headAccumulator
}

func (l accumulatingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &accumulatingConn{Conn: conn, owner: l.owner}, nil
}

type accumulatingConn struct {
	net.Conn
	owner *headAccumulator

	mu sync.Mutex
	// filled is set once the first read accumulated the fixture.
	filled bool
	// pending holds the accumulated bytes that no read has returned yet.
	pending []byte
}

func (c *accumulatingConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.filled {
		c.filled = true
		pending, err := c.accumulate()
		if err != nil {
			c.owner.fail(err)
			return 0, err
		}
		c.pending = pending
	}
	if len(c.pending) > 0 {
		n := copy(p, c.pending)
		c.pending = c.pending[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}

// accumulate reads exactly the fixture bytes from the underlying connection
// within the owner's timeout.
func (c *accumulatingConn) accumulate() ([]byte, error) {
	buf := make([]byte, c.owner.want)
	_ = c.Conn.SetReadDeadline(time.Now().Add(c.owner.timeout))
	// Clear the deadline for the reads that follow. net/http sets its own
	// deadlines through the observed connection above this one.
	defer func() { _ = c.Conn.SetReadDeadline(time.Time{}) }()
	got := 0
	for got < len(buf) {
		n, err := c.Conn.Read(buf[got:])
		got += n
		if err != nil && got < len(buf) {
			// The error is deliberately not a net.Error: the observer would
			// count a timeout as a header read timeout.
			return nil, fmt.Errorf("read %d of %d request bytes within %s: %v", got, len(buf), c.owner.timeout, err)
		}
	}
	return buf, nil
}

// firstReadSplit wraps the connections that a listener accepts so that the
// first read of a connection returns at most firstChunk bytes. The client waits
// for firstRead before it writes the rest, so the bytes after the first chunk
// are a later chunk on every machine.
type firstReadSplit struct {
	firstChunk int
	firstRead  chan struct{}
	once       sync.Once
}

func newFirstReadSplit(firstChunk int) *firstReadSplit {
	return &firstReadSplit{firstChunk: firstChunk, firstRead: make(chan struct{})}
}

func (s *firstReadSplit) wrap(listener net.Listener) net.Listener {
	return splitListener{Listener: listener, owner: s}
}

// waitFirstRead blocks until the first read of a connection returned.
func (s *firstReadSplit) waitFirstRead(t *testing.T) {
	t.Helper()
	select {
	case <-s.firstRead:
	case <-time.After(headReadTimeout):
		t.Fatal("the server did not read the first chunk of the request in time")
	}
}

type splitListener struct {
	net.Listener
	owner *firstReadSplit
}

func (l splitListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &splitConn{Conn: conn, owner: l.owner}, nil
}

type splitConn struct {
	net.Conn
	owner *firstReadSplit
	// first is only touched by the goroutine that reads the connection.
	first bool
}

func (c *splitConn) Read(p []byte) (int, error) {
	if c.first {
		return c.Conn.Read(p)
	}
	c.first = true
	if len(p) > c.owner.firstChunk {
		p = p[:c.owner.firstChunk]
	}
	n, err := c.Conn.Read(p)
	c.owner.once.Do(func() { close(c.owner.firstRead) })
	return n, err
}

// writeRequest writes request to conn. A positive splitAt writes the request
// in two writes, and the second one waits until the server read the first
// chunk below the accumulator, so that the second head is a later chunk.
func writeRequest(t *testing.T, conn net.Conn, request string, splitAt int, split *firstReadSplit) {
	t.Helper()
	if splitAt <= 0 {
		if _, err := io.WriteString(conn, request); err != nil {
			t.Fatalf("write: %v", err)
		}
		return
	}
	if _, err := io.WriteString(conn, request[:splitAt]); err != nil {
		t.Fatalf("write first head: %v", err)
	}
	split.waitFirstRead(t)
	if _, err := io.WriteString(conn, request[splitAt:]); err != nil {
		t.Fatalf("write second head: %v", err)
	}
}

// TestHeadAccumulatorMergesChunksIntoTheFirstRead forces the underlying read to
// return the first head alone and the second head in a later chunk. The first
// read above the accumulator must still return both heads, and the reads after
// it must pass through.
func TestHeadAccumulatorMergesChunksIntoTheFirstRead(t *testing.T) {
	const (
		probe = "GET /probe HTTP/1.1\r\nHost: t\r\n\r\n"
		bad   = "GET /bad HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
		tail  = "later bytes"
	)
	split := newFirstReadSplit(len(probe))
	acc := newHeadAccumulator(len(probe)+len(bad), headReadTimeout)
	acc.split = split
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()
	wrapped := acc.wrap(listener)
	client := dialObserved(t, listener.Addr().String())
	server, err := wrapped.Accept()
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	defer server.Close()

	type readResult struct {
		data []byte
		err  error
	}
	first := make(chan readResult, 1)
	go func() {
		buf := make([]byte, connReadBufferBytes)
		n, err := server.Read(buf)
		first <- readResult{buf[:n], err}
	}()
	writeRequest(t, client, probe+bad, len(probe), split)
	select {
	case got := <-first:
		if got.err != nil {
			t.Fatalf("first read: %v", got.err)
		}
		if string(got.data) != probe+bad {
			t.Fatalf("first read = %q, want both heads %q", got.data, probe+bad)
		}
	case <-time.After(headReadTimeout):
		t.Fatal("the first read did not return in time")
	}
	acc.requireComplete(t)

	if _, err := io.WriteString(client, tail); err != nil {
		t.Fatalf("write tail: %v", err)
	}
	buf := make([]byte, connReadBufferBytes)
	n, err := server.Read(buf)
	if err != nil || string(buf[:n]) != tail {
		t.Fatalf("read after the first = %q, %v, want %q passed through", buf[:n], err, tail)
	}
}

// TestHeadGateReportsAWithheldSecondHead is the negative control of the
// accumulation: when the client withholds the second head, the accumulator must
// report within its timeout that the connection never read it instead of
// passing silently.
func TestHeadGateReportsAWithheldSecondHead(t *testing.T) {
	const (
		first  = "GET /a HTTP/1.1\r\nHost: t\r\nConnection: close\r\n\r\n"
		second = "GET /b HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
	)
	// The wait is short because the missing bytes never arrive.
	acc := newHeadAccumulator(len(first)+len(second), 100*time.Millisecond)
	var handled atomic.Bool
	addr, _ := serveObservedOn(t, func(w http.ResponseWriter, r *http.Request) {
		handled.Store(true)
		w.WriteHeader(http.StatusOK)
	}, nil, acc.wrap)
	conn := dialObserved(t, addr)
	if _, err := io.WriteString(conn, first); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = readUntilServerClose(t, conn)
	err := acc.setupError()
	if err == nil {
		t.Fatal("the accumulator released the first read without the second head")
	}
	if want := fmt.Sprintf("read %d of %d request bytes", len(first), len(first)+len(second)); !strings.Contains(err.Error(), want) {
		t.Errorf("setup error = %q, want it to contain %q", err, want)
	}
	if handled.Load() {
		t.Error("the handler ran although the fixture was incomplete")
	}
}

// TestObserverLogsNoRejectionBehindARealClose pipelines a request with an
// unsupported Expect header behind a request that really closes the
// connection. net/http reads nothing after the close, so the second request
// is never answered and must produce no record of its own. The fixture
// accumulates both heads into the first read, so the observer has queued the
// second head before the first handler runs and the close cannot win a race
// against the read of the second head. The split case makes the underlying
// connection return the heads in separate chunks.
func TestObserverLogsNoRejectionBehindARealClose(t *testing.T) {
	const (
		first   = "GET /a HTTP/1.1\r\nHost: t\r\nConnection: close\r\n\r\n"
		request = first + "GET /b HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
	)
	for _, tc := range []struct {
		name    string
		splitAt int
	}{
		{"both heads in one write", 0},
		{"heads in separate chunks", len(first)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			acc := newHeadAccumulator(len(request), headReadTimeout)
			var split *firstReadSplit
			if tc.splitAt > 0 {
				split = newFirstReadSplit(tc.splitAt)
				acc.split = split
			}
			addr, logs := serveObservedOn(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			}, nil, acc.wrap)
			conn := dialObserved(t, addr)
			writeRequest(t, conn, request, tc.splitAt, split)
			response := string(readUntilServerClose(t, conn))
			acc.requireComplete(t)
			if !strings.Contains(response, "HTTP/1.1 200 ") || strings.Contains(response, " 417 ") {
				t.Fatalf("response = %q, want only a 200", response)
			}
			records := methodRecords(t, logs)
			if len(records) != 1 || records[0].Path != "/a" || records[0].Status != 200 {
				t.Fatalf("http_request records = %+v, want only GET /a 200: %s", records, logs.String())
			}
			if n := countRecords(logs, "http_request_rejected"); n != 0 {
				t.Errorf("http_request_rejected records = %d, want 0: %s", n, logs.String())
			}
		})
	}
}

// readResponseHead reads one response head and its empty body from conn. The
// test handlers write an empty body, so the head ends the response.
func readResponseHead(t *testing.T, conn net.Conn) string {
	t.Helper()
	var head []byte
	buf := make([]byte, 1)
	for !strings.HasSuffix(string(head), "\r\n\r\n") {
		if _, err := conn.Read(buf); err != nil {
			t.Fatalf("read response head: %v after %q", err, head)
		}
		head = append(head, buf[0])
	}
	return string(head)
}

type methodRecord struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Status int    `json:"status"`
	Bytes  int64  `json:"bytes"`
}

// methodRecords returns the http_request records in logs, with their method,
// in log order.
func methodRecords(t *testing.T, logs *lockedBuffer) []methodRecord {
	t.Helper()
	var records []methodRecord
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var entry struct {
			Msg string `json:"msg"`
			methodRecord
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q is not JSON: %v", line, err)
		}
		if entry.Msg == "http_request" {
			records = append(records, entry.methodRecord)
		}
	}
	return records
}
