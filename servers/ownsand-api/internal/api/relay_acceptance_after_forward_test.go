// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

const (
	relayAcceptanceWindow = time.Second
	stalledExecPhaseLimit = 5 * time.Second
)

// gatedExecTransport lets the HTTP transport send the headers while the
// fixture controls when it can read the body.
type gatedExecTransport struct {
	base     http.RoundTripper
	bodyGate <-chan struct{}
}

func (tr gatedExecTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Body = &gatedExecBody{
		ReadCloser: r.Body,
		ctx:        r.Context(),
		bodyGate:   tr.bodyGate,
		closed:     make(chan struct{}),
	}
	return tr.base.RoundTrip(r)
}

type gatedExecBody struct {
	io.ReadCloser
	ctx      context.Context
	bodyGate <-chan struct{}
	closed   chan struct{}
	close    sync.Once
}

func (b *gatedExecBody) Read(p []byte) (int, error) {
	select {
	case <-b.bodyGate:
		return b.ReadCloser.Read(p)
	case <-b.ctx.Done():
		return 0, b.ctx.Err()
	case <-b.closed:
		return 0, io.ErrClosedPipe
	}
}

func (b *gatedExecBody) Close() error {
	b.close.Do(func() { close(b.closed) })
	return b.ReadCloser.Close()
}

type acceptanceCall struct {
	relay         *testenv.FakeRelay
	conn          *relay.Conn
	execID        string
	grantID       string
	streamID      uint64
	releaseBody   func()
	releaseWriter func()
	enqueued      <-chan time.Time
	sent          <-chan time.Time
	done          chan struct{}
	result        acceptanceResult // Published by closing done.
}

type acceptanceResult struct {
	events      []*ownsandv1.ExecEvent
	err         error
	completedAt time.Time
}

// startStalledExec waits for the agent to see the Exec stream open, then stalls
// the connection writer in a separate stream's metering callback. It returns
// with the body and writer gates closed to traffic.
func startStalledExec(t *testing.T, requestDeadline time.Duration, serve func(s *testenv.RelayStream, f *ownsandv1.DataFrame)) *acceptanceCall {
	t.Helper()
	return startStalledExecWithTiming(t, api.RelayTiming{Rotation: 10 * time.Second, Keepalive: 200 * time.Millisecond, Acceptance: relayAcceptanceWindow,
		RequestDeadline: requestDeadline, GrantAck: time.Second, Signaling: 2 * time.Second}, serve)
}

