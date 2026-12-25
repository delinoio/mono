// SPDX-License-Identifier: FSL-1.1-ALv2

package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/rand"
	"net"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

type pendingSummary struct {
	method       string
	path         string
	expectFailed bool
}

func newTestObserver() (*connObserver, *bytes.Buffer) {
	var logs bytes.Buffer
	return newConnObserver(slog.New(slog.NewJSONHandler(&logs, nil))), &logs
}

func summarize(o *connObserver) []pendingSummary {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []pendingSummary
	for _, p := range o.pending {
		out = append(out, pendingSummary{p.method, p.path, p.expectFailed})
	}
	return out
}

func TestObserverParsesRequestSequences(t *testing.T) {
	get := func(path string) string { return "GET " + path + " HTTP/1.1\r\nHost: t\r\n\r\n" }
	post := func(path string) string {
		return "POST " + path + " HTTP/1.1\r\nHost: t\r\nContent-Length: 0\r\n\r\n"
	}
	const mixedLineEndings = "\n\r\r\n"
	for _, tc := range []struct {
		name   string
		stream string
		want   []pendingSummary
	}{
		{"two gets", get("/a") + get("/b"), []pendingSummary{{"GET", "/a", false}, {"GET", "/b", false}}},
		{"bare LF line ends", "GET /a HTTP/1.1\nHost: t\n\n" + get("/b"), []pendingSummary{{"GET", "/a", false}, {"GET", "/b", false}}},
		{"options star", "OPTIONS * HTTP/1.1\r\nHost: t\r\n\r\n", []pendingSummary{{"OPTIONS", "*", false}}},
		{"absolute form", "GET http://t/abs?q=1 HTTP/1.1\r\nHost: t\r\n\r\n", []pendingSummary{{"GET", "/abs", false}}},
		{
			"content-length body is skipped",
			"POST /a HTTP/1.1\r\nHost: t\r\nContent-Length: 11\r\n\r\nGET /x HTTP" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}, {"GET", "/b", false}},
		},
		{
			"chunked body with extension and trailer is skipped",
			"POST /a HTTP/1.1\r\nHost: t\r\nTransfer-Encoding: chunked\r\n\r\n3;ext=1\r\nabc\r\n0A\r\n0123456789\r\n0\r\nX-Trailer: v\r\n\r\n" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}, {"GET", "/b", false}},
		},
		{
			"chunked body without trailer is skipped",
			"POST /a HTTP/1.1\r\nHost: t\r\nTransfer-Encoding: chunked\r\n\r\n1\r\nz\r\n0\r\n\r\n" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}, {"GET", "/b", false}},
		},
		{
			"unsupported expectation stops parsing",
			get("/a") + "GET /b HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n" + get("/c"),
			[]pendingSummary{{"GET", "/a", false}, {"GET", "/b", true}},
		},
		{
			"100-continue is supported",
			"POST /a HTTP/1.1\r\nHost: t\r\nExpect: 100-continue\r\nContent-Length: 2\r\n\r\nhi" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}, {"GET", "/b", false}},
		},
		{
			"connection close flag alone does not end the stream",
			"GET /a HTTP/1.1\r\nHost: t\r\nConnection: close\r\n\r\n" + get("/b"),
			[]pendingSummary{{"GET", "/a", false}, {"GET", "/b", false}},
		},
		{"malformed request line stops parsing", get("/a") + "NOT A REQUEST\r\n\r\n" + get("/b"), []pendingSummary{{"GET", "/a", false}}},
		{"leading empty line stops parsing", "\r\n" + get("/a"), nil},
		{
			"leading CRLF after a POST is skipped",
			post("/a") + "\r\n" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}, {"GET", "/b", false}},
		},
		{
			"four mixed CR and LF bytes after a POST are skipped",
			post("/a") + mixedLineEndings + get("/b"),
			[]pendingSummary{{"POST", "/a", false}, {"GET", "/b", false}},
		},
		{
			"four mixed CR and LF bytes after a GET stop parsing",
			get("/a") + mixedLineEndings + get("/b"),
			[]pendingSummary{{"GET", "/a", false}},
		},
		{
			"each POST allows its own four leading bytes",
			post("/a") + "\r\n\r\n" + post("/b") + "\n\n\n\n" + get("/c"),
			[]pendingSummary{{"POST", "/a", false}, {"POST", "/b", false}, {"GET", "/c", false}},
		},
		{
			"five leading CR and LF bytes after a POST stop parsing",
			post("/a") + "\r\n\r\n\n" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}},
		},
		{
			"leading CRLF after a POST with a body is skipped",
			"POST /a HTTP/1.1\r\nHost: t\r\nContent-Length: 2\r\n\r\nhi\r\n" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}, {"GET", "/b", false}},
		},
		{
			"leading CRLF after a GET stops parsing",
			get("/a") + "\r\n" + get("/b"),
			[]pendingSummary{{"GET", "/a", false}},
		},
		{
			"leading CRLF after a POST then an unsupported expectation is queued",
			post("/a") + "\r\n" + "GET /b HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n" + get("/c"),
			[]pendingSummary{{"POST", "/a", false}, {"GET", "/b", true}},
		},
		{
			"invalid chunk size stops parsing",
			"POST /a HTTP/1.1\r\nHost: t\r\nTransfer-Encoding: chunked\r\n\r\nzz\r\nabc\r\n0\r\n\r\n" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}},
		},
		{
			"bare LF chunk size stops parsing",
			"POST /a HTTP/1.1\r\nHost: t\r\nTransfer-Encoding: chunked\r\n\r\n3\nabc\r\n0\r\n\r\n" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}},
		},
		{
			"CR before the chunk-size terminator stops parsing",
			"POST /a HTTP/1.1\r\nHost: t\r\nTransfer-Encoding: chunked\r\n\r\n3\r\r\nabc\r\n0\r\n\r\n" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}},
		},
		{
			"bare LF last-chunk size stops parsing",
			"POST /a HTTP/1.1\r\nHost: t\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n0\n\r\n" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}},
		},
		{
			"CR inside a chunk size line stops parsing",
			"POST /a HTTP/1.1\r\nHost: t\r\nTransfer-Encoding: chunked\r\n\r\n3\r;x\r\nabc\r\n0\r\n\r\n" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}},
		},
		{
			"chunk size with trailing space and tab is skipped",
			"POST /a HTTP/1.1\r\nHost: t\r\nTransfer-Encoding: chunked\r\n\r\n3 \r\nabc\r\n3\t\r\nabc\r\n0 \t\r\n\r\n" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}, {"GET", "/b", false}},
		},
		{
			"chunk size with extension and trailing whitespace is skipped",
			"POST /a HTTP/1.1\r\nHost: t\r\nTransfer-Encoding: chunked\r\n\r\n3;e=1 \r\nabc\r\n0;e=2\r\n\r\n" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}, {"GET", "/b", false}},
		},
		{
			"missing CRLF after chunk data stops parsing",
			"POST /a HTTP/1.1\r\nHost: t\r\nTransfer-Encoding: chunked\r\n\r\n1\r\nzXX0\r\n\r\n" + get("/b"),
			[]pendingSummary{{"POST", "/a", false}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			whole, _ := newTestObserver()
			whole.feed([]byte(tc.stream))
			if got := summarize(whole); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("whole stream: pending = %v, want %v", got, tc.want)
			}

			// The result must not depend on how the stream is split into reads.
			bytewise, _ := newTestObserver()
			for i := 0; i < len(tc.stream); i++ {
				bytewise.feed([]byte{tc.stream[i]})
			}
			if got := summarize(bytewise); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("byte by byte: pending = %v, want %v", got, tc.want)
			}

			rng := rand.New(rand.NewSource(1))
			for range 50 {
				split, _ := newTestObserver()
				rest := []byte(tc.stream)
				for len(rest) > 0 {
					n := 1 + rng.Intn(len(rest))
					split.feed(rest[:n])
					rest = rest[n:]
				}
				if got := summarize(split); !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("random split: pending = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestObserverBoundsHeadSize(t *testing.T) {
	o, _ := newTestObserver()
	o.feed([]byte("GET /a HTTP/1.1\r\nHost: t\r\n"))
	// A header section larger than net/http accepts, fed in small reads.
	chunk := []byte("X-Fill: " + strings.Repeat("a", 1000) + "\r\n")
	for i := 0; i < (maxObservedHeadBytes/len(chunk))+5; i++ {
		o.feed(chunk)
		o.mu.Lock()
		size := cap(o.head)
		o.mu.Unlock()
		// append may over-allocate, but never past twice the limit.
		if size > 2*maxObservedHeadBytes {
			t.Fatalf("head buffer capacity %d exceeds twice the limit %d", size, maxObservedHeadBytes)
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.phase != phaseStopped || o.head != nil {
		t.Errorf("phase = %v, head retained = %v, want a stopped observer holding no head", o.phase, o.head != nil)
	}
}

func TestObserverAcceptsHeadAtTheNetHTTPLimit(t *testing.T) {
	o, _ := newTestObserver()
	prefix := "GET /big HTTP/1.1\r\nHost: t\r\nX-Fill: "
	suffix := "\r\n\r\n"
	fill := strings.Repeat("a", maxObservedHeadBytes-len(prefix)-len(suffix))
	o.feed([]byte(prefix + fill + suffix))
	if got := summarize(o); len(got) != 1 || got[0].path != "/big" {
		t.Errorf("pending = %v, want the head of exactly the limit to be observed", got)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if cap(o.head) > retainedHeadCap {
		t.Errorf("head capacity %d retained after the request, want at most %d", cap(o.head), retainedHeadCap)
	}
}

// headOfSize returns a request head of exactly size bytes: one long X-Fill
// header, the shape that net/http accounts for byte by byte.
func headOfSize(path string, size int, extra string) string {
	prefix := "GET " + path + " HTTP/1.1\r\nHost: t\r\n" + extra + "X-Fill: "
	suffix := "\r\n\r\n"
	return prefix + strings.Repeat("a", size-len(prefix)-len(suffix)) + suffix
}

func TestObserverBoundsFollowUpHeadSize(t *testing.T) {
	const (
		first     = "GET /first HTTP/1.1\r\nHost: t\r\n\r\n"
		followUp  = "/follow"
		wantLimit = maxObservedFollowUpHeadBytes
	)
	t.Run("a follow-up head of exactly the limit is observed", func(t *testing.T) {
		o, _ := newTestObserver()
		o.feed([]byte(first))
		o.feed([]byte(headOfSize(followUp, wantLimit, "")))
		if got := summarize(o); len(got) != 2 || got[1].path != followUp {
			t.Errorf("pending = %v, want the follow-up head of exactly the limit to be observed after the first request", got)
		}
	})
	t.Run("one byte more stops the observer", func(t *testing.T) {
		o, _ := newTestObserver()
		o.feed([]byte(first))
		o.feed([]byte(headOfSize(followUp, wantLimit+1, "")))
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.phase != phaseStopped || len(o.pending) != 1 {
			t.Errorf("phase = %v, pending = %d, want a stopped observer with only the first request queued", o.phase, len(o.pending))
		}
	})
	t.Run("the first head keeps the lower limit", func(t *testing.T) {
		o, _ := newTestObserver()
		o.feed([]byte(headOfSize("/big", maxObservedHeadBytes+1, "")))
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.phase != phaseStopped {
			t.Errorf("phase = %v, want the first head of one byte over maxObservedHeadBytes to stop the observer", o.phase)
		}
	})
}

func TestObserverBoundsPendingRequests(t *testing.T) {
	o, _ := newTestObserver()
	request := []byte("GET / HTTP/1.1\r\nHost: t\r\n\r\n")
	for range maxPendingRequests + 10 {
		o.feed(request)
	}
	if got := len(summarize(o)); got != maxPendingRequests {
		t.Errorf("pending = %d, want the cap %d", got, maxPendingRequests)
	}
}

func TestObserverBoundsChunkedScratch(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"chunk size line", strings.Repeat("1", maxChunkLineBytes+10)},
		{"trailer", "0\r\n" + strings.Repeat("X: y\r\n", maxTrailerBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, _ := newTestObserver()
			o.feed([]byte("POST /a HTTP/1.1\r\nHost: t\r\nTransfer-Encoding: chunked\r\n\r\n"))
			for i := 0; i < len(tc.body); i += 100 {
				o.feed([]byte(tc.body[i:min(i+100, len(tc.body))]))
			}
			o.mu.Lock()
			defer o.mu.Unlock()
			if o.phase != phaseStopped || o.line != nil {
				t.Errorf("phase = %v, scratch retained = %v, want a stopped observer", o.phase, o.line != nil)
			}
		})
	}
}

func TestHandlerDequeuesPendingRequests(t *testing.T) {
	o, _ := newTestObserver()
	o.feed([]byte("GET /a HTTP/1.1\r\nHost: t\r\n\r\nGET /b HTTP/1.1\r\nHost: t\r\n\r\n"))
	o.handlerStarted()
	if got := summarize(o); len(got) != 1 || got[0].path != "/b" {
		t.Errorf("pending after one handler = %v, want only /b", got)
	}
	o.handlerFinished()
	o.handlerStarted()
	o.handlerFinished()
	// An extra call, such as after the observer gave up, must not break.
	o.handlerStarted()
	o.handlerFinished()
	if got := summarize(o); len(got) != 0 {
		t.Errorf("pending = %v, want none", got)
	}
}

const expectationFailedResponse = "HTTP/1.1 417 Expectation Failed\r\nConnection: close\r\nContent-Length: 0\r\nDate: Thu, 05 Nov 2026 00:00:00 GMT\r\n\r\n"

func TestClaimRejection(t *testing.T) {
	const badRequest = "GET /bad HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
	const badRequestHTTP10 = "GET /bad HTTP/1.0\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
	for _, tc := range []struct {
		name  string
		setup func(o *connObserver)
		// request is the request the observer sees. The zero value means badRequest.
		request string
		write   string
		wantOK  bool
	}{
		{"417 for the oldest pending rejected request", func(*connObserver) {}, "", expectationFailedResponse, true},
		{"417 answering an HTTP/1.0 request", func(*connObserver) {}, badRequestHTTP10, strings.Replace(expectationFailedResponse, "HTTP/1.1", "HTTP/1.0", 1), true},
		{"417 of another protocol version", func(*connObserver) {}, "", strings.Replace(expectationFailedResponse, "HTTP/1.1", "HTTP/2.0", 1), false},
		{"short write", func(*connObserver) {}, "", "HTTP/1.", false},
		{"handler still running", func(o *connObserver) { o.responding = true }, "", expectationFailedResponse, false},
		{"other status", func(*connObserver) {}, "", "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n", false},
		{"body continuation", func(*connObserver) {}, "", "xxHTTP/1.1 417 Expectation Failed\r\nConnection: close\r\n\r\n", false},
		{"417 answering an HTTP/1.0 request without Connection close", func(*connObserver) {}, badRequestHTTP10, "HTTP/1.0 417 Expectation Failed\r\nContent-Length: 0\r\n\r\n", true},
		{"417 without Connection close", func(*connObserver) {}, "", "HTTP/1.1 417 Expectation Failed\r\nContent-Length: 0\r\n\r\n", false},
		{"Connection close only in the body", func(*connObserver) {}, "", "HTTP/1.1 417 Expectation Failed\r\nContent-Length: 20\r\n\r\n\r\nConnection: close\r\n", false},
		{"Connection close is the first header", func(*connObserver) {}, "", "HTTP/1.1 417 Expectation Failed\r\nConnection: close\r\n\r\n", true},
		{"already claimed", func(o *connObserver) { o.rejected = true }, "", expectationFailedResponse, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, _ := newTestObserver()
			request := tc.request
			if request == "" {
				request = badRequest
			}
			o.feed([]byte(request))
			tc.setup(o)
			_, _, ok := o.claimRejection([]byte(tc.write))
			if ok != tc.wantOK {
				t.Errorf("claimRejection = %v, want %v", ok, tc.wantOK)
			}
		})
	}

	t.Run("response of a handler still being written", func(t *testing.T) {
		// net/http flushes the buffered end of a handler's response after the
		// handler returned. A handler controls those bytes, so they are not a
		// response of net/http even when they look like one.
		o, _ := newTestObserver()
		o.feed([]byte("GET /a HTTP/1.1\r\nHost: t\r\n\r\n" + badRequest))
		o.handlerStarted()
		o.handlerFinished()
		if _, _, ok := o.claimRejection([]byte(expectationFailedResponse)); ok {
			t.Fatal("claimed bytes of the handler's response written after the handler returned")
		}
		o.responseFinished()
		if _, _, ok := o.claimRejection([]byte(expectationFailedResponse)); !ok {
			t.Error("did not claim the 417 that net/http writes once the handler's response is complete")
		}
	})

	t.Run("a request without a rejectable Expect is never claimed", func(t *testing.T) {
		o, _ := newTestObserver()
		o.feed([]byte("GET /a HTTP/1.1\r\nHost: t\r\n\r\n"))
		if _, _, ok := o.claimRejection([]byte(expectationFailedResponse)); ok {
			t.Error("claimed a 417 written for a request without an unsupported Expect header")
		}
	})

	t.Run("claimed once", func(t *testing.T) {
		o, _ := newTestObserver()
		o.feed([]byte(badRequest))
		if _, _, ok := o.claimRejection([]byte(expectationFailedResponse)); !ok {
			t.Fatal("first claim failed")
		}
		if _, _, ok := o.claimRejection([]byte(expectationFailedResponse)); ok {
			t.Error("second claim succeeded, want exactly one record per rejection")
		}
	})
}

func TestUnsupportedExpect(t *testing.T) {
	for _, tc := range []struct {
		values []string
		want   bool
	}{
		{nil, false},
		{[]string{""}, false},
		{[]string{"100-continue"}, false},
		{[]string{"100-Continue"}, false},
		{[]string{"100-continue, a-pony"}, false},
		{[]string{"a-pony, 100-continue"}, false},
		{[]string{"a-pony,100-continue"}, false},
		{[]string{"a-pony\t100-continue"}, false},
		{[]string{"a-pony"}, true},
		{[]string{"x100-continue"}, true},
		{[]string{"100-continued"}, true},
		{[]string{"100-continue-a-pony"}, true},
		{[]string{"a-pony", "100-continue"}, true},
		{[]string{"100-continue", "a-pony"}, false},
	} {
		h := http.Header{}
		for _, v := range tc.values {
			h.Add("Expect", v)
		}
		if got := unsupportedExpect(h); got != tc.want {
			t.Errorf("unsupportedExpect(%q) = %v, want %v", tc.values, got, tc.want)
		}
	}
}

// acceptHandoff passes one accepted connection from a worker goroutine to a
// test. The worker owns the connection until the test receives it. If setup
// ends first (a timeout, a failed assertion or the test returning), the worker
// closes the connection instead of leaving it open after teardown.
type acceptHandoff struct {
	conns   chan net.Conn
	errs    chan error
	done    chan struct{}
	stopped sync.Once
	worker  sync.WaitGroup
}

// startAcceptHandoff runs accept in a worker goroutine and registers cleanup
// that ends the handoff and waits for the worker. A blocked accept returns only
// after its listener closes, so the cleanup closes listener (when not nil)
// before it joins the worker. Closing it again later is harmless. The close
// does not depend on where the test registered its own listener cleanup:
// cleanups run last-in first-out, so a listener cleanup registered before this
// call would run after the join, and a failed dial or a timed-out handoff would
// then hang until the package timeout.
// A test that gates accept registers the release of the gate with t.Cleanup
// right after this call; the release then runs before the join even when setup
// fails.
func startAcceptHandoff(t *testing.T, accept func() (net.Conn, error), listener io.Closer) *acceptHandoff {
	t.Helper()
	h := &acceptHandoff{
		conns: make(chan net.Conn),
		errs:  make(chan error, 1),
		done:  make(chan struct{}),
	}
	h.worker.Add(1)
	go func() {
		defer h.worker.Done()
		conn, err := accept()
		if err != nil {
			h.errs <- err
			return
		}
		select {
		case h.conns <- conn:
		case <-h.done:
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		if listener != nil {
			_ = listener.Close()
		}
		h.stop()
	})
	return h
}

// signal ends the handoff without waiting for the worker, so a worker that is
// still blocked in accept does not delay the caller. A connection that the
// worker accepts afterwards is closed by the worker. It is safe to call more
// than once.
func (h *acceptHandoff) signal() {
	h.stopped.Do(func() { close(h.done) })
}

// stop ends the handoff and waits for the worker. It is safe to call more than
// once. A test that gates accept must release the gate first (see the cleanup
// order of startAcceptHandoff), or stop waits for the gate.
func (h *acceptHandoff) stop() {
	h.signal()
	h.worker.Wait()
}

// receiveWithin takes the accepted connection or returns the accept error. A
// timeout only signals the end of the handoff and does not wait for the worker,
// so it returns its diagnostic even while accept is still blocked. The worker
// closes a connection that arrives late, and the cleanup of startAcceptHandoff
// closes the listener and joins the worker.
func (h *acceptHandoff) receiveWithin(timeout time.Duration) (net.Conn, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case conn := <-h.conns:
		return conn, nil
	case err := <-h.errs:
		return nil, err
	case <-timer.C:
		h.signal()
		return nil, errors.New("timed out waiting for the accepted connection")
	}
}

