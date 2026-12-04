// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// streamEnvelope is an envelope that the test server received, tagged with
// the sequence number of the stream that carried it.
type streamEnvelope struct {
	stream int
	env    *ownsandv1.AgentEnvelope
}

// replaceHarness serves the agent channel and reports every received
// envelope with the stream that carried it.
type replaceHarness struct {
	t        *testing.T
	client   ownsandv1connect.AgentServiceClient
	received chan streamEnvelope
	mu       sync.Mutex
	opened   int
	cancels  []context.CancelFunc
	// ends[n] makes the server end stream n with the error it receives; a nil
	// error ends the stream cleanly, which the client reads as io.EOF.
	ends map[int]chan error
	// sends[n] carries the envelopes that the server sends on stream n.
	sends map[int]chan *ownsandv1.AgentEnvelope
}

func newReplaceHarness(t *testing.T) *replaceHarness {
	t.Helper()
	h := &replaceHarness{t: t, received: make(chan streamEnvelope, 16), ends: map[int]chan error{}, sends: map[int]chan *ownsandv1.AgentEnvelope{}}
	handler := connect.NewBidiStreamHandler(ownsandv1connect.AgentServiceChannelProcedure,
		func(ctx context.Context, stream *connect.BidiStream[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) error {
			// The first envelope of a stream is the marker that open sends,
			// and its heartbeat sequence is the number of the stream.
			first, err := stream.Receive()
			if err != nil {
				return nil //nolint:nilerr // the client ending the stream is the expected end.
			}
			n := int(first.GetEnvelope().GetHeartbeat().GetSequence())
			h.mu.Lock()
			end, sends := h.ends[n], h.sends[n]
			h.mu.Unlock()
			go func() {
				for {
					req, err := stream.Receive()
					if err != nil {
						return
					}
					select {
					case h.received <- streamEnvelope{stream: n, env: req.GetEnvelope()}:
					case <-ctx.Done():
						return
					}
				}
			}()
			for {
				select {
				case err := <-end:
					return err
				case env := <-sends:
					if err := stream.Send(&ownsandv1.ChannelResponse{Envelope: env}); err != nil {
						return nil //nolint:nilerr // the client ending the stream is the expected end.
					}
				case <-ctx.Done():
					return nil
				}
			}
		})
	server := httptest.NewUnstartedServer(handler)
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	t.Cleanup(h.cancelAll)
	h.client = ownsandv1connect.NewAgentServiceClient(server.Client(), server.URL)
	return h
}

// cancelAll ends every stream that the harness opened, so the server can close.
func (h *replaceHarness) cancelAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	// Ending the handlers first lets a stream that already carries server
	// envelopes finish; a client cancellation alone leaves the server
	// connection active until the stream timeout in that case (observed with the
	// HTTP/2 test server).
	for _, end := range h.ends {
		select {
		case end <- nil:
		default:
		}
	}
	for _, cancel := range h.cancels {
		cancel()
	}
}

// open publishes a new channel on a, as OpenChannel does after a reconnect.
// Streams are numbered from 1 in the order of open.
func (h *replaceHarness) open(a *FakeAgent) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	h.mu.Lock()
	h.opened++
	n := h.opened
	h.cancels = append(h.cancels, cancel)
	h.ends[n] = make(chan error, 1)
	h.sends[n] = make(chan *ownsandv1.AgentEnvelope, 8)
	h.mu.Unlock()
	next := newAgentStream(ctx, cancel, h.client.Channel(ctx))
	if err := next.stream.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{
		Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: uint64(n)}},
	}}); err != nil {
		h.t.Fatalf("sending the stream marker: %v", err)
	}
	a.publishChannel(next)
	go a.readChannel(next)
}

// endStream makes the server end stream n with err and waits until the agent
// observed that end on the stream snapshot s.
func (h *replaceHarness) endStream(n int, s agentStream, err error) {
	h.t.Helper()
	h.mu.Lock()
	end := h.ends[n]
	h.mu.Unlock()
	end <- err
	select {
	case <-s.closed:
	case <-time.After(10 * time.Second):
		h.t.Fatalf("stream %d did not close", n)
	}
}

