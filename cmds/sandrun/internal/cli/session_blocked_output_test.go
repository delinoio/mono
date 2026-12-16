// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// blockedOutputPipeSize is larger than the pipe capacity of Linux (64 KiB), so
// a write of this size blocks while no process reads the pipe.
const blockedOutputPipeSize = 1 << 20

// blockedOutputServer streams stdout chunks for an exec or an attach and then
// either finishes the exec or keeps the stream open.
type blockedOutputServer struct {
	sandrunv1connect.UnimplementedDevSessionServiceHandler
	chunks [][]byte
	// stderrChunks follow the stdout chunks on the standard error stream.
	stderrChunks [][]byte
	finish       bool
}

func (s *blockedOutputServer) ExecDevSession(ctx context.Context, req *connect.Request[sandrunv1.ExecDevSessionRequest], stream *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error {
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

func (s *blockedOutputServer) AttachDevSessionExec(ctx context.Context, _ *connect.Request[sandrunv1.AttachDevSessionExecRequest], stream *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
	return s.send(ctx, func(ev *sandrunv1.DevSessionExecEvent) error {
		return stream.Send(&sandrunv1.AttachDevSessionExecResponse{Event: ev})
	})
}

func (s *blockedOutputServer) send(ctx context.Context, send func(*sandrunv1.DevSessionExecEvent) error) error {
	var offset int64
	for _, chunk := range s.chunks {
		output := &sandrunv1.DevSessionExecOutput{Offset: offset, Data: chunk}
		if err := send(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stdout{Stdout: output}}); err != nil {
			return err
		}
		offset += int64(len(chunk))
	}
	offset = 0
	for _, chunk := range s.stderrChunks {
		output := &sandrunv1.DevSessionExecOutput{Offset: offset, Data: chunk}
		if err := send(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stderr{Stderr: output}}); err != nil {
			return err
		}
		offset += int64(len(chunk))
	}
	if !s.finish {
		<-ctx.Done()
		return ctx.Err()
	}
	return send(&sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Exited{
		Exited: &sandrunv1.DevSessionExecExited{Status: &sandrunv1.DevSessionExecExited_ExitCode{}},
	}})
}

// pipeObserver forwards writes to a pipe, records the writes that returned and
// reports when a write that fills the pipe begins.
type pipeObserver struct {
	w       io.Writer
	blocked chan struct{}

	mu        sync.Mutex
	delivered []byte
	once      sync.Once
}

func (p *pipeObserver) Write(b []byte) (int, error) {
	if len(b) >= blockedOutputPipeSize {
		p.once.Do(func() { close(p.blocked) })
	}
	n, err := p.w.Write(b)
	p.mu.Lock()
	p.delivered = append(p.delivered, b[:n]...)
	p.mu.Unlock()
	return n, err
}

func (p *pipeObserver) deliveredText() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return string(p.delivered)
}

type blockedOutputRun struct {
	code     int
	stderr   string
	observer *pipeObserver
}

