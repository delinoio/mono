// SPDX-License-Identifier: FSL-1.1-ALv2

package sandrun_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	rpc "github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
)

type tokens struct{}

func (tokens) Token(context.Context) (string, error) { return "token", nil }

// emptyStreams answers each exec stream with a response without its event.
type emptyStreams struct {
	rpc.UnimplementedDevSessionServiceHandler
}

func (emptyStreams) ExecDevSession(_ context.Context, _ *connect.Request[sandrunv1.ExecDevSessionRequest], s *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error {
	return s.Send(&sandrunv1.ExecDevSessionResponse{})
}

func (emptyStreams) AttachDevSessionExec(_ context.Context, _ *connect.Request[sandrunv1.AttachDevSessionExecRequest], s *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
	return s.Send(&sandrunv1.AttachDevSessionExecResponse{})
}

func TestExecResponseWithoutEvent(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.Handle(rpc.NewDevSessionServiceHandler(emptyStreams{}))
	server := httptest.NewServer(mux)
	defer server.Close()
	client := sandrun.New(server.URL, tokens{}, nil, slog.New(slog.DiscardHandler))
	for name, open := range map[string]func() (sandrun.ExecStream, error){
		"ExecDevSession": func() (sandrun.ExecStream, error) {
			return client.ExecDevSession(t.Context(), "user", &sandrunv1.ExecDevSessionRequest{})
		},
		"AttachDevSessionExec": func() (sandrun.ExecStream, error) {
			return client.AttachDevSessionExec(t.Context(), "user", &sandrunv1.AttachDevSessionExecRequest{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			stream, err := open()
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			event, err := stream.Next()
			if event != nil || sandrun.Code(err) != connect.CodeUnavailable {
				t.Fatalf("Next() = %v, %v, want an unavailable error", event, err)
			}
		})
	}
}
