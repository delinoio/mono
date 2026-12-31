// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/delinoio/mono/go/byoa/acp/wire"
)

type countingHandler struct {
	mu      sync.Mutex
	updates int
}

func (h *countingHandler) SessionUpdate(json.RawMessage, acp.Sequence) {
	h.mu.Lock()
	h.updates++
	h.mu.Unlock()
}

func (h *countingHandler) AdmitPermissionRequest(ctx context.Context) context.Context { return ctx }

func (h *countingHandler) RequestPermission(context.Context, acp.RequestPermissionRequest) (acp.PermissionOutcome, error) {
	return acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}, nil
}

func (h *countingHandler) ProtocolError(err error) {}

func (h *countingHandler) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.updates
}

const updateLine = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk"}}}`

// exitedProcess has exited before the bridge read its output.
type exitedProcess struct {
	stdin  *io.PipeWriter
	stdout *io.PipeReader
}

func (p *exitedProcess) Stdin() io.WriteCloser { return p.stdin }
func (p *exitedProcess) Stdout() io.Reader     { return p.stdout }
func (p *exitedProcess) Wait() Exit            { return Exit{Code: 0} }
func (p *exitedProcess) Kill() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

func waitDone(t *testing.T, a *ACPAgent) {
	t.Helper()
	select {
	case <-a.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the agent did not end")
	}
}

func TestDoneWaitsForTheRemainingOutput(t *testing.T) {
	t.Parallel()
	stdout, stdoutWriter := io.Pipe()
	_, stdin := io.Pipe()
	go func() {
		for range 1000 {
			if _, err := stdoutWriter.Write([]byte(updateLine + "\n")); err != nil {
				return
			}
		}
		stdoutWriter.Close()
	}()
	handler := &countingHandler{}
	a := NewACPAgent(&exitedProcess{stdin: stdin, stdout: stdout}, ACPOptions{Handler: handler})
	waitDone(t, a)
	if got := handler.count(); got != 1000 {
		t.Fatalf("handled %d updates before Done, want 1000", got)
	}
}

func TestDoneAfterTheDrainTimeout(t *testing.T) { //nolint:paralleltest // Not parallel: replaces drainTimeout.
	old := drainTimeout
	drainTimeout = 20 * time.Millisecond
	defer func() { drainTimeout = old }()
	// The output never ends, like a child of the adapter that keeps
	// stdout open.
	stdout, stdoutWriter := io.Pipe()
	defer stdoutWriter.Close()
	_, stdin := io.Pipe()
	a := NewACPAgent(&exitedProcess{stdin: stdin, stdout: stdout}, ACPOptions{Handler: &countingHandler{}})
	waitDone(t, a)
}

func TestExecProcessKeepsOutputAfterTheExit(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	script := fmt.Sprintf(`i=0; while [ $i -lt 1000 ]; do echo '%s'; i=$((i+1)); done`, strings.ReplaceAll(updateLine, "'", ""))
	process, err := ExecProcess("sh", []string{"-c", script}, t.TempDir(), nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	handler := &countingHandler{}
	a := NewACPAgent(process, ACPOptions{Handler: handler})
	waitDone(t, a)
	if got := handler.count(); got != 1000 {
		t.Fatalf("handled %d updates before Done, want 1000", got)
	}
	if exit := a.Exit(); exit.Code != 0 {
		t.Fatalf("exit %+v", exit)
	}
}

// runningProcess runs until Kill.
type runningProcess struct {
	stdin  *io.PipeWriter
	stdout io.Reader
	killed chan struct{}
	once   sync.Once
}

func (p *runningProcess) Stdin() io.WriteCloser { return p.stdin }
func (p *runningProcess) Stdout() io.Reader     { return p.stdout }
func (p *runningProcess) Wait() Exit {
	<-p.killed
	return Exit{Code: -1, Signal: "terminated"}
}
func (p *runningProcess) Kill() <-chan struct{} {
	p.once.Do(func() { close(p.killed) })
	return p.killed
}

type repeatReader byte

func (r repeatReader) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = byte(r)
	}
	return len(b), nil
}

type errorHandler struct {
	countingHandler
	mu     sync.Mutex
	errors []error
}