// receive takes the accepted connection and fails the test on an accept error
// or a timeout. The caller owns the returned connection.
func (h *acceptHandoff) receive(t *testing.T) net.Conn {
	t.Helper()
	conn, err := h.receiveWithin(5 * time.Second)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	return conn
}

// TestAcceptHandoff checks the handoff helper that the observer fixtures use.
func TestAcceptHandoff(t *testing.T) {
	t.Parallel()

	listen := func(t *testing.T) net.Listener {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		return ln
	}

	t.Run("closes the accepted socket when setup ends first", func(t *testing.T) {
		t.Parallel()
		ln := listen(t)
		acceptedByWorker := make(chan struct{})
		h := startAcceptHandoff(t, func() (net.Conn, error) {
			conn, err := ln.Accept()
			close(acceptedByWorker)
			return conn, err
		}, ln)
		client, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer client.Close()
		select {
		case <-acceptedByWorker:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for the worker to accept")
		}

		// Nobody receives the connection; setup ends instead.
		stopped := make(chan struct{})
		go func() {
			h.stop()
			close(stopped)
		}()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Fatal("worker goroutine did not finish after setup ended")
		}
		if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatalf("set read deadline: %v", err)
		}
		// A closed server socket reads as EOF or a reset; an open one would
		// time out.
		_, err = client.Read(make([]byte, 1))
		var netErr net.Error
		if err == nil || (errors.As(err, &netErr) && netErr.Timeout()) {
			t.Fatalf("client read = %v; want the abandoned server socket closed", err)
		}
	})

	t.Run("keeps the accepted socket for the receiver", func(t *testing.T) {
		t.Parallel()
		ln := listen(t)
		h := startAcceptHandoff(t, ln.Accept, ln)
		client, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer client.Close()
		conn := h.receive(t)
		defer conn.Close()
		deadline := time.Now().Add(5 * time.Second)
		_ = client.SetDeadline(deadline)
		_ = conn.SetDeadline(deadline)
		if _, err := io.WriteString(client, "x"); err != nil {
			t.Fatalf("client write: %v", err)
		}
		got := make([]byte, 1)
		if _, err := io.ReadFull(conn, got); err != nil || string(got) != "x" {
			t.Fatalf("server read %q, %v; want %q", got, err, "x")
		}
		h.stop()
		// The receiver still owns the socket after the handoff ends.
		if _, err := io.WriteString(conn, "y"); err != nil {
			t.Fatalf("server write after stop: %v", err)
		}
	})

	t.Run("closes the listener before it joins a blocked accept", func(t *testing.T) {
		t.Parallel()
		// The inner test registers its listener cleanup before the handoff, like
		// a fixture whose setup then fails, and ends with accept still blocked
		// because no client dials. The listener closes only if the handoff
		// cleanup closes it before the join; otherwise the inner test never
		// finishes. The watchdog closes the listener on that failure so that
		// this test reports it instead of waiting for the package timeout.
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			t.Run("fixture", func(t *testing.T) {
				t.Cleanup(func() { _ = ln.Close() })
				startAcceptHandoff(t, ln.Accept, ln)
			})
		}()
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			_ = ln.Close()
			<-finished
			t.Fatal("the handoff cleanup joined the blocked accept before it closed the listener")
		}
	})

	t.Run("reports an accept failure", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("accept failed")
		h := startAcceptHandoff(t, func() (net.Conn, error) { return nil, wantErr }, nil)
		conn, err := h.receiveWithin(5 * time.Second)
		if conn != nil || !errors.Is(err, wantErr) {
			t.Fatalf("receive = %v, %v; want the accept error", conn, err)
		}
	})

	t.Run("closes a connection that arrives after the receive timed out", func(t *testing.T) {
		t.Parallel()
		ln := listen(t)
		// The gate holds accept until the test releases it. The cleanup is
		// registered right after the worker starts, so a failed setup step
		// releases the gate before the cleanup of startAcceptHandoff joins the
		// worker. That cleanup closes the listener first, so an accept that no
		// client reaches returns too.
		gate := make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		var serverSide net.Conn
		h := startAcceptHandoff(t, func() (net.Conn, error) {
			<-gate
			conn, err := ln.Accept()
			serverSide = conn
			return conn, err
		}, ln)
		t.Cleanup(release)
		client, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer client.Close()
		// The receive times out while the worker is still blocked before accept,
		// so the handoff ends first. The timeout must not wait for the worker:
		// the gate stays closed until the diagnostic arrived.
		type result struct {
			conn net.Conn
			err  error
		}
		results := make(chan result, 1)
		go func() {
			conn, err := h.receiveWithin(time.Millisecond)
			results <- result{conn, err}
		}()
		select {
		case got := <-results:
			if got.conn != nil || got.err == nil {
				t.Fatalf("receive = %v, %v; want a timeout", got.conn, got.err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("receiveWithin did not return its timeout while the worker was blocked")
		}
		release()
		// Joining the worker makes serverSide safe to read.
		h.stop()
		if serverSide == nil {
			t.Fatal("worker did not accept")
		}
		if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatalf("set read deadline: %v", err)
		}
		var netErr net.Error
		if _, err := client.Read(make([]byte, 1)); err == nil || (errors.As(err, &netErr) && netErr.Timeout()) {
			t.Fatalf("client read = %v; want the late socket closed", err)
		}
	})
}

// closeWriter is the half-close method that net/http looks for on a connection.
type closeWriter interface{ CloseWrite() error }

// closeWriterOf returns the half-close view of conn, or an error when conn hides
// CloseWrite. Callers save the result instead of asserting the interface again.
func closeWriterOf(conn net.Conn) (closeWriter, error) {
	cw, ok := conn.(closeWriter)
	if !ok {
		return nil, errors.New("observed connection hides CloseWrite")
	}
	return cw, nil
}

// TestCloseWriterOfReportsAHiddenCloseWrite is a negative control for the
// CloseWrite guard. A connection type without CloseWrite must give a clear
// error and must not panic.
func TestCloseWriterOfReportsAHiddenCloseWrite(t *testing.T) {
	t.Parallel()

	// The embedded net.Conn interface exposes only the net.Conn methods, so the
	// wrapper hides the CloseWrite of the connection inside it.
	type hidingConn struct{ net.Conn }
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	var cw closeWriter
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("closeWriterOf panicked: %v", r)
			}
		}()
		cw, err = closeWriterOf(hidingConn{server})
	}()
	if err == nil || !strings.Contains(err.Error(), "hides CloseWrite") {
		t.Fatalf("closeWriterOf error = %v, want a hides CloseWrite error", err)
	}
	if cw != nil {
		t.Fatalf("closeWriterOf = %v, want nil", cw)
	}

	// A connection that has CloseWrite passes the guard.
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer tcp.Close()
	dialed, err := net.Dial("tcp", tcp.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer dialed.Close()
	if cw, err := closeWriterOf(dialed); err != nil || cw == nil {
		t.Fatalf("closeWriterOf(tcp) = %v, %v; want a CloseWrite view", cw, err)
	}
}

// observerFramePattern matches a stack frame of the connection observer: a
// method of observedConn, observedListener or connObserver (including their
// closures), ObserveListener and newConnObserver.
var observerFramePattern = regexp.MustCompile(
	`\bserver\.(?:\(\*)?(?:observedConn|observedListener|connObserver)\)?\.` +
		`|\bserver\.(?:ObserveListener|newConnObserver)\b`)

// observerGoroutines returns the stack of every goroutine that runs a frame of
// the connection observer or that an observer frame started. Unrelated
// goroutines of the process (other tests, the runtime, the handoff worker) are
// ignored, so the result does not change while they start and end.
func observerGoroutines() []string {
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	var found []string
	for _, stack := range strings.Split(string(buf), "\n\n") {
		if observerFramePattern.MatchString(stack) {
			found = append(found, stack)
		}
	}
	return found
}

// requireNoObserverGoroutine fails the test when a goroutine runs observer code
// at the given point of the connection lifetime.
func requireNoObserverGoroutine(t *testing.T, point string) {
	t.Helper()
	if found := observerGoroutines(); len(found) > 0 {
		t.Errorf("observer goroutines %s = %d, want none:\n%s", point, len(found), strings.Join(found, "\n\n"))
	}
}

// TestObserverFramePattern is a negative control for the goroutine check: the
// pattern must match the frame names of the observer, including closures and
// the created-by line of a goroutine that an observer method started, and must
// not match the frames of the tests or of unrelated code.
func TestObserverFramePattern(t *testing.T) {
	t.Parallel()

	const pkg = "github.com/delinoio/mono/servers/accounts-api/internal/server."
	for _, tc := range []struct {
		frame string
		want  bool
	}{
		{pkg + "(*observedConn).Read(0xc000)", true},
		{pkg + "(*observedConn).Close.func1()", true},
		{pkg + "observedListener.Accept.func1()", true},
		{pkg + "(*connObserver).feed(0xc000)", true},
		{pkg + "ObserveListener.func1()", true},
		{pkg + "newConnObserver.func1()", true},
		{"created by " + pkg + "observedListener.Accept in goroutine 7", true},
		{pkg + "startAcceptHandoff.func1()", false},
		{pkg + "TestObservedConnForwardsTrafficUnchanged(0xc000)", false},
		{pkg + "TestObserveListenerLogs(0xc000)", false},
		{"net/http.(*conn).serve(0xc000)", false},
	} {
		if got := observerFramePattern.MatchString(tc.frame); got != tc.want {
			t.Errorf("observerFramePattern.MatchString(%q) = %v, want %v", tc.frame, got, tc.want)
		}
	}
}

// TestObservedConnForwardsTrafficUnchanged checks that the wrapper passes bytes
// through unmodified in both directions and keeps CloseWrite, which net/http
// uses to half-close, and that observing a connection starts no goroutine. The
// goroutine check looks for goroutines that run observer code (see
// observerGoroutines) at each stage of the connection lifetime. A worker that
// starts when the connection is observed and ends when it closes is therefore
// found while the connection is open, and unrelated goroutines of the process
// do not change the result.
func TestObservedConnForwardsTrafficUnchanged(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()
	observed := ObserveListener(listener, logger)
	requireNoObserverGoroutine(t, "after wrapping the listener")

	handoff := startAcceptHandoff(t, observed.Accept, listener)
	client, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer client.Close()
	conn := handoff.receive(t)
	// Close the accepted socket on every exit path, including a failed
	// assertion above the explicit close below. Closing twice is harmless.
	t.Cleanup(func() { _ = conn.Close() })
	// Join the accept worker so that it cannot show up in the goroutine check,
	// and check that accepting the connection started no goroutine of its own.
	handoff.stop()
	requireNoObserverGoroutine(t, "after Accept")
	// Bound every read and write so a stalled peer fails the test instead of
	// hanging it.
	ioDeadline := time.Now().Add(5 * time.Second)
	if err := conn.SetDeadline(ioDeadline); err != nil {
		t.Fatalf("set server deadline: %v", err)
	}
	if err := client.SetDeadline(ioDeadline); err != nil {
		t.Fatalf("set client deadline: %v", err)
	}
	// Stop at the guard when CloseWrite is hidden: the half-close check below
	// needs the saved value, and an unchecked assertion would panic.
	closeWriter, err := closeWriterOf(conn)
	if err != nil {
		t.Fatal(err)
	}

	request := "GET /a HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
	if _, err := io.WriteString(client, request); err != nil {
		t.Fatalf("write request: %v", err)
	}
	received := make([]byte, len(request))
	if _, err := io.ReadFull(conn, received); err != nil || string(received) != request {
		t.Fatalf("server read %q, %v; want the request unchanged", received, err)
	}
	if _, err := io.WriteString(conn, expectationFailedResponse); err != nil {
		t.Fatalf("write response: %v", err)
	}
	response := make([]byte, len(expectationFailedResponse))
	if _, err := io.ReadFull(client, response); err != nil || string(response) != expectationFailedResponse {
		t.Fatalf("client read %q, %v; want the response unchanged", response, err)
	}
	if err := closeWriter.CloseWrite(); err != nil {
		t.Errorf("CloseWrite: %v", err)
	}
	if n, err := client.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Errorf("client read after CloseWrite = %d, %v; want EOF", n, err)
	}
	// A full Close would also give the client EOF, so EOF alone does not prove a
	// half-close. Send bytes the other way: the server read half must survive
	// CloseWrite. The payload is a partial request line with no line ending, so
	// the observer sees no complete request head and logs nothing for it. The
	// client and server deadlines above bound both calls.
	const afterCloseWrite = "ping"
	if _, err := io.WriteString(client, afterCloseWrite); err != nil {
		t.Fatalf("client write after CloseWrite: %v", err)
	}
	trailing := make([]byte, len(afterCloseWrite))
	if _, err := io.ReadFull(conn, trailing); err != nil || string(trailing) != afterCloseWrite {
		t.Fatalf("server read after CloseWrite %q, %v; want %q", trailing, err, afterCloseWrite)
	}
	if got := strings.Count(logs.String(), `"msg":"http_request"`); got != 1 {
		t.Errorf("http_request records = %d, want exactly 1: %s", got, logs.String())
	}
	// The connection is still open: a worker that lives for the open
	// connection and joins on Close must be visible here.
	requireNoObserverGoroutine(t, "while the connection is open")
	conn.Close()
	client.Close()
	requireNoObserverGoroutine(t, "after closing the connection")
}

// stalledReadWatchdog bounds a fixture read that the code under test must end
// with a deadline. It does not rely on that deadline: if the read is still
// blocked after the bound, the fixture closes the connection itself to end it.
const stalledReadWatchdog = 5 * time.Second

// stalledRead is the outcome of readWithWatchdog.
type stalledRead struct {
	n        int
	err      error
	elapsed  time.Duration
	watchdog bool // the read was still blocked when the watchdog bound passed
}

// readWithWatchdog sets a read deadline on conn and reads one byte while the
// peer sends nothing. The read runs in its own goroutine so that the caller
// does not depend on conn to honor the deadline. When the read is still blocked
// after bound, the watchdog closes conn to end the read and reports it in the
// result. The function returns only after the read goroutine has finished.
func readWithWatchdog(conn net.Conn, deadline, bound time.Duration) (result stalledRead, setErr error) {
	if setErr = conn.SetReadDeadline(time.Now().Add(deadline)); setErr != nil {
		return result, setErr
	}
	type outcome struct {
		n   int
		err error
	}
	start := time.Now()
	done := make(chan outcome, 1)
	go func() {
		n, err := conn.Read(make([]byte, 1))
		done <- outcome{n: n, err: err}
	}()
	timer := time.NewTimer(bound)
	defer timer.Stop()
	var got outcome
	select {
	case got = <-done:
	case <-timer.C:
		result.watchdog = true
		// Closing the connection unblocks a read that ignored the deadline.
		_ = conn.Close()
		got = <-done
	}
	result.n, result.err, result.elapsed = got.n, got.err, time.Since(start)
	return result, nil
}

// deadlineIgnoringConn accepts a read deadline but never applies it, like a
// wrapper that fails to forward SetReadDeadline and SetDeadline.
type deadlineIgnoringConn struct {
	net.Conn
}

func (deadlineIgnoringConn) SetReadDeadline(time.Time) error { return nil }
func (deadlineIgnoringConn) SetDeadline(time.Time) error     { return nil }

// acceptObservedPair returns an accepted observed connection and its dialed
// peer. Both are closed when the test ends.
func acceptObservedPair(t *testing.T) (conn, client net.Conn) {
	t.Helper()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	observed := ObserveListener(listener, logger)

	handoff := startAcceptHandoff(t, observed.Accept, listener)
	client, err = net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	conn = handoff.receive(t)
	t.Cleanup(func() { _ = conn.Close() })
	return conn, client
}

// TestObservedConnStalledReadFailsWithTimeout checks that a read on an observed
// connection whose peer sends nothing fails with a bounded timeout error and
// that the connection is closed afterwards. The fixture bounds the read with
// its own watchdog, so a wrapper that drops the deadline fails the test at the
// watchdog bound and not at the package timeout.
func TestObservedConnStalledReadFailsWithTimeout(t *testing.T) {
	conn, client := acceptObservedPair(t)

	got, err := readWithWatchdog(conn, 50*time.Millisecond, stalledReadWatchdog)
	if err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	if got.watchdog {
		t.Fatalf("stalled read was still blocked after %v: the observed connection did not apply the read deadline (read = %d, %v)", stalledReadWatchdog, got.n, got.err)
	}
	var netErr net.Error
	if got.n != 0 || !errors.As(got.err, &netErr) || !netErr.Timeout() {
		t.Fatalf("stalled read = %d, %v; want a timeout error", got.n, got.err)
	}
	if got.elapsed > 2*time.Second {
		t.Errorf("stalled read took %v, want it bounded by the deadline", got.elapsed)
	}

	if err := conn.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	// The peer sees the close as EOF, which shows the socket was released.
	if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set client read deadline: %v", err)
	}
	if n, err := client.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Errorf("client read after close = %d, %v; want EOF", n, err)
	}
}

