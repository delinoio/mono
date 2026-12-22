// SPDX-License-Identifier: FSL-1.1-ALv2

package server

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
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
	addr, logs, closed := serveObserved(t, func(w http.ResponseWriter, r *http.Request) {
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
	// net/http closes the socket before it runs the close hook, which can still
	// log a rejection. The count below is exact, so wait for the hook.
	closed.wait(t)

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

// headReadTimeout bounds how long a gated handler waits for the request bytes
// that the connection has to read. It only expires when a test is already
// failing or when a control withholds the bytes on purpose.
const headReadTimeout = 5 * time.Second

// readCounter counts the bytes that net/http reads from the accepted sockets.
// It sits below ObserveListener, so it sees what the kernel handed to the
// server and not what the observer or the HTTP parser consumed. A client write
// does not prove that the server read those bytes: the close of the first
// response can race the read of the second head.
type readCounter struct {
	mu      sync.Mutex
	n       int
	changed chan struct{}
}

func newReadCounter() *readCounter {
	return &readCounter{changed: make(chan struct{})}
}

func (c *readCounter) add(n int) {
	c.mu.Lock()
	c.n += n
	close(c.changed)
	c.changed = make(chan struct{})
	c.mu.Unlock()
}

// await blocks until the connections have read at least want bytes and reports
// whether they did before timeout.
func (c *readCounter) await(want int, timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		c.mu.Lock()
		reached, changed := c.n >= want, c.changed
		c.mu.Unlock()
		if reached {
			return true
		}
		select {
		case <-changed:
		case <-timer.C:
			return false
		}
	}
}

// wrap counts the reads of every connection that listener accepts.
func (c *readCounter) wrap(listener net.Listener) net.Listener {
	return countingListener{Listener: listener, counter: c}
}

type countingListener struct {
	net.Listener
	counter *readCounter
}

func (l countingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return countingConn{Conn: conn, counter: l.counter}, nil
}

type countingConn struct {
	net.Conn
	counter *readCounter
}

func (c countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.counter.add(n)
	}
	return n, err
}

// firstReadListener wraps the connections that a listener accepts so that the
// first read of each connection returns want bytes, as far as the connection
// delivers them, regardless of how TCP splits them into segments.
type firstReadListener struct {
	net.Listener
	want int
}

func (l firstReadListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &firstReadConn{Conn: conn, want: l.want}, nil
}

type firstReadConn struct {
	net.Conn
	want int
	mu   sync.Mutex
	// started is set by the first read. pending holds the bytes of that read
	// that did not fit the caller's buffer.
	started bool
	pending []byte
}

func (c *firstReadConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.started {
		c.started = true
		// Read until want bytes arrived. An error ends the wait early: the
		// bytes read so far are returned and the next read reports the error
		// again, as the connection does for a closed or timed-out socket.
		buf := make([]byte, c.want)
		got := 0
		var readErr error
		for got < c.want && readErr == nil {
			var n int
			n, readErr = c.Conn.Read(buf[got:])
			got += n
		}
		if got == 0 {
			return 0, readErr
		}
		c.pending = buf[:got]
	}
	if len(c.pending) > 0 {
		n := copy(p, c.pending)
		c.pending = c.pending[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}

// headGate holds the response of the first request until the connection has
// read every byte of the pipelined requests, so that the server cannot close
// the connection before it has seen the second head.
type headGate struct {
	counter *readCounter
	want    int
	timeout time.Duration
	// missed is set when the bytes did not arrive before the timeout. The
	// handler goroutine cannot fail the test, so the test checks it after the
	// response.
	mu     sync.Mutex
	missed bool
}

func newHeadGate(want int, timeout time.Duration) *headGate {
	return &headGate{counter: newReadCounter(), want: want, timeout: timeout}
}

// wrap counts the reads of every connection that listener accepts, like
// counter.wrap, and makes the first read of each connection return all want
// bytes of the pipelined heads. A client write does not fix the boundaries of
// the server reads: TCP may hand the two heads over in two reads, and then
// net/http, which reads one byte in the background while the handler runs,
// never reads the second head before the gated handler gives up waiting for
// it. The control TestHeadGateReportsAWithheldSecondHead uses counter.wrap
// because it withholds the second head on purpose.
func (g *headGate) wrap(listener net.Listener) net.Listener {
	return g.counter.wrap(firstReadListener{Listener: listener, want: g.want})
}

// hold blocks the calling handler until the connection read the whole request.
func (g *headGate) hold() {
	if !g.counter.await(g.want, g.timeout) {
		g.mu.Lock()
		g.missed = true
		g.mu.Unlock()
	}
}

func (g *headGate) wasMissed() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.missed
}

// requireReleasedAfterRead fails the test when the gate released a handler
// before the connection read both heads.
func (g *headGate) requireReleasedAfterRead(t *testing.T) {
	t.Helper()
	if g.wasMissed() {
		t.Fatalf("the first response was released before the connection read all %d request bytes", g.want)
	}
}

// TestHeadGateReportsAWithheldSecondHead is the negative control of the
// closing tests below: when the client withholds the second head, the gate
// must report that the connection never read it instead of passing silently.
func TestHeadGateReportsAWithheldSecondHead(t *testing.T) {
	const (
		first  = "GET /a HTTP/1.1\r\nHost: t\r\nConnection: close\r\n\r\n"
		second = "GET /b HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
	)
	// The wait is short because the missing bytes never arrive.
	gate := newHeadGate(len(first)+len(second), 100*time.Millisecond)
	addr, _, _ := serveObservedOn(t, func(w http.ResponseWriter, r *http.Request) {
		gate.hold()
		w.WriteHeader(http.StatusOK)
	}, nil, gate.counter.wrap)
	conn := dialObserved(t, addr)
	if _, err := io.WriteString(conn, first); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = readUntilServerClose(t, conn)
	if !gate.wasMissed() {
		t.Fatal("the gate released the first response without the second head")
	}
}

// TestFirstReadConnCoalescesTheFirstRead shows that the first read returns
// every requested byte although the connection delivers them in pieces, and
// that the reads after it continue the stream.
func TestFirstReadConnCoalescesTheFirstRead(t *testing.T) {
	const data = "0123456789abcdefghij"
	for _, tc := range []struct {
		name   string
		reader io.Reader
		bufLen int
		want   int
	}{
		{"split pieces", io.MultiReader(strings.NewReader(data[:3]), strings.NewReader(data[3:11]), strings.NewReader(data[11:])), 4096, len(data)},
		{"one piece", strings.NewReader(data), 4096, len(data)},
		{"smaller buffer", io.MultiReader(strings.NewReader(data[:5]), strings.NewReader(data[5:])), 8, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &firstReadConn{Conn: readerConn{reader: tc.reader}, want: len(data)}
			buf := make([]byte, tc.bufLen)
			n, err := conn.Read(buf)
			if err != nil || n != tc.want || string(buf[:n]) != data[:tc.want] {
				t.Fatalf("first read = %q, %v; want %q", buf[:n], err, data[:tc.want])
			}
			rest, err := io.ReadAll(conn)
			if err != nil || string(buf[:n])+string(rest) != data {
				t.Fatalf("stream after the first read = %q + %q, %v; want %q", buf[:n], rest, err, data)
			}
		})
	}
}