func (h *errorHandler) ProtocolError(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.errors = append(h.errors, err)
}

func TestAConnectionFailureStopsTheAgent(t *testing.T) {
	t.Parallel()
	// One message larger than the reader limit.
	stdout := io.MultiReader(strings.NewReader(`{"jsonrpc":"2.0","method":"session/update","params":"`), io.LimitReader(repeatReader('a'), 65<<20))
	_, stdin := io.Pipe()
	process := &runningProcess{stdin: stdin, stdout: stdout, killed: make(chan struct{})}
	handler := &errorHandler{}
	a := NewACPAgent(process, ACPOptions{Handler: handler})
	waitDone(t, a)
	handler.mu.Lock()
	defer handler.mu.Unlock()
	if len(handler.errors) != 1 || !strings.Contains(handler.errors[0].Error(), "ACP connection failed") {
		t.Fatalf("protocol errors %v, want one connection failure", handler.errors)
	}
	if exit := a.Exit(); exit.Signal != "terminated" {
		t.Fatalf("exit %+v", exit)
	}
}

// closableStdout records Close calls. When errAfter is set, Read returns
// the lines first and then that error instead of EOF.
type closableStdout struct {
	reader  io.Reader
	mu      sync.Mutex
	closed  int
	unblock chan struct{}
}

func (s *closableStdout) Read(b []byte) (int, error) {
	n, err := s.reader.Read(b)
	if err != nil && s.unblock != nil {
		<-s.unblock
	}
	return n, err
}

func (s *closableStdout) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed++
	if s.closed == 1 && s.unblock != nil {
		close(s.unblock)
	}
	return nil
}

func (s *closableStdout) closeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

type closableProcess struct {
	stdin  io.WriteCloser
	stdout *closableStdout
}

func (p *closableProcess) Stdin() io.WriteCloser { return p.stdin }
func (p *closableProcess) Stdout() io.Reader     { return p.stdout }
func (p *closableProcess) Wait() Exit            { return Exit{Code: 0} }
func (p *closableProcess) Kill() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

// errThenReader returns the data and then err.
type errThenReader struct {
	data io.Reader
	err  error
}

func (r *errThenReader) Read(b []byte) (int, error) {
	n, err := r.data.Read(b)
	if err == io.EOF {
		return n, r.err
	}
	return n, err
}

func TestDoneClosesStdout(t *testing.T) { //nolint:paralleltest // Not parallel: replaces drainTimeout.
	lines := strings.Repeat(updateLine+"\n", 10)
	tests := []struct {
		name   string
		stdout func() *closableStdout
	}{
		{"eof", func() *closableStdout {
			return &closableStdout{reader: strings.NewReader(lines)}
		}},
		{"read error", func() *closableStdout {
			return &closableStdout{reader: &errThenReader{data: strings.NewReader(lines), err: errors.New("boom")}}
		}},
		{"blocked read", func() *closableStdout {
			// Blocks after the data until Close, like a child that keeps stdout open.
			return &closableStdout{reader: strings.NewReader(lines), unblock: make(chan struct{})}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			old := drainTimeout
			drainTimeout = 50 * time.Millisecond
			defer func() { drainTimeout = old }()
			_, stdin := io.Pipe()
			stdout := tt.stdout()
			handler := &countingHandler{}
			a := NewACPAgent(&closableProcess{stdin: stdin, stdout: stdout}, ACPOptions{Handler: handler})
			waitDone(t, a)
			if got := stdout.closeCount(); got != 1 {
				t.Fatalf("stdout closed %d times by Done, want 1", got)
			}
			if got := handler.count(); got != 10 {
				t.Fatalf("handled %d updates, want 10", got)
			}
		})
	}
}

// permissionHandler counts the calls of RequestPermission and the protocol
// errors.
type permissionHandler struct {
	countingHandler
	requests       int
	protocolErrors int
}

func (h *permissionHandler) RequestPermission(context.Context, acp.RequestPermissionRequest) (acp.PermissionOutcome, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.requests++
	return acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}, nil
}

func (h *permissionHandler) ProtocolError(error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.protocolErrors++
}