// startStalledExecWithTiming is startStalledExec with explicit relay timing.
func startStalledExecWithTiming(t *testing.T, timing api.RelayTiming, serve func(s *testenv.RelayStream, f *ownsandv1.DataFrame)) *acceptanceCall {
	t.Helper()
	env := testenv.New(t, func(o *app.Options) {
		o.RelayTiming = &timing
	})
	org, agent, sandboxID := runningSandbox(t, env)
	req := newExec(org.ID, sandboxID)
	c := &acceptanceCall{execID: req.GetExecId(), done: make(chan struct{})}
	c.relay = agent.ConnectRelay(serve)
	c.relay.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })
	t.Cleanup(keepAlive(c.relay))

	grant, err := authorizeExec(t, org.OwnerClient, req)
	if err != nil {
		t.Fatal(err)
	}
	plane := env.App.Plane
	g := plane.Grants.Get(grant.GetGrantId())
	if g == nil {
		t.Fatal("the grant of the call is gone")
	}
	conn := plane.Relays.Get(g.DeviceID, g.ChannelGen)
	if conn == nil {
		t.Fatal("the agent relay connection is gone")
	}
	c.conn = conn
	setupCtx, stopSetup := context.WithTimeout(t.Context(), stalledExecPhaseLimit)
	defer stopSetup()
	filler, err := conn.Open(setupCtx, "filler-grant", g.SandboxID)
	if err != nil {
		t.Fatal(err)
	}

	bodyGate, writerGate := make(chan struct{}), make(chan struct{})
	c.releaseBody = sync.OnceFunc(func() { close(bodyGate) })
	c.releaseWriter = sync.OnceFunc(func() { close(writerGate) })
	callCtx, cancelCall := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancelCall()
		c.releaseBody()
		c.releaseWriter()
		select {
		case <-c.done:
		case <-time.After(stalledExecPhaseLimit):
			t.Error("the Exec RPC did not stop during fixture cleanup")
		}
	})

	httpClient := &http.Client{Transport: gatedExecTransport{base: env.Server.Client().Transport, bodyGate: bodyGate}}
	client := ownsandv1connect.NewRelayServiceClient(httpClient, env.Server.URL)
	rpcReq := connect.NewRequest(req)
	rpcReq.Header().Set("Authorization", "Bearer "+testenv.UserToken(org.Owner))
	rpcReq.Header().Set(api.RelayGrantHeader, grant.GetGrantId())
	go func() {
		defer close(c.done)
		stream, err := client.Exec(callCtx, rpcReq)
		var events []*ownsandv1.ExecEvent
		if err == nil {
			events, err = collectExec(t, stream)
		}
		c.result = acceptanceResult{events: events, err: err, completedAt: time.Now()}
	}()

	c.streamID = streamOf(t, c.relay, grant.GetGrantId())
	c.enqueued, c.sent = conn.WatchExecSendForTest(c.streamID, c.execID)

	writerEntered := make(chan struct{})
	err = filler.SendMetered(setupCtx, datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{}), func([]relay.WireWrite) {
		close(writerEntered)
		<-writerGate
	})
	if err != nil {
		t.Fatalf("queue the filler frame: %v", err)
	}
	select {
	case <-writerEntered:
	case <-c.done:
		t.Fatalf("the Exec RPC completed before the writer entered its gate: %v", c.result.err)
	case <-time.After(stalledExecPhaseLimit):
		t.Fatal("timed out waiting for the writer to enter its gate")
	}
	return c
}

func (c *acceptanceCall) waitPhase(phase string, reached <-chan time.Time) (time.Time, error) {
	select {
	case at := <-reached:
		// When the RPC also completed, select picks a ready case at random, so
		// compare the observation with the completion time like the done case.
		select {
		case <-c.done:
			if at.After(c.result.completedAt) {
				return time.Time{}, c.completedBefore(phase)
			}
		default:
		}
		return at, nil
	case <-c.done:
		// The observation may already be available when the RPC completes.
		select {
		case at := <-reached:
			if !at.After(c.result.completedAt) {
				return at, nil
			}
		default:
		}
		return time.Time{}, c.completedBefore(phase)
	case <-time.After(stalledExecPhaseLimit):
		return time.Time{}, fmt.Errorf("timed out waiting for Exec %s", phase)
	}
}

// completedBefore reports that the RPC completed before the phase. It must be
// called only after done is closed.
func (c *acceptanceCall) completedBefore(phase string) error {
	if c.result.err == nil {
		return fmt.Errorf("the Exec RPC completed successfully before %s", phase)
	}
	return fmt.Errorf("the Exec RPC completed before %s: %w", phase, c.result.err)
}

func (c *acceptanceCall) releaseBodyAndWaitForEnqueue(t *testing.T) time.Time {
	t.Helper()
	c.releaseBody()
	queuedAt, err := c.waitPhase("outbound enqueue", c.enqueued)
	if err != nil {
		t.Fatal(err)
	}
	return queuedAt
}

func (c *acceptanceCall) holdWriter(t *testing.T, queuedAt time.Time, duration time.Duration) {
	t.Helper()
	select {
	case <-c.done:
		t.Fatalf("the Exec RPC completed while the writer was gated: %v", c.result.err)
	case <-c.sent:
		t.Fatal("the writer sent the Exec frame while it was gated")
	case <-time.After(time.Until(queuedAt.Add(duration))):
	}
}

