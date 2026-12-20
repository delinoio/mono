// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestRelayExecStreamCloseEndsConfirmationWait holds the transport send of the
// request frame behind a blocked connection writer, lets the agent accept the
// request and overflows the receive queue of the stream. The queue limit
// closes the stream. The call must then end with unavailable at once, not
// with deadline_exceeded when the forwarding deadline expires, and a sibling
// stream on the same connection must keep working.
func TestRelayExecStreamCloseEndsConfirmationWait(t *testing.T) {
	t.Parallel()
	limits := relay.DefaultLimits()
	limits.MaxQueuedFrames = 3
	const requestDeadline = 20 * time.Second
	env := testenv.New(t, func(o *app.Options) {
		o.RelayLimits = &limits
		o.RelayTiming.Acceptance = 30 * time.Second
		o.RelayTiming.RequestDeadline = requestDeadline
		o.RelayTiming.Rotation = 30 * time.Second
		o.RelayTiming.Keepalive = 30 * time.Second
	})
	org, agent, sandboxID := runningSandbox(t, env)
	req := newExec(org.ID, sandboxID)
	peer := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		if f.GetExecRequest() == nil || f.GetExecRequest().GetExecId() == req.GetExecId() {
			return
		}
		s.Send(&ownsandv1.RequestAccepted{})
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{
			Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0},
		}}})
	})
	peer.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

	grant, err := authorizeExec(t, org.OwnerClient, req)
	if err != nil {
		t.Fatal(err)
	}
	g := env.App.Plane.Grants.Get(grant.GetGrantId())
	if g == nil {
		t.Fatal("the grant is gone")
	}
	conn := env.App.Plane.Relays.Get(g.DeviceID, g.ChannelGen)
	if conn == nil {
		t.Fatal("the agent relay connection is gone")
	}

	// Block the connection writer: the agent stops reading and large frames of
	// a filler stream fill the HTTP/2 window of the connection.
	filler, err := conn.Open(t.Context(), "filler-grant", sandboxID)
	if err != nil {
		t.Fatal(err)
	}
	peer.WaitFrame("filler stream open", func(f *ownsandv1.DataFrame) bool {
		return f.GetRelayStreamOpen() != nil && f.GetStreamId() == filler.ID
	})
	time.Sleep(200 * time.Millisecond)
	peer.PauseReads()
	t.Cleanup(peer.ResumeReads)
	data := make([]byte, 512<<10)
	_, _ = rand.Read(data)
	for range 12 {
		sctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		err := filler.Send(sctx, datapath.MustNewFrame(0, "", &ownsandv1.WriteFileRequest{Data: data}))
		cancel()
		if err != nil {
			t.Fatalf("queue a large frame: %v", err)
		}
	}

	// The Exec stream is the next stream of the connection.
	execStream := filler.ID + 1
	enqueued, _ := conn.WatchExecSendForTest(execStream, req.GetExecId())
	creditWait := conn.WatchCreditWaitForTest(execStream)
	confirmWait := conn.WatchConfirmationWaitForTest(execStream)
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		client := env.ClientsWith(testenv.UserToken(org.Owner), grantHeader(grant.GetGrantId())).Relay
		callCtx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		stream, err := client.Exec(callCtx, connect.NewRequest(req))
		if err != nil {
			done <- err
			return
		}
		_, err = collectExec(t, stream)
		done <- err
	}()

	// The paused agent cannot grant the credit of the Exec stream, so grant it
	// as soon as the request frame waits for it.
	select {
	case <-creditWait:
	case <-time.After(10 * time.Second):
		t.Fatal("the Exec request frame never waited for credit")
	}
	peer.SendFrame(datapath.MustNewFrame(execStream, sandboxID, &ownsandv1.RelayWindowUpdate{IncrementBytes: 1 << 20}))
	select {
	case <-enqueued:
	case <-time.After(10 * time.Second):
		t.Fatal("the Exec request frame was never queued")
	}
	// The agent has seen none of the frames of the Exec stream, but it can
	// still send on it.
	peer.SendFrame(datapath.MustNewFrame(execStream, sandboxID, &ownsandv1.RequestAccepted{}))
	// Wait until the handler has dequeued the acceptance and blocks on the
	// forwarding confirmation. The transport stays paused, so the forwarding
	// is still pending. Only then overflow the receive queue: the queue limit
	// must end this wait, not the ordinary receive path.
	select {
	case <-confirmWait:
	case <-time.After(10 * time.Second):
		t.Fatal("the Exec handler never reached the forwarding confirmation wait after the acceptance")
	}
	for i := range limits.MaxQueuedFrames + 1 {
		peer.SendFrame(datapath.MustNewFrame(execStream, sandboxID, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{
			Stdout: &ownsandv1.ExecOutput{Offset: int64(i), Data: []byte("x")},
		}}))
	}

	select {
	case err := <-done:
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Code() != connect.CodeUnavailable {
			t.Fatalf("Exec = %v, want unavailable", err)
		}
		if elapsed := time.Since(start); elapsed > requestDeadline/2 {
			t.Fatalf("Exec ended after %v, want well before the %v forwarding deadline", elapsed, requestDeadline)
		}
	case <-time.After(requestDeadline / 2):
		t.Fatal("Exec did not end after the stream closed")
	}

	// The connection stays live and a sibling stream works.
	peer.ResumeReads()
	healthy := newExec(org.ID, sandboxID)
	healthyGrant, err := authorizeExec(t, org.OwnerClient, healthy)
	if err != nil {
		t.Fatal(err)
	}
	healthyClient := env.ClientsWith(testenv.UserToken(org.Owner), grantHeader(healthyGrant.GetGrantId())).Relay
	healthyCtx, cancelHealthy := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancelHealthy()
	healthyStream, err := healthyClient.Exec(healthyCtx, connect.NewRequest(healthy))
	if err != nil {
		t.Fatal(err)
	}
	events, err := collectExec(t, healthyStream)
	if err != nil || len(events) == 0 || events[len(events)-1].GetExited() == nil {
		t.Fatalf("sibling Exec events = %v, error = %v", events, err)
	}
}
