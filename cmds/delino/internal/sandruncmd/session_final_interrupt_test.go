// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// finalOutputServer streams one stdout chunk and one stderr chunk and then
// either finishes the exec or fails the stream. It can send a start event so
// that a stream error records a confirmed start.
type finalOutputServer struct {
	sandrunv1connect.UnimplementedDevSessionServiceHandler
	stdout, stderr []byte
	sendStarted    bool
	streamErr      bool
}

func (s *finalOutputServer) ExecDevSession(_ context.Context, req *connect.Request[sandrunv1.ExecDevSessionRequest], stream *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error {
	return s.send(req.Msg.GetExecId(), func(ev *sandrunv1.DevSessionExecEvent) error {
		return stream.Send(&sandrunv1.ExecDevSessionResponse{Event: ev})
	})
}

func (s *finalOutputServer) AttachDevSessionExec(_ context.Context, req *connect.Request[sandrunv1.AttachDevSessionExecRequest], stream *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
	return s.send(req.Msg.GetExecId(), func(ev *sandrunv1.DevSessionExecEvent) error {
		return stream.Send(&sandrunv1.AttachDevSessionExecResponse{Event: ev})
	})
}

func (s *finalOutputServer) send(execID string, send func(*sandrunv1.DevSessionExecEvent) error) error {
	if s.sendStarted {
		started := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Started{
			Started: &sandrunv1.DevSessionExecStarted{ExecId: execID},
		}}
		if err := send(started); err != nil {
			return err
		}
	}
	if len(s.stdout) > 0 {
		out := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stdout{
			Stdout: &sandrunv1.DevSessionExecOutput{Offset: 0, Data: s.stdout},
		}}
		if err := send(out); err != nil {
			return err
		}
	}
	if len(s.stderr) > 0 {
		out := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stderr{
			Stderr: &sandrunv1.DevSessionExecOutput{Offset: 0, Data: s.stderr},
		}}
		if err := send(out); err != nil {
			return err
		}
	}
	if s.streamErr {
		return connect.NewError(connect.CodePermissionDenied, errors.New("stream refused"))
	}
	return send(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Exited{
		Exited: &sandrunv1.DevSessionExecExited{Status: &sandrunv1.DevSessionExecExited_ExitCode{}},
	}})
}

func startFinalOutputServer(t *testing.T, srv *finalOutputServer) *httptest.Server {
	t.Helper()
	_, handler := sandrunv1connect.NewDevSessionServiceHandler(srv)
	server := httptest.NewUnstartedServer(handler)
	server.Config.Protocols = new(http.Protocols)
	server.Config.Protocols.SetUnencryptedHTTP2(true)
	server.Start()
	t.Cleanup(server.Close)
	return server
}