func (c *acceptanceCall) waitSent(t *testing.T) time.Time {
	t.Helper()
	sentAt, err := c.waitPhase("transport send completion", c.sent)
	if err != nil {
		t.Fatal(err)
	}
	return sentAt
}

func (c *acceptanceCall) waitResult(t *testing.T) acceptanceResult {
	t.Helper()
	select {
	case <-c.done:
		return c.result
	case <-time.After(stalledExecPhaseLimit):
		t.Fatal("timed out waiting for the Exec RPC result")
		return acceptanceResult{}
	}
}

func (c *acceptanceCall) matchesRequest(f *ownsandv1.DataFrame) bool {
	return f.GetStreamId() == c.streamID && f.GetExecRequest().GetExecId() == c.execID
}

func (c *acceptanceCall) waitStreamClose() {
	c.relay.WaitFrame("close of the Exec stream", func(f *ownsandv1.DataFrame) bool {
		return f.GetStreamId() == c.streamID && f.GetRelayStreamClose() != nil
	})
}

func requireStalledExecError(t *testing.T, err error, code connect.Code, message string) {
	t.Helper()
	var rpcErr *connect.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code() != code || rpcErr.Message() != message {
		t.Fatalf("Exec returned %v, want %s with message %q", err, code, message)
	}
}

// TestRelayAcceptanceWaitPhaseComparesWithCompletion pins the outcome of
// waitPhase when both the phase observation and the RPC completion are ready,
// whichever case the select would pick first.
func TestRelayAcceptanceWaitPhaseComparesWithCompletion(t *testing.T) {
	t.Parallel()
	completedAt := time.Unix(1_000, 0)
	tests := []struct {
		name    string
		at      time.Time
		wantErr bool
	}{
		{name: "phase before completion", at: completedAt.Add(-time.Millisecond)},
		{name: "phase at completion", at: completedAt},
		{name: "phase after completion", at: completedAt.Add(time.Millisecond), wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Repeat so that the random choice between the ready select cases
			// cannot hide a wrong outcome.
			for range 200 {
				c := &acceptanceCall{done: make(chan struct{})}
				c.result = acceptanceResult{completedAt: completedAt}
				close(c.done)
				reached := make(chan time.Time, 1)
				reached <- tc.at
				got, err := c.waitPhase("test phase", reached)
				if tc.wantErr {
					if err == nil || !strings.Contains(err.Error(), "completed successfully before test phase") {
						t.Fatalf("waitPhase with a phase after completion = %v, %v; want a completed-before error", got, err)
					}
					continue
				}
				if err != nil || !got.Equal(tc.at) {
					t.Fatalf("waitPhase = %v, %v; want %v and no error", got, err, tc.at)
				}
			}
		})
	}
}

// TestRelayAcceptanceStartsAfterTheRequestWasWritten holds the frame in
// the outbound queue longer than the acceptance window and then lets the
// agent accept and complete the request.
func TestRelayAcceptanceStartsAfterTheRequestWasWritten(t *testing.T) {
	t.Parallel()
	c := startStalledExec(t, 20*time.Second, serveExec)
	queuedAt := c.releaseBodyAndWaitForEnqueue(t)
	const queueHold = 1600 * time.Millisecond
	c.holdWriter(t, queuedAt, queueHold)
	c.releaseWriter()
	if held := c.waitSent(t).Sub(queuedAt); held < queueHold {
		t.Fatalf("the writer sent after %v in the queue, want at least %v", held, queueHold)
	}
	r := c.waitResult(t)
	if r.err != nil || len(r.events) == 0 || !hasAccepted(r.events) || r.events[len(r.events)-1].GetExited() == nil {
		t.Fatalf("Exec after a long queue wait: %v, events %v; want acceptance and completion", r.err, r.events)
	}
}

