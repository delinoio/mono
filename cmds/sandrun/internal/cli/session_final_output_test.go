// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// markerSink is an output stream whose write blocks when match accepts the
// data, until open is called. It counts every write that starts and records the
// data of every write that returned.
type markerSink struct {
	match   func([]byte) bool
	failure error // Returned by a matching write instead of blocking.
	entered chan struct{}
	release chan struct{}

	enterOnce, releaseOnce sync.Once
	mu                     sync.Mutex
	attempts               int
	delivered              []byte
}

func newMarkerSink(t *testing.T, match func([]byte) bool) *markerSink {
	t.Helper()
	s := &markerSink{match: match, entered: make(chan struct{}), release: make(chan struct{})}
	// Release a blocked write on every exit path so the abandoned goroutine ends.
	t.Cleanup(s.open)
	return s
}

func (s *markerSink) open() { s.releaseOnce.Do(func() { close(s.release) }) }

func (s *markerSink) Write(b []byte) (int, error) {
	s.mu.Lock()
	s.attempts++
	s.mu.Unlock()
	if s.match != nil && s.match(b) {
		if s.failure != nil {
			return 0, s.failure
		}
		s.enterOnce.Do(func() { close(s.entered) })
		<-s.release
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delivered = append(s.delivered, b...)
	return len(b), nil
}

func (s *markerSink) snapshot() (attempts int, delivered string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attempts, string(s.delivered)
}

func matchAll([]byte) bool { return true }

func matchContaining(parts ...string) func([]byte) bool {
	return func(b []byte) bool {
		for _, part := range parts {
			if bytes.Contains(b, []byte(part)) {
				return true
			}
		}
		return false
	}
}

type finalOutputRun struct {
	code   int
	stderr string
}

// runWithSinks runs one exec or attach command against srv with the given
// output sinks. The caller cancels ctx to send the one interrupt.
func runWithSinks(t *testing.T, ctx context.Context, srv *blockedOutputServer, command, format string, stdout, stderr io.Writer, extra ...string) <-chan finalOutputRun {
	t.Helper()
	_, handler := sandrunv1connect.NewDevSessionServiceHandler(srv)
	server := httptest.NewUnstartedServer(handler)
	server.Config.Protocols = new(http.Protocols)
	server.Config.Protocols.SetUnencryptedHTTP2(true)
	server.Start()
	t.Cleanup(server.Close)

	args := []string{"--api-url", server.URL, "--org", "org", "--output", format, "session", command}
	if command == "exec" {
		args = append(args, "session", "--", "command")
	} else {
		args = append(args, "session", "exec")
		args = append(args, extra...)
	}
	done := make(chan finalOutputRun, 1)
	go func() {
		code := Run(ctx, Env{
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
		var captured string
		if buf, ok := stderr.(*markerSink); ok {
			_, captured = buf.snapshot()
		} else if buf, ok := stderr.(*bytes.Buffer); ok {
			captured = buf.String()
		}
		done <- finalOutputRun{code: code, stderr: captured}
	}()
	return done
}

func waitRun(t *testing.T, done <-chan finalOutputRun, what string) finalOutputRun {
	t.Helper()
	select {
	case got := <-done:
		return got
	case <-time.After(5 * time.Second):
		t.Fatalf("the command did not exit after one interrupt while %s", what)
		return finalOutputRun{}
	}
}

func waitSink(t *testing.T, s *markerSink, what string) {
	t.Helper()
	select {
	case <-s.entered:
	case <-time.After(10 * time.Second):
		t.Fatalf("the command did not start %s", what)
	}
}

// TestExecInterruptWhileGuestStderrIsBlocked sends one interrupt while a write
// of the guest standard error is blocked. The CLI writes nothing more to that
// stream, so the interrupt cannot block on its own diagnostic.
func TestExecInterruptWhileGuestStderrIsBlocked(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"exec", "attach"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stderr := newMarkerSink(t, matchAll)
			var stdout bytes.Buffer
			srv := &blockedOutputServer{stderrChunks: [][]byte{[]byte("err\n")}}
			done := runWithSinks(t, ctx, srv, command, "text", &stdout, stderr)
			waitSink(t, stderr, "the guest standard error write")
			cancel() // The one interrupt.
			got := waitRun(t, done, "standard error was blocked")
			if got.code != ExitInterrupted {
				t.Fatalf("exit = %d, want %d", got.code, ExitInterrupted)
			}
			if attempts, delivered := stderr.snapshot(); attempts != 1 || delivered != "" {
				t.Fatalf("standard error saw %d writes and delivered %q before its release, want only the blocked guest write", attempts, delivered)
			}
			stderr.open()
			deadline := time.Now().Add(5 * time.Second)
			for {
				attempts, delivered := stderr.snapshot()
				if delivered == "err\n" {
					if attempts != 1 {
						t.Fatalf("standard error saw %d writes, want only the guest write", attempts)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("standard error delivered %q, want the guest write", delivered)
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
}

// TestExecInterruptWhileFinalOutputIsBlocked sends one interrupt while the final
// JSON status write or the flush of an incomplete character is blocked on
// standard output. The resume offsets stay at the last acknowledged byte.
func TestExecInterruptWhileFinalOutputIsBlocked(t *testing.T) {
	t.Parallel()
	replacement := matchContaining("\xef\xbf\xbd", `�`)
	for _, tc := range []struct {
		name        string
		stdout      [][]byte
		stderr      [][]byte
		block       func([]byte) bool
		attachArgs  []string
		wantOffsets string
		attachOnly  bool
	}{
		{
			name: "final result", stdout: [][]byte{[]byte("ok\n")}, stderr: [][]byte{[]byte("err\n")},
			block: matchContaining(`"event":"exited"`), wantOffsets: "--stdout-offset 3 --stderr-offset 4",
		},
		{
			name: "pending stdout character", stdout: [][]byte{[]byte("a\xe2\x82")}, stderr: [][]byte{[]byte("hi")},
			block: replacement, wantOffsets: "--stdout-offset 1 --stderr-offset 2",
		},
		{
			name: "pending stderr character", stdout: [][]byte{[]byte("ok\n")}, stderr: [][]byte{[]byte("x\xe2\x82")},
			block: replacement, wantOffsets: "--stdout-offset 3 --stderr-offset 1",
		},
		{
			name:  "empty attach",
			block: matchContaining(`"event":"exited"`), attachArgs: []string{"--stdout-offset", "11", "--stderr-offset", "13"},
			wantOffsets: "--stdout-offset 11 --stderr-offset 13", attachOnly: true,
		},
	} {
		for _, command := range []string{"exec", "attach"} {
			if tc.attachOnly && command == "exec" {
				continue
			}
			t.Run(tc.name+" "+command, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				stdout := newMarkerSink(t, tc.block)
				var stderr bytes.Buffer
				srv := &blockedOutputServer{chunks: tc.stdout, stderrChunks: tc.stderr, finish: true}
				done := runWithSinks(t, ctx, srv, command, "json", stdout, &stderr, tc.attachArgs...)
				waitSink(t, stdout, "the final write")
				cancel() // The one interrupt.
				got := waitRun(t, done, "the final output was blocked")
				if got.code != ExitInterrupted || !strings.Contains(got.stderr, "interrupted.") ||
					!strings.Contains(got.stderr, "sandrun session attach session ") || !strings.Contains(got.stderr, tc.wantOffsets) {
					t.Fatalf("exit = %d, stderr %q, want %d and a resume hint with %q", got.code, got.stderr, ExitInterrupted, tc.wantOffsets)
				}
				if _, delivered := stdout.snapshot(); strings.Contains(delivered, `"event":"exited"`) {
					t.Fatalf("the blocked final record counts as delivered: %q", delivered)
				}
			})
		}
	}
}

// TestExecFinalOutputWriteFailure keeps a local write failure of the final
// record apart from an interrupt: it exits with 1 and no resume command.
func TestExecFinalOutputWriteFailure(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"exec", "attach"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			stdout := newMarkerSink(t, matchContaining(`"event":"exited"`))
			stdout.failure = errors.New("local write failed")
			var stderr bytes.Buffer
			srv := &blockedOutputServer{chunks: [][]byte{[]byte("ok\n")}, finish: true}
			got := waitRun(t, runWithSinks(t, ctx, srv, command, "json", stdout, &stderr), "waiting for the failure")
			stderrText := stderr.String()
			if got.code != ExitError || !strings.Contains(stderrText, "local write failed") || strings.Contains(stderrText, "interrupted") {
				t.Fatalf("exit = %d, stderr %q, want %d and the write failure", got.code, stderrText, ExitError)
			}
		})
	}
}