func runFinalOutput(ctx context.Context, serverURL, command string, stdout, stderr io.Writer, attachStdout, attachStderr int64) int {
	args := []string{"--api-url", serverURL, "--org", "org", "--output", "json", "session"}
	switch command {
	case "exec":
		args = append(args, "exec", "session", "--", "command")
	case "attach":
		args = append(args, "attach", "session", "exec",
			fmt.Sprintf("--stdout-offset=%d", attachStdout), fmt.Sprintf("--stderr-offset=%d", attachStderr))
	}
	return Run(ctx, Env{
		Args: args, Stdout: stdout, Stderr: stderr,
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

// gatedWriteWriter forwards writes until allowed of them returned and then
// blocks the next write until release is closed. It reports the blocked write
// and records the returned writes and write attempts. It reads the bytes of
// the blocked write only after release, like a write that waits on a full pipe.
type gatedWriteWriter struct {
	allowed int
	blocked chan struct{}
	release chan struct{}
	finish  chan struct{}
	once    sync.Once
	openOne sync.Once

	mu          sync.Mutex
	attempts    int
	blockedLen  int
	blockedData []byte
	data        bytes.Buffer
}

func newGatedWriteWriter(t *testing.T, allowed int) *gatedWriteWriter {
	t.Helper()
	g := &gatedWriteWriter{
		allowed: allowed,
		blocked: make(chan struct{}),
		release: make(chan struct{}),
		finish:  make(chan struct{}),
	}
	t.Cleanup(g.open)
	return g
}

func (g *gatedWriteWriter) open() {
	g.openOne.Do(func() { close(g.release) })
}

func (g *gatedWriteWriter) Write(p []byte) (int, error) {
	g.mu.Lock()
	g.attempts++
	if g.allowed > 0 {
		g.allowed--
		n, err := g.data.Write(p)
		g.mu.Unlock()
		return n, err
	}
	g.blockedLen = len(p)
	g.mu.Unlock()
	g.once.Do(func() { close(g.blocked) })
	<-g.release
	g.mu.Lock()
	g.blockedData = append(g.blockedData[:0], p...)
	g.mu.Unlock()
	close(g.finish)
	return len(p), nil
}

func (g *gatedWriteWriter) attemptCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.attempts
}

func (g *gatedWriteWriter) blockedRecordLength() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.blockedLen
}

// openAndRead opens the gate and returns the bytes that the blocked write read
// after Write returned.
func (g *gatedWriteWriter) openAndRead(t *testing.T) string {
	t.Helper()
	g.open()
	select {
	case <-g.finish:
	case <-time.After(5 * time.Second):
		t.Fatal("the blocked write did not finish after release")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return string(g.blockedData)
}

const (
	finalResultInterrupted       = "interrupted. The command result arrived, but the interrupt stopped its local delivery. Continue with: "
	streamDetachedInterrupted    = "interrupted. Detached from the output stream after the command started. Continue with: "
	streamUnconfirmedInterrupted = "interrupted. The command start was not confirmed. Check with: "
)

// TestExecAndAttachFinalJSONWriteInterrupt sends one interrupt after a final
// JSON write or a replacement record of pending decoder bytes blocks and
// checks that the command returns with exit 130 and a resume command that
// keeps the last acknowledged offset of each stream.
func TestExecAndAttachFinalJSONWriteInterrupt(t *testing.T) {
	t.Parallel()
	pendingStdout := []byte("a\xe2\x82")
	pendingStderr := []byte("ok\xe2\x82")
	for _, command := range []string{"exec", "attach"} {
		for _, terminal := range []struct {
			name    string
			wantMsg string
			stream  bool
		}{
			{"exited", finalResultInterrupted, false},
			{"stream_error", streamDetachedInterrupted, true},
		} {
			for _, tc := range []struct {
				name                   string
				stdout, stderr         []byte
				extraWrites            int
				wantStdout, wantStderr int64
			}{
				// A complete chunk has no pending bytes, so the final status
				// line is the next write.
				{"status line", []byte("abc"), []byte("defg"), 0, 3, 4},
				// Both chunks end in pending bytes: the first replacement
				// record blocks before either stream is acknowledged.
				{"first final flush", pendingStdout, pendingStderr, 0, 1, 2},
				// The stdout replacement record returned; the stderr one blocks.
				{"second final flush", pendingStdout, pendingStderr, 1, 3, 2},
				// Both replacement records returned; the final status line
				// blocks without consuming guest output bytes, so both streams
				// start at the offset that the SDK accepted.
				{"status line after flushes", pendingStdout, pendingStderr, 2, 3, 4},
			} {
				t.Run(command+"/"+terminal.name+"/"+tc.name, func(t *testing.T) {
					t.Parallel()
					server := startFinalOutputServer(t, &finalOutputServer{
						stdout: tc.stdout, stderr: tc.stderr, sendStarted: true, streamErr: terminal.stream,
					})
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					// The exec writes the started line first; the attach
					// streams write stdout and stderr before finalization.
					outputWrites := 2
					if command == "exec" {
						outputWrites++
					}
					allowed := outputWrites + tc.extraWrites
					out := newGatedWriteWriter(t, allowed)
					var stderr bytes.Buffer
					done := make(chan int, 1)
					go func() {
						done <- runFinalOutput(ctx, server.URL, command, out, &stderr, 0, 0)
					}()
					select {
					case <-out.blocked:
					case <-time.After(10 * time.Second):
						t.Fatal("the command did not start the gated final write")
					}
					cancel() // The one interrupt.
					var code int
					select {
					case code = <-done:
					case <-time.After(5 * time.Second):
						t.Fatal("the command did not exit after one interrupt while the final JSON write was blocked")
					}
					if code != ExitInterrupted {
						t.Fatalf("exit = %d, stderr %q, want %d", code, stderr.String(), ExitInterrupted)
					}
					wantHint := fmt.Sprintf("--stdout-offset %d --stderr-offset %d", tc.wantStdout, tc.wantStderr)
					if got := stderr.String(); !strings.Contains(got, terminal.wantMsg) ||
						!strings.Contains(got, "delino sandrun session attach session ") || !strings.Contains(got, wantHint) {
						t.Fatalf("stderr = %q, want %q and resume hint with %q", got, terminal.wantMsg, wantHint)
					}
					if attempts := out.attemptCount(); attempts != allowed+1 {
						t.Fatalf("stdout write attempts = %d, want %d: no write after the abandoned write", attempts, allowed+1)
					}
				})
			}
		}
	}
}

// TestAttachEmptyFinalRecordInterruptKeepsRequestedOffsets sends an empty
// attach stream whose first write is the final record and checks that the
// resume command keeps the requested offsets of both streams.
func TestAttachEmptyFinalRecordInterruptKeepsRequestedOffsets(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		streamErr   bool
		sendStarted bool
		wantMsg     string
	}{
		{"exited", false, true, finalResultInterrupted},
		{"stream_error with a started stream", true, true, streamDetachedInterrupted},
		{"stream_error without a start event", true, false, streamUnconfirmedInterrupted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := startFinalOutputServer(t, &finalOutputServer{sendStarted: tc.sendStarted, streamErr: tc.streamErr})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out := newGatedWriteWriter(t, 0)
			var stderr bytes.Buffer
			done := make(chan int, 1)
			go func() {
				done <- runFinalOutput(ctx, server.URL, "attach", out, &stderr, 11, 13)
			}()
			select {
			case <-out.blocked:
			case <-time.After(10 * time.Second):
				t.Fatal("the command did not start the gated final record write")
			}
			cancel() // The one interrupt.
			var code int
			select {
			case code = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the command did not exit after one interrupt while the final record was blocked")
			}
			if code != ExitInterrupted {
				t.Fatalf("exit = %d, stderr %q, want %d", code, stderr.String(), ExitInterrupted)
			}
			got := stderr.String()
			if !strings.Contains(got, tc.wantMsg) || !strings.Contains(got, "--stdout-offset 11 --stderr-offset 13") {
				t.Fatalf("stderr = %q, want %q with stdout offset 11 and stderr offset 13", got, tc.wantMsg)
			}
			if attempts := out.attemptCount(); attempts != 1 {
				t.Fatalf("stdout write attempts = %d, want 1: no write after the abandoned record", attempts)
			}
		})
	}
}