// TestRelayForwardingDeadlineHoldsBehindBlockedWriter keeps the writer gated
// through the forwarding deadline and checks the close of the same stream.
func TestRelayForwardingDeadlineHoldsBehindBlockedWriter(t *testing.T) {
	t.Parallel()
	c := startStalledExec(t, 3*time.Second, serveExec)
	c.releaseBodyAndWaitForEnqueue(t)
	r := c.waitResult(t)
	requireStalledExecError(t, r.err, connect.CodeDeadlineExceeded, "the request was not forwarded within the request deadline")
	select {
	case <-c.sent:
		t.Fatal("the writer sent the Exec frame before the gate was released")
	default:
	}
	c.releaseWriter()
	c.waitStreamClose()
}

// TestRelayForwardingDeadlineWakesIdleStream sets the first wake tick of the
// stream handler (a quarter of the keepalive interval) far after the request
// deadline. The RPC must end with deadline_exceeded, and the relay must close
// its stream, at the deadline: before the first tick and while the writer is
// still blocked, so the handler cannot have waited for the tick.
func TestRelayForwardingDeadlineWakesIdleStream(t *testing.T) {
	t.Parallel()
	const (
		requestDeadline = time.Second
		keepalive       = 40 * time.Second // The first tick is keepalive/4: 10 s.
		firstTick       = keepalive / 4
	)
	c := startStalledExecWithTiming(t, api.RelayTiming{Rotation: 40 * time.Second, Keepalive: keepalive, Acceptance: keepalive,
		RequestDeadline: requestDeadline, GrantAck: time.Second, Signaling: 2 * time.Second}, serveExec)
	// The handler starts its ticker only after it decodes the body, so the
	// instant before the gate opens is a lower bound on the first tick's
	// start. The fixture setup above (database, sandbox, fake agent and Exec
	// authorization) happens before this anchor and cannot consume the window.
	released := time.Now()
	c.releaseBodyAndWaitForEnqueue(t)
	r := c.waitResult(t)
	requireStalledExecError(t, r.err, connect.CodeDeadlineExceeded, "the request was not forwarded within the request deadline")
	if !endedBeforeFirstTick(r.completedAt, released, firstTick) {
		t.Fatalf("the RPC ended %v after the body gate opened, want before the first tick at %v", r.completedAt.Sub(released), firstTick)
	}
	select {
	case <-c.sent:
		t.Fatal("the writer sent the Exec frame before the gate was released")
	default:
	}
	// The fixture's filler stream stays open; only the Exec stream closed.
	deadline := time.Now().Add(stalledExecPhaseLimit)
	for c.conn.StreamCount() != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("the relay still holds %d streams after the RPC ended, want only the filler stream", c.conn.StreamCount())
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.releaseWriter()
	c.waitStreamClose()
}

// endedBeforeFirstTick reports whether an RPC that completed at completedAt
// ended before the first wake tick, bounded from below by the instant at which
// the body gate opened (released) plus the tick interval.
func endedBeforeFirstTick(completedAt, released time.Time, firstTick time.Duration) bool {
	return completedAt.Before(released.Add(firstTick))
}

// TestRelayForwardingDeadlineTimingIgnoresSetup checks the first-tick verdict
// with synthetic traces that differ only in the setup duration before the body
// gate opens: a long setup must not change the result, and a completion at or
// after the cutoff must still fail.
func TestRelayForwardingDeadlineTimingIgnoresSetup(t *testing.T) {
	t.Parallel()
	const firstTick = 10 * time.Second
	fixtureStart := time.Unix(1_000, 0)
	for _, setup := range []time.Duration{0, 500 * time.Millisecond, 12 * time.Second} {
		released := fixtureStart.Add(setup)
		for _, tc := range []struct {
			name  string
			after time.Duration
			want  bool
		}{
			{name: "at the forwarding deadline", after: time.Second, want: true},
			{name: "just before the first tick", after: firstTick - time.Millisecond, want: true},
			{name: "at the first tick", after: firstTick, want: false},
			{name: "after the first tick", after: firstTick + time.Millisecond, want: false},
		} {
			if got := endedBeforeFirstTick(released.Add(tc.after), released, firstTick); got != tc.want {
				t.Errorf("setup %v, completion %s: endedBeforeFirstTick = %v, want %v", setup, tc.name, got, tc.want)
			}
		}
	}
}