// deliver makes the server send env on stream n.
func (h *replaceHarness) deliver(n int, env *ownsandv1.AgentEnvelope) {
	h.t.Helper()
	h.mu.Lock()
	sends := h.sends[n]
	h.mu.Unlock()
	sends <- env
}

// tryNext returns the next envelope that the server received, or false when
// none arrived within the bound of next.
func (h *replaceHarness) tryNext() (streamEnvelope, bool) {
	select {
	case got := <-h.received:
		return got, true
	case <-time.After(10 * time.Second):
		return streamEnvelope{}, false
	}
}

func (h *replaceHarness) next() streamEnvelope {
	h.t.Helper()
	got, ok := h.tryNext()
	if !ok {
		h.t.Fatal("timed out waiting for an envelope at the server")
	}
	return got
}

func gatedResultAgent(t *testing.T, gate <-chan struct{}) *FakeAgent {
	t.Helper()
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	a.OnCommand = func(_ *FakeAgent, _ *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		<-gate
		return &ownsandv1.AgentCommandResult{}
	}
	t.Cleanup(a.Close)
	return a
}

// A result that completes after a reconnect goes out on the current stream.
func TestFakeAgentLateResultUsesReplacementStream(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	gate := make(chan struct{})
	a := gatedResultAgent(t, gate)
	h.open(a)
	first := a.channel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		a.answer(&ownsandv1.AgentCommand{CommandId: "late"}, a.commandHook())
	}()

	// Replace the stream while the command is still pending, and end the old one.
	h.open(a)
	first.cancel()
	<-first.closed
	close(gate)
	<-done

	got := h.next()
	if got.env.GetCommandResult().GetCommandId() != "late" {
		t.Fatalf("envelope = %v, want the result of the late command", got.env)
	}
	if got.stream != 2 {
		t.Fatalf("late result went out on stream %d, want the replacement stream 2", got.stream)
	}
}

// Publishing a replacement while a late result, Send, Close and Closed run is
// race-free; run with -race. Every late command result and every heartbeat
// reaches the server, and the test counts them separately, so a lost result
// cannot hide behind a heartbeat.
func TestFakeAgentReplacementRacesWithLateResult(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	gate := make(chan struct{})
	a := gatedResultAgent(t, gate)
	h.open(a)

	const commands, heartbeats = 8, 4
	var wg sync.WaitGroup
	for range commands {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.answer(&ownsandv1.AgentCommand{CommandId: "late"}, a.commandHook())
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range heartbeats {
			a.Heartbeat(1)
			_ = a.Closed()
		}
	}()
	close(gate)
	h.open(a)
	wg.Wait()

	results, beats := 0, 0
	for results < commands || beats < heartbeats {
		got, ok := h.tryNext()
		if !ok {
			t.Fatalf("timed out at the server with %d of %d command results and %d of %d heartbeats", results, commands, beats, heartbeats)
		}
		switch {
		case got.env.GetCommandResult() != nil:
			if id := got.env.GetCommandResult().GetCommandId(); id != "late" {
				t.Fatalf("command result for %q, want %q", id, "late")
			}
			results++
		case got.env.GetHeartbeat() != nil:
			beats++
		default:
			t.Fatalf("unexpected envelope %v", got.env)
		}
		if results > commands || beats > heartbeats {
			t.Fatalf("received %d command results and %d heartbeats, want %d and %d", results, beats, commands, heartbeats)
		}
	}
}

func requireCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	if got := connect.CodeOf(err); err == nil || got != want {
		t.Fatalf("CloseErr = %v (code %v), want code %v", err, got, want)
	}
}