// TestObservedConnStalledReadWatchdogBoundsDroppedDeadline is the negative
// control for the stalled-read fixture. A wrapper that accepts a read deadline
// without applying it must make the fixture report the stall at the watchdog
// bound instead of blocking until the package timeout.
func TestObservedConnStalledReadWatchdogBoundsDroppedDeadline(t *testing.T) {
	conn, _ := acceptObservedPair(t)
	const bound = 200 * time.Millisecond

	got, err := readWithWatchdog(deadlineIgnoringConn{Conn: conn}, 10*time.Millisecond, bound)
	if err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	if !got.watchdog {
		t.Fatalf("read = %d, %v after %v; want the watchdog to end a read whose deadline was dropped", got.n, got.err, got.elapsed)
	}
	if got.n != 0 || got.err == nil {
		t.Errorf("read ended by the watchdog = %d, %v; want 0 bytes and an error", got.n, got.err)
	}
	if got.elapsed < bound {
		t.Errorf("read ended after %v, before the watchdog bound %v", got.elapsed, bound)
	}
	if got.elapsed > 5*time.Second {
		t.Errorf("read ended after %v, want it bounded near the watchdog bound %v", got.elapsed, bound)
	}
}

func TestConnContextPairsOnlyObservedConnections(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	plain, other := net.Pipe()
	defer plain.Close()
	defer other.Close()
	if obs := observerFrom(ConnContext(t.Context(), plain)); obs != nil {
		t.Error("an unobserved connection was given an observer")
	}
	observed := &observedConn{Conn: plain, obs: newConnObserver(logger)}
	if obs := observerFrom(ConnContext(t.Context(), observed)); obs != observed.obs {
		t.Error("an observed connection was not paired with its observer")
	}
}

func TestParseDirectErrorResponse(t *testing.T) {
	const headers = "\r\nContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\n\r\n"
	for _, tc := range []struct {
		name       string
		write      string
		wantStatus int
		wantOK     bool
	}{
		{"400", "HTTP/1.1 400 Bad Request" + headers + "400 Bad Request", 400, true},
		{"400 with a detail", "HTTP/1.1 400 Bad Request: missing required Host header" + headers + "400 Bad Request: missing required Host header", 400, true},
		{"431", "HTTP/1.1 431 Request Header Fields Too Large" + headers + "431 Request Header Fields Too Large", 431, true},
		{"501", "HTTP/1.1 501 Not Implemented" + headers + "Unsupported transfer encoding", 501, true},
		{"505 with a detail", "HTTP/1.1 505 HTTP Version Not Supported: unsupported protocol version" + headers, 505, true},
		{"status line only without the headers yet", "HTTP/1.1 400 Bad Request\r\n", 0, false},
		{"a handler response carries Date", "HTTP/1.1 400 Bad Request\r\nDate: Thu, 05 Nov 2026 00:00:00 GMT\r\nContent-Length: 4\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nnope", 0, false},
		{"handler response with the same headers and Date", "HTTP/1.1 400 Bad Request\r\nContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\nDate: Thu, 05 Nov 2026 00:00:00 GMT\r\n\r\n", 0, false},
		{"handler response with Content-Length", "HTTP/1.1 400 Bad Request\r\nContent-Length: 4\r\nContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\n\r\n", 0, false},
		{"other protocol version", "HTTP/1.0 400 Bad Request" + headers, 0, false},
		{"success status", "HTTP/1.1 200 OK" + headers, 0, false},
		{"status text of another code", "HTTP/1.1 400 Not Implemented" + headers, 0, false},
		{"unknown status", "HTTP/1.1 499 " + headers, 0, false},
		{"unterminated detail", "HTTP/1.1 400 Bad Request: detail", 0, false},
		{"body continuation", "xxHTTP/1.1 400 Bad Request" + headers, 0, false},
		{"short write", "HTTP/1.1 4", 0, false},
		{"not a number", "HTTP/1.1 4x0 Bad Request" + headers, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, ok := parseDirectErrorResponse([]byte(tc.write))
			if ok != tc.wantOK || status != tc.wantStatus {
				t.Errorf("parseDirectErrorResponse = %d, %v; want %d, %v", status, ok, tc.wantStatus, tc.wantOK)
			}
		})
	}
}

func TestRejectionReasonFor(t *testing.T) {
	for status, want := range map[int]RejectionReason{
		400: RejectionMalformedRequest,
		431: RejectionHeaderTooLarge,
		501: RejectionUnsupportedTransferEncoding,
		505: RejectionUnsupportedProtocolVersion,
		414: RejectionOther,
		503: RejectionOther,
	} {
		if got := rejectionReasonFor(status); got != want {
			t.Errorf("rejectionReasonFor(%d) = %q, want %q", status, got, want)
		}
	}
}

const directBadRequest = "HTTP/1.1 400 Bad Request\r\nContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\n\r\n400 Bad Request"

func TestClaimDirectRejection(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(o *connObserver)
		write  string
		wantOK bool
	}{
		{"no pending request needed", func(*connObserver) {}, directBadRequest, true},
		{"handler running", func(o *connObserver) { o.responding = true }, directBadRequest, false},
		{"hijacked", func(o *connObserver) { o.markHijacked() }, directBadRequest, false},
		{"already claimed", func(o *connObserver) { o.rejected = true }, directBadRequest, false},
		{"parser gave up on the head", func(o *connObserver) { o.stop() }, directBadRequest, true},
		{"not a direct error response", func(*connObserver) {}, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, _ := newTestObserver()
			tc.setup(o)
			_, _, _, ok := o.claimDirectRejection([]byte(tc.write))
			if ok != tc.wantOK {
				t.Errorf("claimDirectRejection = %v, want %v", ok, tc.wantOK)
			}
		})
	}

	t.Run("response of a handler still being written", func(t *testing.T) {
		// The buffered end of a handler's response body is written after the
		// handler returned; it must not be taken for a response of net/http.
		o, _ := newTestObserver()
		o.handlerStarted()
		o.handlerFinished()
		if _, _, _, ok := o.claimDirectRejection([]byte(directBadRequest)); ok {
			t.Fatal("claimed bytes of the handler's response written after the handler returned")
		}
		o.responseFinished()
		if _, _, _, ok := o.claimDirectRejection([]byte(directBadRequest)); !ok {
			t.Error("did not claim the response that net/http writes once the handler's response is complete")
		}
	})

	t.Run("claimed once", func(t *testing.T) {
		o, _ := newTestObserver()
		reason, status, _, ok := o.claimDirectRejection([]byte(directBadRequest))
		if !ok || reason != RejectionMalformedRequest || status != 400 {
			t.Fatalf("first claim = %q, %d, %v", reason, status, ok)
		}
		if _, _, _, ok := o.claimDirectRejection([]byte(directBadRequest)); ok {
			t.Error("second claim succeeded, want exactly one record per connection")
		}
	})
}

func TestNoteReadTimeout(t *testing.T) {
	const postRequest = "POST / HTTP/1.1\r\nHost: t\r\nContent-Length: 0\r\n\r\n"
	now := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		setup func(o *connObserver)
		// deadline is relative to the moment it is set.
		deadline    time.Duration
		wantPending bool
	}{
		{"connection that sent nothing", func(*connObserver) {}, time.Second, true},
		{"partial head at a line boundary", func(o *connObserver) { o.feed([]byte("GET / HTTP/1.1\r\nHost: t\r\n")) }, time.Second, true},
		{"partial head inside a line", func(o *connObserver) { o.feed([]byte("GET / HTTP/1.1\r\nHo")) }, time.Second, true},
		{"idle wait after a request", func(o *connObserver) { o.feed([]byte("GET / HTTP/1.1\r\nHost: t\r\n\r\n")) }, time.Second, false},
		{"partial head after a request, at a line boundary", func(o *connObserver) {
			o.feed([]byte("GET / HTTP/1.1\r\nHost: t\r\n\r\nGET / HTTP/1.1\r\nHost: t\r\n"))
		}, time.Second, true},
		{"partial head after a request, inside a line", func(o *connObserver) {
			o.feed([]byte("GET / HTTP/1.1\r\nHost: t\r\n\r\nGET / HTTP/1.1\r\nHo"))
		}, time.Second, true},
		{"idle wait after a POST", func(o *connObserver) { o.feed([]byte(postRequest)) }, time.Second, false},
		// net/http waits for four bytes of the next request under IdleTimeout and
		// reads the head under ReadHeaderTimeout only afterwards. The skipped
		// bytes are received bytes of that request although the head buffer is
		// empty, so four of them count and fewer do not.
		{"one skipped CR after a POST", func(o *connObserver) { o.feed([]byte(postRequest + "\r")) }, time.Second, false},
		{"three skipped bytes after a POST", func(o *connObserver) { o.feed([]byte(postRequest + "\r\n\r")) }, time.Second, false},
		{"four skipped CR and LF bytes after a POST", func(o *connObserver) { o.feed([]byte(postRequest + "\r\n\r\n")) }, time.Second, true},
		{"skipped bytes after a POST in separate reads", func(o *connObserver) {
			o.feed([]byte(postRequest))
			o.feed([]byte("\r"))
			o.feed([]byte("\n"))
		}, time.Second, false},
		{"four skipped bytes after a POST in separate reads", func(o *connObserver) {
			o.feed([]byte(postRequest))
			o.feed([]byte("\r"))
			o.feed([]byte("\n"))
			o.feed([]byte("\r\n"))
		}, time.Second, true},
		{"idle wait after a head that followed skipped bytes", func(o *connObserver) {
			o.feed([]byte(postRequest + "\r\n" + "GET / HTTP/1.1\r\nHost: t\r\n\r\n"))
		}, time.Second, false},
		{"read interrupted by a deadline in the past", func(*connObserver) {}, -time.Second, false},
		{"no deadline set", func(*connObserver) {}, 0, false},
		{"request body", func(o *connObserver) { o.feed([]byte("POST / HTTP/1.1\r\nHost: t\r\nContent-Length: 9\r\n\r\nab")) }, time.Second, false},
		{"handler running", func(o *connObserver) { o.responding = true }, time.Second, false},
		{"hijacked", func(o *connObserver) { o.markHijacked() }, time.Second, false},
		{"already claimed", func(o *connObserver) { o.rejected = true }, time.Second, false},
		{"parser stopped", func(o *connObserver) { o.feed([]byte("GARBAGE\r\n\r\n")) }, time.Second, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, _ := newTestObserver()
			clock := now
			o.now = func() time.Time { return clock }
			tc.setup(o)
			if tc.deadline != 0 {
				o.setReadDeadline(now.Add(tc.deadline))
				// A timer fires only after its deadline, so the read timeout is
				// reported once the clock passed the deadline. deadlineSetAt keeps
				// the time of the setReadDeadline call.
				clock = now.Add(max(tc.deadline, 0) + time.Second)
			}
			o.noteReadTimeout()
			if o.timeoutPending != tc.wantPending {
				t.Errorf("timeoutPending = %v, want %v", o.timeoutPending, tc.wantPending)
			}
		})
	}
}

// TestNoteReadTimeoutFourByteRule checks when a keep-alive connection starts
// the header read after a successful request.
func TestNoteReadTimeoutFourByteRule(t *testing.T) {
	const get = "GET / HTTP/1.1\r\nHost: t\r\n\r\n"
	now := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name        string
		feed        string
		wantPending bool
	}{
		{"one byte after a request", get + "G", false},
		{"three bytes after a request", get + "GET", false},
		{"four bytes after a request", get + "GET ", true},
		{"more than four bytes after a request", get + "GET /he", true},
		{"one byte of the first request", "G", true},
		{"three bytes of the first request", "GET", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, _ := newTestObserver()
			clock := now
			o.now = func() time.Time { return clock }
			o.feed([]byte(tc.feed))
			o.setReadDeadline(now.Add(time.Second))
			// The timer fires after its deadline: advance the clock past it.
			clock = now.Add(2 * time.Second)
			o.noteReadTimeout()
			if o.timeoutPending != tc.wantPending {
				t.Errorf("timeoutPending = %v, want %v", o.timeoutPending, tc.wantPending)
			}
		})
	}
}

func TestRejectionStart(t *testing.T) {
	clock := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	o, _ := newTestObserver()
	o.now = func() time.Time { return clock }
	o.acceptedAt = clock
	// Nothing arrived yet: the connection start counts.
	clock = clock.Add(2 * time.Second)
	if _, _, start, ok := o.claimDirectRejection([]byte(directBadRequest)); !ok || !start.Equal(o.acceptedAt) {
		t.Errorf("start = %v, %v; want the accept time %v", start, ok, o.acceptedAt)
	}

	o, _ = newTestObserver()
	o.now = func() time.Time { return clock }
	o.acceptedAt = clock.Add(-time.Hour)
	o.feed([]byte("GET / HTTP/1.1\r\n"))
	first := clock
	clock = clock.Add(time.Second)
	o.noteReadTimeout()
	if o.timeoutPending {
		t.Fatal("recorded a timeout without a deadline")
	}
	o.setReadDeadline(clock.Add(time.Second))
	clock = clock.Add(2 * time.Second)
	o.noteReadTimeout()
	if start, ok := o.claimPendingTimeout(); !ok || !start.Equal(first) {
		t.Errorf("start = %v, %v; want the first byte %v", start, ok, first)
	}
}

// TestRejectionStartOfAnAlreadyBufferedPartialRequest checks that the start of
// a request whose first bytes arrived together with the previous request is not
// moved by a later byte of the same request.
func TestRejectionStartOfAnAlreadyBufferedPartialRequest(t *testing.T) {
	const get = "GET / HTTP/1.1\r\nHost: t\r\n\r\n"
	origin := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		// arrival is what the first read holds. More bytes arrive nine seconds
		// later and end at a line boundary before the timeout.
		arrival string
		more    string
		// handlers is the number of handler calls that finish before that.
		handlers  int
		wantStart time.Duration
	}{
		{"partial head after a complete request", get + "GET / HTTP/1.1\r\nHo", "st: t\r\n", 1, time.Millisecond},
		{"partial head after two pipelined requests", get + get + "GET / HTTP/1.1\r\nHo", "st: t\r\n", 2, 2 * time.Millisecond},
		// Nothing of the next request arrived before the handler finished, so
		// its first byte starts it.
		{"nothing buffered when the handler finishes", get, "GET / HTTP/1.1\r\n", 1, 9 * time.Second},
		// Leading CR and LF bytes after a POST are skipped, so they are in
		// neither the head buffer nor the pending requests, but they are the first
		// bytes of the next request.
		{"leading bytes skipped before the handler finished", "POST / HTTP/1.1\r\nHost: t\r\nContent-Length: 0\r\n\r\n\r\n", "GET / HTTP/1.1\r\n", 1, time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := origin
			o, _ := newTestObserver()
			o.now = func() time.Time { return clock }
			o.acceptedAt = origin.Add(-time.Hour)
			o.feed([]byte(tc.arrival))
			for range tc.handlers {
				clock = clock.Add(time.Millisecond)
				o.handlerStarted()
				o.handlerFinished()
				// net/http reaches StateIdle after every response, also when
				// the next request is already buffered.
				o.responseFinished()
			}
			clock = origin.Add(9 * time.Second)
			o.feed([]byte(tc.more))
			o.setReadDeadline(clock.Add(time.Second))
			clock = clock.Add(time.Second)
			o.noteReadTimeout()
			start, ok := o.claimPendingTimeout()
			if !ok || !start.Equal(origin.Add(tc.wantStart)) {
				t.Errorf("start = %v, %v; want %v after the first byte", start, ok, tc.wantStart)
			}
		})
	}
}

// TestLeadingCRLFDuringTheHandlerKeepsTheRejectionStart checks the start of a
// rejected request after leading CR and LF bytes that net/http skips after a
// POST. The bytes belong to the next request, so when they arrive while the
// handler still runs, the request starts when the handler ends, and a later
// byte must not move it. Skipped bytes that arrive after the handler, or none,
// leave the start unchanged.
func TestLeadingCRLFDuringTheHandlerKeepsTheRejectionStart(t *testing.T) {
	const post = "POST / HTTP/1.1\r\nHost: t\r\nContent-Length: 0\r\n\r\n"
	origin := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		// skippedAt is when "\r\n" arrives; a negative value means it never does.
		skippedAt time.Duration
		// wantStart is relative to origin.
		wantStart time.Duration
	}{
		{"skipped bytes during the handler", 5 * time.Millisecond, 10 * time.Millisecond},
		{"skipped bytes after the handler", 200 * time.Millisecond, 200 * time.Millisecond},
		{"no skipped bytes", -1, 500 * time.Millisecond},
	} {
		// run feeds the POST and starts its handler at origin, finishes the handler at origin+10ms, and
		// sends the later bytes at origin+500ms, then claims with claim.
		run := func(t *testing.T, claim func(o *connObserver, clock *time.Time) (time.Time, bool), later string) {
			clock := origin
			o, _ := newTestObserver()
			o.now = func() time.Time { return clock }
			o.acceptedAt = origin.Add(-time.Hour)
			o.feed([]byte(post))
			// The handler starts before any skipped byte arrives, so the bytes
			// that arrive before 10ms are fed while the handler is active.
			o.handlerStarted()
			skipped := tc.skippedAt >= 0
			if skipped && tc.skippedAt < 10*time.Millisecond {
				clock = origin.Add(tc.skippedAt)
				o.feed([]byte("\r\n"))
			}
			clock = origin.Add(10 * time.Millisecond)
			o.handlerFinished()
			o.responseFinished()
			if skipped && tc.skippedAt >= 10*time.Millisecond {
				clock = origin.Add(tc.skippedAt)
				o.feed([]byte("\r\n"))
			}
			clock = origin.Add(500 * time.Millisecond)
			o.feed([]byte(later))
			start, ok := claim(o, &clock)
			if !ok || !start.Equal(origin.Add(tc.wantStart)) {
				t.Errorf("start = %v, %v; want %v after the origin", start, ok, tc.wantStart)
			}
		}
		t.Run(tc.name+", rejected with a 400", func(t *testing.T) {
			run(t, func(o *connObserver, _ *time.Time) (time.Time, bool) {
				reason, status, start, ok := o.claimDirectRejection([]byte(directBadRequest))
				return start, ok && reason == RejectionMalformedRequest && status == http.StatusBadRequest
			}, "GARBAGE\r\n\r\n")
		})
		t.Run(tc.name+", header read timeout", func(t *testing.T) {
			run(t, func(o *connObserver, clock *time.Time) (time.Time, bool) {
				o.setReadDeadline(clock.Add(time.Second))
				*clock = clock.Add(time.Second)
				o.noteReadTimeout()
				return o.claimPendingTimeout()
			}, "GET / HTTP/1.1\r\n")
		})
	}
}

