// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

const (
	// stalledFillChunks and stalledFillChunkBytes size the stdout that the
	// fake agent sends to a caller that reads nothing. The total exceeds the
	// HTTP/2 stream window and the socket buffers on the path to the caller.
	stalledFillChunks     = 40
	stalledFillChunkBytes = 1 << 20

	// blockedSendQuiet is how long a response send must stay unfinished
	// before the observer reports it as blocked.
	blockedSendQuiet = 300 * time.Millisecond
	// blockedSendWait bounds the wait for a blocked send.
	blockedSendWait = 15 * time.Second
	// blockedSendPoll is the observer's polling interval.
	blockedSendPoll = 10 * time.Millisecond

	// stalledCallBudget bounds each stalled caller request, from the moment
	// that its fixture has been set up until the collection of its response
	// ends. It exceeds the longest wait that the cases make while their
	// request is open, so only a response that stopped progressing reaches
	// it.
	stalledCallBudget = 60 * time.Second
	// stalledCallJoinWait bounds the cleanup wait for the reader goroutines
	// of a stalled call after the cleanup canceled its request.
	stalledCallJoinWait = 5 * time.Second
)

// stalledFillChunk returns the stdout chunk of the stalled caller fixture.
// It is deterministic and incompressible: the control plane compresses its
// replies with gzip when the caller accepts it, and a compressible chunk
// (zeroes, for example) would shrink to a few kilobytes, fit into the buffers
// of the path and let the handler finish its send before the caller reads.
func stalledFillChunk() []byte {
	rng := rand.New(rand.NewPCG(0x6f776e73, 0x616e6421))
	chunk := make([]byte, stalledFillChunkBytes)
	for i := 0; i < len(chunk); i += 8 {
		v := rng.Uint64()
		for j := 0; j < 8; j++ {
			chunk[i+j] = byte(v >> (8 * j))
		}
	}
	return chunk
}

// TestStalledFillChunkIsIncompressible keeps the fixture honest: if the
// filler ever became compressible, the stalled caller cases could pass
// without the handler blocking.
func TestStalledFillChunkIsIncompressible(t *testing.T) {
	t.Parallel()
	chunk := stalledFillChunk()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(chunk); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if buf.Len() < len(chunk) {
		t.Fatalf("gzip shrank the filler chunk from %d to %d bytes", len(chunk), buf.Len())
	}
}

// blockedSendObserver observes the response writes of the Exec handler. A
// write that has entered and not completed means that the handler is blocked
// in its send, which happens when the caller does not read and the buffers on
// the path are full.
type blockedSendObserver struct {
	mu        sync.Mutex
	entered   int
	completed int
	finished  bool
}

type blockedSendSnapshot struct {
	entered, completed int
	finished           bool
}

func (o *blockedSendObserver) snapshot() blockedSendSnapshot {
	o.mu.Lock()
	defer o.mu.Unlock()
	return blockedSendSnapshot{entered: o.entered, completed: o.completed, finished: o.finished}
}

func (o *blockedSendObserver) enter() {
	o.mu.Lock()
	o.entered++
	o.mu.Unlock()
}

func (o *blockedSendObserver) complete() {
	o.mu.Lock()
	o.completed++
	o.mu.Unlock()
}

func (o *blockedSendObserver) finish() {
	o.mu.Lock()
	o.finished = true
	o.mu.Unlock()
}

// Handler observes the Exec responses that next serves.
func (o *blockedSendObserver) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != ownsandv1connect.RelayServiceExecProcedure {
			next.ServeHTTP(w, r)
			return
		}
		defer o.finish()
		next.ServeHTTP(&observedResponseWriter{ResponseWriter: w, observer: o}, r)
	})
}

// observedResponseWriter records the entry and completion of every write and
// flush, which are the calls that block on the HTTP/2 flow control window.
type observedResponseWriter struct {
	http.ResponseWriter
	observer *blockedSendObserver
}

func (w *observedResponseWriter) Write(p []byte) (int, error) {
	w.observer.enter()
	defer w.observer.complete()
	return w.ResponseWriter.Write(p)
}

func (w *observedResponseWriter) Flush() {
	w.observer.enter()
	defer w.observer.complete()
	w.ResponseWriter.(http.Flusher).Flush()
}

