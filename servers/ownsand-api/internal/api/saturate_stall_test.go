// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// stalledAgentWithHeldWriter returns a connected agent that stopped reading,
// as saturate arms it, whose server writer is held before its next transport
// write: the writer dequeues one envelope and does not start the write, as a
// writer that the scheduler does not run. The returned channel reports the
// queue-full observations of the fill sends.
func stalledAgentWithHeldWriter(t *testing.T) (env *testenv.Env, agent *testenv.FakeAgent, release func(), queueFull <-chan struct{}) {
	t.Helper()
	env = testenv.New(t)
	env.App.Service.Hub.QueueFullWait = saturationQueueFullWait
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	agent.StallReadsAfter(func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 900 })
	agent.Heartbeat(900)
	agent.WaitFor("last heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 900 })
	release = agent.HoldServerWrites()
	conn := env.App.Service.Hub.Get(dev.ID)
	full := make(chan struct{}, 1)
	conn.SetQueueFullWaitHook(func() {
		select {
		case full <- struct{}{}:
		default:
		}
	})
	t.Cleanup(func() { conn.SetQueueFullWaitHook(nil) })
	return env, agent, release, full
}

// TestSaturateWaitsWhileWriterIsDelayed checks that the setup of saturate
// does not return because the fill sends timed out while the server writer is
// merely delayed. The writer is held for far longer than the saturationConfirmations
// timed-out sends that the former setup accepted as proof, with the queue
// full behind it. The setup must keep waiting, and it returns only after the
// writer started a write that the stalled agent does not let finish.
func TestSaturateWaitsWhileWriterIsDelayed(t *testing.T) {
	t.Parallel()
	env, agent, release, queueFull := stalledAgentWithHeldWriter(t)
	conn := env.App.Service.Hub.Get(agent.Device.ID)

	done := make(chan error, 1)
	go func() { done <- fillUntilWriterStalled(conn, agent, saturationSetupTimeout) }()

	select {
	case <-queueFull:
	case err := <-done:
		t.Fatalf("the setup returned (%v) before the queue was full", err)
	case <-time.After(30 * time.Second):
		t.Fatal("the queue never became full behind the held writer")
	}
	// Several times the interval that the former setup accepted as proof.
	hold := 4 * saturationConfirmations * saturationQueueFullWait / 4
	select {
	case err := <-done:
		t.Fatalf("the setup returned (%v) after the queue was full while the writer was delayed for less than %s", err, hold)
	case <-time.After(hold):
	}
	if n := agent.WriteInFlight(); n != 0 {
		t.Fatalf("a write is in flight (%d) although the writer is held", n)
	}

	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the setup did not return after the writer started its blocked write")
	}
	// The returned state: the writer is inside a write that the stalled agent
	// does not let finish, and the next send still finds no room.
	if agent.WriteInFlight() == 0 {
		t.Fatal("the setup returned without a write in flight")
	}
	ctx, cancel := context.WithTimeout(context.Background(), saturationQueueFullWait/4)
	defer cancel()
	if err := conn.Send(ctx, &ownsandv1.AgentEnvelope{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a send after the setup returned %v, want a timeout on the full queue", err)
	}
}

// TestSaturateFailsAtBoundWhenWriterNeverStalls checks that the setup fails
// at its bound with a diagnostic when the writer never reaches the transport
// stall, instead of reporting a saturated channel.
func TestSaturateFailsAtBoundWhenWriterNeverStalls(t *testing.T) {
	t.Parallel()
	env, agent, _, _ := stalledAgentWithHeldWriter(t)
	conn := env.App.Service.Hub.Get(agent.Device.ID)

	const bound = 2 * time.Second
	start := time.Now()
	err := fillUntilWriterStalled(conn, agent, bound)
	if err == nil {
		t.Fatal("the setup returned nil although the writer never started a write")
	}
	if !strings.Contains(err.Error(), "did not stall in the transport") {
		t.Fatalf("the setup error = %v", err)
	}
	if elapsed := time.Since(start); elapsed < bound {
		t.Fatalf("the setup failed after %s, before its bound %s", elapsed, bound)
	}
}