func TestHandleRequestRejectsInvalidPermissionRequests(t *testing.T) {
	t.Parallel()

	const (
		toolCall = `{"toolCallId":"c1","title":"Run ls"}`
		options  = `[{"optionId":"once","name":"Once","kind":"allow_once"}]`
	)
	cases := []struct {
		name   string
		params string
		valid  bool
	}{
		{name: "valid request", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":` + options + `}`, valid: true},
		{name: "unrecognized option kind", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":[{"optionId":"x","name":"X","kind":"future_kind"}]}`, valid: true},
		{name: "explicit empty option name", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":[{"optionId":"x","name":"","kind":"allow_once"}]}`, valid: true},
		{name: "reject-only options", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":[{"optionId":"no","name":"No","kind":"reject_once"}]}`, valid: true},
		{name: "null params", params: `null`},
		{name: "empty params", params: `{}`},
		{name: "not an object", params: `[]`},
		{name: "missing tool call", params: `{"sessionId":"s","options":` + options + `}`},
		{name: "null tool call", params: `{"sessionId":"s","toolCall":null,"options":` + options + `}`},
		{name: "tool call without an ID", params: `{"sessionId":"s","toolCall":{"title":"x"},"options":` + options + `}`},
		{name: "tool call with an empty ID", params: `{"sessionId":"s","toolCall":{"toolCallId":""},"options":` + options + `}`},
		{name: "tool call with a non-string title", params: `{"sessionId":"s","toolCall":{"toolCallId":"c1","title":1},"options":` + options + `}`},
		{name: "missing options", params: `{"sessionId":"s","toolCall":` + toolCall + `}`},
		{name: "null options", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":null}`},
		{name: "empty options", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":[]}`},
		{name: "option without an optionId", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":[{"name":"Once","kind":"allow_once"}]}`},
		{name: "option with a null optionId", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":[{"optionId":null,"name":"Once","kind":"allow_once"}]}`},
		{name: "option without a name", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":[{"optionId":"once","kind":"allow_once"}]}`},
		{name: "option with a null name", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":[{"optionId":"once","name":null,"kind":"allow_once"}]}`},
		{name: "option without a kind", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":[{"optionId":"once","name":"Once"}]}`},
		{name: "option with a null kind", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":[{"optionId":"once","name":"Once","kind":null}]}`},
		{name: "option with a non-string optionId", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":[{"optionId":1,"name":"Once","kind":"allow_once"}]}`},
		{name: "null option", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":[null]}`},
		{name: "malformed option after a valid one", params: `{"sessionId":"s","toolCall":` + toolCall + `,"options":[{"optionId":"once","name":"Once","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			handler := &permissionHandler{}
			h := connHandler{a: &ACPAgent{handler: handler, logger: slog.New(slog.DiscardHandler)}}
			result, err := h.HandleRequest(t.Context(), acp.MethodRequestPermission, json.RawMessage(tc.params))
			if tc.valid {
				if err != nil || result == nil || handler.requests != 1 || handler.protocolErrors != 0 {
					t.Fatalf("result %v, error %v, %d requests, %d protocol errors; want a handled request", result, err, handler.requests, handler.protocolErrors)
				}
				return
			}
			var rpcErr *acp.RPCError
			if !errors.As(err, &rpcErr) || rpcErr.Code != acp.CodeInvalidParams || result != nil {
				t.Fatalf("result %v, error %v, want JSON-RPC invalid params", result, err)
			}
			if handler.requests != 0 || handler.protocolErrors != 1 {
				t.Fatalf("%d requests and %d protocol errors, want 0 and 1", handler.requests, handler.protocolErrors)
			}
		})
	}
}

// sessionFixture is a connection handler of an agent whose session/new reply
// established the session s.
func sessionFixture(established string) (connHandler, *permissionHandler) {
	handler := &permissionHandler{}
	a := &ACPAgent{handler: handler, logger: slog.New(slog.DiscardHandler), sessionID: established}
	return connHandler{a: a}, handler
}

func TestHandleNotificationKeepsUpdatesBoundToTheSession(t *testing.T) {
	t.Parallel()

	const update = `"update":{"sessionUpdate":"agent_message_chunk"}`
	cases := []struct {
		name        string
		established string
		params      string
		want        int
	}{
		{name: "matching session", established: "s", params: `{"sessionId":"s",` + update + `}`, want: 1},
		{name: "different session", established: "s", params: `{"sessionId":"other",` + update + `}`},
		{name: "empty session", established: "s", params: `{"sessionId":"",` + update + `}`},
		{name: "missing session", established: "s", params: `{` + update + `}`},
		{name: "null session", established: "s", params: `{"sessionId":null,` + update + `}`},
		{name: "before session/new returns", params: `{"sessionId":"any",` + update + `}`, want: 1},
		{name: "before session/new returns without a session", params: `{` + update + `}`, want: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h, handler := sessionFixture(tc.established)
			h.HandleNotification(acp.MethodSessionUpdate, json.RawMessage(tc.params), 1)
			if got := handler.count(); got != tc.want {
				t.Fatalf("forwarded %d updates, want %d", got, tc.want)
			}
			if handler.protocolErrors != 0 {
				t.Fatalf("%d protocol errors, want 0: a dropped update must not add a transcript item", handler.protocolErrors)
			}
		})
	}
}

func TestHandleNotificationHandlesAValidUpdateAfterAMismatchedOne(t *testing.T) {
	t.Parallel()

	h, handler := sessionFixture("s")
	const update = `"update":{"sessionUpdate":"agent_message_chunk"}`
	h.HandleNotification(acp.MethodSessionUpdate, json.RawMessage(`{"sessionId":"other",`+update+`}`), 1)
	h.HandleNotification(acp.MethodSessionUpdate, json.RawMessage(`{`+update+`}`), 2)
	h.HandleNotification(acp.MethodSessionUpdate, json.RawMessage(`{"sessionId":"s",`+update+`}`), 3)
	if got := handler.count(); got != 1 {
		t.Fatalf("forwarded %d updates, want only the valid one", got)
	}
}

func TestHandleRequestKeepsPermissionRequestsBoundToTheSession(t *testing.T) {
	t.Parallel()

	const rest = `"toolCall":{"toolCallId":"c1","title":"Run ls"},"options":[{"optionId":"once","name":"Once","kind":"allow_once"}]`
	cases := []struct {
		name        string
		established string
		params      string
		handled     bool
	}{
		{name: "matching session", established: "s", params: `{"sessionId":"s",` + rest + `}`, handled: true},
		{name: "different session", established: "s", params: `{"sessionId":"other",` + rest + `}`},
		{name: "empty session", established: "s", params: `{"sessionId":"",` + rest + `}`},
		{name: "missing session", established: "s", params: `{` + rest + `}`},
		{name: "null session", established: "s", params: `{"sessionId":null,` + rest + `}`},
		{name: "before session/new returns", params: `{"sessionId":"any",` + rest + `}`, handled: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h, handler := sessionFixture(tc.established)
			result, err := h.HandleRequest(t.Context(), acp.MethodRequestPermission, json.RawMessage(tc.params))
			if tc.handled {
				if err != nil || result == nil || handler.requests != 1 {
					t.Fatalf("result %v, error %v, %d requests; want a handled request", result, err, handler.requests)
				}
				return
			}
			var rpcErr *acp.RPCError
			if !errors.As(err, &rpcErr) || rpcErr.Code != acp.CodeInvalidParams || result != nil {
				t.Fatalf("result %v, error %v, want JSON-RPC invalid params without an outcome", result, err)
			}
			if handler.requests != 0 || handler.protocolErrors != 0 {
				t.Fatalf("%d requests and %d protocol errors, want 0 and 0", handler.requests, handler.protocolErrors)
			}
		})
	}
}

func TestNewCommandDropsDiscardedStderr(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	for _, tc := range []struct {
		name   string
		stderr io.Writer
		want   io.Writer
	}{
		{"nil", nil, nil},
		{"discard", io.Discard, nil},
		{"writer", &buf, &buf},
	} {
		cmd := newCommand("agent", nil, "", nil, tc.stderr)
		if cmd.Stderr != tc.want {
			t.Errorf("%s: Stderr = %v, want %v", tc.name, cmd.Stderr, tc.want)
		}
	}
}
