// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// attachCaptureHandler records every AttachDevSessionExec request that reaches
// the server and then answers not_found, so the test inspects the offsets the
// CLI actually sent instead of inferring them from the exit code.
type attachCaptureHandler struct {
	sandrunv1connect.UnimplementedDevSessionServiceHandler
	mu       sync.Mutex
	requests []*sandrunv1.AttachDevSessionExecRequest
}

func (h *attachCaptureHandler) AttachDevSessionExec(_ context.Context, req *connect.Request[sandrunv1.AttachDevSessionExecRequest], _ *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
	h.mu.Lock()
	h.requests = append(h.requests, req.Msg)
	h.mu.Unlock()
	return connect.NewError(connect.CodeNotFound, errors.New("exec is not retained"))
}

func (h *attachCaptureHandler) captured() []*sandrunv1.AttachDevSessionExecRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]*sandrunv1.AttachDevSessionExecRequest(nil), h.requests...)
}

func TestSessionAttachOffsets(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		args []string
		// wantStdout and wantStderr are the offsets the server must receive.
		// They are distinct nonzero values wherever both are set so that a CLI
		// that swaps or drops one of them fails.
		wantStdout, wantStderr int64
		// negativeFlag names the flag that must be rejected before any RPC.
		negativeFlag string
	}{
		{name: "both positive offsets", args: []string{"--stdout-offset=7", "--stderr-offset=11"}, wantStdout: 7, wantStderr: 11},
		{name: "both positive offsets as separate arguments", args: []string{"--stdout-offset", "7", "--stderr-offset", "11"}, wantStdout: 7, wantStderr: 11},
		{name: "positive stdout offset only", args: []string{"--stdout-offset=7"}, wantStdout: 7},
		{name: "positive stderr offset only", args: []string{"--stderr-offset=11"}, wantStderr: 11},
		{name: "zero offsets", args: []string{"--stdout-offset=0", "--stderr-offset=0"}},
		{name: "default offsets", args: nil},
		{name: "negative stdout offset", args: []string{"--stdout-offset=-1"}, negativeFlag: "stdout-offset"},
		{name: "negative stderr offset", args: []string{"--stderr-offset=-1"}, negativeFlag: "stderr-offset"},
		{name: "negative stderr offset after positive stdout offset", args: []string{"--stdout-offset=7", "--stderr-offset=-1"}, negativeFlag: "stderr-offset"},
	} {
		for _, output := range []string{"text", "json"} {
			t.Run(tc.name+" "+output, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				handler := &attachCaptureHandler{}
				_, h := sandrunv1connect.NewDevSessionServiceHandler(handler)
				srv := httptest.NewUnstartedServer(h)
				srv.Config.Protocols = new(http.Protocols)
				srv.Config.Protocols.SetUnencryptedHTTP2(true)
				srv.Start()
				t.Cleanup(srv.Close)

				var stdout, stderr bytes.Buffer
				args := append([]string{"--api-url", srv.URL, "--org", "org", "--output", output, "session", "attach"}, tc.args...)
				args = append(args, "session-id", "exec-id")
				code := Run(ctx, Env{
					Args:   args,
					Stdout: &stdout,
					Stderr: &stderr,
					LookupEnv: func(key string) (string, bool) {
						switch key {
						case EnvAPIKey:
							return sandruntest.DefaultAPIKey, true
						case EnvNoColor:
							return "1", true
						default:
							return "", false
						}
					},
				})
				requests := handler.captured()

				if tc.negativeFlag != "" {
					if code != ExitUsage || stdout.Len() != 0 || !strings.Contains(stderr.String(), "--"+tc.negativeFlag+" must not be negative") {
						t.Errorf("exit = %d, stdout %q, stderr %q, want exit %d, empty stdout and a diagnostic naming --%s", code, &stdout, &stderr, ExitUsage, tc.negativeFlag)
					}
					if len(requests) != 0 {
						t.Errorf("AttachDevSessionExec requests = %v, want none before the usage error", requests)
					}
					return
				}

				if len(requests) != 1 {
					t.Fatalf("AttachDevSessionExec requests = %d (exit %d, stderr %q), want exactly 1", len(requests), code, &stderr)
				}
				req := requests[0]
				if req.GetDevSessionId() != "session-id" || req.GetExecId() != "exec-id" {
					t.Errorf("attach request = %v, want dev session ID session-id and exec ID exec-id", req)
				}
				if req.GetStdoutOffset() != tc.wantStdout || req.GetStderrOffset() != tc.wantStderr {
					t.Errorf("attach request offsets = stdout %d, stderr %d, want stdout %d, stderr %d", req.GetStdoutOffset(), req.GetStderrOffset(), tc.wantStdout, tc.wantStderr)
				}
			})
		}
	}
}