// runBlockedOutput runs one exec or attach command whose standard output is a
// pipe. Closed readers and draining readers are set up by the callers.
func runBlockedOutput(t *testing.T, ctx context.Context, srv *blockedOutputServer, command, format string, stdout io.Writer, blocked chan struct{}) (int, string, *pipeObserver) {
	t.Helper()
	_, handler := sandrunv1connect.NewDevSessionServiceHandler(srv)
	server := httptest.NewUnstartedServer(handler)
	server.Config.Protocols = new(http.Protocols)
	server.Config.Protocols.SetUnencryptedHTTP2(true)
	server.Start()
	t.Cleanup(server.Close)

	observer := &pipeObserver{w: stdout, blocked: blocked}
	args := []string{"--api-url", server.URL, "--org", "org", "--output", format, "session", command, "session"}
	if command == "exec" {
		args = append(args, "--", "command")
	} else {
		args = append(args, "exec")
	}
	var stderr bytes.Buffer
	code := Run(ctx, Env{
		Args: args, Stdout: observer, Stderr: &stderr,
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
	return code, stderr.String(), observer
}

// TestExecInterruptWhileOutputIsBlocked sends one interrupt while a write to a
// full standard output pipe is blocked, with a reader that stays open but
// never reads.
func TestExecInterruptWhileOutputIsBlocked(t *testing.T) {
	t.Parallel()
	big := bytes.Repeat([]byte("x"), blockedOutputPipeSize)
	for _, tc := range []struct {
		name       string
		chunks     [][]byte
		format     string
		wantOffset int
		wantOutput string
	}{
		{name: "text", chunks: [][]byte{[]byte("ok\n"), big}, format: "text", wantOffset: 3, wantOutput: "ok\n"},
		{name: "json", chunks: [][]byte{[]byte("ok\n"), big}, format: "json", wantOffset: 3, wantOutput: "ok\n"},
		// The incomplete rune of the first chunk is pending in the decoder. The
		// blocked line includes it, so the resume offset starts at its first byte.
		{name: "json with a pending character", chunks: [][]byte{[]byte("ok\xe2\x82"), append([]byte("\xac"), big...)}, format: "json", wantOffset: 2, wantOutput: "ok"},
	} {
		for _, command := range []string{"exec", "attach"} {
			t.Run(tc.name+" "+command, func(t *testing.T) {
				t.Parallel()
				pr, pw, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				// Close the reader first: it ends the abandoned blocked write.
				t.Cleanup(func() { pw.Close() })
				t.Cleanup(func() { pr.Close() })

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				blocked := make(chan struct{})
				type outcome struct {
					code     int
					stderr   string
					observer *pipeObserver
				}
				done := make(chan outcome, 1)
				go func() {
					code, stderr, observer := runBlockedOutput(t, ctx, &blockedOutputServer{chunks: tc.chunks}, command, tc.format, pw, blocked)
					done <- outcome{code, stderr, observer}
				}()
				select {
				case <-blocked:
				case <-time.After(10 * time.Second):
					t.Fatal("the command did not start the write that fills the pipe")
				}
				cancel() // The one interrupt.
				var got outcome
				select {
				case got = <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("the command did not exit after one interrupt while standard output was blocked")
				}
				wantHint := fmt.Sprintf("--stdout-offset %d --stderr-offset 0", tc.wantOffset)
				if got.code != ExitInterrupted || !strings.Contains(got.stderr, "interrupted.") ||
					!strings.Contains(got.stderr, "sandrun session attach session ") || !strings.Contains(got.stderr, wantHint) {
					t.Fatalf("exit = %d, stderr %q, want %d and a resume hint with %q", got.code, got.stderr, ExitInterrupted, wantHint)
				}
				delivered := got.observer.deliveredText()
				if tc.format == "text" {
					if delivered != tc.wantOutput {
						t.Fatalf("acknowledged output = %q, want %q", delivered, tc.wantOutput)
					}
					return
				}
				var stdout []execJSONLine
				for _, line := range parseExecJSONLines(t, delivered) {
					if line.Event == "stdout" {
						stdout = append(stdout, line)
					}
				}
				if want := []execJSONLine{execOutputLine("stdout", 0, tc.wantOutput)}; !reflect.DeepEqual(stdout, want) {
					t.Fatalf("acknowledged stdout events = %+v, want %+v (output %q)", stdout, want, delivered)
				}
			})
		}
	}
}

// TestExecOutputPipeControls covers a reader that drains the pipe and a
// reader that closed it: neither involves an interrupt.
func TestExecOutputPipeControls(t *testing.T) {
	t.Parallel()
	big := bytes.Repeat([]byte("x"), blockedOutputPipeSize)
	for _, format := range []string{"text", "json"} {
		for _, command := range []string{"exec", "attach"} {
			t.Run("draining reader "+format+" "+command, func(t *testing.T) {
				t.Parallel()
				pr, pw, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { pr.Close() })
				var read bytes.Buffer
				readDone := make(chan struct{})
				go func() {
					defer close(readDone)
					_, _ = io.Copy(&read, pr)
				}()
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				srv := &blockedOutputServer{chunks: [][]byte{[]byte("ok\n"), big}, finish: true}
				code, stderr, _ := runBlockedOutput(t, ctx, srv, command, format, pw, make(chan struct{}))
				pw.Close()
				<-readDone
				if code != ExitOK || stderr != "" {
					t.Fatalf("exit = %d, stderr %q, want 0 and no diagnostic", code, stderr)
				}
				if format == "text" && read.String() != "ok\n"+string(big) {
					t.Fatalf("read %d bytes, want the complete output", read.Len())
				}
				if format == "json" && (!strings.Contains(read.String(), `"data":"ok\n"`) || !strings.Contains(read.String(), `"event":"exited"`)) {
					t.Fatalf("JSON output lacks the output or the result: %.200s", read.String())
				}
			})
			t.Run("closed reader "+format+" "+command, func(t *testing.T) {
				t.Parallel()
				pr, pw, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { pw.Close() })
				pr.Close()
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				srv := &blockedOutputServer{chunks: [][]byte{[]byte("ok\n"), big}, finish: true}
				code, stderr, _ := runBlockedOutput(t, ctx, srv, command, format, pw, make(chan struct{}))
				if code != ExitError || !strings.Contains(stderr, "broken pipe") || strings.Contains(stderr, "interrupted") {
					t.Fatalf("exit = %d, stderr %q, want %d and a broken pipe error", code, stderr, ExitError)
				}
			})
		}
	}
}