// splitListener caps the bytes that each read of the connections returns, so
// that a test forces the split of pipelined heads that TCP may produce.
type splitListener struct {
	net.Listener
	limit int
}

func (l splitListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return splitConn{Conn: conn, limit: l.limit}, nil
}

type splitConn struct {
	net.Conn
	limit int
}

func (c splitConn) Read(p []byte) (int, error) {
	if len(p) > c.limit {
		p = p[:c.limit]
	}
	return c.Conn.Read(p)
}

// TestObserverLogsNoRejectionBehindARealClose pipelines a request with an
// unsupported Expect header behind a request that really closes the
// connection. net/http reads nothing after the close, so the second request
// is never answered and must produce no record of its own. The first handler
// waits until the connection has read both heads, so the close cannot win a
// race against the read of the second head, and the first read of the
// connection returns both heads, so the wait does not depend on how TCP
// splits them. The second case forces a split at the head boundary below that
// read to prove it.
func TestObserverLogsNoRejectionBehindARealClose(t *testing.T) {
	const (
		firstHead = "GET /a HTTP/1.1\r\nHost: t\r\nConnection: close\r\n\r\n"
		request   = firstHead + "GET /b HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
	)
	for _, tc := range []struct {
		name string
		// below wraps the accepted connections under the gate, or is nil.
		below func(net.Listener) net.Listener
	}{
		{"as TCP delivers the heads", nil},
		{"reads split at the head boundary", func(l net.Listener) net.Listener {
			return splitListener{Listener: l, limit: len(firstHead)}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkNoRejectionBehindARealClose(t, request, tc.below)
		})
	}
}

func checkNoRejectionBehindARealClose(t *testing.T, request string, below func(net.Listener) net.Listener) {
	t.Helper()
	gate := newHeadGate(len(request), headReadTimeout)
	addr, logs, closed := serveObservedOn(t, func(w http.ResponseWriter, r *http.Request) {
		gate.hold()
		w.WriteHeader(http.StatusOK)
	}, nil, func(l net.Listener) net.Listener {
		if below != nil {
			l = below(l)
		}
		return gate.wrap(l)
	})
	conn := dialObserved(t, addr)
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatalf("write: %v", err)
	}
	response := string(readUntilServerClose(t, conn))
	gate.requireReleasedAfterRead(t)
	if !strings.Contains(response, "HTTP/1.1 200 ") || strings.Contains(response, " 417 ") {
		t.Fatalf("response = %q, want only a 200", response)
	}
	// net/http closes the socket before it runs the close hook, which can still
	// log a rejection. The count below is exact, so wait for the hook.
	closed.wait(t)
	records := methodRecords(t, logs)
	if len(records) != 1 || records[0].Path != "/a" || records[0].Status != 200 {
		t.Fatalf("http_request records = %+v, want only GET /a 200: %s", records, logs.String())
	}
	if n := countRecords(logs, "http_request_rejected"); n != 0 {
		t.Errorf("http_request_rejected records = %d, want 0: %s", n, logs.String())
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