// TestHeaderTimeoutWaitsForNetHTTP checks that the write or close determines
// the outcome of a pending timeout at a line boundary.
func TestHeaderTimeoutWaitsForNetHTTP(t *testing.T) {
	origin := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	// pendingObserver records a timeout for a head that arrived at origin.
	pendingObserver := func(t *testing.T, head string) *connObserver {
		t.Helper()
		clock := origin
		o, _ := newTestObserver()
		o.now = func() time.Time { return clock }
		o.acceptedAt = origin.Add(-time.Hour)
		o.feed([]byte(head))
		o.setReadDeadline(origin.Add(time.Second))
		clock = origin.Add(2 * time.Second)
		o.noteReadTimeout()
		if !o.timeoutPending || !o.timeoutPendingStart.Equal(origin) {
			t.Fatalf("timeoutPending = %v, start = %v; want a pending timeout started at the first byte", o.timeoutPending, o.timeoutPendingStart)
		}
		if o.rejected {
			t.Fatal("marked the connection rejected while the timeout is pending")
		}
		return o
	}

	t.Run("net/http answers with a 400", func(t *testing.T) {
		o := pendingObserver(t, "GET / HTTP/1.1\r\nHost: t\r\nX-Test: bad\x01value\r\n")
		reason, status, start, ok := o.claimDirectRejection([]byte(directBadRequest))
		if !ok || reason != RejectionMalformedRequest || status != http.StatusBadRequest || !start.Equal(origin) {
			t.Fatalf("claimDirectRejection = %q, %d, %v, %v; want a malformed_request 400 started at the first byte", reason, status, start, ok)
		}
		if o.timeoutPending {
			t.Error("the timeout is still pending after the 400 claimed the rejection")
		}
		if _, ok := o.claimPendingTimeout(); ok {
			t.Error("the close claimed a second record for the connection")
		}
	})

	t.Run("net/http closes without a response", func(t *testing.T) {
		o := pendingObserver(t, "GET / HTTP/1.1\r\nHost: t\r\n")
		start, ok := o.claimPendingTimeout()
		if !ok || !start.Equal(origin) {
			t.Fatalf("claimPendingTimeout = %v, %v; want the first byte %v", start, ok, origin)
		}
		if _, ok := o.claimPendingTimeout(); ok {
			t.Error("claimed the pending timeout twice")
		}
		if _, _, _, ok := o.claimDirectRejection([]byte(directBadRequest)); ok {
			t.Error("claimed a rejection after the timeout record was written")
		}
	})

	t.Run("a hijacked connection logs nothing", func(t *testing.T) {
		o := pendingObserver(t, "GET /hea")
		o.markHijacked()
		if _, ok := o.claimPendingTimeout(); ok {
			t.Error("claimed a pending timeout on a hijacked connection")
		}
	})

	t.Run("a later read timeout keeps the first start", func(t *testing.T) {
		clock := origin
		o, _ := newTestObserver()
		o.now = func() time.Time { return clock }
		o.acceptedAt = origin
		o.setReadDeadline(origin.Add(time.Second))
		clock = origin.Add(2 * time.Second)
		o.noteReadTimeout()
		o.feed([]byte("GET / HTTP/1.1\r\n"))
		o.setReadDeadline(clock.Add(time.Second))
		clock = origin.Add(4 * time.Second)
		o.noteReadTimeout()
		if _, _, start, ok := o.claimDirectRejection([]byte(directBadRequest)); !ok || !start.Equal(origin) {
			t.Errorf("direct rejection start = %v, %v; want %v", start, ok, origin)
		}
	})

	t.Run("nothing pending", func(t *testing.T) {
		o, _ := newTestObserver()
		if _, ok := o.claimPendingTimeout(); ok {
			t.Error("claimed a timeout that never happened")
		}
	})
}

// TestConnStateLogsAPendingHeaderTimeoutWhenTheConnectionCloses drives the
// ConnState hook of a wrapped connection: the pending timeout is logged once,
// with status 0 and the start of the request, when net/http reports the
// connection closed without a 400.
func TestConnStateLogsAPendingHeaderTimeoutWhenTheConnectionCloses(t *testing.T) {
	origin := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	clock := origin
	client, serverSide := net.Pipe()
	defer client.Close()
	defer serverSide.Close()
	var logs bytes.Buffer
	observed := &observedConn{Conn: serverSide, obs: newConnObserver(slog.New(slog.NewJSONHandler(&logs, nil)))}
	observed.obs.now = func() time.Time { return clock }
	observed.obs.acceptedAt = origin.Add(-time.Hour)
	observed.obs.feed([]byte("GET /hea"))
	observed.obs.setReadDeadline(origin.Add(time.Second))
	clock = origin.Add(2 * time.Second)
	observed.obs.noteReadTimeout()
	if logs.Len() != 0 {
		t.Fatal("logged a timeout before the close")
	}

	ConnState(observed, http.StateClosed)
	ConnState(observed, http.StateClosed)
	var record map[string]any
	if lines := strings.Split(strings.TrimSpace(logs.String()), "\n"); len(lines) != 1 {
		t.Fatalf("got %d log lines, want exactly 1: %s", len(lines), logs.String())
	} else if err := json.Unmarshal([]byte(lines[0]), &record); err != nil {
		t.Fatalf("log is not JSON: %v: %s", err, logs.String())
	}
	want := map[string]any{"msg": "http_request_rejected", "reason": "header_read_timeout", "status": float64(0), "duration_ms": float64(2000)}
	for key, value := range want {
		if record[key] != value {
			t.Errorf("%s = %v, want %v", key, record[key], value)
		}
	}

	// A connection that ObserveListener did not wrap is left alone.
	ConnState(serverSide, http.StateClosed)
}

// TestRejectionStartIgnoresDrainedBodyBytes checks that the body of a request
// whose handler returned without reading it does not start the next request.
// net/http drains that body afterwards, and the drained bytes reach the
// observer after the handler finished, so a start stamped from them would lie
// between the end of the handler and the first byte of the rejected request.
func TestRejectionStartIgnoresDrainedBodyBytes(t *testing.T) {
	const head = "POST /a HTTP/1.1\r\nHost: t\r\n"
	origin := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		// request is the head of the POST; body is what arrives 90 ms after the
		// handler finished.
		request string
		body    string
	}{
		{"content length", head + "Content-Length: 5\r\n\r\n", "hello"},
		{"chunked with a trailer", head + "Transfer-Encoding: chunked\r\n\r\n", "5\r\nhello\r\n0\r\nX-T: 1\r\n\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := origin
			o, _ := newTestObserver()
			o.now = func() time.Time { return clock }
			o.acceptedAt = origin.Add(-time.Hour)
			o.feed([]byte(tc.request))
			clock = origin.Add(10 * time.Millisecond)
			o.handlerStarted()
			o.handlerFinished()
			clock = origin.Add(100 * time.Millisecond)
			// net/http drains the body while the response is still active.
			o.feed([]byte(tc.body))
			o.responseFinished()
			clock = origin.Add(500 * time.Millisecond)
			o.feed([]byte("GARBAGE\r\n\r\n"))
			clock = origin.Add(501 * time.Millisecond)
			_, _, start, ok := o.claimDirectRejection([]byte(directBadRequest))
			if !ok {
				t.Fatal("did not claim the 400")
			}
			if want := origin.Add(500 * time.Millisecond); !start.Equal(want) {
				t.Errorf("start = %v after the origin, want %v: the drained body must not move it", start.Sub(origin), want.Sub(origin))
			}
		})
	}

	t.Run("a stalled partial head after the drained body", func(t *testing.T) {
		// The start of a partial head that arrives after the drained body is its
		// own first byte, and the timeout is measured from there.
		clock := origin
		o, _ := newTestObserver()
		o.now = func() time.Time { return clock }
		o.acceptedAt = origin.Add(-time.Hour)
		o.feed([]byte(head + "Content-Length: 5\r\n\r\n"))
		clock = origin.Add(10 * time.Millisecond)
		o.handlerStarted()
		o.handlerFinished()
		clock = origin.Add(100 * time.Millisecond)
		// net/http drains the body while the response is still active.
		o.feed([]byte("hello"))
		o.responseFinished()
		clock = origin.Add(500 * time.Millisecond)
		o.feed([]byte("GET /next HTTP/1.1\r\nHost: t\r\n"))
		o.setReadDeadline(origin.Add(time.Second))
		clock = origin.Add(2 * time.Second)
		o.noteReadTimeout()
		start, ok := o.claimPendingTimeout()
		if !ok || !start.Equal(origin.Add(500*time.Millisecond)) {
			t.Errorf("start = %v, %v; want the first byte of the partial head at 500ms", start.Sub(origin), ok)
		}
	})

	t.Run("a body without a rejected request after it", func(t *testing.T) {
		// With only the drained body after the handler, nothing started the next
		// request, so the start falls back to the end of the last handler call.
		clock := origin
		o, _ := newTestObserver()
		o.now = func() time.Time { return clock }
		o.acceptedAt = origin.Add(-time.Hour)
		o.feed([]byte(head + "Content-Length: 5\r\n\r\n"))
		clock = origin.Add(10 * time.Millisecond)
		o.handlerStarted()
		o.handlerFinished()
		clock = origin.Add(100 * time.Millisecond)
		// net/http drains the body while the response is still active.
		o.feed([]byte("hello"))
		o.responseFinished()
		_, _, start, ok := o.claimDirectRejection([]byte(directBadRequest))
		if want := origin.Add(10 * time.Millisecond); !ok || !start.Equal(want) {
			t.Errorf("start = %v, %v; want the end of the handler at %v", start.Sub(origin), ok, want.Sub(origin))
		}
	})
}

func TestLogRejectedRecordShape(t *testing.T) {
	o, logs := newTestObserver()
	clock := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	o.now = func() time.Time { return clock.Add(1500 * time.Millisecond) }
	o.logRejected(RejectionHeaderReadTimeout, 0, clock)
	var record map[string]any
	if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
		t.Fatalf("log is not JSON: %v: %s", err, logs.String())
	}
	want := map[string]any{"level": "INFO", "msg": "http_request_rejected", "reason": "header_read_timeout", "status": float64(0), "duration_ms": float64(1500)}
	for key, value := range want {
		if record[key] != value {
			t.Errorf("%s = %v, want %v", key, record[key], value)
		}
	}
	if got, want := slices.Sorted(maps.Keys(record)), []string{"duration_ms", "level", "msg", "reason", "status", "time"}; !slices.Equal(got, want) {
		t.Errorf("record keys = %v, want %v: %v", got, want, record)
	}
}

func TestConnStateEndsTheResponseOnIdle(t *testing.T) {
	client, serverSide := net.Pipe()
	defer client.Close()
	defer serverSide.Close()
	observed := &observedConn{Conn: serverSide, obs: newConnObserver(slog.New(slog.NewJSONHandler(io.Discard, nil)))}
	observed.obs.handlerStarted()
	observed.obs.handlerFinished()
	ConnState(observed, http.StateActive)
	if !observed.obs.responding {
		t.Fatal("the response ended before net/http reported the connection idle")
	}
	ConnState(observed, http.StateIdle)
	if observed.obs.responding {
		t.Error("the response did not end when net/http reported the connection idle")
	}
	// A connection that ObserveListener did not wrap is left alone.
	ConnState(serverSide, http.StateIdle)
}

// lockedBuffer is a log destination that the server goroutines and the test
// read and write concurrently.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// serveObserved serves handler behind the request logger on a real net/http
// server whose listener is observed, configured like newServer in
// cmd/accounts-api, and returns its address, its logs and the checkpoint of its
// completed close hooks. A test that counts http_request_rejected records
// after the client saw EOF waits on the checkpoint first.
func serveObserved(t *testing.T, handler http.HandlerFunc) (string, *lockedBuffer, *closeCheckpoint) {
	t.Helper()
	return serveObservedWith(t, handler, nil)
}

// serveObservedWith is serveObserved with a hook that adjusts the server, for
// example to set the timeouts, before it starts serving.
func serveObservedWith(t *testing.T, handler http.HandlerFunc, configure func(*http.Server)) (string, *lockedBuffer, *closeCheckpoint) {
	t.Helper()
	return serveObservedOn(t, handler, configure, nil)
}

// serveObservedOn is serveObservedWith with a hook that wraps the TCP listener
// before ObserveListener sees it, so that a test controls the bytes that each
// read of the connection returns. A nil wrap serves the plain listener.
func serveObservedOn(t *testing.T, handler http.HandlerFunc, configure func(*http.Server), wrap func(net.Listener) net.Listener) (string, *lockedBuffer, *closeCheckpoint) {
	t.Helper()
	return serveObservedClosing(t, handler, configure, wrap, nil)
}

// closeCheckpoint reports connections whose real ConnState(StateClosed) hook
// has returned. net/http closes the socket before it runs that hook, so a client
// that sees EOF cannot yet rely on what the hook logs.
type closeCheckpoint struct {
	closed chan net.Conn
}

// wait blocks until the close hook of one more connection has returned.
func (c *closeCheckpoint) wait(t *testing.T) {
	t.Helper()
	select {
	case <-c.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the ConnState(StateClosed) hook did not return in time")
	}
}

// serveObservedClosing is serveObservedOn that also returns a checkpoint for the
// completed close hook. A non-nil hold delays the real hook of a closing
// connection until it is released, to prove that an assertion waits for the
// hook, and signals through hold.entered that the held callback was entered.
//
// The cleanup of the fixture closes the server, waits for the listener loop and
// then joins every handler call. http.Server.Close closes the connections but
// does not wait for the handlers, and a handler reports a failure through
// t.Errorf, which panics once the test has completed. t.Cleanup functions run
// last in, first out, so a release that a test registers after it called this
// function runs before the join and can still unblock a handler.
func serveObservedClosing(t *testing.T, handler http.HandlerFunc, configure func(*http.Server), wrap func(net.Listener) net.Listener, hold *closeHold) (string, *lockedBuffer, *closeCheckpoint) {
	t.Helper()
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	checkpoint := &closeCheckpoint{closed: make(chan net.Conn, 16)}
	var handlers sync.WaitGroup
	logged := logRequests(logger, handler)
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlers.Add(1)
			defer handlers.Done()
			logged.ServeHTTP(w, r)
		}),
		ConnContext: ConnContext,
		ConnState: func(c net.Conn, state http.ConnState) {
			if state == http.StateClosed && hold != nil {
				hold.enter()
				<-hold.gate
			}
			ConnState(c, state)
			if state == http.StateClosed {
				checkpoint.closed <- c
			}
		},
		MaxHeaderBytes: MaxHeaderBytes,
		// Mirrors newServer: without it net/http answers "OPTIONS *" itself,
		// which the observer cannot pair with a handler call.
		DisableGeneralOptionsHandler: true,
	}
	if configure != nil {
		configure(srv)
	}
	var served net.Listener = listener
	if wrap != nil {
		served = wrap(listener)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ObserveListener(served, logger))
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		<-done
		joinFixtureHandlers(t, &handlers)
	})
	return listener.Addr().String(), logs, checkpoint
}

// fixtureHandlerJoinTimeout bounds how long the cleanup of a fixture server
// waits for its handlers, so that a handler that never returns fails the test
// with a diagnostic instead of hanging it.
const fixtureHandlerJoinTimeout = 5 * time.Second

// joinFixtureHandlers blocks until every handler call that handlers counts has
// returned, so that none of them can report through t after its test ended.
func joinFixtureHandlers(t *testing.T, handlers *sync.WaitGroup) {
	t.Helper()
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		handlers.Wait()
	}()
	timer := time.NewTimer(fixtureHandlerJoinTimeout)
	defer timer.Stop()
	select {
	case <-joined:
	case <-timer.C:
		// A handler that never returns is a fixture defect. The goroutine
		// above ends when that handler returns.
		t.Errorf("a fixture handler did not return within %v after the server closed", fixtureHandlerJoinTimeout)
	}
}

// TestFixtureTeardownJoinsHandlersThatOutliveTheConnection proves that the
// cleanup of serveObservedClosing waits for a handler that is still completing
// a write after the server closed its connection.
func TestFixtureTeardownJoinsHandlersThatOutliveTheConnection(t *testing.T) {
	t.Parallel()
	const finishDelay = 100 * time.Millisecond
	var finished atomic.Bool
	t.Run("handler outlives the close", func(t *testing.T) {
		started := make(chan struct{})
		addr, _, _ := serveObservedClosing(t, func(w http.ResponseWriter, r *http.Request) {
			close(started)
			// The server closing the connection cancels the request
			// context. The handler then keeps running, as one that is
			// completing a write does, and reports its end late.
			<-r.Context().Done()
			time.Sleep(finishDelay)
			finished.Store(true)
		}, nil, nil, nil)
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()
		if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
			t.Fatalf("write request: %v", err)
		}
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("the handler did not start")
		}
	})
	if !finished.Load() {
		t.Fatal("t.Run returned while the handler was still running")
	}
}

// readBoundary selects how the next keep-alive read of a connection is cut.
type readBoundary int32

const (
	// readBoundaryOff leaves the reads of the connection as TCP delivers them.
	readBoundaryOff readBoundary = iota
	// readBoundaryFullPrebuffer makes the next read that net/http issues with
	// its 4096-byte connection buffer return a full buffer, which is what its
	// Peek(4) wait after a response buffers when a large head arrives at once.
	readBoundaryFullPrebuffer
	// readBoundaryShortPrebuffer fills shortPrebufferBytes, about one TCP
	// segment, and leaves the remaining bytes for later reads.
	readBoundaryShortPrebuffer
)

const (
	// connReadBufferBytes is the size of the buffer that net/http reads a
	// connection through.
	connReadBufferBytes = 4096
	// shortPrebufferBytes is the first read of a head that arrived in several
	// TCP segments of a typical 1500-byte path MTU.
	shortPrebufferBytes = 1460
)

// readBoundaries wraps the connections that a listener accepts so that a test
// decides how much of the head that follows a response the keep-alive wait of
// net/http buffers. Without it the amount depends on how the kernel splits the
// bytes of one write into reads, which differs between machines and runs.
type readBoundaries struct {
	net.Listener
	mode atomic.Int32
	// fullReads counts the reads through the full connection buffer that are
	// blocked in the underlying connection.
	fullReads atomic.Int32
	// readDeadlinesSuspended makes the accepted connections ignore a future
	// read deadline that net/http sets. See suspendReadDeadlines.
	readDeadlinesSuspended atomic.Bool
}

