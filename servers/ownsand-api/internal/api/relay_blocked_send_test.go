// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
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
