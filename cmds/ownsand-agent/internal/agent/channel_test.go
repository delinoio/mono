// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

func newTestConn(queueSize int, cancel context.CancelFunc) *conn {
	return &conn{
		gen:    1,
		queue:  make(chan *ownsandv1.AgentEnvelope, queueSize),
		done:   make(chan struct{}),
		cancel: cancel,
		logger: quietLogger(),
	}
}

func heartbeatEnvelope() *ownsandv1.AgentEnvelope {
	return &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: 1}}}
}

func TestConnSendWithSpareCapacityQueuesWithoutCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := newTestConn(2, cancel)
	env := heartbeatEnvelope()
	if !c.Send(env) || !c.Send(env) {
		t.Fatal("Send with spare capacity returned false")
	}
	if len(c.queue) != 2 {
		t.Fatalf("queued %d envelopes, want 2", len(c.queue))
	}
	select {
	case <-c.Done():
		t.Fatal("channel closed with spare capacity")
	default:
	}
	if ctx.Err() != nil {
		t.Fatal("stream context canceled with spare capacity")
	}
}

func TestConnSendOnFullQueueCancelsStreamContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := newTestConn(1, cancel)
	env := heartbeatEnvelope()
	if !c.Send(env) {
		t.Fatal("first Send returned false")
	}
	if c.Send(env) {
		t.Fatal("Send on a full queue returned true")
	}
	select {
	case <-c.Done():
	default:
		t.Fatal("Send on a full queue did not close the connection")
	}
	if ctx.Err() == nil {
		t.Fatal("Send on a full queue did not cancel the stream context")
	}
	if c.Send(env) {
		t.Fatal("Send on a closed connection returned true")
	}
}

type blockedChannelSend struct {
	first   atomic.Bool
	marked  *ownsandv1.AgentEnvelope
	entered chan struct{}
	result  chan error
}

func (*blockedChannelSend) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc { return next }

func (*blockedChannelSend) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

func (b *blockedChannelSend) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		stream := next(ctx, spec)
		if spec.Procedure == ownsandv1connect.AgentServiceChannelProcedure && b.first.CompareAndSwap(false, true) {
			return &blockedChannelSendConn{StreamingClientConn: stream, ctx: ctx, send: b}
		}
		return stream
	}
}

type blockedChannelSendConn struct {
	connect.StreamingClientConn
	ctx  context.Context
	send *blockedChannelSend
}

func (c *blockedChannelSendConn) Send(msg any) error {
	if req, ok := msg.(*ownsandv1.ChannelRequest); ok && req.GetEnvelope() == c.send.marked {
		close(c.send.entered)
		<-c.ctx.Done()
		err := c.ctx.Err()
		c.send.result <- err
		return err
	}
	return c.StreamingClientConn.Send(msg)
}

// TestChannelSendQueueOverflowEndsBlockedStream checks that an overflow cancels
// a blocked send and prompts the next channel to report capabilities and full state.
func TestChannelSendQueueOverflowEndsBlockedStream(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	blocked := &blockedChannelSend{
		marked:  heartbeatEnvelope(),
		entered: make(chan struct{}),
		result:  make(chan error, 1),
	}
	h := startWith(t, cp, st, id, func(o *Options) {
		control := *o.Control
		control.Agent = ownsandv1connect.NewAgentServiceClient(control.HTTP, control.APIURL, connect.WithInterceptors(blocked))
		o.Control = &control
		// Keep heartbeat traffic and acknowledgement timeouts out of this test.
		o.HeartbeatInterval = time.Hour
		o.AckTimeout = time.Hour
	})

	isCapabilityReport := func(e *ownsandv1.AgentEnvelope) bool { return e.GetCapabilityReport() != nil }
	isStateReport := func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateReportPage().GetReport() != nil }
	_, firstCapability := h.wait(0, "capability report of the first channel", isCapabilityReport)
	_, firstState := h.wait(firstCapability+1, "state report of the first channel", isStateReport)

	h.agent.mu.Lock()
	first := h.agent.conn
	h.agent.mu.Unlock()
	if first == nil || cp.Channels() != 1 {
		t.Fatal("the first connection is no longer active")
	}
	if !first.Send(blocked.marked) {
		t.Fatal("could not queue the marked envelope")
	}
	select {
	case <-blocked.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the writer did not enter Send for the marked envelope")
	}
	pending := heartbeatEnvelope()
	for i := range sendQueue {
		if !first.Send(pending) {
			t.Fatalf("Send rejected pending envelope %d of %d", i+1, sendQueue)
		}
	}
	if first.Send(pending) {
		t.Fatal("Send on a full queue returned true")
	}
	select {
	case <-first.Done():
	default:
		t.Fatal("the first connection is not closed")
	}
	select {
	case err := <-blocked.result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("blocked Send returned %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the overflow did not cancel the blocked send")
	}

	_, nextCapability := h.wait(firstState+1, "capability report of the next channel", isCapabilityReport)
	h.wait(nextCapability+1, "state report of the next channel", isStateReport)
	if n := cp.Channels(); n != 2 {
		t.Fatalf("control plane saw %d channels, want 2", n)
	}
	select {
	case err := <-h.errc:
		t.Fatalf("the agent stopped after the overflow: %v", err)
	default:
	}
}

