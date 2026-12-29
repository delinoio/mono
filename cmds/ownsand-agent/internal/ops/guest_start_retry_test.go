// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package ops_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// silentFirstStreamGuest is an inert GuestService whose first streams end with
// a retryable error before they report any exec event, as a stream does that
// fails before the helper received the start request. A later stream reports a
// clean exit. It keeps the first frame of every stream.
type silentFirstStreamGuest struct {
	ownsandv1connect.UnimplementedGuestServiceHandler

	silentStreams int

	mu    sync.Mutex
	first []*ownsandv1.DataFrame
}

func (g *silentFirstStreamGuest) firstFrames() []*ownsandv1.DataFrame {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]*ownsandv1.DataFrame(nil), g.first...)
}

func (g *silentFirstStreamGuest) Serve(_ context.Context, stream *connect.BidiStream[ownsandv1.ServeRequest, ownsandv1.ServeResponse]) error {
	req, err := stream.Receive()
	if err != nil {
		return err
	}
	f := req.GetFrame()
	g.mu.Lock()
	g.first = append(g.first, proto.Clone(f).(*ownsandv1.DataFrame))
	attempt := len(g.first)
	g.mu.Unlock()
	if attempt <= g.silentStreams {
		return connect.NewError(connect.CodeUnavailable, errors.New("scripted stream lost before delivery"))
	}
	return stream.Send(&ownsandv1.ServeResponse{Frame: datapath.MustNewFrame(f.GetStreamId(), f.GetSandboxId(),
		&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{
			Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0},
		}}})})
}

// TestExecSendsTheStartRequestAgainUntilTheGuestShowsTheExec checks that a
// guest stream that fails before the guest reported any exec event, whatever
// the cause, makes the next attempt send the original start request with the
// same exec ID, and not an attach: the guest may never have received the
// request, and an attach to an unknown exec would end the exec with NOT_FOUND.
func TestExecSendsTheStartRequestAgainUntilTheGuestShowsTheExec(t *testing.T) {
	const silentStreams = 2
	guest := &silentFirstStreamGuest{silentStreams: silentStreams}
	e := newEnvWith(t, envOptions{wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		return &faultySandboxes{Manager: m, wrap: func(guestclient.Dialer) guestclient.Dialer {
			// The scripted service replaces the guest helper of the sandbox.
			return serveScriptedGuest(t, guest)
		}}
	}})
	req := e.execReq("/bin/true")
	out, frames, _ := e.handle(req, nil)
	if !out.Finished {
		t.Fatalf("outcome %+v", out)
	}
	requireCleanExit(t, frames)

	first := guest.firstFrames()
	if len(first) != silentStreams+1 {
		t.Fatalf("guest saw %d streams, want %d", len(first), silentStreams+1)
	}
	for i, f := range first {
		got := f.GetExecRequest()
		if got == nil {
			t.Fatalf("stream %d opened with %v, want the start request and no attach", i, f)
		}
		if !proto.Equal(got, req) {
			t.Fatalf("stream %d start request %v, want the original %v", i, got, req)
		}
	}
}

// TestExecStopsSendingTheStartRequestAfterTheGuestDeduplicationWindow checks
// that an exec whose guest streams keep failing before any event does not send
// the start request for ever: the guest helper forgets the exec after
// execlog.Retention, and a later start request could run the command again.
// The exec ends with a failure and the helper sees no start request after the
// window.
func TestExecStopsSendingTheStartRequestAfterTheGuestDeduplicationWindow(t *testing.T) {
	guest := &silentFirstStreamGuest{silentStreams: 1 << 30}
	e := newEnvWith(t, envOptions{frozenClock: true, wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		return &faultySandboxes{Manager: m, wrap: func(guestclient.Dialer) guestclient.Dialer {
			return serveScriptedGuest(t, guest)
		}}
	}})
	req := e.execReq("/bin/true")
	type result struct {
		out    ops.Outcome
		frames []*ownsandv1.DataFrame
	}
	done := make(chan result, 1)
	go func() {
		out, frames, _ := e.handle(req, nil)
		done <- result{out, frames}
	}()
	// The exec keeps sending the start request while the window is open.
	deadline := time.Now().Add(20 * time.Second)
	for len(guest.firstFrames()) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the start request was not sent again")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case r := <-done:
		t.Fatalf("the exec ended inside the window: %+v", r.out)
	default:
	}
	e.clk.Advance(10 * time.Minute)
	var r result
	select {
	case r = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the exec did not end after the window")
	}
	if !r.out.Finished {
		t.Fatalf("outcome %+v", r.out)
	}
	if failed := last(r.frames).GetExecEvent().GetFailed(); failed == nil {
		t.Fatalf("last frame %v, want an exec failure", last(r.frames))
	}
	sent := len(guest.firstFrames())
	time.Sleep(1500 * time.Millisecond)
	if got := len(guest.firstFrames()); got != sent {
		t.Fatalf("the guest saw %d streams after the failure, want %d", got, sent)
	}
}

func TestExecStartRetryWindowExpiresWhilePaused(t *testing.T) {
	guest := &silentFirstStreamGuest{silentStreams: 1 << 30}
	e := newEnvWith(t, envOptions{frozenClock: true, wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		return &faultySandboxes{Manager: m, wrap: func(guestclient.Dialer) guestclient.Dialer {
			return serveScriptedGuest(t, guest)
		}}
	}})
	ctx, cancel := context.WithTimeout(t.Context(), waitBound)
	defer cancel()
	req := e.execReq("/bin/sh", "-c", ":")
	done, response := startExecRecordRequest(ctx, e, req)
	if !waitUntil(waitBound, func() bool { return len(guest.firstFrames()) > 0 }) {
		t.Fatal("the guest did not receive the first start request")
	}
	if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: e.sandbox}); err != nil {
		t.Fatal(err)
	}
	atPause := len(guest.firstFrames())
	e.clk.Advance(10 * time.Minute)

	select {
	case out := <-done:
		if failed := last(response.frames).GetExecEvent().GetFailed(); !out.Finished || failed == nil {
			t.Fatalf("paused exec did not report the start failure: %+v %v", out, response.frames)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the exec did not end while paused after the retry window")
	}
	if !e.d.ExecEnded(req.GetExecId()) {
		t.Fatal("start failure did not end the exec")
	}
	if got := len(guest.firstFrames()); got != atPause {
		t.Fatalf("the guest saw %d start requests while paused", got-atPause)
	}
}