// suspendReadDeadlines makes the connections ignore the future read deadlines
// that net/http arms while suspended is true, so that a ReadHeaderTimeout
// cannot expire while a test transfers a head of about 1 MiB.
//
// Workaround for the cost of that transfer. net/http arms ReadHeaderTimeout
// when the first bytes of a head arrive and applies it to the whole head. The
// observer parses every byte of such a head, which takes about as long as the
// 300 ms stall timeout that the tests use on a slow runner (the Windows CI
// runner, or a race build on one CPU). When the timeout expires first, net/http
// closes the connection with the rest of the head unread. The kernel then
// sends a TCP reset, which discards the 200 response that the client has not
// read yet, and the test fails with a connection reset before it reaches the
// stall that it tests.
//
// The suspension covers only the large head and its response. net/http arms
// the timeout of the stall that follows when the stall bytes arrive, after
// the test resumed the deadlines, so the timeout under test is unchanged.
// Deadlines in the past are never ignored: net/http uses one to interrupt its
// background read. Remove this when the stall timeout is longer than the
// slowest transfer of the large head by a wide margin.
func (l *readBoundaries) suspendReadDeadlines(suspended bool) {
	l.readDeadlinesSuspended.Store(suspended)
}

// set arms the next qualifying read of any accepted connection. The mode
// applies when that read returns.
func (l *readBoundaries) set(mode readBoundary) {
	l.mode.Store(int32(mode))
}

// setAtKeepAliveWait waits until net/http is blocked in the Peek(4) read of
// its keep-alive wait and then arms mode for that read. Call it after the
// response before the head and before writing that head.
//
// The test must not write the head earlier. net/http writes the response
// before it stops the one-byte background read of the finished request. A
// head that arrives in that window loses its first byte to that read, and the
// keep-alive wait then reads the rest through 4095 bytes of its buffer, which
// is not a qualifying read: the mode does not apply and the head is not cut
// as the test requires.
func (l *readBoundaries) setAtKeepAliveWait(t *testing.T, mode readBoundary) {
	t.Helper()
	// Between the response and the head no other full-buffer read is in
	// progress: the read of the earlier head returned before its handler ran,
	// and the background read during the handler reads one byte.
	deadline := time.Now().Add(5 * time.Second)
	for l.fullReads.Load() == 0 {
		if !time.Now().Before(deadline) {
			t.Fatal("timed out waiting for the keep-alive read of net/http")
		}
		time.Sleep(time.Millisecond)
	}
	l.set(mode)
}

func (l *readBoundaries) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &boundedConn{Conn: conn, owner: l}, nil
}

type boundedConn struct {
	net.Conn
	owner *readBoundaries
	// held is the part of an earlier read that a short read held back. Only
	// the goroutine that reads the connection touches it.
	held []byte
}

func (c *boundedConn) SetReadDeadline(t time.Time) error {
	if c.owner.readDeadlinesSuspended.Load() && t.After(time.Now()) {
		return nil
	}
	return c.Conn.SetReadDeadline(t)
}

// CloseWrite forwards the half-close that net/http sends after it writes an
// error response, so the test connection ends like a production one: the peer
// reads EOF and not a reset. A wrapped connection without a write half, such as
// readerConn, has nothing to close.
func (c *boundedConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func (c *boundedConn) Read(p []byte) (int, error) {
	if len(c.held) > 0 {
		n := copy(p, c.held)
		c.held = c.held[n:]
		return n, nil
	}
	// Only the read through the full connection buffer is the keep-alive wait;
	// the one-byte background read during a handler must not use up the mode.
	if len(p) < connReadBufferBytes {
		return c.Conn.Read(p)
	}
	c.owner.fullReads.Add(1)
	n, err := c.Conn.Read(p)
	c.owner.fullReads.Add(-1)
	if n == 0 || err != nil {
		return n, err
	}
	switch readBoundary(c.owner.mode.Load()) {
	case readBoundaryFullPrebuffer:
		if !c.owner.mode.CompareAndSwap(int32(readBoundaryFullPrebuffer), int32(readBoundaryOff)) {
			return n, nil
		}
		if n < connReadBufferBytes {
			more, err := io.ReadFull(c.Conn, p[n:connReadBufferBytes])
			n += more
			if err != nil {
				return n, err
			}
		}
	case readBoundaryShortPrebuffer:
		if !c.owner.mode.CompareAndSwap(int32(readBoundaryShortPrebuffer), int32(readBoundaryOff)) {
			return n, nil
		}
		if n < shortPrebufferBytes {
			// Fill the short prebuffer before the keep-alive peek can read again.
			more, err := io.ReadFull(c.Conn, p[n:shortPrebufferBytes])
			return n + more, err
		}
		if n > shortPrebufferBytes {
			c.held = append([]byte(nil), p[shortPrebufferBytes:n]...)
			n = shortPrebufferBytes
		}
	}
	return n, nil
}

type readerConn struct {
	net.Conn
	reader io.Reader
}

func (c readerConn) Read(p []byte) (int, error) {
	return c.reader.Read(p)
}

func TestBoundedConnCloseWrite(t *testing.T) {
	t.Run("forwards the half-close to a TCP connection", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		defer ln.Close()
		handoff := startAcceptHandoff(t, ln.Accept, ln)
		client, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer client.Close()
		serverSide := handoff.receive(t)
		defer serverSide.Close()
		deadline := time.Now().Add(5 * time.Second)
		_ = client.SetDeadline(deadline)
		_ = serverSide.SetDeadline(deadline)

		conn := &boundedConn{Conn: serverSide, owner: &readBoundaries{}}
		if err := conn.CloseWrite(); err != nil {
			t.Fatalf("CloseWrite: %v", err)
		}
		if n, err := client.Read(make([]byte, 1)); n != 0 || err != io.EOF {
			t.Errorf("client read after CloseWrite = %d, %v; want EOF", n, err)
		}
		// The read direction stays open after the half-close.
		if _, err := io.WriteString(client, "x"); err != nil {
			t.Fatalf("client write: %v", err)
		}
		got := make([]byte, 1)
		if _, err := io.ReadFull(conn, got); err != nil || string(got) != "x" {
			t.Errorf("server read %q, %v; want %q after CloseWrite", got, err, "x")
		}
	})
	t.Run("is a no-op without a write half", func(t *testing.T) {
		conn := &boundedConn{Conn: readerConn{reader: strings.NewReader("")}, owner: &readBoundaries{}}
		if err := conn.CloseWrite(); err != nil {
			t.Fatalf("CloseWrite: %v", err)
		}
	})
}

func TestShortPrebufferReadBoundary(t *testing.T) {
	data := strings.Repeat("0123456789", connReadBufferBytes/10+1)
	for _, tc := range []struct {
		name   string
		reader io.Reader
	}{
		{"segmented initial reads", io.MultiReader(
			strings.NewReader(data[:1]),
			strings.NewReader(data[1:3]),
			strings.NewReader(data[3:]),
		)},
		{"full initial read", strings.NewReader(data)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bounds := &readBoundaries{}
			bounds.set(readBoundaryShortPrebuffer)
			conn := &boundedConn{Conn: readerConn{reader: tc.reader}, owner: bounds}
			reader := bufio.NewReaderSize(conn, connReadBufferBytes)

			// Match the keep-alive wait in net/http.
			if _, err := reader.Peek(4); err != nil {
				t.Fatalf("peek: %v", err)
			}
			if got := reader.Buffered(); got != shortPrebufferBytes {
				t.Fatalf("buffered bytes after peek = %d, want %d", got, shortPrebufferBytes)
			}
			got, err := io.ReadAll(reader)
			if err != nil {
				t.Fatalf("read all: %v", err)
			}
			if string(got) != data {
				t.Errorf("read after peek did not preserve the input stream (read %d bytes, want %d)", len(got), len(data))
			}
		})
	}
}

// serveObservedBounded is serveObservedWith on a listener whose reads the test
// controls through the returned readBoundaries. The checkpoint is the third
// result, as in the other serveObserved helpers.
func serveObservedBounded(t *testing.T, handler http.HandlerFunc, configure func(*http.Server)) (string, *lockedBuffer, *closeCheckpoint, *readBoundaries) {
	t.Helper()
	var bounds *readBoundaries
	addr, logs, closed := serveObservedOn(t, handler, configure, func(listener net.Listener) net.Listener {
		bounds = &readBoundaries{Listener: listener}
		return bounds
	})
	return addr, logs, closed, bounds
}

func countRecords(logs *lockedBuffer, msg string) int {
	return strings.Count(logs.String(), `"msg":"`+msg+`"`)
}

// TestHandlerResponseBytesAreNeverARejection writes, as the body of a handler's
// own response, the bytes that net/http writes for a rejection. net/http
// flushes the buffered end of that body after the handler returned, with the
// connection already past the handler call, so it must not be logged as a
// rejection next to the request's own http_request record.
func TestHandlerResponseBytesAreNeverARejection(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		// request is sent after the first one in the same write when non-empty.
		pipelined string
	}{
		{"mimics a 400", directBadRequest, ""},
		{"mimics a 417 for a pipelined request", expectationFailedResponse, "GET /bad HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr, logs, closed := serveObserved(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/probe" {
					return
				}
				w.Header().Set("Content-Length", strconv.Itoa(len(tc.body)))
				w.WriteHeader(http.StatusOK)
				// Send the headers on their own, so that the body is the first
				// bytes of the final write that net/http makes after the handler.
				if err := http.NewResponseController(w).Flush(); err != nil {
					t.Errorf("flush: %v", err)
				}
				_, _ = io.WriteString(w, tc.body)
			})
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			request := "GET /probe HTTP/1.1\r\nHost: t\r\n"
			if tc.pipelined == "" {
				request += "Connection: close\r\n"
			}
			if _, err := io.WriteString(conn, request+"\r\n"+tc.pipelined); err != nil {
				t.Fatalf("write: %v", err)
			}
			response := readUntilServerClose(t, conn)
			if !bytes.Contains(response, []byte(tc.body)) {
				t.Fatalf("response = %q, want the handler's body", response)
			}
			// The client saw EOF, but net/http runs the close hook after it closed the
			// socket, and that hook can still log a rejection. Count only after it
			// returned.
			closed.wait(t)
			if tc.pipelined != "" {
				// The pipelined request is the 417 that net/http answers itself, and
				// it is logged once, by the observer, after the handler's response.
				if got := countRecords(logs, "http_request"); got != 2 {
					t.Errorf("http_request records = %d, want 2: %s", got, logs.String())
				}
			} else if got := countRecords(logs, "http_request"); got != 1 {
				t.Errorf("http_request records = %d, want 1: %s", got, logs.String())
			}
			if got := countRecords(logs, "http_request_rejected"); got != 0 {
				t.Errorf("http_request_rejected records = %d, want none: %s", got, logs.String())
			}
		})
	}
}

// writeCheckpoints wraps the connections that a listener accepts, below the
// observer, and snapshots the log at every outbound write that starts a 417
// response. The observer logs a rejection before it forwards the write, so a
// snapshot shows what the observer decided about exactly that write.
type writeCheckpoints struct {
	net.Listener
	mu   sync.Mutex
	logs *lockedBuffer
	// status417 holds one snapshot per write that starts with a 417 status
	// line, in write order.
	status417 []string
}

func (l *writeCheckpoints) setLogs(logs *lockedBuffer) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.logs = logs
}

func (l *writeCheckpoints) snapshots() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.status417...)
}

func (l *writeCheckpoints) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &checkpointConn{Conn: conn, owner: l}, nil
}

type checkpointConn struct {
	net.Conn
	owner *writeCheckpoints
}

func (c *checkpointConn) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte("HTTP/1.1 417 ")) {
		c.owner.mu.Lock()
		if c.owner.logs != nil {
			c.owner.status417 = append(c.owner.status417, c.owner.logs.String())
		}
		c.owner.mu.Unlock()
	}
	return c.Conn.Write(p)
}

// pipelinedProbeHead and pipelinedBadHead are the fixture of the pipelined 417
// checkpoints: the heads of /probe and of /bad, which carries an unsupported
// Expect header.
const (
	pipelinedProbeHead = "GET /probe HTTP/1.1\r\nHost: t\r\n\r\n"
	pipelinedBadHead   = "GET /bad HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
)

// pipelinedRejectionCheckpoints serves the pipelined 417 scenario of
// TestHandlerResponseBytesAreNeverARejection and returns the log snapshots of
// the two writes that start a 417 response: the handler's own body, flushed
// after the handler returned, and the 417 that net/http writes for the
// pipelined request. When clearAtHandlerReturn is set, the server ends the
// response at handler return, which is the regression that the checkpoints
// must detect.
//
// The first read of the connection below the observer returns both heads, so
// the observer has queued /bad before the /probe handler starts, whatever the
// TCP read boundaries are. When split is set, the reads below that first read
// return /probe and /bad in separate chunks, which it merges.
func pipelinedRejectionCheckpoints(t *testing.T, clearAtHandlerReturn, split bool) []string {
	t.Helper()
	checkpoints := &writeCheckpoints{}
	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/probe" {
			return
		}
		if clearAtHandlerReturn {
			if obs := observerFrom(r.Context()); obs != nil {
				// The handler's deferred call runs before net/http flushes the
				// buffered body, like handlerFinished in logRequests.
				defer obs.responseFinished()
			}
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(expectationFailedResponse)))
		w.WriteHeader(http.StatusOK)
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush: %v", err)
		}
		_, _ = io.WriteString(w, expectationFailedResponse)
	}
	const request = pipelinedProbeHead + pipelinedBadHead
	addr, logs, _ := serveObservedClosing(t, handler, nil, func(l net.Listener) net.Listener {
		if split {
			l = splitListener{Listener: l, limit: len(pipelinedProbeHead)}
		}
		checkpoints.Listener = firstReadListener{Listener: l, want: len(request)}
		return checkpoints
	}, nil)
	checkpoints.setLogs(logs)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatalf("write: %v", err)
	}
	readUntilServerClose(t, conn)
	return checkpoints.snapshots()
}

// pipelinedRejectionViolations lists what the two snapshots of
// pipelinedRejectionCheckpoints get wrong. At the handler's own body write only
// the handler's record may exist; the 417 record must appear exactly once, at
// the write of the 417 that net/http made for the pipelined request.
func pipelinedRejectionViolations(snapshots []string) []string {
	if len(snapshots) != 2 {
		return []string{fmt.Sprintf("got %d writes that start a 417, want 2", len(snapshots))}
	}
	var violations []string
	body, rejection := snapshots[0], snapshots[1]
	if got := strings.Count(body, `"msg":"http_request"`); got != 1 {
		violations = append(violations, fmt.Sprintf("at the body write: http_request records = %d, want 1 (the handler's)", got))
	}
	if strings.Contains(body, `"status":417`) || strings.Contains(body, `"path":"/bad"`) {
		violations = append(violations, "at the body write: the 417 of the pipelined request is already logged")
	}
	if got := strings.Count(rejection, `"msg":"http_request"`); got != 2 {
		violations = append(violations, fmt.Sprintf("at the 417 write: http_request records = %d, want 2", got))
	}
	if got := strings.Count(rejection, pipelinedBadRecord); got != 1 {
		violations = append(violations, fmt.Sprintf("at the 417 write: 417 records = %d, want exactly 1", got))
	}
	return violations
}

// pipelinedBadRecord is the part of the /bad record that identifies its path
// and its 417 status.
const pipelinedBadRecord = `"path":"/bad","status":417`

// pipelinedEarlyClaimDeviations lists how the snapshots of the control differ
// from the exact early claim of a response that ends at handler return: both
// 417 writes were observed, the /bad 417 record is already present at the
// handler's body write, and the rejection write leaves that count at one.
// Anything else, such as a missing write, is not the regression that the
// control stands for and must fail it.
func pipelinedEarlyClaimDeviations(snapshots []string) []string {
	if len(snapshots) != 2 {
		return []string{fmt.Sprintf("got %d writes that start a 417, want 2", len(snapshots))}
	}
	var deviations []string
	body, rejection := snapshots[0], snapshots[1]
	if got := strings.Count(body, pipelinedBadRecord); got != 1 {
		deviations = append(deviations, fmt.Sprintf("at the body write: /bad 417 records = %d, want 1 (the early claim)", got))
	}
	if got := strings.Count(rejection, pipelinedBadRecord); got != 1 {
		deviations = append(deviations, fmt.Sprintf("at the 417 write: /bad 417 records = %d, want the early claim to stay at 1", got))
	}
	return deviations
}

// TestPipelinedRejectionIsClaimedByTheRejectionWrite shows which outbound write
// triggers the rejection claim in the pipelined 417 case. The control ends the
// response at handler return, and the checkpoints must then show the early
// claim at the handler's body write, which proves that they can tell the two
// writes apart. Both cases run with the heads in one read and in separate
// chunks, which the fixture merges before the observer sees them.
func TestPipelinedRejectionIsClaimedByTheRejectionWrite(t *testing.T) {
	for _, split := range []bool{false, true} {
		name := "heads as TCP delivers them"
		if split {
			name = "heads in separate chunks"
		}
		t.Run(name, func(t *testing.T) {
			t.Run("claims at the 417 write only", func(t *testing.T) {
				for _, v := range pipelinedRejectionViolations(pipelinedRejectionCheckpoints(t, false, split)) {
					t.Error(v)
				}
			})
			t.Run("control: clearing responding at handler return is detected", func(t *testing.T) {
				snapshots := pipelinedRejectionCheckpoints(t, true, split)
				for _, v := range pipelinedEarlyClaimDeviations(snapshots) {
					t.Error(v)
				}
				// The same snapshots must fail the normal assertions at the body
				// write, so the control cannot pass for an unrelated reason.
				if len(snapshots) == 2 && !strings.Contains(strings.Join(pipelinedRejectionViolations(snapshots), "\n"), "the 417 of the pipelined request is already logged") {
					t.Error("the checkpoints did not detect a response that ends at handler return")
				}
			})
		})
	}
}

// TestObservedHTTP10ExpectationFailedWithoutKeepAlives sends an HTTP/1.0
// request with an unsupported Expect header to a server with keep-alives
// disabled. net/http then answers 417 without a Connection header, and the
// observer must still log the request once. The HTTP/1.1 form, which carries
// Connection: close, is the control.
func TestObservedHTTP10ExpectationFailedWithoutKeepAlives(t *testing.T) {
	for _, tc := range []struct {
		name            string
		version         string
		wantConnClose   bool
		wantStatusStart string
	}{
		{"HTTP/1.0 has no Connection header", "HTTP/1.0", false, "HTTP/1.0 417 "},
		{"HTTP/1.1 keeps Connection close", "HTTP/1.1", true, "HTTP/1.1 417 "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr, logs, closed := serveObservedWith(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			}, func(srv *http.Server) {
				srv.SetKeepAlivesEnabled(false)
			})
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			request := "GET /bad " + tc.version + "\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
			if _, err := io.WriteString(conn, request); err != nil {
				t.Fatalf("write: %v", err)
			}
			response := string(readUntilServerClose(t, conn))
			if !strings.HasPrefix(response, tc.wantStatusStart) {
				t.Fatalf("response = %q, want it to start with %q", response, tc.wantStatusStart)
			}
			if got := strings.Contains(response, "\r\nConnection: close\r\n"); got != tc.wantConnClose {
				t.Fatalf("response = %q, Connection: close present = %v, want %v", response, got, tc.wantConnClose)
			}
			// Wait for the close hook so that the event stream is complete,
			// then count every observer event, rejected ones included.
			closed.wait(t)
			requireSingleRequestEvent(t, logs.String(), observerEvent{Msg: "http_request", Path: "/bad", Status: 417, Bytes: 0, Method: http.MethodGet})
		})
	}
}