// An upload deadline has the same status and stream close as a forwarding
// deadline. The fixture must report that the call never reached enqueue.
func TestRelayForwardingFixtureRejectsIncompleteUpload(t *testing.T) {
	t.Parallel()
	c := startStalledExec(t, 3*time.Second, serveExec)
	_, err := c.waitPhase("outbound enqueue", c.enqueued)
	if err == nil || !strings.HasPrefix(err.Error(), "the Exec RPC completed before outbound enqueue: ") {
		t.Fatalf("phase check with the body withheld returned %v, want RPC completion before outbound enqueue", err)
	}
	if testenv.Code(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("upload with the body withheld returned %v, want deadline_exceeded", err)
	}
	c.releaseWriter()
	c.waitStreamClose()
	for _, f := range c.relay.Frames() {
		if c.matchesRequest(f) {
			t.Fatalf("the agent received the Exec request of stream %d while the upload was withheld", c.streamID)
		}
	}
}

// TestRelayAcceptanceTimeoutAfterWrittenRequest keeps the agent silent after
// it receives the request and measures the timeout from transport completion.
func TestRelayAcceptanceTimeoutAfterWrittenRequest(t *testing.T) {
	t.Parallel()
	c := startStalledExec(t, 20*time.Second, nil)
	queuedAt := c.releaseBodyAndWaitForEnqueue(t)
	c.holdWriter(t, queuedAt, 600*time.Millisecond)
	c.releaseWriter()
	sentAt := c.waitSent(t)
	c.relay.WaitFrame("Exec request", c.matchesRequest)
	r := c.waitResult(t)
	requireStalledExecError(t, r.err, connect.CodeUnavailable, "the agent did not accept the request")
	if elapsed := r.completedAt.Sub(sentAt); elapsed < relayAcceptanceWindow-200*time.Millisecond || elapsed > relayAcceptanceWindow+750*time.Millisecond {
		t.Fatalf("the acceptance timeout ended the call %v after transport send completion, want about %v", elapsed, relayAcceptanceWindow)
	}
}

// gatedAgentWriter holds the first write after arm closes. The relay has
// one writer, so a blocked request stays ahead of its reserved close frame.
type gatedAgentWriter struct {
	http.ResponseWriter
	ctx     context.Context
	arm     <-chan struct{}
	entered chan<- struct{}
	release <-chan error
}

func (w *gatedAgentWriter) Write(p []byte) (int, error) {
	select {
	case <-w.arm:
		w.arm = nil
		close(w.entered)
		select {
		case err := <-w.release:
			if err != nil {
				return 0, err
			}
		case <-w.ctx.Done():
			return 0, w.ctx.Err()
		}
	default:
	}
	return w.ResponseWriter.Write(p)
}

func (w *gatedAgentWriter) Flush() { w.ResponseWriter.(http.Flusher).Flush() }