func (w *observedResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// waitBlocked waits, for at most timeout, until a response send has been
// entered and stayed unfinished for quiet without any other send completing
// meanwhile. It returns a setup error when the handler finished its response
// first or the send did not block in time.
func (o *blockedSendObserver) waitBlocked(quiet, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(blockedSendPoll)
	defer tick.Stop()
	var (
		since time.Time
		last  blockedSendSnapshot
	)
	for {
		s := o.snapshot()
		switch {
		case s.finished:
			return fmt.Errorf("the handler finished its response before its send blocked (%d writes entered, %d completed)", s.entered, s.completed)
		case s.entered == s.completed:
			since = time.Time{}
		case since.IsZero() || s != last:
			since = time.Now()
		case time.Since(since) >= quiet:
			return nil
		}
		last = s
		select {
		case <-deadline.C:
			return fmt.Errorf("the handler send did not stay blocked within %v (%d writes entered, %d completed)", timeout, s.entered, s.completed)
		case <-tick.C:
		}
	}
}

// requireBlocked fails the test with a setup error when the response send is
// not blocked.
func (o *blockedSendObserver) requireBlocked(t *testing.T) {
	t.Helper()
	if err := o.waitBlocked(blockedSendQuiet, blockedSendWait); err != nil {
		t.Fatalf("setup: the stalled caller did not block the handler send: %v", err)
	}
}

// observedExecServer serves the control plane of env on a second HTTP/2
// server that observes the Exec response writes. The fake agent keeps its
// connection on env.Server; both servers share one application.
func observedExecServer(t *testing.T, env *testenv.Env) (*httptest.Server, *blockedSendObserver) {
	t.Helper()
	observer := &blockedSendObserver{}
	server := httptest.NewUnstartedServer(observer.Handler(env.App.Handler()))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, observer
}

// execClient returns the Relay client of the observed server that sends the
// bearer token and the extra headers.
func execClient(server *httptest.Server, token string, extra http.Header) ownsandv1connect.RelayServiceClient {
	return ownsandv1connect.NewRelayServiceClient(server.Client(), server.URL, connect.WithInterceptors(headerInterceptor{token: token, extra: extra}))
}

// stalledCallResult is the outcome of one response collection.
type stalledCallResult struct {
	events []*ownsandv1.ExecEvent
	err    error
}

// stalledCall is an Exec request of the stalled caller fixture. The fixture
// owns the request deadline, which starts when the request opens and stays
// active through the collection, and the cleanup that cancels the request
// and joins every reader that the call started, so a response that stops
// progressing ends the read within the budget instead of the package
// timeout.
type stalledCall struct {
	observer *blockedSendObserver
	stream   *connect.ServerStreamForClient[ownsandv1.ExecResponse]
	cancel   context.CancelFunc
	readers  sync.WaitGroup

	shutdownOnce sync.Once
	shutdownErr  error
}

// startStalledCall opens the Exec request on server with a deadline of
// budget and registers the cleanup of the call. Register the cleanup of the
// server before this call: cleanups run in reverse order, and the call has
// to end before server.Close, which waits for active requests.
func startStalledCall(t *testing.T, server *httptest.Server, observer *blockedSendObserver, token string, extra http.Header, req *ownsandv1.ExecRequest, budget time.Duration) *stalledCall {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	c := &stalledCall{observer: observer, cancel: cancel}
	t.Cleanup(func() {
		if err := c.shutdown(stalledCallJoinWait); err != nil {
			t.Errorf("stalled call cleanup: %v", err)
		}
	})
	stream, err := execClient(server, token, extra).Exec(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	c.stream = stream
	return c
}

// collect reads the response until it ends. The request deadline bounds the
// read.
func (c *stalledCall) collect(t *testing.T) ([]*ownsandv1.ExecEvent, error) {
	t.Helper()
	return collectExec(t, c.stream)
}

// collectAsync reads the response in a goroutine that the cleanup joins.
func (c *stalledCall) collectAsync(t *testing.T) <-chan stalledCallResult {
	t.Helper()
	out := make(chan stalledCallResult, 1)
	c.readers.Add(1)
	go func() {
		defer c.readers.Done()
		events, err := collectExec(t, c.stream)
		out <- stalledCallResult{events: events, err: err}
	}()
	return out
}

// shutdown cancels the request, closes the response and waits, for at most
// wait, for the readers that collectAsync started. It runs its steps once and
// repeats their result.
func (c *stalledCall) shutdown(wait time.Duration) error {
	c.shutdownOnce.Do(func() {
		c.cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			if c.stream != nil {
				_ = c.stream.Close()
			}
			c.readers.Wait()
		}()
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			c.shutdownErr = fmt.Errorf("the response reader did not end within %v after the request was canceled", wait)
		}
	})
	return c.shutdownErr
}

// headerInterceptor adds the bearer token and extra headers to every
// streaming request.
type headerInterceptor struct {
	token string
	extra http.Header
}

func (h headerInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		h.apply(req.Header())
		return next(ctx, req)
	}
}

func (h headerInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		h.apply(conn.RequestHeader())
		return conn
	}
}

