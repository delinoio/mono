// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

type acceptanceTrafficKind uint8

const (
	largeStreamFrame acceptanceTrafficKind = iota
	smallStreamFrame
	largeConnectionFrame
	largeClosedStreamFrame
	relayKeepalive
)

type blockedAcceptanceReceiptClock struct {
	*testenv.Clock
	block    atomic.Bool
	observed chan struct{}
	resume   chan struct{}
}

func (c *blockedAcceptanceReceiptClock) Now() time.Time {
	wall := c.Clock.Now()
	if c.block.Swap(false) {
		close(c.observed)
		<-c.resume
	}
	return wall
}

func TestRelayAcceptanceWallClockSteps(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		step       time.Duration
		stepBefore bool
		traffic    acceptanceTrafficKind
		accept     bool
		stallReply bool
	}{
		{name: "forward before receipt", step: 25 * time.Second, stepBefore: true, traffic: largeStreamFrame},
		{name: "backward before receipt", step: -25 * time.Second, stepBefore: true, traffic: largeStreamFrame},
		{name: "forward after receipt", step: 25 * time.Second, traffic: largeStreamFrame},
		{name: "backward after receipt", step: -25 * time.Second, traffic: largeStreamFrame},
		{name: "notice after original deadline", step: 25 * time.Second, traffic: largeStreamFrame, accept: true},
		{name: "notice before deadline with delayed bookkeeping", traffic: smallStreamFrame, accept: true, stallReply: true},
		{name: "small stream frame", traffic: smallStreamFrame},
		{name: "large connection frame", traffic: largeConnectionFrame},
		{name: "large closed-stream frame", traffic: largeClosedStreamFrame},
		{name: "keepalive", traffic: relayKeepalive},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clock := &blockedAcceptanceReceiptClock{
				Clock: testenv.NewClock(), observed: make(chan struct{}), resume: make(chan struct{}),
			}
			env := testenv.New(t, func(o *app.Options) {
				o.RelayClock = clock
				o.RelayTiming.Acceptance = 30 * time.Second
				o.RelayTiming.Keepalive = 40 * time.Millisecond
				// Set the idle keepalive interval beyond the fake clock's
				// 40-second maximum so each barrier waits for its own echo.
				limits := relay.DefaultLimits()
				limits.Keepalive = time.Minute
				o.RelayLimits = &limits
			})
			if tt.stallReply {
				srv := httptest.NewUnstartedServer(env.App.Handler())
				var protocols http.Protocols
				protocols.SetUnencryptedHTTP2(true)
				srv.Config.Protocols = &protocols
				srv.Start()
				t.Cleanup(srv.Close)
				srv.Client().Transport = h2cClient(t).Transport
				env.Server = srv
			}
			org, agent, sandboxID := runningSandbox(t, env)
			r := agent.ConnectRelay(nil)
			r.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

			req := newExec(org.ID, sandboxID)
			grant, err := authorizeExec(t, org.OwnerClient, req)
			if err != nil {
				t.Fatal(err)
			}
			g := env.App.Plane.Grants.Get(grant.GetGrantId())
			if g == nil {
				t.Fatal("relay grant is missing")
			}
			conn := env.App.Plane.Relays.Get(g.DeviceID, g.ChannelGen)
			if conn == nil {
				t.Fatal("agent relay connection is missing")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			other, err := conn.Open(ctx, "other-grant", sandboxID)
			if err != nil {
				t.Fatal(err)
			}
			defer other.Close(false)
			if tt.traffic == largeClosedStreamFrame {
				other.Close(false)
			}

			client := env.ClientsWith(testenv.UserToken(org.Owner), grantHeader(grant.GetGrantId())).Relay
			done := make(chan acceptanceResult, 1)
			go func() {
				es, err := client.Exec(ctx, connect.NewRequest(req))
				if err != nil {
					done <- acceptanceResult{err: err}
					return
				}
				events, err := collectExec(t, es)
				done <- acceptanceResult{events: events, err: err}
			}()
			forwarded := r.WaitFrame("forwarded exec", func(f *ownsandv1.DataFrame) bool {
				return f.GetExecRequest().GetExecId() == req.GetExecId()
			})
			// The writer must finish confirming the request before writing the
			// echo. Elapsed time stays at zero until we observe the echo.
			awaitRelayEcho(r)

			clock.Advance(10 * time.Second)
			if tt.stepBefore {
				clock.StepWall(tt.step)
			}
			r.SendFrame(acceptanceTraffic(other, tt.traffic))
			// The receive loop must dispatch the traffic before the echo.
			awaitRelayEcho(r)
			if tt.traffic == largeStreamFrame && !conn.LastLargeReceive().Equal(clock.Now()) {
				t.Fatal("the large-frame observer did not report the wall time of receipt")
			}
			clock.Advance(5 * time.Second)
			if !tt.stepBefore {
				clock.StepWall(tt.step)
			}

			deadline := 30 * time.Second
			if tt.traffic == largeStreamFrame {
				deadline = 40 * time.Second
			}
			if tt.accept {
				resume := sync.OnceFunc(func() { close(clock.resume) })
				defer resume()
				noticeAt := 35 * time.Second
				if tt.stallReply {
					noticeAt = deadline - time.Nanosecond
					clock.block.Store(true)
				}
				clock.Advance(noticeAt - clock.Elapsed())
				assertAcceptancePending(t, done)
				r.SendFrame(datapath.MustNewFrame(forwarded.GetStreamId(), sandboxID, &ownsandv1.RequestAccepted{}))
				if tt.stallReply {
					select {
					case <-clock.observed:
					case <-ctx.Done():
						t.Fatalf("waiting for the notice receipt: %v", ctx.Err())
					}
					clock.Advance(2 * time.Nanosecond)
					assertAcceptancePending(t, done)
					resume()
				}
				r.SendFrame(datapath.MustNewFrame(forwarded.GetStreamId(), sandboxID, &ownsandv1.ExecEvent{
					Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{
						Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0},
					}},
				}))
				result := <-done
				if result.err != nil || !hasAccepted(result.events) {
					t.Fatalf("exec with notice at elapsed %v returned %v with accepted=%t", noticeAt, result.err, hasAccepted(result.events))
				}
				if n := len(result.events); n == 0 || result.events[n-1].GetExited() == nil || result.events[n-1].GetExited().GetExitCode() != 0 {
					t.Fatalf("exec with notice at elapsed %v returned events %v, want a final Exited event with exit code 0", noticeAt, result.events)
				}
				return
			}

			clock.Advance(deadline - time.Nanosecond - clock.Elapsed())
			assertAcceptancePending(t, done)
			clock.Advance(time.Nanosecond)
			result := <-done
			if testenv.Code(result.err) != connect.CodeUnavailable || hasAccepted(result.events) {
				t.Fatalf("exec at elapsed %v returned %v with accepted=%t", deadline, result.err, hasAccepted(result.events))
			}
			isClose := func(f *ownsandv1.DataFrame) bool {
				return f.GetStreamId() == forwarded.GetStreamId() && f.GetRelayStreamClose() != nil
			}
			r.WaitFrame("acceptance timeout stream close", isClose)
			// A late acceptance on the closed stream must send no second close.
			r.SendFrame(datapath.MustNewFrame(forwarded.GetStreamId(), sandboxID, &ownsandv1.RequestAccepted{}))
			awaitRelayDispatchAndSend(t, ctx, r, conn, sandboxID)
			closeCount := 0
			for _, f := range r.Frames() {
				if isClose(f) {
					closeCount++
				}
			}
			if closeCount != 1 {
				t.Fatalf("stream close count = %d, want 1", closeCount)
			}
		})
	}
}

