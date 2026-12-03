// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// gatedFirstResponse holds the first response of the first agent channel
// until the test releases it, then either passes it through or fails it.
type gatedFirstResponse struct {
	first   atomic.Bool
	release chan struct{}
	failure error
}

func (*gatedFirstResponse) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc { return next }

func (*gatedFirstResponse) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

func (g *gatedFirstResponse) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		stream := next(ctx, spec)
		if spec.Procedure == ownsandv1connect.AgentServiceChannelProcedure && g.first.CompareAndSwap(false, true) {
			return &gatedFirstResponseConn{StreamingClientConn: stream, ctx: ctx, gate: g}
		}
		return stream
	}
}

type gatedFirstResponseConn struct {
	connect.StreamingClientConn
	ctx   context.Context
	gate  *gatedFirstResponse
	freed bool
}

func (c *gatedFirstResponseConn) Receive(dst any) error {
	if !c.freed {
		select {
		case <-c.gate.release:
			c.freed = true
		case <-c.ctx.Done():
			return c.ctx.Err()
		}
		if c.gate.failure != nil {
			return c.gate.failure
		}
	}
	return c.StreamingClientConn.Receive(dst)
}

// waitStatus polls status.json until match accepts it.
func waitStatus(t *testing.T, h *harness, what string, match func(Status) bool) Status {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var s Status
		if err := h.st.LoadStatus(&s); err == nil && match(s) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("status file never showed %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestChannelReportsConnectedAfterFirstResponse checks that a channel whose
// first control-plane response is still pending keeps the status disconnected
// with the previous last_connected, and that the first response flips it.
func TestChannelReportsConnectedAfterFirstResponse(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	gate := &gatedFirstResponse{release: make(chan struct{})}
	previous := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	a := newAgent(t, cp, st, id, func(o *Options) {
		control := *o.Control
		control.Agent = ownsandv1connect.NewAgentServiceClient(control.HTTP, control.APIURL, connect.WithInterceptors(gate))
		o.Control = &control
	})
	a.status.LastConnected = previous
	h := startAgent(t, cp, st, id, a)

	// The channel is open and reported capabilities, but no response arrived.
	pending := waitStatus(t, h, "the pending channel", func(s Status) bool { return !s.CapabilitiesAt.IsZero() })
	if pending.Connected {
		t.Fatal("status reports connected before the first response")
	}
	if !pending.LastConnected.Equal(previous) {
		t.Fatalf("last_connected = %v before the first response, want %v", pending.LastConnected, previous)
	}

	close(gate.release)
	connected := waitStatus(t, h, "connected after the first response", func(s Status) bool { return s.Connected })
	if !connected.LastConnected.After(previous) {
		t.Fatalf("last_connected = %v after the first response, want after %v", connected.LastConnected, previous)
	}
}

// TestChannelFailureBeforeFirstResponseStaysDisconnected checks that a stream
// that fails before its first response never reports connected and leaves
// last_connected unchanged.
func TestChannelFailureBeforeFirstResponseStaysDisconnected(t *testing.T) {
	cp := testcp.New(t)
	st, id := enrollDevice(t, cp)
	gate := &gatedFirstResponse{release: make(chan struct{}), failure: connect.NewError(connect.CodeUnavailable, errors.New("stream rejected"))}
	previous := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	a := newAgent(t, cp, st, id, func(o *Options) {
		control := *o.Control
		control.Agent = ownsandv1connect.NewAgentServiceClient(control.HTTP, control.APIURL, connect.WithInterceptors(gate))
		o.Control = &control
		// Keep the next attempt out of the observation window.
		o.BackoffMin, o.BackoffMax = time.Hour, time.Hour
	})
	a.status.LastConnected = previous
	h := startAgent(t, cp, st, id, a)

	waitStatus(t, h, "the pending channel", func(s Status) bool { return !s.CapabilitiesAt.IsZero() })
	close(gate.release)

	deadline := time.Now().Add(10 * time.Second)
	for {
		h.agent.mu.Lock()
		gone := h.agent.conn == nil
		h.agent.mu.Unlock()
		if gone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the failed channel was never torn down")
		}
		time.Sleep(10 * time.Millisecond)
	}
	var s Status
	if err := h.st.LoadStatus(&s); err != nil {
		t.Fatal(err)
	}
	if s.Connected {
		t.Fatal("status reports connected although the stream failed before the first response")
	}
	if !s.LastConnected.Equal(previous) {
		t.Fatalf("last_connected = %v, want %v unchanged", s.LastConnected, previous)
	}
}