// TestChannelAckTimeoutStillReconnects checks that a missing heartbeat
// acknowledgement still ends the channel and starts the next one.
func TestChannelAckTimeoutStillReconnects(t *testing.T) {
	t.Parallel()
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	cp.SetAck(false, true)
	h := startWith(t, cp, st, id, func(o *Options) {
		o.AckTimeout = 500 * time.Millisecond
	})
	h.wait(0, "capability report", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCapabilityReport() != nil })
	deadline := time.Now().Add(10 * time.Second)
	for cp.Channels() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the agent did not reconnect after the acknowledgement timeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// syncBuffer is a log sink that the agent goroutines and the test share.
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

// TestStalledAuthenticationBacksOffAndRetries reproduces a control plane that
// accepts the first Authenticate call and never answers it while the HTTP/2
// connection stays healthy. The attempt must end at the authentication
// deadline, so that channelLoop logs its back-off and the second attempt
// opens the channel. The channel that it opens outlives the deadline: only
// the unary authentication calls are bound.
func TestStalledAuthenticationBacksOffAndRetries(t *testing.T) {
	t.Parallel()
	const authTimeout = 300 * time.Millisecond
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	cp.StallNextAuthenticate()
	logs := &syncBuffer{}
	h := startWith(t, cp, st, id, func(o *Options) {
		o.Control.AuthTimeout = authTimeout
		o.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	})

	h.wait(0, "capability report of the channel after the stalled attempt", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCapabilityReport() != nil })
	out := logs.String()
	for _, want := range []string{`"msg":"authentication failed"`, `"msg":"agent channel closed; reconnecting"`, `"retry_in_ms"`, "no answer within"} {
		if !strings.Contains(out, want) {
			t.Errorf("agent log lacks %q:\n%s", want, out)
		}
	}
	if n := cp.Channels(); n != 1 {
		t.Fatalf("control plane saw %d channels, want 1", n)
	}

	// The channel context has no deadline: the channel is still the same
	// one long after the authentication deadline.
	time.Sleep(3 * authTimeout)
	if n := cp.Channels(); n != 1 {
		t.Fatalf("control plane saw %d channels after the authentication deadline, want 1", n)
	}
	select {
	case err := <-h.errc:
		t.Fatalf("the agent stopped: %v", err)
	default:
	}
}

type reconnectAttempt struct {
	name            string
	authDelay       time.Duration
	authFailed      bool
	responseDelay   time.Duration
	channelUptime   time.Duration
	noResponse      bool
	wantBackoffStep time.Duration
}

type reconnectControl struct {
	started  chan time.Time
	attempts []reconnectAttempt
	attempt  reconnectAttempt
}

func (c *reconnectControl) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		switch req.Spec().Procedure {
		case ownsandv1connect.AgentServiceCreateChallengeProcedure:
			select {
			case c.started <- time.Now():
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if len(c.attempts) == 0 {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			c.attempt, c.attempts = c.attempts[0], c.attempts[1:]
			return connect.NewResponse(&ownsandv1.CreateChallengeResponse{Nonce: []byte("nonce")}), nil
		case ownsandv1connect.AgentServiceAuthenticateProcedure:
			time.Sleep(c.attempt.authDelay)
			if c.attempt.authFailed {
				return nil, connect.NewError(connect.CodeUnavailable, errors.New("authentication failed"))
			}
			return connect.NewResponse(&ownsandv1.AuthenticateResponse{Result: &ownsandv1.AuthenticateResponse_Session{
				Session: &ownsandv1.DeviceSession{DeviceSessionCredential: "test-session"},
			}}), nil
		default:
			return next(ctx, req)
		}
	}
}