// TestFinalJSONAbandonedWriteKeepsRecordBytes proves that the final JSON write
// path keeps the record bytes after cancelableWriter.Write returns while the
// gated sink is blocked. With one processor, fmt reuses the printer buffer of
// the abandoned write for the attach hint and the diagnostic, as it can in
// normal execution.
func TestFinalJSONAbandonedWriteKeepsRecordBytes(t *testing.T) { //nolint:paralleltest // Not parallel: GOMAXPROCS sets the process-wide scheduler setting.
	previous := runtime.GOMAXPROCS(1)
	t.Cleanup(func() { runtime.GOMAXPROCS(previous) })
	for _, tc := range []struct {
		name      string
		streamErr bool
		wantCode  int
	}{
		{"exited", false, ExitOK},
		{"stream_error", true, ExitDataPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control := startFinalOutputServer(t, &finalOutputServer{
				stdout: []byte("abc"), stderr: []byte("defg"), sendStarted: true, streamErr: tc.streamErr,
			})
			var controlOut, controlErr bytes.Buffer
			if code := runFinalOutput(t.Context(), control.URL, "attach", &controlOut, &controlErr, 0, 0); code != tc.wantCode {
				t.Fatalf("control exit = %d, stderr %q, want %d", code, controlErr.String(), tc.wantCode)
			}
			lines := strings.Split(strings.TrimSuffix(controlOut.String(), "\n"), "\n")
			wantRecord := lines[len(lines)-1] + "\n"

			server := startFinalOutputServer(t, &finalOutputServer{
				stdout: []byte("abc"), stderr: []byte("defg"), sendStarted: true, streamErr: tc.streamErr,
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out := newGatedWriteWriter(t, 2) // Attach stdout and stderr; the final record is next.
			var stderr bytes.Buffer
			done := make(chan int, 1)
			go func() {
				done <- runFinalOutput(ctx, server.URL, "attach", out, &stderr, 0, 0)
			}()
			select {
			case <-out.blocked:
			case <-time.After(10 * time.Second):
				t.Fatal("the command did not start the gated final record write")
			}
			cancel() // The one interrupt.
			var code int
			select {
			case code = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the command did not exit after one interrupt while the final record was blocked")
			}
			if code != ExitInterrupted {
				t.Fatalf("exit = %d, stderr %q, want %d", code, stderr.String(), ExitInterrupted)
			}
			// Reuse fmt's pooled buffers at the record length, like the attach
			// hint and the interrupt diagnostic format after the abandon.
			reuse := strings.Repeat("z", out.blockedRecordLength())
			for range 4 {
				_ = fmt.Sprintf("%s", reuse)
			}
			if got := out.openAndRead(t); got != wantRecord {
				t.Fatalf("abandoned final record = %q, want the original record %q", got, wantRecord)
			}
		})
	}
}

// TestExecAndAttachFinalJSONControls covers finalization without an
// interrupt: a complete result exits 0, an ordinary stream error exits 255 and
// a local write failure of the final record exits 1.
func TestExecAndAttachFinalJSONControls(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"exec", "attach"} {
		for _, tc := range []struct {
			name      string
			streamErr bool
			wantCode  int
			wantEvent string
		}{
			{"complete result", false, ExitOK, `"event":"exited"`},
			{"stream error", true, ExitDataPath, `"event":"stream_error"`},
		} {
			t.Run(command+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				server := startFinalOutputServer(t, &finalOutputServer{
					stdout: []byte("abc"), stderr: []byte("defg"), sendStarted: true, streamErr: tc.streamErr,
				})
				var stdout, stderr bytes.Buffer
				code := runFinalOutput(t.Context(), server.URL, command, &stdout, &stderr, 0, 0)
				if code != tc.wantCode || stderr.Len() != 0 {
					t.Fatalf("exit = %d, stderr %q, want %d and no diagnostic", code, stderr.String(), tc.wantCode)
				}
				if !strings.Contains(stdout.String(), tc.wantEvent) {
					t.Fatalf("stdout = %q, want the %s record", stdout.String(), tc.wantEvent)
				}
				if tc.streamErr && strings.Contains(stdout.String(), `"event":"exited"`) {
					t.Fatalf("stdout = %q, want no exited record after a stream error", stdout.String())
				}
			})
		}
	}
	for _, command := range []string{"exec", "attach"} {
		for _, tc := range []struct {
			name      string
			streamErr bool
		}{
			{"final status write failure", false},
			{"stream_error write failure", true},
		} {
			t.Run(command+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				server := startFinalOutputServer(t, &finalOutputServer{
					stdout: []byte("abc"), stderr: []byte("defg"), sendStarted: true, streamErr: tc.streamErr,
				})
				failAt := 3 // attach: stdout, stderr, final record.
				if command == "exec" {
					failAt = 4 // exec: started, stdout, stderr, final record.
				}
				out := &failingExecOutput{failAt: failAt, err: errors.New("local output write failed")}
				var stderr bytes.Buffer
				code := runFinalOutput(t.Context(), server.URL, command, out, &stderr, 0, 0)
				if code != ExitError || !strings.HasSuffix(stderr.String(), "error: local output write failed\n") {
					t.Fatalf("exit = %d, stderr = %q, want exit 1 and the write error", code, stderr.String())
				}
				if out.writes != failAt {
					t.Fatalf("writes = %d, want %d attempts before the CLI exited", out.writes, failAt)
				}
				if strings.Contains(out.String(), `"event":"exited"`) || strings.Contains(out.String(), `"event":"stream_error"`) {
					t.Fatalf("stdout = %q, want no final record after a local write failure", out.String())
				}
			})
		}
	}
}