// observerEvent is the part of an http_request or http_request_rejected
// record that the 417 tests compare.
type observerEvent struct {
	Msg    string `json:"msg"`
	Path   string `json:"path"`
	Status int    `json:"status"`
	Bytes  int64  `json:"bytes"`
	Method string `json:"method"`
}

// errorReporter is the part of testing.TB that requireSingleRequestEvent
// needs, so that a test can run the helper against a fake reporter.
type errorReporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// requireSingleRequestEvent reports an error unless logs holds exactly one
// request event, http_request or http_request_rejected, and that event equals
// want. Records with other messages are ignored.
func requireSingleRequestEvent(t errorReporter, logs string, want observerEvent) {
	t.Helper()
	var events []observerEvent
	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		if line == "" {
			continue
		}
		var entry observerEvent
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Errorf("log line %q is not JSON: %v", line, err)
			return
		}
		if entry.Msg == "http_request" || entry.Msg == "http_request_rejected" {
			events = append(events, entry)
		}
	}
	if len(events) != 1 || events[0] != want {
		t.Errorf("request events = %+v, want exactly [%+v]: %s", events, want, logs)
	}
}

// fakeReporter records the errors that requireSingleRequestEvent reports.
type fakeReporter struct{ errors []string }

func (f *fakeReporter) Helper() {}

func (f *fakeReporter) Errorf(format string, args ...any) {
	f.errors = append(f.errors, fmt.Sprintf(format, args...))
}

// TestRequireSingleRequestEvent is the negative control of the 417 fixture: the
// helper accepts one matching event and rejects extra, missing or different
// events, including an added http_request_rejected record.
func TestRequireSingleRequestEvent(t *testing.T) {
	want := observerEvent{Msg: "http_request", Path: "/bad", Status: 417, Method: "GET"}
	good := `{"msg":"http_request","path":"/bad","status":417,"bytes":0,"method":"GET"}` + "\n"
	rejected := `{"msg":"http_request_rejected","path":"/bad","status":417,"bytes":0,"method":"GET"}` + "\n"
	other := `{"msg":"server_started"}` + "\n"
	for _, tc := range []struct {
		name    string
		logs    string
		wantErr bool
	}{
		{"one matching event", other + good, false},
		{"extra rejected record", good + rejected, true},
		{"extra second record", good + good, true},
		{"only a rejected record", rejected, true},
		{"no event", other, true},
		{"wrong method", strings.Replace(good, "GET", "POST", 1), true},
		{"wrong status", strings.Replace(good, "417", "400", 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reporter fakeReporter
			requireSingleRequestEvent(&reporter, tc.logs, want)
			if got := len(reporter.errors) > 0; got != tc.wantErr {
				t.Errorf("reported errors = %v, want error = %v", reporter.errors, tc.wantErr)
			}
		})
	}
}

// requestRecord is the part of an http_request record that the 417 tests
// compare.
type requestRecord struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Status int    `json:"status"`
	Bytes  int64  `json:"bytes"`
}

// requestRecords returns the http_request records in logs, in log order.
func requestRecords(t *testing.T, logs *lockedBuffer) []requestRecord {
	t.Helper()
	var records []requestRecord
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var entry struct {
			Msg string `json:"msg"`
			requestRecord
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q is not JSON: %v", line, err)
		}
		if entry.Msg == "http_request" {
			records = append(records, entry.requestRecord)
		}
	}
	return records
}