func (c *reconnectControl) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		return &reconnectStream{StreamingClientConn: next(ctx, spec), attempt: c.attempt}
	}
}

func (*reconnectControl) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

type reconnectStream struct {
	connect.StreamingClientConn
	attempt reconnectAttempt
	replied bool
}

func (*reconnectStream) Send(any) error      { return nil }
func (*reconnectStream) CloseRequest() error { return nil }

func (s *reconnectStream) Receive(dst any) error {
	if !s.replied {
		time.Sleep(s.attempt.responseDelay)
		if s.attempt.noResponse {
			return io.EOF
		}
		dst.(*ownsandv1.ChannelResponse).Envelope = &ownsandv1.AgentEnvelope{
			Message: &ownsandv1.AgentEnvelope_Configuration{Configuration: &ownsandv1.AgentConfiguration{StateReportPaging: &ownsandv1.StateReportPaging{MaxPageBytes: maxStateReportPageBytes, MaxPages: 16, MaxSnapshots: 200_000}}},
		}
		s.replied = true
		return nil
	}
	time.Sleep(s.attempt.channelUptime)
	return io.EOF
}

const reconnectTeardownTime = 30 * time.Second

type slowReconnectTeardown struct{ NoDataPath }

func (slowReconnectTeardown) ChannelLost(Channel) { time.Sleep(reconnectTeardownTime) }

func TestChannelReconnectBackoffUsesEstablishedUptime(t *testing.T) {
	t.Parallel()
	attempts := []reconnectAttempt{
		{name: "first authentication failure", authFailed: true, wantBackoffStep: time.Second},
		{name: "slow authentication and short channel", authDelay: 25 * time.Second, channelUptime: 40 * time.Second, wantBackoffStep: 2 * time.Second},
		{name: "exactly one minute", channelUptime: time.Minute, wantBackoffStep: 4 * time.Second},
		{name: "late first response and short channel", responseDelay: 30 * time.Second, channelUptime: 40 * time.Second, wantBackoffStep: 8 * time.Second},
		{name: "more than one minute", channelUptime: time.Minute + time.Nanosecond, wantBackoffStep: time.Second},
		{name: "stream failed before first response", responseDelay: 65 * time.Second, noResponse: true, wantBackoffStep: 2 * time.Second},
		{name: "slow authentication failure", authDelay: 65 * time.Second, authFailed: true, wantBackoffStep: 4 * time.Second},
	}
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	synctest.Test(t, func(t *testing.T) {
		control := &reconnectControl{started: make(chan time.Time), attempts: attempts}
		a := newAgent(t, cp, st, id, func(o *Options) {
			o.Control.Agent = ownsandv1connect.NewAgentServiceClient(o.Control.HTTP, o.Control.APIURL, connect.WithInterceptors(control))
			o.Control.AuthTimeout = 2 * time.Minute
			o.BackoffMin, o.BackoffMax = time.Second, 30*time.Second
			o.HeartbeatInterval = time.Hour
			// The stub control plane never acknowledges heartbeats. Keep the
			// acknowledgement watchdog out of this back-off measurement.
			o.AckTimeout = time.Hour
			o.NewDataPath = func(*Agent) DataPath { return slowReconnectTeardown{} }
		})
		defer a.shutdown()

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			a.channelLoop(ctx)
		}()
		defer func() {
			cancel()
			<-done
		}()

		started := <-control.started
		for _, attempt := range attempts {
			next := <-control.started
			delay := next.Sub(started) - attempt.authDelay - attempt.responseDelay - attempt.channelUptime
			if !attempt.authFailed {
				delay -= reconnectTeardownTime
			}
			minDelay := attempt.wantBackoffStep - attempt.wantBackoffStep/5
			if delay < minDelay || delay > attempt.wantBackoffStep {
				t.Errorf("%s: reconnect delay = %v, want %v to %v", attempt.name, delay, minDelay, attempt.wantBackoffStep)
			}
			started = next
		}
		// The last challenge blocks until canceled. Shutdown must not retry it.
	})
}

