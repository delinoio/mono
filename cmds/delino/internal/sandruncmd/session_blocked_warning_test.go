// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// truncatedServer streams one output truncation event for stdout bytes 0 to
// 5 and then either finishes the exec or keeps the stream open.
type truncatedServer struct {
	sandrunv1connect.UnimplementedDevSessionServiceHandler
	finish bool
}

func (s *truncatedServer) ExecDevSession(ctx context.Context, req *connect.Request[sandrunv1.ExecDevSessionRequest], stream *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error {
	started := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Started{
		Started: &sandrunv1.DevSessionExecStarted{ExecId: req.Msg.GetExecId()},
	}}
	if err := stream.Send(&sandrunv1.ExecDevSessionResponse{Event: started}); err != nil {
		return err
	}
	return s.send(ctx, func(ev *sandrunv1.DevSessionExecEvent) error {
		return stream.Send(&sandrunv1.ExecDevSessionResponse{Event: ev})
	})
}

func (s *truncatedServer) AttachDevSessionExec(ctx context.Context, _ *connect.Request[sandrunv1.AttachDevSessionExecRequest], stream *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
	return s.send(ctx, func(ev *sandrunv1.DevSessionExecEvent) error {
		return stream.Send(&sandrunv1.AttachDevSessionExecResponse{Event: ev})
	})
}

func (s *truncatedServer) send(ctx context.Context, send func(*sandrunv1.DevSessionExecEvent) error) error {
	truncated := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_OutputTruncated{
		OutputTruncated: &sandrunv1.DevSessionExecOutputTruncated{StdoutOffset: 5},
	}}
	if err := send(truncated); err != nil {
		return err
	}
	if !s.finish {
		<-ctx.Done()
		return ctx.Err()
	}
	return send(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Exited{
		Exited: &sandrunv1.DevSessionExecExited{Status: &sandrunv1.DevSessionExecExited_ExitCode{}},
	}})
}

// gatedWriter blocks every write until release is closed. It records each
// write attempt and the bytes of the attempts that returned.
type gatedWriter struct {
	started chan struct{} // Closed when the first write begins.
	release chan struct{}

	mu       sync.Mutex
	attempts int
	written  bytes.Buffer
	once     sync.Once
}

func newGatedWriter() *gatedWriter {
	return &gatedWriter{started: make(chan struct{}), release: make(chan struct{})}
}

func (g *gatedWriter) Write(p []byte) (int, error) {
	g.mu.Lock()
	g.attempts++
	g.mu.Unlock()
	g.once.Do(func() { close(g.started) })
	<-g.release
	g.mu.Lock()
	defer g.mu.Unlock()
	g.written.Write(p)
	return len(p), nil
}

func (g *gatedWriter) snapshot() (int, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.attempts, g.written.String()
}

func runTruncatedOutput(ctx context.Context, t *testing.T, srv *truncatedServer, command, format string, noColor bool, stderr io.Writer) int {
	t.Helper()
	_, handler := sandrunv1connect.NewDevSessionServiceHandler(srv)
	server := httptest.NewUnstartedServer(handler)
	server.Config.Protocols = new(http.Protocols)
	server.Config.Protocols.SetUnencryptedHTTP2(true)
	server.Start()
	t.Cleanup(server.Close)

	args := []string{"--api-url", server.URL, "--org", "org", "--output", format, "session", command, "session"}
	if command == "exec" {
		args = append(args, "--", "command")
	} else {
		args = append(args, "exec")
	}
	env := Env{
		Args: args, Stdout: &bytes.Buffer{},
		LookupEnv: func(key string) (string, bool) {
			switch key {
			case EnvAPIKey:
				return sandruntest.DefaultAPIKey, true
			case EnvNoColor:
				if noColor {
					return "1", true
				}
			}
			return "", false
		},
	}
	env.Stderr = stderr
	return Run(ctx, env)
}

// TestExecInterruptWhileTruncationWarningIsBlocked sends one interrupt while
// the text warning about lost output blocks on standard error. The command
// must exit with 130 before the sink is released, and it must not write to the
// abandoned sink again: neither the warning nor the interrupt diagnostic.
func TestExecInterruptWhileTruncationWarningIsBlocked(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"exec", "attach"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			stderr := newGatedWriter()
			// Release the abandoned write after the test, so its goroutine ends.
			t.Cleanup(func() { close(stderr.release) })

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan int, 1)
			go func() {
				done <- runTruncatedOutput(ctx, t, &truncatedServer{}, command, "text", true, stderr)
			}()
			select {
			case <-stderr.started:
			case <-time.After(10 * time.Second):
				t.Fatal("the command did not start the warning write")
			}
			cancel() // The one interrupt.
			select {
			case code := <-done:
				if code != ExitInterrupted {
					t.Fatalf("exit = %d, want %d", code, ExitInterrupted)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the command did not exit after one interrupt while the warning write was blocked")
			}
			if attempts, _ := stderr.snapshot(); attempts != 1 {
				t.Fatalf("write attempts = %d, want 1: no write after the abandoned warning", attempts)
			}
		})
	}
}

// TestExecTruncationWarningWithWritableStderr keeps the warning text, the
// color and the lost-output status when standard error is writable.
func TestExecTruncationWarningWithWritableStderr(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"exec", "attach"} {
		for _, tc := range []struct {
			name    string
			noColor bool
			want    string
		}{
			{"plain", true, "warning: output was lost: stdout bytes 0 to 5\nwarning: the output is incomplete\n"},
			{"color", false, "\x1b[33mwarning:\x1b[0m output was lost: stdout bytes 0 to 5\n\x1b[33mwarning:\x1b[0m the output is incomplete\n"},
		} {
			t.Run(command+" "+tc.name, func(t *testing.T) {
				t.Parallel()
				var stderr bytes.Buffer
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				code := runTruncatedOutput(ctx, t, &truncatedServer{finish: true}, command, "text", tc.noColor, &stderr)
				if code != ExitDataPath {
					t.Fatalf("exit = %d, want %d", code, ExitDataPath)
				}
				if got := stderr.String(); got != tc.want {
					t.Fatalf("stderr = %q, want %q", got, tc.want)
				}
			})
		}
	}
}