func (w *gatedAgentWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func TestRelayForwardingTransportCompletion(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"on time", "late", "caller canceled", "transport failed"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			requestDeadline := 2 * time.Second
			if scenario == "caller canceled" {
				// Leave room for the fixture setup before the cancellation, so
				// the server observation below ends well before the deadline
				// and cannot be mistaken for the deadline result.
				requestDeadline = 10 * time.Second
			}
			env := testenv.New(t, func(o *app.Options) {
				o.RelayTiming.RequestDeadline = requestDeadline
				limits := relay.DefaultLimits()
				limits.Keepalive = time.Minute
				o.RelayLimits = &limits
			})
			org, agent, sandboxID := runningSandbox(t, env)
			arm, entered, release := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			handler := env.App.Handler()
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handler.ServeHTTP(&gatedAgentWriter{ResponseWriter: w, ctx: r.Context(), arm: arm, entered: entered, release: release}, r)
			}))
			server.EnableHTTP2 = true
			server.StartTLS()
			defer server.Close()
			defer server.CloseClientConnections()
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()

			peer := ownsandv1connect.NewRelayAgentServiceClient(server.Client(), server.URL).Connect(ctx)
			defer peer.CloseResponse()
			defer peer.CloseRequest()
			peer.RequestHeader().Set("Authorization", "Bearer "+env.SessionCredential(agent.Device))
			send := func(id uint64, sandbox string, payload proto.Message) {
				t.Helper()
				err := peer.Send(&ownsandv1.ConnectRequest{Frame: datapath.MustNewFrame(id, sandbox, payload)})
				if err != nil {
					t.Fatal(err)
				}
			}
			receive := func(match func(*ownsandv1.DataFrame) bool) *ownsandv1.DataFrame {
				t.Helper()
				for {
					msg, err := peer.Receive()
					if err != nil {
						t.Fatal(err)
					}
					if f := msg.GetFrame(); match(f) {
						return f
					}
				}
			}
			send(0, "", &ownsandv1.RelayKeepalive{})
			receive(func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

			startExec := func(callCtx context.Context, gateWrite bool) *acceptanceCall {
				t.Helper()
				req := newExec(org.ID, sandboxID)
				grant, err := authorizeExec(t, org.OwnerClient, req)
				if err != nil {
					t.Fatal(err)
				}
				r := connect.NewRequest(req)
				r.Header().Set(api.RelayGrantHeader, grant.GetGrantId())
				c := &acceptanceCall{execID: req.GetExecId(), grantID: grant.GetGrantId(), done: make(chan struct{})}
				go func() {
					defer close(c.done)
					stream, err := org.OwnerClient.Relay.Exec(callCtx, r)
					if err == nil {
						c.result.events, err = collectExec(t, stream)
					}
					c.result.err = err
				}()
				open := receive(func(f *ownsandv1.DataFrame) bool {
					return f.GetRelayStreamOpen().GetGrantId() == grant.GetGrantId()
				})
				c.streamID = open.GetStreamId()
				if gateWrite {
					close(arm)
				}
				send(c.streamID, sandboxID, &ownsandv1.RelayWindowUpdate{IncrementBytes: datapath.MaxWindowSize})
				return c
			}
			finishExec := func(c *acceptanceCall) {
				t.Helper()
				receive(c.matchesRequest)
				send(c.streamID, sandboxID, &ownsandv1.RequestAccepted{})
				send(c.streamID, sandboxID, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{
					Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0},
				}}})
				result := c.waitResult(t)
				if result.err != nil || !hasAccepted(result.events) || result.events[len(result.events)-1].GetExited() == nil {
					t.Fatalf("Exec = %v, events %v; want acceptance and completion", result.err, result.events)
				}
			}

			// Bounded teardown: when a scenario fails while the transport write
			// is still blocked, fail that write so the handler and the server
			// shut down without waiting for the fixture context.
			defer func() {
				select {
				case release <- io.ErrClosedPipe:
				default:
				}
			}()
			// waitWhileWriteBlocked waits for the RPC result within the fixture
			// limit while the caller keeps the write gate closed.
			waitWhileWriteBlocked := func(c *acceptanceCall, what string) acceptanceResult {
				t.Helper()
				select {
				case <-c.done:
					return c.result
				case <-time.After(stalledExecPhaseLimit):
					t.Fatalf("no %s within %v while the transport write stayed blocked", what, stalledExecPhaseLimit)
					return acceptanceResult{}
				}
			}
			callCtx, cancelCall := context.WithCancel(ctx)
			defer cancelCall()
			callStarted := time.Now() // Before the stream allocation: a safe lower bound of the deadline start.
			c := startExec(callCtx, true)
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("the Exec request did not enter the agent transport write")
			}

			switch scenario {
			case "on time":
				release <- nil
				finishExec(c)
				t.Log("an on-time transport send produced acceptance and completion")
			case "late":
				// The stream was allocated before the writer entered. Keep the
				// write gate closed until the RPC returns: an RPC that waits for
				// the blocked write to finish would return nothing in this
				// window, and the bounded wait fails while the gate is closed.
				result := waitWhileWriteBlocked(c, "forwarding deadline result")
				requireStalledExecError(t, result.err, connect.CodeDeadlineExceeded, "the request was not forwarded within the request deadline")
				if hasAccepted(result.events) {
					t.Fatal("Exec accepted a request before the blocked transport write was released")
				}
				// Release the write after the deadline result. The agent then
				// receives the request late, and its acceptance must not
				// revive the call.
				release <- nil
				receive(c.matchesRequest)
				send(c.streamID, sandboxID, &ownsandv1.RequestAccepted{})
				receive(func(f *ownsandv1.DataFrame) bool {
					return f.GetStreamId() == c.streamID && f.GetRelayStreamClose() != nil
				})
				finishExec(startExec(ctx, false))
				t.Log("the late send produced a forwarding deadline and a stream close, and the next Exec completed on the same connection")
			case "caller canceled":
				// The client result can come from the local HTTP abort alone, so
				// it does not show that the server handled the cancellation.
				// Require the server's relay_rpc record with the canceled code
				// while the transport write stays blocked, within a bound that
				// ends well before the forwarding deadline. A server that
				// handles the cancellation only after the write resumes, or at
				// the deadline, fails here with the gate still closed.
				const cancelObservationBound = 3 * time.Second
				cancelCall()
				result := c.waitResult(t)
				if connect.CodeOf(result.err) != connect.CodeCanceled || hasAccepted(result.events) {
					t.Fatalf("Exec = %v, events %v; want cancellation without acceptance", result.err, result.events)
				}
				waitRelayRPCWithin(t, env, c.grantID, connect.CodeCanceled, cancelObservationBound)
				if elapsed := time.Since(callStarted); elapsed >= requestDeadline {
					t.Fatalf("the server cancellation record appeared %v after the call started, not before the %v forwarding deadline", elapsed, requestDeadline)
				}
				// The write gate was closed through the observation. Release it
				// and check that the original stream closes and the connection
				// still serves another Exec.
				release <- nil
				receive(func(f *ownsandv1.DataFrame) bool {
					return f.GetStreamId() == c.streamID && f.GetRelayStreamClose() != nil
				})
				finishExec(startExec(ctx, false))
				t.Log("the server handled the caller cancellation while the write was blocked, closed only its relay stream, and the next Exec completed on the same connection")
			case "transport failed":
				release <- io.ErrClosedPipe
				result := c.waitResult(t)
				requireStalledExecError(t, result.err, connect.CodeUnavailable, "the relay connection closed")
				if hasAccepted(result.events) {
					t.Fatal("Exec accepted a request after a transport failure")
				}
				// Observe the closure while the peer context is still live: an
				// error caused by the fixture's own deadline or cancellation
				// means the connection stayed open and must not count.
				const closeObservationBound = 5 * time.Second
				closed := make(chan error, 1)
				go func() {
					for {
						if _, err := peer.Receive(); err != nil {
							closed <- err
							return
						}
					}
				}()
				select {
				case err := <-closed:
					if ctx.Err() != nil {
						t.Fatalf("the fixture context ended (%v) before the relay connection closed; Receive = %v", ctx.Err(), err)
					}
				case <-time.After(closeObservationBound):
					t.Fatalf("the relay connection stayed open %v after a transport send failed", closeObservationBound)
				}
				t.Log("a transport send error closed the relay connection and the RPC returned unavailable")
			}
		})
	}
}