// TestObservedOptionsStarRequestThenUnsupportedExpect sends a server-wide
// "OPTIONS *" request and then a request with an unsupported Expect header on
// one connection. The observed server sets DisableGeneralOptionsHandler, as
// newServer does, so the handler sees "OPTIONS *" and the observer pairs the
// later 417 with its own request. With the field left false, net/http answers
// "OPTIONS *" itself, the observer keeps its entry queued and the 417 is lost.
func TestObservedOptionsStarRequestThenUnsupportedExpect(t *testing.T) {
	addr, logs, closed := serveObserved(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	const request = "OPTIONS * HTTP/1.1\r\nHost: t\r\n\r\n" +
		"GET /b HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatalf("write: %v", err)
	}
	response := readUntilServerClose(t, conn)
	text := string(response)
	i200 := strings.Index(text, "HTTP/1.1 200 ")
	i417 := strings.Index(text, "HTTP/1.1 417 ")
	if i200 < 0 || i417 < i200 || !strings.Contains(text[i417:], "Connection: close") {
		t.Fatalf("response = %q, want 200 and then 417 with Connection: close", text)
	}
	// The records below are exact, so wait for the close hook that can still
	// log a rejection after the client saw EOF.
	closed.wait(t)

	var records []struct {
		Msg    string `json:"msg"`
		Method string `json:"method"`
		Path   string `json:"path"`
		Status int    `json:"status"`
	}
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var entry struct {
			Msg    string `json:"msg"`
			Method string `json:"method"`
			Path   string `json:"path"`
			Status int    `json:"status"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q is not JSON: %v", line, err)
		}
		records = append(records, entry)
	}
	if len(records) != 2 {
		t.Fatalf("records = %+v, want exactly two http_request records: %s", records, logs.String())
	}
	for i, want := range []struct {
		method, path string
		status       int
	}{{"OPTIONS", "*", 200}, {"GET", "/b", 417}} {
		got := records[i]
		if got.Msg != "http_request" || got.Method != want.method || got.Path != want.path || got.Status != want.status {
			t.Errorf("record %d = %+v, want http_request %s %s %d", i, got, want.method, want.path, want.status)
		}
	}
}

// TestHandlerExpectationFailedIsNotClaimedAsARejection pipelines a request with
// an unsupported Expect header behind a request whose handler answers 417
// itself. The Expect request is queued as the oldest pending request when the
// handler's response is flushed, so a handler 417 that carries Connection: close
// has the same bytes as the 417 that net/http writes for a rejection. The
// observer must not claim those bytes: net/http never read or answered the
// Expect request when the handler closes the connection.
func TestHandlerExpectationFailedIsNotClaimedAsARejection(t *testing.T) {
	const (
		teapot  = "GET /teapot HTTP/1.1\r\nHost: t\r\n\r\n"
		missing = "GET /missing HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
	)
	for _, tc := range []struct {
		name string
		// handlerClose makes the /teapot handler send Connection: close with its 417.
		handlerClose bool
		// request is written to the connection in one write.
		request string
		// splitAt, when positive, caps the reads below the first-read fixture
		// at that many bytes, so that the heads arrive in separate chunks.
		splitAt int
		// statuses is the number of 417 status lines the client must read.
		statuses int
		records  []requestRecord
	}{
		{
			name:         "handler 417 with Connection close logs only the handler's request",
			handlerClose: true,
			request:      teapot + missing,
			statuses:     1,
			records:      []requestRecord{{Method: "GET", Path: "/teapot", Status: 417, Bytes: 0}},
		},
		{
			name:         "handler 417 with Connection close and heads in separate chunks logs only the handler's request",
			handlerClose: true,
			request:      teapot + missing,
			splitAt:      len(teapot),
			statuses:     1,
			records:      []requestRecord{{Method: "GET", Path: "/teapot", Status: 417, Bytes: 0}},
		},
		{
			name:         "handler 417 without Connection close still logs the request that net/http rejects",
			handlerClose: false,
			request:      teapot + missing,
			statuses:     2,
			records: []requestRecord{
				{Method: "GET", Path: "/teapot", Status: 417, Bytes: 0},
				{Method: "GET", Path: "/missing", Status: 417, Bytes: 0},
			},
		},
		{
			name:     "a lone Expect request is logged once",
			request:  missing,
			statuses: 1,
			records:  []requestRecord{{Method: "GET", Path: "/missing", Status: 417, Bytes: 0}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A closing handler responds only after the connection read both
			// heads, so that its close cannot race the read of the second head.
			gate := newHeadGate(len(tc.request), headReadTimeout)
			addr, logs, closed := serveObservedOn(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/teapot" {
					return
				}
				if tc.handlerClose {
					gate.hold()
					w.Header().Set("Connection", "close")
				}
				w.WriteHeader(http.StatusExpectationFailed)
			}, nil, func(l net.Listener) net.Listener {
				if tc.splitAt > 0 {
					l = splitListener{Listener: l, limit: tc.splitAt}
				}
				return gate.wrap(l)
			})
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.WriteString(conn, tc.request); err != nil {
				t.Fatalf("write: %v", err)
			}
			// net/http closes the connection after a 417 with Connection: close, and
			// after its own 417, so the read ends at EOF.
			response := readUntilServerClose(t, conn)
			gate.requireReleasedAfterRead(t)
			if got := bytes.Count(response, []byte("HTTP/1.1 417 Expectation Failed\r\n")); got != tc.statuses {
				t.Errorf("417 status lines = %d, want %d: %q", got, tc.statuses, response)
			}
			// The observer logs a net/http rejection before it writes the response,
			// and the request logger logs after the handler returns, which is before
			// net/http flushes the handler's response. The client has read to EOF, so
			// every record exists; the connection teardown is the only thing left, so
			// wait for the close hook, which can still log a rejection.
			closed.wait(t)
			if got := requestRecords(t, logs); !reflect.DeepEqual(got, tc.records) {
				t.Errorf("http_request records = %+v, want %+v: %s", got, tc.records, logs.String())
			}
			if got := countRecords(logs, "http_request_rejected"); got != 0 {
				t.Errorf("http_request_rejected records = %d, want none: %s", got, logs.String())
			}
		})
	}
}

// TestLeadingCRLFAfterAPostKeepsTheConnectionObserved sends raw bytes to a real
// net/http server. net/http discards up to four leading CR or LF bytes after a
// POST, so it answers the request that follows (here a 417) and the observer
// must still log that 417; with five bytes or after another method net/http
// answers 400, which is an http_request_rejected record.
//
// A case sends no bytes after the bytes that net/http answers with a closing
// response. net/http closes the socket right after a 400 without reading the
// rest, so bytes that arrive later make the server's OS reset the connection.
// Windows then discards the response that the client has not read yet, and
// the client reads nothing.
func TestLeadingCRLFAfterAPostKeepsTheConnectionObserved(t *testing.T) {
	const (
		post   = "POST /post HTTP/1.1\r\nHost: t\r\nContent-Length: 0\r\n\r\n"
		get    = "GET /get HTTP/1.1\r\nHost: t\r\n\r\n"
		expect = "GET /missing HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
	)
	for _, tc := range []struct {
		name string
		// writes are sent one by one over one connection. The last write
		// completes the request that net/http answers with a closing response.
		writes []string
		// statuses are the response statuses the client must read, in order.
		statuses []string
		// records are the substrings that the http_request records contain in
		// order; rejected is the number of http_request_rejected records.
		records  []string
		rejected int
		// rejectedReason and rejectedStatus are the reason and the status of the
		// one http_request_rejected record, when rejected is 1.
		rejectedReason RejectionReason
		rejectedStatus int
	}{
		{
			name:     "POST, CRLF, unsupported expectation",
			writes:   []string{post, "\r\n", expect},
			statuses: []string{"200", "417"},
			records:  []string{`"path":"/post","status":200`, `"path":"/missing","status":417`},
		},
		{
			name:     "POST, CRLF, normal request",
			writes:   []string{post, "\r\n", get, get},
			statuses: []string{"200", "200", "200"},
			records:  []string{`"path":"/post"`, `"path":"/get"`, `"path":"/get"`},
		},
		{
			name:     "POST, four bytes, unsupported expectation",
			writes:   []string{post, "\r\n\r\n", expect},
			statuses: []string{"200", "417"},
			records:  []string{`"path":"/post"`, `"path":"/missing","status":417`},
		},
		{
			// net/http discards four bytes and rejects the fifth as an empty
			// request line, before any request that follows.
			name:     "POST, five bytes",
			writes:   []string{post, "\r\n\r\n\n"},
			statuses: []string{"200", "400"},
			records:  []string{`"path":"/post"`},
			rejected: 1,

			rejectedReason: RejectionMalformedRequest,
			rejectedStatus: http.StatusBadRequest,
		},
		{
			// net/http rejects the empty request line at once.
			name:     "CRLF as the first bytes",
			writes:   []string{"\r\n"},
			statuses: []string{"400"},
			rejected: 1,

			rejectedReason: RejectionMalformedRequest,
			rejectedStatus: http.StatusBadRequest,
		},
		{
			// net/http waits for four bytes before it reads the request that
			// follows a keep-alive response, so it reads the CRLF together with
			// the expectation request and then rejects the empty request line.
			// No bytes arrive after the rejection.
			name:     "GET, CRLF",
			writes:   []string{get, "\r\n", expect},
			statuses: []string{"200", "400"},
			records:  []string{`"path":"/get"`},
			rejected: 1,

			rejectedReason: RejectionMalformedRequest,
			rejectedStatus: http.StatusBadRequest,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr, logs, closed := serveObserved(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "ok")
			})
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			for _, w := range tc.writes {
				if _, err := io.WriteString(conn, w); err != nil {
					t.Fatalf("write: %v", err)
				}
				// Separate reads, so the parsing cannot depend on the writes
				// arriving together.
				time.Sleep(30 * time.Millisecond)
			}
			// Every case ends with a response that closes the connection, except
			// the keep-alive one, which the client ends itself.
			if tc.name == "POST, CRLF, normal request" {
				time.Sleep(100 * time.Millisecond)
				_ = conn.(*net.TCPConn).CloseWrite()
			}
			response, err := io.ReadAll(conn)
			if err != nil {
				t.Errorf("read: %v after %q", err, response)
			}
			// A handler body has no line end, so find the status lines anywhere.
			var got []string
			for _, m := range regexp.MustCompile(`HTTP/1\.1 (\d{3}) `).FindAllStringSubmatch(string(response), -1) {
				got = append(got, m[1])
			}
			if !reflect.DeepEqual(got, tc.statuses) {
				t.Errorf("response statuses = %v, want %v: %q", got, tc.statuses, response)
			}
			// The records are written before the responses, but the logger of the
			// last request may still be finishing when the client sees the close.
			deadline := time.Now().Add(2 * time.Second)
			for countRecords(logs, "http_request") < len(tc.records) && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			var lines []string
			for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
				if strings.Contains(line, `"msg":"http_request"`) {
					lines = append(lines, line)
				}
			}
			if len(lines) != len(tc.records) {
				t.Fatalf("http_request records = %d, want %d: %s", len(lines), len(tc.records), logs.String())
			}
			for i, want := range tc.records {
				if !strings.Contains(lines[i], want) {
					t.Errorf("record %d = %s, want it to contain %s", i, lines[i], want)
				}
			}
			// The close hook runs after the client saw EOF and can still log the
			// rejection; count only once it returned.
			closed.wait(t)
			if got := countRecords(logs, "http_request_rejected"); got != tc.rejected {
				t.Errorf("http_request_rejected records = %d, want %d: %s", got, tc.rejected, logs.String())
			}
			if tc.rejected == 1 {
				requireOneRejection(t, logs, tc.rejectedReason, tc.rejectedStatus)
			}
		})
	}
}

// readUntilServerClose requires the reader to reach EOF. If the read fails,
// for example on a client deadline or a reset, it reports the bytes received.
func readUntilServerClose(t *testing.T, reader io.Reader) []byte {
	t.Helper()
	response, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read until the server closed the connection: %v after %q", err, response)
	}
	return response
}

// TestLeadingCRLFAfterAPostThenStallIsAHeaderReadTimeout stalls a real net/http
// server after a POST and four leading CR and LF bytes. net/http waits for four
// bytes of the next request under IdleTimeout, discards them and then reads the
// head under ReadHeaderTimeout, so the stall is a header read timeout although
// the observer's head buffer is empty (the bytes were skipped). The same stall
// without the extra bytes is the keep-alive wait and is not logged.
func TestLeadingCRLFAfterAPostThenStallIsAHeaderReadTimeout(t *testing.T) {
	const (
		headerTimeout = 200 * time.Millisecond
		post          = "POST /post HTTP/1.1\r\nHost: t\r\nContent-Length: 0\r\n\r\n"
	)
	for _, tc := range []struct {
		name string
		// idleTimeout is long enough that only ReadHeaderTimeout can expire in time
		// when net/http reads a head, and short enough for the idle case to expire.
		idleTimeout time.Duration
		writes      []string
		wantLogged  bool
	}{
		{"POST, four leading bytes, stall", time.Hour, []string{post, "\r\n\r\n"}, true},
		{"POST, stall", 3 * headerTimeout, []string{post}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr, logs, closed := serveObservedClosing(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "ok")
			}, func(srv *http.Server) {
				srv.ReadHeaderTimeout = headerTimeout
				srv.IdleTimeout = tc.idleTimeout
			}, nil, nil)
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			for _, w := range tc.writes {
				if _, err := io.WriteString(conn, w); err != nil {
					t.Fatalf("write: %v", err)
				}
				// Separate reads, so the parsing cannot depend on the writes
				// arriving together.
				time.Sleep(30 * time.Millisecond)
			}
			// net/http closes the connection without a response once the timeout
			// expires, which the client sees as the end of the stream after the
			// response to the POST.
			response := readUntilServerClose(t, conn)
			if got := strings.Count(string(response), "HTTP/1.1 "); got != 1 {
				t.Fatalf("responses = %d, want only the one to the POST: %q", got, response)
			}
			// The close hook runs after the client sees EOF; count only once it returned.
			closed.wait(t)
			got := countRecords(logs, "http_request_rejected")
			if tc.wantLogged {
				requireOneRejection(t, logs, RejectionHeaderReadTimeout, 0)
			} else if got != 0 {
				t.Errorf("http_request_rejected records = %d, want none for the keep-alive wait: %s", got, logs.String())
			}
		})
	}
}

// TestCloseCheckpointWaitsForADelayedCloseHook holds the real close hook after
// the client saw EOF. The record is not logged until the hook runs, and the
// checkpoint reports the connection only after the hook returned, so an
// assertion that waits on it sees the exact count.
func TestCloseCheckpointWaitsForADelayedCloseHook(t *testing.T) {
	const post = "POST /post HTTP/1.1\r\nHost: t\r\nContent-Length: 0\r\n\r\n"
	hold := newCloseHold(t)
	addr, logs, closed := serveObservedClosing(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}, func(srv *http.Server) {
		srv.ReadHeaderTimeout = 200 * time.Millisecond
		srv.IdleTimeout = time.Hour
	}, nil, hold)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	for _, w := range []string{post, "\r\n\r\n"} {
		if _, err := io.WriteString(conn, w); err != nil {
			t.Fatalf("write: %v", err)
		}
		time.Sleep(30 * time.Millisecond)
	}
	readUntilServerClose(t, conn)
	// The client saw EOF, but net/http may reach the held callback much later.
	// Wait until it was entered, so that the absence checks below observe the
	// state after a checkpoint that is emitted at callback entry would have fired.
	hold.waitEntered(t)
	// The real hook is held, so nothing is logged and the checkpoint has not
	// fired. The grace period gives a premature signal time to arrive.
	select {
	case <-closed.closed:
		t.Fatal("the checkpoint fired before the close hook returned")
	case <-time.After(100 * time.Millisecond):
	}
	if got := countRecords(logs, "http_request_rejected"); got != 0 {
		t.Fatalf("records before the close hook ran = %d, want 0: %s", got, logs.String())
	}
	hold.release()
	closed.wait(t)
	if got := countRecords(logs, "http_request_rejected"); got != 1 {
		t.Fatalf("records after the close hook returned = %d, want 1: %s", got, logs.String())
	}
}

// closeHold gates the real close hook of serveObservedClosing. gate blocks the
// hook until release runs, and entered is closed when a hook first reaches the
// gate, so that a test can tell a hook that is held from one that net/http has
// not called yet.
type closeHold struct {
	gate    chan struct{}
	entered chan struct{}
	enter   func()
	release func()
}

// newCloseHold returns a closeHold for serveObservedClosing. Its release is
// idempotent and also runs from t.Cleanup, so a test that fails or returns
// before it releases the gate does not leave the held close hook goroutine of
// net/http blocked after the test ended.
func newCloseHold(t *testing.T) *closeHold {
	t.Helper()
	hold := &closeHold{
		gate:    make(chan struct{}),
		entered: make(chan struct{}),
	}
	hold.enter = sync.OnceFunc(func() { close(hold.entered) })
	hold.release = sync.OnceFunc(func() { close(hold.gate) })
	t.Cleanup(hold.release)
	return hold
}

// waitEntered blocks until the held close hook was entered. It fails the test
// when no hook reached the gate in time.
func (h *closeHold) waitEntered(t *testing.T) {
	t.Helper()
	select {
	case <-h.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the held ConnState(StateClosed) hook was not entered in time")
	}
}

// TestCloseHoldIsReleasedWhenTheTestEndsEarly proves that a test that returns
// before it releases the gate, as an early t.Fatal does, still releases it, and
// that releasing it again is safe.
func TestCloseHoldIsReleasedWhenTheTestEndsEarly(t *testing.T) {
	t.Parallel()
	var hold *closeHold
	t.Run("ends early", func(t *testing.T) {
		hold = newCloseHold(t)
		select {
		case <-hold.gate:
			t.Fatal("the gate was released at creation")
		default:
		}
		select {
		case <-hold.entered:
			t.Fatal("the entry signal fired at creation")
		default:
		}
		// Return without releasing, like a test that stopped at an early failure.
	})
	select {
	case <-hold.gate:
	default:
		t.Fatal("the gate stayed closed after the test and its cleanup ended")
	}
	// The explicit release of the normal path and the cleanup both run, so a
	// second call must not panic on a double close. The same holds for the
	// entry signal.
	hold.release()
	hold.enter()
	hold.enter()
}

// TestStallWithFewerThanFourHeadBytesIsNotAHeaderReadTimeout stalls a real
// net/http server after a served request. net/http waits for the first four
// bytes of the next request under IdleTimeout and arms ReadHeaderTimeout only
// once it has them, so a stall after one to three bytes (leading CR and LF bytes
// after a POST included) is the keep-alive wait and is not logged, while four
// bytes or more are a header read timeout. The close time shows which timer
// fired: IdleTimeout is short and ReadHeaderTimeout six times longer.
func TestStallWithFewerThanFourHeadBytesIsNotAHeaderReadTimeout(t *testing.T) {
	const (
		idleTimeout   = 200 * time.Millisecond
		headerTimeout = 1200 * time.Millisecond
		get           = "GET /get HTTP/1.1\r\nHost: t\r\n\r\n"
		post          = "POST /post HTTP/1.1\r\nHost: t\r\nContent-Length: 0\r\n\r\n"
	)
	for _, tc := range []struct {
		name string
		// served is the request that is answered first; empty for a fresh
		// connection.
		served string
		// stall is sent after the served request, then the client goes quiet.
		stall string
		// wantReason is the reason of the one record that is logged; empty when
		// the stall is the keep-alive wait and nothing is logged. A partial line
		// that is not a valid start of a line gets the 400 of net/http when the
		// timer expires, which is logged as the malformed request it is.
		wantReason string
		wantStatus int
	}{
		{"GET, one byte", get, "G", "", 0},
		{"GET, two bytes", get, "GE", "", 0},
		{"GET, three bytes", get, "GET", "", 0},
		{"GET, four bytes", get, "GET ", string(RejectionMalformedRequest), 400},
		{"GET, request line at a line boundary", get, "GET / HTTP/1.1\r\n", string(RejectionHeaderReadTimeout), 0},
		{"POST, one leading CR", post, "\r", "", 0},
		{"POST, CR LF", post, "\r\n", "", 0},
		{"POST, CR LF CR", post, "\r\n\r", "", 0},
		{"POST, four leading CR and LF bytes", post, "\r\n\r\n", string(RejectionHeaderReadTimeout), 0},
		{"GET, no next byte", get, "", "", 0},
		{"fresh connection, nothing", "", "", string(RejectionHeaderReadTimeout), 0},
		{"fresh connection, one byte", "", "G", string(RejectionMalformedRequest), 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			addr, logs, closed := serveObservedClosing(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "ok")
			}, func(srv *http.Server) {
				srv.ReadHeaderTimeout = headerTimeout
				srv.IdleTimeout = idleTimeout
			}, nil, nil)
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
			reader := bufio.NewReader(conn)
			if tc.served != "" {
				if _, err := io.WriteString(conn, tc.served); err != nil {
					t.Fatalf("write: %v", err)
				}
				response, err := http.ReadResponse(reader, nil)
				if err != nil {
					t.Fatalf("read response: %v", err)
				}
				_, _ = io.Copy(io.Discard, response.Body)
				_ = response.Body.Close()
			}
			stalled := time.Now()
			if tc.stall != "" {
				if _, err := io.WriteString(conn, tc.stall); err != nil {
					t.Fatalf("write: %v", err)
				}
			}
			rest := readUntilServerClose(t, reader)
			if tc.wantStatus == 0 && len(rest) != 0 {
				t.Fatalf("unexpected bytes after the stall: %q", rest)
			}
			if tc.wantStatus != 0 && !strings.HasPrefix(string(rest), "HTTP/1.1 "+strconv.Itoa(tc.wantStatus)+" ") {
				t.Fatalf("response after the stall = %q, want a %d", rest, tc.wantStatus)
			}
			elapsed := time.Since(stalled)
			// The close hook runs after the client sees EOF; count only once it returned.
			closed.wait(t)
			got := countRecords(logs, "http_request_rejected")
			if tc.wantReason != "" {
				if elapsed < headerTimeout-200*time.Millisecond {
					t.Errorf("connection closed after %v, want the ReadHeaderTimeout of %v to have fired", elapsed, headerTimeout)
				}
				// The logged status is the one that net/http sent to the client:
				// 400 for the malformed request and 0 for the silent close.
				requireOneRejection(t, logs, RejectionReason(tc.wantReason), tc.wantStatus)
				return
			}
			if elapsed >= headerTimeout-200*time.Millisecond {
				t.Errorf("connection closed after %v, want the IdleTimeout of %v to have fired", elapsed, idleTimeout)
			}
			if got != 0 {
				t.Errorf("http_request_rejected records = %d, want none for the keep-alive wait: %s", got, logs.String())
			}
		})
	}
}

// TestLeadingCRLFDuringTheHandlerKeepsTheRejectedRequestStart sends a leading
// CR while a POST handler still runs, so net/http skips it as the start of the
// next request. After the handler ended, an LF and then a malformed request
// line arrive, and net/http rejects the request with a 400. The logged duration
// starts when the handler ended: the documented anchor is the later of the
// first byte of the request and the end of the last handler.
//
// The test runs on the real http.Server, handler and observer inside a
// testing/synctest bubble over a net.Pipe connection, so the connection
// accept, the CR, the end of the handler, the LF and the rejection are at
// distinct virtual times and the assertion is exact. A duration measured from
// any other of these instants differs from the expected one.
func TestLeadingCRLFDuringTheHandlerKeepsTheRejectedRequestStart(t *testing.T) {
	const (
		post = "POST /slow HTTP/1.1\r\nHost: t\r\nContent-Length: 0\r\n\r\n"
		// Virtual gaps between the instants of the connection. They are all
		// different, so each possible start of the duration gives its own value.
		acceptToPost    = 50 * time.Millisecond
		postToCR        = 200 * time.Millisecond
		crToHandlerDone = 250 * time.Millisecond
		doneToLF        = 300 * time.Millisecond
		lfToRejection   = 400 * time.Millisecond
		// wantDuration is the time from the end of the handler to the rejection.
		wantDuration = doneToLF + lfToRejection
	)
	synctest.Test(t, func(t *testing.T) {
		handlerEntered := make(chan *connObserver, 1)
		handlerRelease := make(chan struct{})
		dial, logs, closedHooks := virtualObservedServer(t, func(w http.ResponseWriter, r *http.Request) {
			handlerEntered <- observerFrom(r.Context())
			<-handlerRelease
			_, _ = io.WriteString(w, "ok")
		}, nil)
		accepted := time.Now()
		conn := dial()
		time.Sleep(acceptToPost)
		conn.write(t, post)
		synctest.Wait()
		var obs *connObserver
		select {
		case obs = <-handlerEntered:
			if obs == nil {
				t.Fatal("request context has no connection observer")
			}
		default:
			t.Fatal("the POST handler did not start")
		}
		time.Sleep(postToCR)
		// One byte per write: net/http reads a single byte in the background
		// while the handler runs.
		leadingCR := time.Now()
		conn.write(t, "\r")
		synctest.Wait()
		obs.mu.Lock()
		skipped := obs.leadingSkipped
		obs.mu.Unlock()
		if skipped != 1 {
			t.Fatalf("leadingSkipped = %d, want 1: the observer must skip the leading CR while the handler runs", skipped)
		}
		time.Sleep(crToHandlerDone)
		close(handlerRelease)
		// The handler returns without virtual time passing, and net/http then
		// waits for the next request, so the end of the handler is now.
		synctest.Wait()
		handlerDone := time.Now()
		time.Sleep(doneToLF)
		leadingLF := time.Now()
		conn.write(t, "\n")
		time.Sleep(lfToRejection)
		conn.write(t, "GARBAGE\r\n\r\n")
		rejected := time.Now()
		received := conn.received(t)
		<-closedHooks
		synctest.Wait()

		// Check the fixture's own timeline before the logged value is compared
		// with it, so a change to the sequence cannot weaken the assertion.
		want := rejected.Sub(handlerDone)
		if want != wantDuration {
			t.Fatalf("virtual time from the end of the handler to the rejection = %v, want %v", want, wantDuration)
		}
		fromCR := rejected.Sub(leadingCR)
		fromLF := rejected.Sub(leadingLF)
		fromAccept := rejected.Sub(accepted)
		for name, other := range map[string]time.Duration{"the leading CR": fromCR, "the leading LF": fromLF, "the accepted connection": fromAccept} {
			if other == want {
				t.Fatalf("a duration measured from %s equals the expected %v, so the fixture could not tell the anchors apart", name, want)
			}
		}

		records := rejectedRecords(t, logs)
		if len(records) != 1 || records[0].Status != http.StatusBadRequest || records[0].Reason != string(RejectionMalformedRequest) {
			t.Fatalf("rejected records = %+v, want one malformed_request 400: %s", records, logs.String())
		}
		if got := time.Duration(records[0].DurationMS) * time.Millisecond; got != want {
			t.Errorf("duration_ms = %d, want exactly %d from the end of the handler; the start was not the handler end (from the leading CR %d, from the leading LF %d, from the accepted connection %d): %s",
				records[0].DurationMS, want.Milliseconds(), fromCR.Milliseconds(), fromLF.Milliseconds(), fromAccept.Milliseconds(), logs.String())
		}
		// The POST is answered with a 200 and the rejected request with a 400.
		requireWireResponses(t, received, []int{http.StatusOK}, badRequestWire)
	})
}

func TestConnStateMarksOnlyObservedHijackedConnections(t *testing.T) {
	client, serverSide := net.Pipe()
	defer client.Close()
	defer serverSide.Close()
	observed := &observedConn{Conn: serverSide, obs: newConnObserver(slog.New(slog.NewJSONHandler(io.Discard, nil)))}
	ConnState(observed, http.StateActive)
	if observed.obs.hijacked {
		t.Fatal("an active connection was marked hijacked")
	}
	ConnState(observed, http.StateHijacked)
	if !observed.obs.hijacked {
		t.Error("a hijacked connection was not marked")
	}
	// A connection that ObserveListener did not wrap is left alone.
	ConnState(serverSide, http.StateHijacked)
}

// rejectedRecord is the part of an http_request_rejected record that the
// duration tests compare.
type rejectedRecord struct {
	Reason     string `json:"reason"`
	Status     int    `json:"status"`
	DurationMS int64  `json:"duration_ms"`
}

// rejectedRecords returns the http_request_rejected records in logs, in log
// order.
func rejectedRecords(t *testing.T, logs *lockedBuffer) []rejectedRecord {
	t.Helper()
	var records []rejectedRecord
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var entry struct {
			Msg string `json:"msg"`
			rejectedRecord
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q is not JSON: %v", line, err)
		}
		if entry.Msg == "http_request_rejected" {
			records = append(records, entry.rejectedRecord)
		}
	}
	return records
}

// requireOneRejection requires exactly one http_request_rejected record in logs
// and compares its reason and its numeric status with the documented pair, so a
// record with the right reason and the wrong status fails.
func requireOneRejection(t *testing.T, logs *lockedBuffer, reason RejectionReason, status int) {
	t.Helper()
	records := rejectedRecords(t, logs)
	if len(records) != 1 {
		t.Errorf("http_request_rejected records = %d, want one %s record with status %d: %s", len(records), reason, status, logs.String())
		return
	}
	if got := records[0]; got.Reason != string(reason) || got.Status != status {
		t.Errorf("http_request_rejected record = {reason %q, status %d}, want {reason %q, status %d}: %s", got.Reason, got.Status, reason, status, logs.String())
	}
}

// virtualListener hands the server ends of net.Pipe connections to the real
// http.Server, so that a test inside a testing/synctest bubble controls every
// byte and every virtual timer of the connection.
type virtualListener struct {
	conns     chan net.Conn
	closed    chan struct{}
	closeOnce sync.Once
}

func (l *virtualListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *virtualListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return nil
}

func (l *virtualListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
}

// virtualClient is the client end of a connection that virtualObservedServer
// accepted. A goroutine reads every response byte, because net.Pipe writes block
// until the peer reads them, and keeps the bytes and the error that ended the
// read for received.
type virtualClient struct {
	conn net.Conn
	// eof is closed when the read goroutine returned, which is when the server
	// closed the connection or the read failed. The fields below are valid
	// after it.
	eof      chan struct{}
	response bytes.Buffer
	readErr  error
}

// received waits for the end of the connection and returns every byte that the
// server wrote. It fails the test when the read ended with an error and not with
// EOF, so a reset is not mistaken for a clean close.
func (c *virtualClient) received(t *testing.T) []byte {
	t.Helper()
	<-c.eof
	if c.readErr != nil {
		t.Fatalf("read until the server closed the connection: %v after %q", c.readErr, c.response.Bytes())
	}
	return c.response.Bytes()
}

func (c *virtualClient) write(t *testing.T, s string) {
	t.Helper()
	if _, err := io.WriteString(c.conn, s); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// virtualObservedServer serves handler behind the request logger on a real
// net/http server whose listener, a channel of net.Pipe connections, is
// observed, configured like newServer in cmd/accounts-api. It must run inside a
// synctest bubble: every deadline and duration it measures is virtual time. It
// returns a dial function, the logs and a channel that receives each connection
// once its real ConnState(StateClosed) hook has returned.
func virtualObservedServer(t *testing.T, handler http.HandlerFunc, configure func(*http.Server)) (func() *virtualClient, *lockedBuffer, <-chan struct{}) {
	t.Helper()
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	listener := &virtualListener{conns: make(chan net.Conn), closed: make(chan struct{})}
	closedHooks := make(chan struct{}, 16)
	srv := &http.Server{
		Handler:     logRequests(logger, handler),
		ConnContext: ConnContext,
		ConnState: func(c net.Conn, state http.ConnState) {
			ConnState(c, state)
			if state == http.StateClosed {
				closedHooks <- struct{}{}
			}
		},
		MaxHeaderBytes:               MaxHeaderBytes,
		DisableGeneralOptionsHandler: true,
	}
	if configure != nil {
		configure(srv)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ObserveListener(listener, logger))
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		<-done
	})
	dial := func() *virtualClient {
		client, serverSide := net.Pipe()
		listener.conns <- serverSide
		c := &virtualClient{conn: client, eof: make(chan struct{})}
		go func() {
			defer close(c.eof)
			_, c.readErr = io.Copy(&c.response, client)
		}()
		t.Cleanup(func() { _ = client.Close() })
		return c
	}
	return dial, logs, closedHooks
}

// badRequestWire is the complete response that net/http writes for a malformed
// request line: it has no Date header and no Content-Length, and it closes the
// connection.
const badRequestWire = "HTTP/1.1 400 Bad Request\r\nContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\n\r\n400 Bad Request"

// requireWireResponses requires that stream, the bytes that a client received
// until the server closed the connection, is the responses with the statuses
// wantStatuses (each with a length-delimited body) in this order, followed by
// exactly wantRest. The rejection log is written before the response, so a
// logged 400 or timeout does not show what reached the client. An empty wantRest
// requires that nothing follows the responses, which is how the silent close
// after a header read timeout looks on the wire.
func requireWireResponses(t *testing.T, stream []byte, wantStatuses []int, wantRest string) {
	t.Helper()
	reader := bufio.NewReader(bytes.NewReader(stream))
	for i, want := range wantStatuses {
		resp, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatalf("response %d: %v, want status %d; received %q", i+1, err, want, stream)
		}
		_, err = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("response %d: read the body: %v; received %q", i+1, err, stream)
		}
		if resp.StatusCode != want {
			t.Fatalf("response %d: status = %d, want %d; received %q", i+1, resp.StatusCode, want, stream)
		}
	}
	rest, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read the rest of the received bytes: %v", err)
	}
	if string(rest) != wantRest {
		t.Fatalf("bytes after the %d expected responses = %q, want %q; received %q", len(wantStatuses), rest, wantRest, stream)
	}
}

// TestDrainedRequestBodyDoesNotMoveRejectionStart sends a request whose handler
// never reads the body, so net/http drains the body when it arrives, and then
// rejects the next request. The logged duration is the time since the first
// byte of the rejected request, not since the drained body.
//
// Both cases run on the real http.Server, handler and observer inside a
// testing/synctest bubble over net.Pipe connections, so every gap, deadline and
// duration is virtual time and the assertions are exact.
func TestDrainedRequestBodyDoesNotMoveRejectionStart(t *testing.T) {
	const (
		// gap separates the head of the POST, its body and the rejected
		// request. A duration that counts the drained body is at least gap
		// longer than one that starts at the first byte of the rejected request.
		gap           = 300 * time.Millisecond
		headerTimeout = 400 * time.Millisecond
		// rejectedHeadGap is the virtual time between the first and the last
		// bytes of the malformed request line.
		rejectedHeadGap = 20 * time.Millisecond
		postHead        = "POST /post HTTP/1.1\r\nHost: t\r\nContent-Length: 5\r\n\r\n"
	)
	handler := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "0")
	}

	t.Run("malformed request", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			dial, logs, closedHooks := virtualObservedServer(t, handler, nil)
			conn := dial()
			conn.write(t, postHead)
			time.Sleep(gap)
			conn.write(t, "hello")
			time.Sleep(gap)
			// The rejected request starts with its first byte and is answered
			// when its line is complete rejectedHeadGap later.
			started := time.Now()
			conn.write(t, "GARB")
			time.Sleep(rejectedHeadGap)
			conn.write(t, "AGE\r\n\r\n")
			received := conn.received(t)
			<-closedHooks
			synctest.Wait()
			want := time.Since(started)
			if want != rejectedHeadGap {
				t.Fatalf("virtual time from the rejected request to its response = %v, want %v", want, rejectedHeadGap)
			}
			records := rejectedRecords(t, logs)
			if len(records) != 1 || records[0].Status != http.StatusBadRequest || records[0].Reason != string(RejectionMalformedRequest) {
				t.Fatalf("rejected records = %+v, want one malformed_request 400: %s", records, logs.String())
			}
			if got := time.Duration(records[0].DurationMS) * time.Millisecond; got != want {
				t.Errorf("duration_ms = %d, want exactly %d: the rejected request started when its own bytes arrived, not %v earlier with the drained body", records[0].DurationMS, want.Milliseconds(), gap)
			}
			// The answered POST is logged too, so the body was drained on a
			// keep-alive connection.
			if got := countRecords(logs, "http_request"); got != 1 {
				t.Errorf("http_request records = %d, want 1: %s", got, logs.String())
			}
			// The 400 is logged before it is written, so the log does not show
			// that it reached the client: the POST is answered with an empty 200
			// and the 400 follows it in full.
			requireWireResponses(t, received, []int{http.StatusOK}, badRequestWire)
		})
	})

	t.Run("header read timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			dial, logs, closedHooks := virtualObservedServer(t, handler, func(srv *http.Server) {
				srv.ReadHeaderTimeout = headerTimeout
			})
			conn := dial()
			conn.write(t, postHead)
			time.Sleep(gap)
			conn.write(t, "hello")
			time.Sleep(gap)
			// The valid incomplete head closes silently when the timeout expires.
			started := time.Now()
			conn.write(t, "GET /next HTTP/1.1\r\nHost: t\r\n")
			received := conn.received(t)
			<-closedHooks
			synctest.Wait()
			if got := time.Since(started); got != headerTimeout {
				t.Fatalf("virtual time from the partial head to the close = %v, want %v", got, headerTimeout)
			}
			records := rejectedRecords(t, logs)
			if len(records) != 1 || records[0].Status != 0 || records[0].Reason != string(RejectionHeaderReadTimeout) {
				t.Fatalf("rejected records = %+v, want one header_read_timeout: %s", records, logs.String())
			}
			// The timeout runs from the first byte of the partial head, and the
			// drained body arrived gap before it. If the body counted, the
			// duration would be headerTimeout+gap.
			if ms := records[0].DurationMS; ms != headerTimeout.Milliseconds() {
				t.Errorf("duration_ms = %d, want exactly %d: the drained body must not count", ms, headerTimeout.Milliseconds())
			}
			if got := countRecords(logs, "http_request"); got != 1 {
				t.Errorf("http_request records = %d, want 1: %s", got, logs.String())
			}
			// net/http closes the connection without a response when the
			// timeout expires, so only the answer to the POST was written
			// before EOF.
			requireWireResponses(t, received, []int{http.StatusOK}, "")
		})
	})
}

// exchangeRequest writes request in a single write, reads the response head
// and drains the response body. It returns the status once the head is read,
// together with the first error. A body without Content-Length, like the one
// of a net/http 431, is drained to the end of the stream, so the drain also
// observes a reset or a stream that stays open instead of hiding it from the
// caller's later reads.
func exchangeRequest(w io.Writer, reader *bufio.Reader, request string) (int, error) {
	if _, err := io.WriteString(w, request); err != nil {
		return 0, fmt.Errorf("write: %w", err)
	}
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		return 0, fmt.Errorf("read response: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return resp.StatusCode, fmt.Errorf("drain the response body: %s", describeStreamEnd(err))
	}
	return resp.StatusCode, nil
}

// describeStreamEnd names how a read ended when it did not end with EOF.
func describeStreamEnd(err error) string {
	var netErr net.Error
	switch {
	case errors.Is(err, syscall.ECONNRESET):
		return fmt.Sprintf("the connection was reset: %v", err)
	case errors.As(err, &netErr) && netErr.Timeout():
		return fmt.Sprintf("the connection stayed open: %v", err)
	default:
		return fmt.Sprintf("unexpected read error: %v", err)
	}
}

// errorAfterReader serves data and then fails every read with err.
type errorAfterReader struct {
	data io.Reader
	err  error
}

func (r errorAfterReader) Read(p []byte) (int, error) {
	if n, err := r.data.Read(p); n > 0 || err == nil {
		return n, nil
	}
	return 0, r.err
}

// TestExchangeRequestReportsBodyDrainFailures is the control for the 431
// fixtures of TestKeepAliveHeadBeyondTheFirstHeadLimit: the response helper
// must not hide how a close-delimited body ended. A reset or a stream that
// stays open after the 431 head would otherwise be consumed by the drain, and
// the fixture's later read would see a clean EOF.
func TestExchangeRequestReportsBodyDrainFailures(t *testing.T) {
	const response = "HTTP/1.1 431 Request Header Fields Too Large\r\nConnection: close\r\n\r\n431 Request Header Fields Too Large"
	for _, tc := range []struct {
		name    string
		end     error
		wantErr string
	}{
		{name: "clean end of stream", end: io.EOF},
		{name: "reset", end: &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}, wantErr: "the connection was reset"},
		{name: "stream stays open", end: os.ErrDeadlineExceeded, wantErr: "the connection stayed open"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := bufio.NewReader(errorAfterReader{data: strings.NewReader(response), err: tc.end})
			status, err := exchangeRequest(io.Discard, reader, "GET / HTTP/1.1\r\nHost: t\r\n\r\n")
			if status != http.StatusRequestHeaderFieldsTooLarge {
				t.Errorf("status = %d, want 431", status)
			}
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "drain the response body") || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want a body drain failure containing %q", err, tc.wantErr)
			}
		})
	}
}

// TestKeepAliveHeadBeyondTheFirstHeadLimit sends, on a kept-alive connection to
// a real net/http server, a head that is up to 4096 bytes larger than the
// limit for the first head of a connection. net/http does not charge the bytes
// that its keep-alive wait already buffered to that head, so it serves the
// request, and the observer must keep parsing the connection: the request that
// follows is logged, and so is a stall after it.
func TestKeepAliveHeadBeyondTheFirstHeadLimit(t *testing.T) {
	const headerTimeout = 300 * time.Millisecond
	handler := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "0")
	}
	dial := func(t *testing.T, addr string) (net.Conn, *bufio.Reader) {
		t.Helper()
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		return conn, bufio.NewReader(conn)
	}
	// roundTrip writes one request in a single write and reads its response. A
	// failure to drain the response body fails the test: net/http's 431 is
	// close-delimited, so the drain reads to the end of the stream and is the
	// first place that a reset or a stream that stays open shows.
	roundTrip := func(t *testing.T, conn net.Conn, reader *bufio.Reader, request string) int {
		t.Helper()
		status, err := exchangeRequest(conn, reader, request)
		if err != nil {
			t.Fatalf("exchange with status %d: %v", status, err)
		}
		return status
	}
	waitFor := func(logs *lockedBuffer, msg string, want int) {
		deadline := time.Now().Add(3 * time.Second)
		for countRecords(logs, msg) < want && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
	}
	const (
		first = "GET /first HTTP/1.1\r\nHost: t\r\n\r\n"
		pony  = "GET /missing HTTP/1.1\r\nHost: t\r\nExpect: a-pony\r\n\r\n"
	)

	for _, over := range []int{1, 904, 4096} {
		size := maxObservedHeadBytes + over
		t.Run("later 417 is logged, head "+strconv.Itoa(over)+" bytes over the first head limit", func(t *testing.T) {
			addr, logs, closed, bounds := serveObservedBounded(t, handler, nil)
			conn, reader := dial(t, addr)
			if got := roundTrip(t, conn, reader, first); got != http.StatusOK {
				t.Fatalf("first status = %d, want 200", got)
			}
			// net/http buffers a full 4096 bytes of the head in its keep-alive
			// wait, so it does not charge them to the head's limit.
			bounds.setAtKeepAliveWait(t, readBoundaryFullPrebuffer)
			if got := roundTrip(t, conn, reader, headOfSize("/big", size, "")); got != http.StatusOK {
				t.Fatalf("big status = %d, want 200 (net/http serves a head of %d bytes here)", got, size)
			}
			if got := roundTrip(t, conn, reader, pony); got != http.StatusExpectationFailed {
				t.Fatalf("pony status = %d, want 417", got)
			}
			waitFor(logs, "http_request", 3)
			// The server keeps this connection open. End it from the client and
			// wait for the close hook before the exact rejection count.
			_ = conn.Close()
			closed.wait(t)
			// Compare each completed record, so that a 417 on /big with a 200 on
			// /missing does not pass.
			wantRecords := []requestRecord{
				{Method: "GET", Path: "/first", Status: http.StatusOK, Bytes: 0},
				{Method: "GET", Path: "/big", Status: http.StatusOK, Bytes: 0},
				{Method: "GET", Path: "/missing", Status: http.StatusExpectationFailed, Bytes: 0},
			}
			if got := requestRecords(t, logs); !reflect.DeepEqual(got, wantRecords) {
				t.Errorf("http_request records = %+v, want %+v: %s", got, wantRecords, logs.String())
			}
			if got := countRecords(logs, "http_request_rejected"); got != 0 {
				t.Errorf("http_request_rejected records = %d, want none: %s", got, logs.String())
			}
		})
	}

	t.Run("later header read timeout is logged", func(t *testing.T) {
		addr, logs, closed, bounds := serveObservedBounded(t, handler, func(srv *http.Server) {
			srv.ReadHeaderTimeout = headerTimeout
		})
		conn, reader := dial(t, addr)
		if got := roundTrip(t, conn, reader, first); got != http.StatusOK {
			t.Fatalf("first status = %d, want 200", got)
		}
		bounds.setAtKeepAliveWait(t, readBoundaryFullPrebuffer)
		// The header timeout is for the stall below, not for the transfer of
		// the large head.
		bounds.suspendReadDeadlines(true)
		if got := roundTrip(t, conn, reader, headOfSize("/big", maxObservedHeadBytes+5000-4096, "")); got != http.StatusOK {
			t.Fatalf("big status = %d, want 200", got)
		}
		bounds.suspendReadDeadlines(false)
		if _, err := io.WriteString(conn, "GET /stall HTTP/1.1\r\nHost: t\r\n"); err != nil {
			t.Fatalf("write: %v", err)
		}
		// net/http closes the connection without a response, so nothing follows
		// the answers that roundTrip already read.
		requireWireResponses(t, readUntilServerClose(t, reader), nil, "")
		// The close hook logs the timeout after the client saw EOF.
		closed.wait(t)
		records := rejectedRecords(t, logs)
		if len(records) != 1 || records[0].Reason != string(RejectionHeaderReadTimeout) || records[0].Status != 0 {
			t.Fatalf("rejected records = %+v, want one header_read_timeout with status 0: %s", records, logs.String())
		}
	})

	t.Run("a head past the follow-up limit is a 431", func(t *testing.T) {
		addr, logs, closed := serveObserved(t, handler)
		conn, reader := dial(t, addr)
		if got := roundTrip(t, conn, reader, first); got != http.StatusOK {
			t.Fatalf("first status = %d, want 200", got)
		}
		// The 431 closes the connection, so the request after the head never
		// reaches net/http and must not be logged as a 417.
		request := headOfSize("/huge", maxObservedFollowUpHeadBytes+1, "") + pony
		if got := roundTrip(t, conn, reader, request); got != http.StatusRequestHeaderFieldsTooLarge {
			t.Fatalf("status = %d, want 431", got)
		}
		// net/http closes the connection after the 431; wait for the close hook
		// before the exact rejection count.
		closed.wait(t)
		records := rejectedRecords(t, logs)
		if len(records) != 1 || records[0].Reason != string(RejectionHeaderTooLarge) || records[0].Status != http.StatusRequestHeaderFieldsTooLarge {
			t.Fatalf("rejected records = %+v, want one request_header_too_large 431: %s", records, logs.String())
		}
		// The only completed request is the first one. An http_request record for
		// /huge (the rejected head), a duplicate /first record or a /missing
		// record (the request behind the head) each fail this comparison.
		wantRecords := []requestRecord{
			{Method: "GET", Path: "/first", Status: http.StatusOK, Bytes: 0},
		}
		if got := requestRecords(t, logs); !reflect.DeepEqual(got, wantRecords) {
			t.Errorf("http_request records = %+v, want only the first request %+v: %s", got, wantRecords, logs.String())
		}
		if strings.Contains(logs.String(), `"path":"/missing"`) {
			t.Errorf("a /missing record was written for a request behind a rejected head: %s", logs.String())
		}
	})

	checkShortRead := func(t *testing.T, delayAfterFlush bool) {
		t.Helper()
		firstResponseRead := make(chan struct{})
		addr, logs, closed, bounds := serveObservedBounded(t, func(w http.ResponseWriter, r *http.Request) {
			handler(w, r)
			if !delayAfterFlush || r.URL.Path != "/first" {
				return
			}
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Errorf("flush first response: %v", err)
				return
			}
			// Keep the background read pending while the client reads
			// the response and starts waiting for the keep-alive read.
			select {
			case <-firstResponseRead:
				time.Sleep(100 * time.Millisecond)
			case <-t.Context().Done():
			}
		}, nil)
		conn, reader := dial(t, addr)
		if got := roundTrip(t, conn, reader, first); got != http.StatusOK {
			t.Fatalf("first status = %d, want 200", got)
		}
		close(firstResponseRead)
		// Only about one TCP segment of the head is buffered before net/http
		// reads it, so it charges all but that part to the head: the largest
		// head that a full prebuffer accepts is too large now. The 431 closes
		// the connection, so the request after the head must not be logged.
		bounds.setAtKeepAliveWait(t, readBoundaryShortPrebuffer)
		request := headOfSize("/big", maxObservedFollowUpHeadBytes, "") + pony
		if got := roundTrip(t, conn, reader, request); got != http.StatusRequestHeaderFieldsTooLarge {
			t.Fatalf("status = %d, want 431", got)
		}
		// The server closes the connection after the 431. The close-delimited
		// body already ended at the end of the stream, which roundTrip checked
		// (a timeout means the connection stayed open and a reset means the
		// server closed it without the half-close). Reading to the end again
		// is a separate check that the stream has no bytes after that body and
		// is still at EOF; it fails on the same two causes.
		if rest, err := io.ReadAll(reader); err != nil {
			t.Fatalf("read to the end after the 431: %s, want EOF", describeStreamEnd(err))
		} else if len(rest) != 0 {
			t.Fatalf("read %q after the 431 body, want the end of the stream", rest)
		}
		// The close hook logs the rejection after the client saw EOF.
		closed.wait(t)
		records := rejectedRecords(t, logs)
		if len(records) != 1 || records[0].Reason != string(RejectionHeaderTooLarge) || records[0].Status != http.StatusRequestHeaderFieldsTooLarge {
			t.Fatalf("rejected records = %+v, want one request_header_too_large 431: %s", records, logs.String())
		}
		if got := countRecords(logs, "http_request"); got != 1 {
			t.Errorf("http_request records = %d, want only the first request: %s", got, logs.String())
		}
		if strings.Contains(logs.String(), `"path":"/missing"`) || strings.Contains(logs.String(), `"path":"/big"`) {
			t.Errorf("a record was written for a request that net/http rejected or never read: %s", logs.String())
		}
	}
	t.Run("a head that needs the full prebuffer is a 431 after a short read", func(t *testing.T) {
		checkShortRead(t, false)
	})
	t.Run("a head that needs the full prebuffer is a 431 after a short read and an early flush", func(t *testing.T) {
		checkShortRead(t, true)
	})

	t.Run("a fresh connection keeps the first head limit", func(t *testing.T) {
		for _, tc := range []struct {
			size int
			want int
		}{
			{maxObservedHeadBytes, http.StatusOK},
			{maxObservedHeadBytes + 1, http.StatusRequestHeaderFieldsTooLarge},
		} {
			addr, logs, _ := serveObserved(t, handler)
			conn, reader := dial(t, addr)
			if got := roundTrip(t, conn, reader, headOfSize("/big", tc.size, "")); got != tc.want {
				t.Errorf("size %d: status = %d, want %d: %s", tc.size, got, tc.want, logs.String())
			}
		}
	})

	t.Run("a stall in the middle of a line after a large head is a malformed request", func(t *testing.T) {
		addr, logs, closed, bounds := serveObservedBounded(t, handler, func(srv *http.Server) {
			srv.ReadHeaderTimeout = headerTimeout
		})
		conn, reader := dial(t, addr)
		if got := roundTrip(t, conn, reader, first); got != http.StatusOK {
			t.Fatalf("first status = %d, want 200", got)
		}
		bounds.setAtKeepAliveWait(t, readBoundaryFullPrebuffer)
		// The header timeout is for the stall below, not for the transfer of
		// the large head.
		bounds.suspendReadDeadlines(true)
		if got := roundTrip(t, conn, reader, headOfSize("/big", maxObservedHeadBytes+904, "")); got != http.StatusOK {
			t.Fatalf("big status = %d, want 200", got)
		}
		bounds.suspendReadDeadlines(false)
		if _, err := io.WriteString(conn, "GET /stall HTTP/1.1\r\nHos"); err != nil {
			t.Fatalf("write: %v", err)
		}
		// The rejection is logged before the 400 is written, so require the
		// complete 400 on the wire, followed by the end of the stream.
		requireWireResponses(t, readUntilServerClose(t, reader), nil, badRequestWire)
		// The close hook logs the rejection after the client saw EOF.
		closed.wait(t)
		records := rejectedRecords(t, logs)
		if len(records) != 1 || records[0].Reason != string(RejectionMalformedRequest) || records[0].Status != http.StatusBadRequest {
			t.Fatalf("rejected records = %+v, want one malformed_request 400: %s", records, logs.String())
		}
	})
}
