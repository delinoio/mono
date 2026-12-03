// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

func TestChannelReadinessIgnoresReplacingChannel(t *testing.T) {
	t.Parallel()
	const device = "dev-1"
	h := hub.New()
	after := h.LastGeneration()
	if ownChannel(h, device, after) != nil {
		t.Fatal("a device without a channel reported an own channel")
	}

	// Ordinary initial connect: pending until reconciled, then ready.
	first := h.Register(context.Background(), device, "org-1")
	if got := ownChannel(h, device, after); got != first {
		t.Fatalf("own channel = %v, want the first registered channel", got)
	}
	if got := channelReadiness(h, device, first); got != channelPending {
		t.Fatalf("unreconciled channel = %v, want pending", got)
	}
	first.SetReconciled()
	if got := channelReadiness(h, device, first); got != channelReady {
		t.Fatalf("reconciled channel = %v, want ready", got)
	}

	// First replacement: the displaced channel is never ready, even while the
	// replacement is not reconciled yet.
	second := h.Register(context.Background(), device, "org-1")
	if got := channelReadiness(h, device, first); got != channelReplaced {
		t.Fatalf("displaced channel before replacement reconciled = %v, want replaced", got)
	}
	if got := channelReadiness(h, device, second); got != channelPending {
		t.Fatalf("single replacement before reconcile = %v, want pending", got)
	}
	second.SetReconciled()
	if got := channelReadiness(h, device, second); got != channelReady {
		t.Fatalf("single replacement = %v, want ready", got)
	}
	// The live replacement must not make the displaced channel ready.
	if got := channelReadiness(h, device, first); got != channelReplaced {
		t.Fatalf("displaced channel while replacement is live = %v, want replaced", got)
	}

	// Two consecutive replacements: the first pin stays replaced until, and
	// after, the second is live.
	third := h.Register(context.Background(), device, "org-1")
	if got := channelReadiness(h, device, first); got != channelReplaced {
		t.Fatalf("first channel before second replacement is live = %v, want replaced", got)
	}
	third.SetReconciled()
	if got := channelReadiness(h, device, first); got != channelReplaced {
		t.Fatalf("first channel after second replacement is live = %v, want replaced", got)
	}
	if got := channelReadiness(h, device, third); got != channelReady {
		t.Fatalf("second replacement = %v, want ready", got)
	}
}

func TestChannelReadinessClosedChannelIsReplaced(t *testing.T) {
	t.Parallel()
	h := hub.New()
	c := h.Register(context.Background(), "dev-1", "org-1")
	c.SetReconciled()
	c.Close(context.Canceled)
	if got := channelReadiness(h, "dev-1", c); got != channelReplaced {
		t.Fatalf("closed channel = %v, want replaced", got)
	}
}

// A hook replacement made after the agent observed a command does not change
// how that command is answered; a retry uses the replacement. The window
// between the receipt and the answer is a goroutine start, so the test
// repeats the sequence to make an unfixed read loop fail reliably.
func TestFakeAgentCommandUsesHookSetAtReceipt(t *testing.T) {
	t.Parallel()

	toAgent := make(chan *ownsandv1.AgentCommand)
	results := make(chan *ownsandv1.AgentCommandResult, 4)
	handler := connect.NewBidiStreamHandler(ownsandv1connect.AgentServiceChannelProcedure,
		func(ctx context.Context, stream *connect.BidiStream[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) error {
			// The first envelope is the stream marker.
			if _, err := stream.Receive(); err != nil {
				return nil //nolint:nilerr // the client ending the stream is the expected end.
			}
			go func() {
				for {
					req, err := stream.Receive()
					if err != nil {
						return
					}
					if r := req.GetEnvelope().GetCommandResult(); r != nil {
						results <- r
					}
				}
			}()
			for {
				select {
				case cmd := <-toAgent:
					if err := stream.Send(&ownsandv1.ChannelResponse{Envelope: &ownsandv1.AgentEnvelope{
						Message: &ownsandv1.AgentEnvelope_Command{Command: cmd},
					}}); err != nil {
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
	client := ownsandv1connect.NewAgentServiceClient(server.Client(), server.URL)

	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})
	t.Cleanup(a.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	next := agentStream{ctx: ctx, cancel: cancel, stream: client.Channel(ctx), closed: make(chan struct{})}
	if err := next.stream.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{
		Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: 1}},
	}}); err != nil {
		t.Fatalf("sending the stream marker: %v", err)
	}
	a.publishChannel(next)
	go a.readChannel(next)

	oldHook := func(_ *FakeAgent, _ *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		return &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{}}
	}
	newHook := func(_ *FakeAgent, _ *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		return &ownsandv1.AgentCommandResult{}
	}
	wait := func(id string) *ownsandv1.AgentCommandResult {
		t.Helper()
		select {
		case r := <-results:
			if r.GetCommandId() != id {
				t.Fatalf("result for command %q, want %q", r.GetCommandId(), id)
			}
			return r
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for the result of %q", id)
			return nil
		}
	}

	for i := range 200 {
		a.SetOnCommand(oldHook)
		first := fmt.Sprintf("first-%d", i)
		toAgent <- &ownsandv1.AgentCommand{CommandId: first}
		a.WaitFor(first, func(env *ownsandv1.AgentEnvelope) bool { return env.GetCommand().GetCommandId() == first })
		a.SetOnCommand(newHook)
		if wait(first).GetError() == nil {
			t.Fatalf("iteration %d: the first command used the replacement hook, want the hook set at receipt", i)
		}

		retry := fmt.Sprintf("retry-%d", i)
		toAgent <- &ownsandv1.AgentCommand{CommandId: retry}
		if wait(retry).GetError() != nil {
			t.Fatalf("iteration %d: the retry used the old hook, want the replacement", i)
		}
	}
}