// newURLRequestAgent builds an agent with a live channel connection and no
// store or runtime, enough for RequestURLs. The returned queue receives the
// signed URL request.
func newURLRequestAgent() (*Agent, chan *ownsandv1.AgentEnvelope) {
	queue := make(chan *ownsandv1.AgentEnvelope, 4)
	a := &Agent{
		urlWaiters: map[string]chan *ownsandv1.SignedUrlGrant{},
		conn: &conn{
			queue:  queue,
			done:   make(chan struct{}),
			logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		},
	}
	return a, queue
}

func (a *Agent) waiterCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.urlWaiters)
}

func TestRequestURLsReportsParentEnd(t *testing.T) {
	t.Parallel()
	canceledWithCause := errors.New("shutting down")
	cases := []struct {
		name     string
		parent   func() (context.Context, context.CancelFunc)
		wantSent int
		wantIs   []error
		wantNot  []error
	}{
		{
			name: "canceled",
			parent: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx, func() {}
			},
			wantIs:  []error{context.Canceled},
			wantNot: []error{errURLGrantTimeout, context.DeadlineExceeded},
		},
		{
			name: "canceled with cause",
			parent: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancelCause(context.Background())
				cancel(canceledWithCause)
				return ctx, func() {}
			},
			wantIs:  []error{context.Canceled, canceledWithCause},
			wantNot: []error{errURLGrantTimeout},
		},
		{
			name: "already expired",
			parent: func() (context.Context, context.CancelFunc) {
				return context.WithDeadline(context.Background(), time.Now())
			},
			wantIs:  []error{context.DeadlineExceeded},
			wantNot: []error{errURLGrantTimeout, context.Canceled},
		},
		{
			name: "parent deadline before the grant timeout",
			parent: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 20*time.Millisecond)
			},
			wantSent: 1,
			wantIs:   []error{context.DeadlineExceeded},
			wantNot:  []error{errURLGrantTimeout, context.Canceled},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, queue := newURLRequestAgent()
				ctx, cancel := tc.parent()
				defer cancel()
				_, err := a.RequestURLs(ctx, "snap", ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_DOWNLOAD, []int32{1})
				if err == nil {
					t.Fatal("RequestURLs returned no error")
				}
				for _, want := range tc.wantIs {
					if !errors.Is(err, want) {
						t.Errorf("error %q does not wrap %v", err, want)
					}
				}
				for _, not := range tc.wantNot {
					if errors.Is(err, not) {
						t.Errorf("error %q wraps %v", err, not)
					}
				}
				if len(queue) != tc.wantSent {
					t.Errorf("sent %d requests, want %d", len(queue), tc.wantSent)
				}
				if n := a.waiterCount(); n != 0 {
					t.Errorf("%d URL waiters left behind", n)
				}
			})
		})
	}
}

func TestRequestURLsPreservesCancellationOnQueueOverflow(t *testing.T) {
	t.Parallel()
	cause := errors.New("channel closed")
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	a, _ := newURLRequestAgent()
	a.conn = newTestConn(1, func() { cancel(cause) })
	if !a.conn.Send(heartbeatEnvelope()) {
		t.Fatal("could not fill the channel queue")
	}

	urls, err := a.RequestURLs(ctx, "snap", ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_DOWNLOAD, []int32{1})
	if urls != nil || !errors.Is(err, context.Canceled) || !errors.Is(err, cause) {
		t.Fatalf("urls = %v, err = %v, want nil URLs and an error wrapping cancellation and its cause", urls, err)
	}
	if n := a.waiterCount(); n != 0 {
		t.Errorf("%d URL waiters left behind", n)
	}
}

func TestRequestURLsGrantTimeoutIsDistinct(t *testing.T) {
	t.Parallel()
	a, _ := newURLRequestAgent()
	a.urlGrantTimeout = 20 * time.Millisecond
	_, err := a.RequestURLs(context.Background(), "snap", ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_DOWNLOAD, []int32{1})
	if !errors.Is(err, errURLGrantTimeout) {
		t.Fatalf("error = %v, want the grant timeout", err)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("grant timeout %q wraps a context error", err)
	}
	if n := a.waiterCount(); n != 0 {
		t.Errorf("%d URL waiters left behind", n)
	}
}