func (h headerInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

func (h headerInterceptor) apply(header http.Header) {
	header.Set("Authorization", "Bearer "+h.token)
	for k, v := range h.extra {
		header[k] = v
	}
}

// TestBlockedSendObserverReportsEarlyFinish is the fast-drain control of the
// stalled caller fixture. A caller that drains the response while the agent
// sends makes the handler finish its send early, and the observation has to
// report that as a setup error instead of a blocked send. The same fixture
// without a draining caller has to report a blocked send.
func TestBlockedSendObserverReportsEarlyFinish(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, stalledCallerOptions)
	org, agent, sandboxID := runningSandbox(t, env)
	exit := func(s *testenv.RelayStream) {
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}}})
	}

	r := agent.ConnectRelay(serveExec)
	stop := keepAlive(r)
	defer stop()
	// Draining caller: the send never stays blocked, so the observation has
	// to fail.
	call := stalledExecCaller(t, env, org, sandboxID, r, exit)
	drained := call.collectAsync(t)
	err := call.observer.waitBlocked(blockedSendQuiet, blockedSendWait)
	if err == nil {
		t.Fatal("a caller that drained the response was observed as blocked")
	}
	t.Logf("fast-drain control: %v", err)
	select {
	case res := <-drained:
		if res.err != nil {
			t.Fatalf("draining caller: %v", res.err)
		}
	case <-time.After(blockedSendWait):
		t.Fatal("draining caller did not finish")
	}

	// Stalled caller on the same fixture: the observation has to succeed.
	r2 := agent.ConnectRelay(serveExec)
	stop2 := keepAlive(r2)
	defer stop2()
	call = stalledExecCaller(t, env, org, sandboxID, r2, exit)
	call.observer.requireBlocked(t)
	if _, err := call.collect(t); err != nil {
		t.Fatalf("stalled caller after the observation: %v", err)
	}
}

// pendingExecServer serves an Exec endpoint whose handler answers with its
// headers and then stays pending until the request is canceled. The returned
// channel closes when the handler returns.
func pendingExecServer(t *testing.T) (*httptest.Server, <-chan struct{}) {
	t.Helper()
	handlerDone := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc(ownsandv1connect.RelayServiceExecProcedure, func(w http.ResponseWriter, r *http.Request) {
		defer close(handlerDone)
		w.Header().Set("Content-Type", "application/connect+proto")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	server := httptest.NewUnstartedServer(mux)
	server.EnableHTTP2 = true
	server.StartTLS()
	// The cleanup of the server runs after the cleanup of the call, which
	// the test registers later.
	t.Cleanup(server.Close)
	return server, handlerDone
}

// TestStalledCallBoundsPendingRead proves that the fixture ends a read that
// the handler never answers, and that its cleanup cancels the request and
// joins the reader, both within the configured budget. A handler that stays
// pending until cancellation stands in for a response that stopped
// progressing.
func TestStalledCallBoundsPendingRead(t *testing.T) {
	t.Parallel()
	// slack covers scheduling delays on a loaded machine; it stays far below
	// the package timeout that an unbounded read would reach.
	const slack = 5 * time.Second

	t.Run("deadline ends the read", func(t *testing.T) {
		t.Parallel()
		const budget = 300 * time.Millisecond
		server, handlerDone := pendingExecServer(t)
		call := startStalledCall(t, server, &blockedSendObserver{}, "token", nil, &ownsandv1.ExecRequest{}, budget)
		start := time.Now()
		result := call.collectAsync(t)
		select {
		case res := <-result:
			if elapsed := time.Since(start); elapsed > budget+slack {
				t.Fatalf("the read ended after %v, want within the %v budget", elapsed, budget)
			}
			if code := testenv.Code(res.err); code != connect.CodeDeadlineExceeded && code != connect.CodeCanceled {
				t.Fatalf("pending read ended with %v, want deadline exceeded or canceled", res.err)
			}
		case <-time.After(budget + slack):
			t.Fatalf("the pending read outlived its %v budget", budget)
		}
		cleanupStart := time.Now()
		if err := call.shutdown(stalledCallJoinWait); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(cleanupStart); elapsed > slack {
			t.Fatalf("cleanup took %v, want within %v", elapsed, slack)
		}
		select {
		case <-handlerDone:
		case <-time.After(slack):
			t.Fatal("the pending handler stayed active after the cleanup")
		}
	})

	t.Run("cleanup cancels and joins the reader", func(t *testing.T) {
		t.Parallel()
		// The budget is far longer than the case: only the cleanup can end
		// the pending read.
		server, handlerDone := pendingExecServer(t)
		call := startStalledCall(t, server, &blockedSendObserver{}, "token", nil, &ownsandv1.ExecRequest{}, time.Hour)
		result := call.collectAsync(t)
		select {
		case res := <-result:
			t.Fatalf("the read ended before the cleanup: %v", res.err)
		case <-time.After(200 * time.Millisecond):
		}
		cleanupStart := time.Now()
		if err := call.shutdown(stalledCallJoinWait); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(cleanupStart); elapsed > stalledCallJoinWait {
			t.Fatalf("cleanup took %v, want within %v", elapsed, stalledCallJoinWait)
		}
		select {
		case res := <-result:
			if res.err == nil {
				t.Fatal("the canceled read reported success")
			}
		default:
			t.Fatal("cleanup returned before the reader ended")
		}
		select {
		case <-handlerDone:
		case <-time.After(slack):
			t.Fatal("the pending handler stayed active after the cleanup")
		}
	})
}
