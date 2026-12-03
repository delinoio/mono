// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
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
}

func newReplaceHarness(t *testing.T) *replaceHarness {
	t.Helper()
	h := &replaceHarness{t: t, received: make(chan streamEnvelope, 16)}
	handler := connect.NewBidiStreamHandler(ownsandv1connect.AgentServiceChannelProcedure,
		func(ctx context.Context, stream *connect.BidiStream[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) error {
			// The first envelope of a stream is the marker that open sends,
			// and its heartbeat sequence is the number of the stream.
			first, err := stream.Receive()
			if err != nil {
				return nil //nolint:nilerr // the client ending the stream is the expected end.
			}
			n := int(first.GetEnvelope().GetHeartbeat().GetSequence())
			for {
				req, err := stream.Receive()
				if err != nil {
					return nil //nolint:nilerr // the client ending the stream is the expected end.
				}
				select {
				case h.received <- streamEnvelope{stream: n, env: req.GetEnvelope()}:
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
	h.mu.Unlock()
	next := agentStream{ctx: ctx, cancel: cancel, stream: h.client.Channel(ctx), closed: make(chan struct{})}
	if err := next.stream.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{
		Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: uint64(n)}},
	}}); err != nil {
		h.t.Fatalf("sending the stream marker: %v", err)
	}
	a.publishChannel(next)
	go a.readChannel(next)
}

func (h *replaceHarness) next() streamEnvelope {
	h.t.Helper()
	select {
	case got := <-h.received:
		return got
	case <-time.After(10 * time.Second):
		h.t.Fatal("timed out waiting for an envelope at the server")
		return streamEnvelope{}
	}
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
// race-free; run with -race.
func TestFakeAgentReplacementRacesWithLateResult(t *testing.T) {
	t.Parallel()

	h := newReplaceHarness(t)
	gate := make(chan struct{})
	a := gatedResultAgent(t, gate)
	h.open(a)

	const commands = 8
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
		for range 4 {
			a.Heartbeat(1)
			_ = a.Closed()
		}
	}()
	close(gate)
	h.open(a)
	wg.Wait()

	for range commands {
		if got := h.next(); got.env.GetCommandResult() == nil && got.env.GetHeartbeat() == nil {
			t.Fatalf("unexpected envelope %v", got.env)
		}
	}
}