// The end of an older stream does not make an open replacement report an
// error, and the replacement reports its own end once it closes.
func TestFakeAgentCloseErrIgnoresOlderStreamWhileReplacementOpen(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	h.open(a)
	first := a.channel()
	h.open(a)
	second := a.channel()

	h.endStream(1, first, connect.NewError(connect.CodeAborted, errors.New("older stream")))
	if err := a.CloseErr(); err != nil {
		t.Fatalf("CloseErr while the replacement is open = %v, want nil", err)
	}
	select {
	case <-a.Closed():
		t.Fatal("Closed is closed while the replacement is open")
	default:
	}

	h.endStream(2, second, connect.NewError(connect.CodeDataLoss, errors.New("replacement")))
	requireCode(t, a.CloseErr(), connect.CodeDataLoss)
}

// A closed replacement keeps its own error when an older stream ends later,
// and a clean end of the replacement reports the raw io.EOF.
func TestFakeAgentCloseErrKeepsReplacementErrorAgainstOlderClosure(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	h.open(a)
	first := a.channel()
	h.open(a)
	second := a.channel()

	h.endStream(2, second, connect.NewError(connect.CodeDataLoss, errors.New("replacement")))
	requireCode(t, a.CloseErr(), connect.CodeDataLoss)
	h.endStream(1, first, connect.NewError(connect.CodeAborted, errors.New("older stream")))
	requireCode(t, a.CloseErr(), connect.CodeDataLoss)

	h.open(a)
	third := a.channel()
	h.endStream(3, third, nil)
	if err := a.CloseErr(); !errors.Is(err, io.EOF) {
		t.Fatalf("CloseErr after a clean end = %v, want io.EOF", err)
	}
}

// heartbeatAckEnvelope is a server envelope with no side effect on the fake
// agent, so a test can use it to arm a read stall and to probe whether the read
// loop of a stream still reads.
func heartbeatAckEnvelope(seq uint64) *ownsandv1.AgentEnvelope {
	return &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_HeartbeatAck{HeartbeatAck: &ownsandv1.HeartbeatAck{Sequence: seq}}}
}

func receivedHeartbeatAck(a *FakeAgent, seq uint64) bool {
	for _, env := range a.Received() {
		if env.GetHeartbeatAck().GetSequence() == seq {
			return true
		}
	}
	return false
}

// The end of an older stream releases only its own stall. The read stall that
// the test armed on the replacement stays in effect until ResumeReads.
func TestFakeAgentOlderStreamEndKeepsReplacementStalled(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	h.open(a)
	first := a.channel()
	h.open(a)

	// The replacement receives the envelope that arms the stall.
	const armSeq, probeSeq = 7, 8
	a.StallReadsAfter(func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == armSeq })
	h.deliver(2, heartbeatAckEnvelope(armSeq))
	a.WaitFor("the envelope that stalls the replacement", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetHeartbeatAck().GetSequence() == armSeq
	})
	// A probe that the replacement reads only after its stall is gone.
	h.deliver(2, heartbeatAckEnvelope(probeSeq))

	// The older stream ends and its read loop runs its cleanup.
	h.endStream(1, first, nil)
	time.Sleep(200 * time.Millisecond)
	if receivedHeartbeatAck(a, probeSeq) {
		t.Fatal("the end of the older stream released the stall of the replacement")
	}

	a.ResumeReads()
	a.WaitFor("the probe after ResumeReads", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetHeartbeatAck().GetSequence() == probeSeq
	})
}

// Closing a stalled stream ends its own read loop and drops its stall.
func TestFakeAgentCloseEndsStalledStream(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	h.open(a)
	stream := a.channel()

	const armSeq = 3
	a.StallReadsAfter(func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == armSeq })
	h.deliver(1, heartbeatAckEnvelope(armSeq))
	a.WaitFor("the envelope that stalls the stream", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetHeartbeatAck().GetSequence() == armSeq
	})

	a.Close()
	select {
	case <-stream.closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the read loop of the stalled stream did not end after Close")
	}
	a.mu.Lock()
	armed := len(a.stalls)
	a.mu.Unlock()
	if armed != 0 {
		t.Fatalf("the closed stream left %d armed stalls, want none", armed)
	}
}
