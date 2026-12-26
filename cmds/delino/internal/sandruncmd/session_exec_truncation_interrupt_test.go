// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// truncationServer streams one stdout chunk that ends in an incomplete
// character, then a truncation notice for the bytes after it. An exec or attach
// that starts at stdoutOffset replays nothing: the server then sends only the
// notice, like a server whose oldest retained stdout byte is 3.
type truncationServer struct {
	sandrunv1connect.UnimplementedDevSessionServiceHandler
}

func truncationEvents(stdoutOffset int64) []*sandrunv1.DevSessionExecEvent {
	var events []*sandrunv1.DevSessionExecEvent
	if stdoutOffset == 0 {
		events = append(events, &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stdout{
			Stdout: &sandrunv1.DevSessionExecOutput{Offset: 0, Data: []byte{0xE2, 0x82}},
		}})
	}
	return append(events,
		&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_OutputTruncated{
			OutputTruncated: &sandrunv1.DevSessionExecOutputTruncated{StdoutOffset: 3},
		}},
	)
}

func (s *truncationServer) ExecDevSession(ctx context.Context, req *connect.Request[sandrunv1.ExecDevSessionRequest], stream *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error {
	started := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Started{
		Started: &sandrunv1.DevSessionExecStarted{ExecId: req.Msg.GetExecId()},
	}}
	if err := stream.Send(&sandrunv1.ExecDevSessionResponse{Event: started}); err != nil {
		return err
	}
	for _, ev := range truncationEvents(0) {
		if err := stream.Send(&sandrunv1.ExecDevSessionResponse{Event: ev}); err != nil {
			return err
		}
	}
	<-ctx.Done()
	return ctx.Err()
}

func (s *truncationServer) AttachDevSessionExec(ctx context.Context, req *connect.Request[sandrunv1.AttachDevSessionExecRequest], stream *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
	for _, ev := range truncationEvents(req.Msg.GetStdoutOffset()) {
		if err := stream.Send(&sandrunv1.AttachDevSessionExecResponse{Event: ev}); err != nil {
			return err
		}
	}
	if req.Msg.GetStdoutOffset() != 0 {
		return stream.Send(&sandrunv1.AttachDevSessionExecResponse{Event: &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Exited{
			Exited: &sandrunv1.DevSessionExecExited{Status: &sandrunv1.DevSessionExecExited_ExitCode{}},
		}}})
	}
	<-ctx.Done()
	return ctx.Err()
}

func runTruncation(t *testing.T, ctx context.Context, srv *httptest.Server, stderr *bytes.Buffer, out io.Writer, args ...string) int {
	t.Helper()
	return Run(ctx, Env{
		Args:   append([]string{"--api-url", srv.URL, "--org", "org", "--output", "json", "session"}, args...),
		Stdout: out, Stderr: stderr,
		LookupEnv: func(key string) (string, bool) {
			switch key {
			case EnvAPIKey:
				return sandruntest.DefaultAPIKey, true
			case EnvNoColor:
				return "1", true
			}
			return "", false
		},
	})
}

// After the replacement record for the pending bytes of a stdout chunk is
// delivered, an interrupt that abandons the truncation notice must keep that
// record accounted for: the resume offset is the first undelivered byte, and an
// attach from it reports only the bytes that were never delivered.
func TestExecInterruptDuringTruncationNoticeKeepsDeliveredReplacement(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		command string
		args    []string
		allowed int // The started line of an exec comes first.
	}{
		{command: "exec", args: []string{"exec", "session", "--", "command"}, allowed: 2},
		{command: "attach", args: []string{"attach", "session", "exec"}, allowed: 1},
	} {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()
			_, handler := sandrunv1connect.NewDevSessionServiceHandler(&truncationServer{})
			srv := httptest.NewUnstartedServer(handler)
			srv.Config.Protocols = new(http.Protocols)
			srv.Config.Protocols.SetUnencryptedHTTP2(true)
			srv.Start()
			t.Cleanup(srv.Close)

			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			runCtx, interrupt := context.WithCancel(ctx)
			defer interrupt()
			sink := &interruptingSink{cancel: interrupt, release: make(chan struct{}), allowed: tc.allowed}
			t.Cleanup(func() { close(sink.release) })

			var stderr bytes.Buffer
			code := runTruncation(t, runCtx, srv, &stderr, sink, tc.args...)
			if code != ExitInterrupted {
				t.Fatalf("exit = %d, stderr %q, want %d", code, &stderr, ExitInterrupted)
			}
			if !strings.Contains(sink.delivered(), `"data":"`+"\ufffd"+`"`) || strings.Contains(sink.delivered(), "output_truncated") {
				t.Fatalf("delivered output = %q, want the replacement record and no notice", sink.delivered())
			}
			if !strings.Contains(stderr.String(), "--stdout-offset 2 --stderr-offset 0") {
				t.Fatalf("stderr = %q, want a resume hint at stdout offset 2", &stderr)
			}

			// Resume with the hint: the server retains stdout from byte 3.
			var resumed, resumedErr bytes.Buffer
			code = runTruncation(t, ctx, srv, &resumedErr, &resumed, "attach", "session", "exec", "--stdout-offset", "2", "--stderr-offset", "0")
			if code != ExitDataPath {
				t.Fatalf("resumed attach exit = %d, stderr %q, want %d for the lost output", code, &resumedErr, ExitDataPath)
			}
			if !strings.Contains(resumed.String(), `"missing_stdout":{"from":2,"to":3}`) {
				t.Fatalf("resumed output = %q, want the missing range [2,3)", &resumed)
			}
		})
	}
}