func TestRequestURLsReplyHonorsEndedContext(t *testing.T) {
	t.Parallel()
	live := context.Background()
	past := time.Now().Add(-time.Second)
	cause := errors.New("shutting down")
	canceled, cancel := context.WithCancelCause(live)
	canceledWait, stopCanceledWait := context.WithDeadline(canceled, past)
	defer stopCanceledWait()
	cancel(cause)
	expired, cancelDeadline := context.WithDeadline(live, past)
	defer cancelDeadline()
	deadlineWait, stopDeadlineWait := context.WithTimeout(expired, time.Minute)
	defer stopDeadlineWait()

	contexts := []struct {
		name    string
		caller  context.Context
		wait    context.Context
		want    error
		cause   error
		wantNot error
	}{
		{"caller canceled with cause", canceled, canceledWait, context.Canceled, cause, errURLGrantTimeout},
		{"caller deadline exceeded", expired, deadlineWait, context.DeadlineExceeded, nil, errURLGrantTimeout},
		{"grant wait expired", live, expired, errURLGrantTimeout, nil, context.DeadlineExceeded},
	}
	grants := []struct {
		name  string
		grant *ownsandv1.SignedUrlGrant
	}{
		{"success", &ownsandv1.SignedUrlGrant{PartUrls: []*ownsandv1.SignedPartUrl{{PartNumber: 1}}}},
		{"rejection", &ownsandv1.SignedUrlGrant{Error: &ownsandv1.ErrorDetail{Message: "no"}}},
	}
	for _, reply := range grants {
		for _, tc := range contexts {
			t.Run(reply.name+"/"+tc.name, func(t *testing.T) {
				urls, err := signedURLGrantResult(tc.caller, tc.wait, reply.grant)
				if urls != nil || !errors.Is(err, tc.want) {
					t.Fatalf("urls = %v, err = %v, want nil URLs and %v", urls, err, tc.want)
				}
				if tc.cause != nil && !errors.Is(err, tc.cause) {
					t.Errorf("error %q does not wrap %v", err, tc.cause)
				}
				if errors.Is(err, tc.wantNot) {
					t.Errorf("error %q wraps %v", err, tc.wantNot)
				}
			})
		}
	}
}

// startURLResponder answers the first signed URL request on queue with a
// grant, or a rejection when reject is set. It also stops when stop closes, so
// it never outlives a RequestURLs call that fails before it enqueues anything.
// The returned channel closes when the responder goroutine exits.
func startURLResponder(a *Agent, queue <-chan *ownsandv1.AgentEnvelope, stop <-chan struct{}, reject bool, part *ownsandv1.SignedPartUrl) <-chan struct{} {
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		select {
		case env := <-queue:
			req := env.GetSignedUrlRequest()
			g := &ownsandv1.SignedUrlGrant{RequestId: req.GetRequestId()}
			if reject {
				g.Error = &ownsandv1.ErrorDetail{Message: "no"}
			} else {
				g.PartUrls = []*ownsandv1.SignedPartUrl{part}
			}
			a.deliverURLs(g)
		case <-stop:
		}
	}()
	return exited
}

func TestRequestURLsGrantAndRejectionRemoveWaiter(t *testing.T) {
	t.Parallel()
	part := &ownsandv1.SignedPartUrl{PartNumber: 1, Url: "https://example.test/part"}
	for _, reject := range []bool{false, true} {
		a, queue := newURLRequestAgent()
		stop := make(chan struct{})
		exited := startURLResponder(a, queue, stop, reject, part)
		urls, err := a.RequestURLs(context.Background(), "snap", ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_DOWNLOAD, []int32{1})
		close(stop)
		waitClosed(t, exited, "the URL responder to exit")
		if reject {
			if urls != nil || err == nil || err.Error() != "agent: signed URL request rejected: no" {
				t.Errorf("urls = %v, err = %v, want nil URLs and the rejection diagnostic", urls, err)
			}
		} else if err != nil || len(urls) != 1 || urls[0] != part {
			t.Errorf("urls = %v, err = %v", urls, err)
		}
		if n := a.waiterCount(); n != 0 {
			t.Errorf("reject=%v: %d URL waiters left behind", reject, n)
		}
	}
}

func TestRequestURLsIncludesExportAttemptID(t *testing.T) {
	t.Parallel()
	a, queue := newURLRequestAgent()
	ctx := context.WithValue(t.Context(), exportAttemptKey{}, "export-command")
	done := make(chan error, 1)
	go func() {
		_, err := a.RequestURLs(ctx, "snapshot", ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_UPLOAD, []int32{1})
		done <- err
	}()
	select {
	case env := <-queue:
		req := env.GetSignedUrlRequest()
		if got := req.GetExportAttemptId(); got != "export-command" {
			t.Errorf("export attempt ID = %q, want export-command", got)
		}
		a.deliverURLs(&ownsandv1.SignedUrlGrant{RequestId: req.GetRequestId()})
	case <-time.After(time.Second):
		t.Fatal("agent did not send an upload URL request")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("upload URL request did not finish")
	}
}

