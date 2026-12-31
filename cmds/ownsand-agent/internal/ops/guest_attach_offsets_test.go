// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package ops_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// Output that the first guest stream delivers before it ends. The saved
// offsets of the agent are the byte lengths of these strings, and they differ,
// so a retry that zeroes or swaps them is distinguishable.
const (
	scriptedStdout = "before\n"
	scriptedStderr = "err\n"
)

// scriptedGuest is an inert GuestService. It never runs a command. Its first
// Serve stream accepts the start request, reports the scripted output of both
// streams and ends with a retryable error. Every later stream reports a clean
// exit. It keeps the first frame of each stream, which is the only frame that
// the agent sends per attempt.
type scriptedGuest struct {
	ownsandv1connect.UnimplementedGuestServiceHandler

	mu    sync.Mutex
	first []*ownsandv1.DataFrame
}

// firstFrames returns the first frame of every stream so far, in order.
func (g *scriptedGuest) firstFrames() []*ownsandv1.DataFrame {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]*ownsandv1.DataFrame(nil), g.first...)
}

func (g *scriptedGuest) Serve(_ context.Context, stream *connect.BidiStream[ownsandv1.ServeRequest, ownsandv1.ServeResponse]) error {
	req, err := stream.Receive()
	if err != nil {
		return err
	}
	f := req.GetFrame()
	g.mu.Lock()
	g.first = append(g.first, proto.Clone(f).(*ownsandv1.DataFrame))
	attempt := len(g.first)
	g.mu.Unlock()

	send := func(ev *ownsandv1.ExecEvent) error {
		return stream.Send(&ownsandv1.ServeResponse{Frame: datapath.MustNewFrame(f.GetStreamId(), f.GetSandboxId(), ev)})
	}
	if attempt > 1 {
		return send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{
			Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0},
		}}})
	}
	for _, ev := range []*ownsandv1.ExecEvent{
		{Event: &ownsandv1.ExecEvent_Started{Started: &ownsandv1.ExecStarted{ExecId: f.GetExecRequest().GetExecId()}}},
		{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 0, Data: []byte(scriptedStdout)}}},
		{Event: &ownsandv1.ExecEvent_Stderr{Stderr: &ownsandv1.ExecOutput{Offset: 0, Data: []byte(scriptedStderr)}}},
	} {
		if err := send(ev); err != nil {
			return err
		}
	}
	// A retryable error: the agent must attach again, not start the command
	// again.
	return connect.NewError(connect.CodeUnavailable, errors.New("scripted guest stream lost"))
}

// serveScriptedGuest serves guest on a loopback listener and returns a dialer
// that connects to it. The server ends with the test.
func serveScriptedGuest(t *testing.T, guest ownsandv1connect.GuestServiceHandler) guestclient.Dialer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, handler := ownsandv1connect.NewGuestServiceHandler(guest)
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	server := &http.Server{Protocols: &protocols, Handler: handler}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", listener.Addr().String())
	}
}

// stderr returns the stderr bytes of the exec frames.
func stderr(frames []*ownsandv1.DataFrame) string {
	var b strings.Builder
	for _, f := range frames {
		b.Write(f.GetExecEvent().GetStderr().GetData())
	}
	return b.String()
}

// TestExecReattachCarriesTheSavedOutputOffsets checks that, after a guest
// stream ended with a retryable error, the first outgoing retry attaches to
// the original exec ID and carries the exact offsets of the output that the
// agent already saved from both streams. A retry that zeroed an offset or
// swapped the two would replay output or skip it, so the offsets are asserted
// on the request itself: the final output of an exec alone cannot show them.
func TestExecReattachCarriesTheSavedOutputOffsets(t *testing.T) {
	t.Parallel()
	guest := &scriptedGuest{}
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
	if got := stdout(frames); got != scriptedStdout {
		t.Fatalf("stdout %q, want %q once", got, scriptedStdout)
	}
	if got := stderr(frames); got != scriptedStderr {
		t.Fatalf("stderr %q, want %q once", got, scriptedStderr)
	}

	first := guest.firstFrames()
	if len(first) != 2 {
		t.Fatalf("guest saw %d streams, want the start and exactly one retry", len(first))
	}
	if got := first[0].GetExecRequest(); got == nil || got.GetExecId() != req.GetExecId() {
		t.Fatalf("first stream opened with %v, want the start request of exec %s", first[0], req.GetExecId())
	}
	attach := first[1].GetExecAttachRequest()
	if attach == nil {
		t.Fatalf("first retry opened with %v, want an attach request and no second start", first[1])
	}
	if attach.GetExecId() != req.GetExecId() {
		t.Fatalf("attach exec ID %q, want the original %q", attach.GetExecId(), req.GetExecId())
	}
	if attach.GetSandboxId() != e.sandbox || attach.GetOrganizationId() != orgID {
		t.Fatalf("attach for sandbox %q organization %q, want %q and %q", attach.GetSandboxId(), attach.GetOrganizationId(), e.sandbox, orgID)
	}
	if want := int64(len(scriptedStdout)); attach.GetStdoutOffset() != want {
		t.Fatalf("attach stdout offset %d, want the saved %d", attach.GetStdoutOffset(), want)
	}
	if want := int64(len(scriptedStderr)); attach.GetStderrOffset() != want {
		t.Fatalf("attach stderr offset %d, want the saved %d", attach.GetStderrOffset(), want)
	}
}