func acceptanceTraffic(other *relay.Stream, traffic acceptanceTrafficKind) *ownsandv1.DataFrame {
	switch traffic {
	case largeConnectionFrame:
		kinds := datapath.AllKinds()
		return datapath.MustNewFrame(0, "", &ownsandv1.SupportedFrameKinds{
			Kinds: slices.Repeat(kinds, 1+relay.LargeFrameBytes/len(kinds)),
		})
	case relayKeepalive:
		return datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})
	default:
		size := relay.LargeFrameBytes
		if traffic == smallStreamFrame {
			size = 1
		}
		return datapath.MustNewFrame(other.ID, other.SandboxID, &ownsandv1.ExecEvent{
			Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: make([]byte, size)}},
		})
	}
}

func awaitRelayDispatchAndSend(t *testing.T, ctx context.Context, r *testenv.FakeRelay, conn *relay.Conn, sandboxID string) {
	t.Helper()
	// The echo confirms the reader dispatched earlier inbound frames. It can
	// overtake queued replies, so wait for a stream open on the same FIFO
	// queue as those replies before inspecting the captured frames.
	awaitRelayEcho(r)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	marker, err := conn.Open(ctx, "barrier-grant", sandboxID)
	if err != nil {
		t.Fatalf("open relay marker stream: %v", err)
	}
	defer marker.Close(false)
	r.WaitFrame("stream-open marker", func(f *ownsandv1.DataFrame) bool {
		return f.GetStreamId() == marker.ID && f.GetRelayStreamOpen() != nil
	})
}

func awaitRelayEcho(r *testenv.FakeRelay) {
	keepalives := 0
	for _, f := range r.Frames() {
		if f.GetRelayKeepalive() != nil {
			keepalives++
		}
	}
	r.SendFrame(datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{EchoRequested: true}))
	r.WaitFrame("keepalive echo", func(f *ownsandv1.DataFrame) bool {
		if f.GetRelayKeepalive() == nil {
			return false
		}
		keepalives--
		return keepalives < 0
	})
}

func assertAcceptancePending(t *testing.T, done <-chan acceptanceResult) {
	t.Helper()
	select {
	case r := <-done:
		t.Fatalf("the call ended before the elapsed deadline: %v", r.err)
	case <-time.After(100 * time.Millisecond):
		// The acceptance handler checks the deadline every 10 ms.
	}
}