func TestRequestURLsFailureBeforeEnqueueStopsResponder(t *testing.T) {
	t.Parallel()
	a, queue := newURLRequestAgent()
	stop := make(chan struct{})
	exited := startURLResponder(a, queue, stop, false, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	urls, err := a.RequestURLs(ctx, "snap", ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_DOWNLOAD, []int32{1})
	if urls != nil || err == nil {
		t.Errorf("urls = %v, err = %v, want nil URLs and a context error", urls, err)
	}
	if n := len(queue); n != 0 {
		t.Errorf("%d requests queued by a canceled call", n)
	}
	close(stop)
	waitClosed(t, exited, "the URL responder to exit")
	if n := a.waiterCount(); n != 0 {
		t.Errorf("%d URL waiters left behind", n)
	}
}

func TestRequestURLsWithoutChannelRemovesWaiter(t *testing.T) {
	t.Parallel()
	a := &Agent{urlWaiters: map[string]chan *ownsandv1.SignedUrlGrant{}}
	urls, err := a.RequestURLs(context.Background(), "snap", ownsandv1.SignedUrlOperation_SIGNED_URL_OPERATION_DOWNLOAD, []int32{1})
	if urls != nil || err == nil || err.Error() != "agent: no agent channel for signed URLs" {
		t.Fatalf("urls = %v, err = %v, want nil URLs and the missing channel error", urls, err)
	}
	if n := a.waiterCount(); n != 0 {
		t.Errorf("%d URL waiters left behind", n)
	}
}

// TestChannelLoopStartsNoAttemptAfterCancellation checks that a canceled
// context stops channelLoop before the next attempt even when the back-off
// timer is already ready, a case in which backoff.Sleep may return nil.
func TestChannelLoopStartsNoAttemptAfterCancellation(t *testing.T) {
	t.Parallel()
	for range 200 {
		ctx, cancel := context.WithCancel(context.Background())
		attempts := 0
		a := &Agent{
			opts:    Options{BackoffMin: time.Nanosecond, BackoffMax: time.Nanosecond},
			logger:  quietLogger(),
			removal: make(chan struct{}),
			channelAttempt: func(context.Context) (time.Duration, error) {
				attempts++
				cancel()
				return 0, errors.New("channel closed")
			},
		}
		a.channelLoop(ctx)
		cancel()
		if attempts != 1 {
			t.Fatalf("channelLoop started %d attempts, want 1", attempts)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a := &Agent{
		opts:    Options{BackoffMin: time.Nanosecond, BackoffMax: time.Nanosecond},
		logger:  quietLogger(),
		removal: make(chan struct{}),
		channelAttempt: func(context.Context) (time.Duration, error) {
			t.Error("channelLoop started an attempt with a canceled context")
			return 0, nil
		},
	}
	a.channelLoop(ctx)
}

// TestChannelLoopStopsBeforeAttemptAfterRemoval checks the removal signal.
func TestChannelLoopStopsBeforeAttemptAfterRemoval(t *testing.T) {
	t.Parallel()
	a := &Agent{
		opts:    Options{BackoffMin: time.Nanosecond, BackoffMax: time.Nanosecond},
		logger:  quietLogger(),
		removal: make(chan struct{}),
		channelAttempt: func(context.Context) (time.Duration, error) {
			t.Error("channelLoop started an attempt after the removal signal")
			return 0, nil
		},
	}
	close(a.removal)
	a.channelLoop(context.Background())
}

// TestChannelLoopRetriesWithLiveContext checks that an ordinary closed
// channel still reconnects.
func TestChannelLoopRetriesWithLiveContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	attempts := 0
	a := &Agent{
		opts:    Options{BackoffMin: time.Nanosecond, BackoffMax: time.Nanosecond},
		logger:  quietLogger(),
		removal: make(chan struct{}),
		channelAttempt: func(context.Context) (time.Duration, error) {
			attempts++
			if attempts == 3 {
				cancel()
			}
			return 0, errors.New("channel closed")
		},
	}
	a.channelLoop(ctx)
	if attempts != 3 {
		t.Fatalf("channelLoop started %d attempts, want 3", attempts)
	}
}
