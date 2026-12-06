// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

type harness struct {
	t       *testing.T
	srv     *sandruntest.Server
	org     string
	session *mcp.ClientSession
	server  *Server
	ws      string
}

func newHarness(t *testing.T, cfg Config) *harness {
	t.Helper()
	srv := sandruntest.New()
	t.Cleanup(srv.Close)
	org := srv.AddOrganization("test").GetOrganizationId()
	ws := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	srv.AddDevSessionProfile(org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, ws)
	if cfg.Client == nil {
		cfg.Client = func(context.Context) (*sandrun.Client, error) {
			return sandrun.New(sandrun.Options{BaseURL: srv.URL, APIKey: srv.APIKey})
		}
	}
	cfg.OrganizationID = org
	if cfg.LookupEnv == nil {
		cfg.LookupEnv = func(string) (string, bool) { return "", false }
	}
	if cfg.WorkDir == "" {
		cfg.WorkDir = t.TempDir()
	}
	s := New(cfg)
	t.Cleanup(s.Close)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.Connect(ctx, st); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return &harness{t: t, srv: srv, org: org, session: cs, server: s, ws: ws}
}

// call calls a tool and decodes its structured result into out. It
// returns the text content and whether the result is an error.
func (h *harness) call(name string, args map[string]any, out any) (string, bool) {
	h.t.Helper()
	return h.callContext(context.Background(), name, args, out)
}

func (h *harness) callContext(ctx context.Context, name string, args map[string]any, out any) (string, bool) {
	h.t.Helper()
	res, err := h.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		h.t.Fatalf("%s: %v", name, err)
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	if out != nil && !res.IsError {
		reflect.ValueOf(out).Elem().SetZero()
		b, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(b, out); err != nil {
			h.t.Fatalf("%s: decode %s: %v", name, b, err)
		}
	}
	return text.String(), res.IsError
}

func (h *harness) running() string {
	h.t.Helper()
	var r sessionResult
	if text, isErr := h.call("create_session", map[string]any{"profile": "linux"}, &r); isErr {
		h.t.Fatalf("create_session: %s", text)
	}
	return r.Session.SessionID
}

func needPOSIX(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands")
	}
}

func TestToolList(t *testing.T) {
	h := newHarness(t, Config{})
	res, err := h.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	schemas := map[string]map[string]any{}
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		b, _ := json.Marshal(tool.InputSchema)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		schemas[tool.Name] = m
	}
	slices.Sort(names)
	want := []string{"create_session", "delete_session", "download", "exec", "exec_output", "get_session", "list_profiles", "list_sessions", "sync", "transfer_status", "wait_session"}
	if !slices.Equal(names, want) {
		t.Fatalf("tools = %v", names)
	}
	required := func(tool string) []string {
		var out []string
		for _, r := range schemas[tool]["required"].([]any) {
			out = append(out, r.(string))
		}
		slices.Sort(out)
		return out
	}
	for tool, want := range map[string][]string{
		"create_session": {"profile"}, "exec": {"command", "session_id"}, "exec_output": {"exec_id", "session_id", "stderr_offset", "stdout_offset"},
		"download": {"guest_path", "local_path", "session_id"}, "transfer_status": {"transfer_id"}, "sync": {"session_id"},
	} {
		if got := required(tool); !slices.Equal(got, want) {
			t.Errorf("%s required = %v, want %v", tool, got, want)
		}
	}
	props := schemas["exec"]["properties"].(map[string]any)
	for _, p := range []string{"cwd", "env", "timeout_seconds", "wait_seconds"} {
		if _, ok := props[p]; !ok {
			t.Errorf("exec has no %s argument", p)
		}
	}
	offsetProps := schemas["exec_output"]["properties"].(map[string]any)
	for _, field := range []string{"stdout_offset", "stderr_offset"} {
		if prop, ok := offsetProps[field].(map[string]any); !ok || prop["type"] != "integer" {
			t.Errorf("exec_output %s schema = %v, want integer", field, offsetProps[field])
		}
	}
}

func TestToolArgumentErrors(t *testing.T) {
	var clientCalls atomic.Int32
	h := newHarness(t, Config{Client: func(context.Context) (*sandrun.Client, error) {
		clientCalls.Add(1)
		return nil, errors.New("unexpected client initialization")
	}})

	for _, tc := range []struct {
		tool string
		args string
		want string
	}{
		{"wait_session", `{"session_id":"test-session","wait_seconds":"1"}`, `validating "arguments":`},
		{"wait_session", `{"session_id":"test-session","wait_seconds":1.5}`, `validating "arguments":`},
		{"wait_session", `{"session_id":"test-session","wait_seconds":9223372036854775808}`, "json: cannot unmarshal"},
		{"get_session", `{}`, `validating "arguments":`},
	} {
		res, err := h.session.CallTool(context.Background(), &mcp.CallToolParams{Name: tc.tool, Arguments: json.RawMessage(tc.args)})
		if err != nil {
			t.Fatal(err)
		}
		if !res.IsError || len(res.Content) != 1 {
			t.Fatalf("%s %s: result = %+v", tc.tool, tc.args, res)
		}
		msg, ok := res.Content[0].(*mcp.TextContent)
		if !ok || !strings.HasPrefix(msg.Text, "invalid_argument: "+tc.want) {
			t.Errorf("%s %s: content = %+v, want invalid_argument: %s", tc.tool, tc.args, res.Content[0], tc.want)
		}
	}

	_, err := h.session.CallTool(context.Background(), &mcp.CallToolParams{Name: "unknown_tool"})
	var rpcErr *jsonrpc.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != jsonrpc.CodeInvalidParams {
		t.Errorf("unknown tool error = %v, want JSON-RPC invalid params", err)
	}
	if n := clientCalls.Load(); n != 0 {
		t.Errorf("invalid calls initialized %d SandRun clients", n)
	}
}

func TestFractionalToolWaits(t *testing.T) {
	var clientCalls atomic.Int32
	h := newHarness(t, Config{Client: func(context.Context) (*sandrun.Client, error) {
		clientCalls.Add(1)
		return nil, errors.New("unexpected client initialization")
	}})

	for tool, args := range map[string]map[string]any{
		"wait_session":    {"session_id": "test-session"},
		"exec":            {"session_id": "test-session", "command": []string{"true"}},
		"exec_output":     {"session_id": "test-session", "exec_id": "exec", "stderr_offset": 0, "stdout_offset": 0},
		"sync":            {"session_id": "test-session"},
		"download":        {"session_id": "test-session", "guest_path": "in", "local_path": "out"},
		"transfer_status": {"transfer_id": "transfer"},
	} {
		for _, seconds := range []json.RawMessage{
			json.RawMessage("1.0000000000000000001"),
			json.RawMessage("50.0000000000000000001"),
			json.RawMessage("1e-1000000"),
			json.RawMessage("1e1000000"),
		} {
			args["wait_seconds"] = seconds
			text, isErr := h.call(tool, args, nil)
			if !isErr || !strings.HasPrefix(text, "invalid_argument: ") || !strings.Contains(text, "wait_seconds") {
				t.Errorf("%s wait_seconds %s = %q, isError = %v", tool, seconds, text, isErr)
			}
		}
	}
	if n := clientCalls.Load(); n != 0 {
		t.Errorf("fractional waits initialized %d SandRun clients", n)
	}
}

func TestWaitLimit(t *testing.T) {
	h := newHarness(t, Config{})
	id := h.running()
	if text, isErr := h.call("wait_session", map[string]any{"session_id": id, "wait_seconds": 51}, nil); !isErr || !strings.HasPrefix(text, "invalid_argument") {
		t.Fatalf("wait_seconds 51 = %q %v", text, isErr)
	}
	if text, isErr := h.call("wait_session", map[string]any{"session_id": id, "wait_seconds": -1}, nil); !isErr {
		t.Fatalf("wait_seconds -1 accepted: %q", text)
	}
	var r sessionResult
	args := map[string]any{"session_id": id}
	for _, wait := range []string{"0", "50", "50.0", "5e1", "50000e-3", "null"} {
		args["wait_seconds"] = json.RawMessage(wait)
		if text, isErr := h.call("wait_session", args, &r); isErr || r.Session.State != "running" {
			t.Errorf("wait_seconds %s = %q %+v", wait, text, r)
		}
	}
	delete(args, "wait_seconds")
	if text, isErr := h.call("wait_session", args, &r); isErr || r.Session.State != "running" {
		t.Errorf("omitted wait_seconds = %q %+v", text, r)
	}

	// A queued session returns its state when the wait passes.
	h.srv.NewSessionState = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	queued := h.running()
	start := time.Now()
	if _, isErr := h.call("wait_session", map[string]any{"session_id": queued, "wait_seconds": 1}, &r); isErr || r.Session.State != "queued" {
		t.Fatalf("queued wait = %+v", r)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("the wait took longer than wait_seconds")
	}
	if _, isErr := h.call("wait_session", map[string]any{"session_id": queued, "wait_seconds": 0}, &r); isErr || r.Session.State != "queued" {
		t.Fatalf("zero wait = %+v", r)
	}
	if waitDur, err := h.server.waitDuration(nil); err != nil || waitDur != MaxWait {
		t.Fatalf("default wait = %v %v", waitDur, err)
	}
}

type toolDeadlineTransport func(*http.Request) (*http.Response, error)

func (f toolDeadlineTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestSessionToolDeadlines(t *testing.T) {
	const budget = 500 * time.Millisecond
	const profiles = sandrunv1connect.DevSessionServiceListDevSessionProfilesProcedure
	const sessions = sandrunv1connect.DevSessionServiceListDevSessionsProcedure

	type call struct {
		path string
		body proto.Message // A nil body stalls the RPC until its context ends.
	}
	for _, tc := range []struct {
		name  string
		args  map[string]any
		calls []call
	}{
		{name: "list_profiles", calls: []call{{path: profiles}}},
		{name: "create_session", args: map[string]any{"profile": "linux"}, calls: []call{{path: profiles}}},
		{name: "list_sessions", calls: []call{{path: sessions}}},
		{name: "get_session", args: map[string]any{"session_id": "test"}, calls: []call{{path: sandrunv1connect.DevSessionServiceGetDevSessionProcedure}}},
		{name: "delete_session", args: map[string]any{"session_id": "test"}, calls: []call{{path: sandrunv1connect.DevSessionServiceDeleteDevSessionProcedure}}},
		{name: "list_profiles", calls: []call{{profiles, &sandrunv1.ListDevSessionProfilesResponse{NextPageToken: "next"}}, {path: profiles}}},
		{name: "list_sessions", calls: []call{{sessions, &sandrunv1.ListDevSessionsResponse{NextPageToken: "next"}}, {path: sessions}}},
		{name: "create_session", args: map[string]any{"profile": "linux"}, calls: []call{
			{profiles, &sandrunv1.ListDevSessionProfilesResponse{NextPageToken: "next"}},
			{profiles, &sandrunv1.ListDevSessionProfilesResponse{Profiles: []*sandrunv1.DevSessionProfile{{Name: "linux", RunnerProfileId: "test-profile"}}}},
			{path: sandrunv1connect.DevSessionServiceCreateDevSessionProcedure},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var seen atomic.Int32
			var toolDeadline time.Time
			httpClient := &http.Client{Transport: toolDeadlineTransport(func(r *http.Request) (*http.Response, error) {
				i := int(seen.Add(1)) - 1
				if i >= len(tc.calls) {
					return nil, errors.New("unexpected RPC")
				}
				want := tc.calls[i]
				if r.URL.Path != want.path {
					t.Errorf("RPC %d path = %q, want %q", i, r.URL.Path, want.path)
				}
				deadline, ok := r.Context().Deadline()
				if !ok || time.Until(deadline) > budget {
					t.Errorf("RPC %d deadline = %v, want a deadline within %v", i, deadline, budget)
				}
				if i == 0 {
					toolDeadline = deadline
				} else if !deadline.Equal(toolDeadline) {
					t.Errorf("RPC %d deadline = %v, want the first RPC's deadline %v", i, deadline, toolDeadline)
				}
				if want.body == nil {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				body, err := proto.Marshal(want.body)
				if err != nil {
					return nil, err
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/proto"}},
					Body:       io.NopCloser(bytes.NewReader(body)),
				}, nil
			})}
			client := func(context.Context) (*sandrun.Client, error) {
				return sandrun.New(sandrun.Options{BaseURL: "http://sandrun.test", APIKey: "test-key", HTTPClient: httpClient})
			}
			h := newHarness(t, Config{maxWait: budget, Client: client})
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			result, err := h.session.CallTool(ctx, &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
			if err != nil {
				t.Fatal(err)
			}
			if !result.IsError || len(result.Content) != 1 {
				t.Fatalf("tool result = %+v, want one error message", result)
			}
			if message, ok := result.Content[0].(*mcp.TextContent); !ok || !strings.HasPrefix(message.Text, "deadline_exceeded:") {
				t.Errorf("tool error = %v, want deadline_exceeded", result.Content[0])
			}
			if got := int(seen.Load()); got != len(tc.calls) {
				t.Errorf("RPCs = %d, want %d", got, len(tc.calls))
			}
		})
	}
}

func TestSessionToolDeadlineDuringClientSetup(t *testing.T) {
	const watchdog = 2 * time.Second
	type outcome struct {
		err        error
		contextErr error
	}
	for _, tc := range []struct {
		name       string
		newContext func(context.Context) (context.Context, context.CancelFunc)
		contextErr error
		code       connect.Code
	}{
		{
			name: "earlier caller deadline",
			newContext: func(parent context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(parent, 500*time.Millisecond)
			},
			contextErr: context.DeadlineExceeded,
			code:       connect.CodeDeadlineExceeded,
		},
		{
			name:       "caller cancellation",
			newContext: context.WithCancel,
			contextErr: context.Canceled,
			code:       connect.CodeCanceled,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
			releaseClient := sync.OnceFunc(func() { close(release) })
			var setupContextErr error
			s := New(Config{maxWait: 3 * time.Second, Client: func(ctx context.Context) (*sandrun.Client, error) {
				defer close(finished)
				setupContextErr = ctx.Err()
				close(entered)
				<-release // Simulate a local file read that ignores cancellation.
				return nil, ctx.Err()
			}})
			t.Cleanup(s.Close)
			ctx, cancel := tc.newContext(t.Context())
			defer cancel()
			returned := make(chan outcome, 1)
			t.Cleanup(func() {
				releaseClient()
				timer := time.NewTimer(watchdog)
				defer timer.Stop()
				select {
				case <-returned:
				case <-timer.C:
					t.Error("get_session did not exit after client setup was released")
					return
				}
				select {
				case <-entered:
					select {
					case <-finished:
					case <-timer.C:
						t.Error("client setup did not exit after release")
					}
				default:
				}
			})
			go func() {
				defer close(returned)
				_, _, err := withToolDeadline(s.cfg.maxWait, s.getSession)(ctx, nil, sessionArgs{SessionID: "test"})
				returned <- outcome{err: err, contextErr: ctx.Err()}
			}()
			select {
			case <-entered:
				if setupContextErr != nil {
					t.Fatalf("client setup started after caller termination: %v", setupContextErr)
				}
			case <-time.After(watchdog):
				t.Fatal("get_session did not enter client setup")
			}
			if tc.contextErr == context.Canceled {
				cancel()
			}
			// Keep setup blocked until the response has been checked.
			select {
			case got := <-returned:
				if got.err == nil || !strings.HasPrefix(got.err.Error(), tc.code.String()+":") || got.contextErr != tc.contextErr {
					t.Errorf("get_session = %v, caller context = %v, want %s and %v", got.err, got.contextErr, tc.code, tc.contextErr)
				}
			case <-time.After(watchdog):
				t.Fatal("get_session did not return while client setup was blocked")
			}
			releaseClient()
		})
	}
}

func TestOperationToolDeadlineDuringClientSetup(t *testing.T) {
	tests := []struct {
		name string
		args map[string]any
	}{
		{name: "exec", args: map[string]any{"session_id": "test-session", "command": []string{"echo", "late"}}},
		{name: "exec_output", args: map[string]any{"session_id": "test-session", "exec_id": "test-exec", "stdout_offset": 0, "stderr_offset": 0}},
		{name: "sync", args: map[string]any{"session_id": "test-session"}},
		{name: "download", args: map[string]any{"session_id": "test-session", "guest_path": "/file", "local_path": filepath.Join(t.TempDir(), "file")}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			entered, release, setupFinished := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var once sync.Once
			releaseSetup := sync.OnceFunc(func() { close(release) })
			var rpcCalls atomic.Int32
			var h *harness
			client := func(context.Context) (*sandrun.Client, error) {
				once.Do(func() { close(entered) })
				<-release // Simulate a credential read that ignores cancellation.
				defer close(setupFinished)
				return sandrun.New(sandrun.Options{
					BaseURL: h.srv.URL, APIKey: h.srv.APIKey,
					HTTPClient: &http.Client{Transport: toolDeadlineTransport(func(req *http.Request) (*http.Response, error) {
						rpcCalls.Add(1)
						return http.DefaultTransport.RoundTrip(req)
					})},
				})
			}
			h = newHarness(t, Config{maxWait: 150 * time.Millisecond, Client: client})
			defer releaseSetup()
			type callResult struct {
				text  string
				isErr bool
			}
			returned := make(chan callResult, 1)
			go func() {
				text, isErr := h.callContext(t.Context(), tc.name, tc.args, nil)
				returned <- callResult{text: text, isErr: isErr}
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("client setup did not start")
			}
			select {
			case got := <-returned:
				if !got.isErr || !strings.HasPrefix(got.text, "deadline_exceeded:") {
					t.Fatalf("%s during setup = %q, error %v; want deadline_exceeded", tc.name, got.text, got.isErr)
				}
			case <-time.After(time.Second):
				t.Fatalf("%s waited for blocked client setup", tc.name)
			}
			releaseSetup()
			select {
			case <-setupFinished:
			case <-time.After(time.Second):
				t.Fatal("client setup did not finish after release")
			}
			// The factory returns before its handler checks the context and
			// can dispatch, so join the handler and any transfer worker
			// before the checks. They fail only on work that the handler
			// admitted after it observed the released factory.
			if !h.server.settle(time.Second) {
				t.Fatalf("the %s handler or its transfer worker did not settle after the client setup was released", tc.name)
			}
			if late := h.server.lateWork(&rpcCalls); len(late) != 0 {
				t.Errorf("%s admitted work after the tool deadline: %s", tc.name, strings.Join(late, "; "))
			}
		})
	}
}

// settle waits up to timeout for every tool handler, including handlers that
// outlive their tool deadline, and every transfer worker to return.
func (s *Server) settle(timeout time.Duration) bool {
	settled := make(chan struct{})
	go func() {
		s.handlers.Wait()
		s.transferWorkers.Wait()
		close(settled)
	}()
	select {
	case <-settled:
		return true
	case <-time.After(timeout):
		return false
	}
}

// lateWork reports work that a settled server admitted: SDK requests that
// reached the transport and transfers in the registry.
func (s *Server) lateWork(rpcCalls *atomic.Int32) []string {
	var late []string
	if n := rpcCalls.Load(); n != 0 {
		late = append(late, fmt.Sprintf("%d RPCs", n))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := len(s.transfers); n != 0 {
		late = append(late, fmt.Sprintf("%d registered transfers", n))
	}
	return late
}

// TestLateWorkDetection is the negative control of
// TestOperationToolDeadlineDuringClientSetup: the settle and lateWork checks
// must report a late dispatch and a late transfer admission, including the
// asynchronous transfer worker that a handler leaves behind.
func TestLateWorkDetection(t *testing.T) {
	s := New(Config{})
	t.Cleanup(s.Close)
	var rpcCalls atomic.Int32
	if !s.settle(time.Second) || len(s.lateWork(&rpcCalls)) != 0 {
		t.Fatalf("an idle server reports late work: %v", s.lateWork(&rpcCalls))
	}

	// A late dispatch counts as an RPC.
	rpcCalls.Add(1)
	if late := s.lateWork(&rpcCalls); len(late) != 1 || !strings.Contains(late[0], "RPCs") {
		t.Errorf("late dispatch = %v, want one RPC finding", late)
	}
	rpcCalls.Store(0)

	// A late transfer admission is visible in the registry, and settle
	// waits for its worker instead of returning early.
	release := make(chan struct{})
	started := make(chan struct{})
	if _, err := s.startTransfer("sync", func(context.Context, *transfer) {
		close(started)
		<-release
	}); err != nil {
		t.Fatal(err)
	}
	<-started
	if s.settle(50 * time.Millisecond) {
		t.Error("settle returned while a transfer worker was running")
	}
	close(release)
	if !s.settle(time.Second) {
		t.Fatal("settle did not return after the transfer worker ended")
	}
	if late := s.lateWork(&rpcCalls); len(late) != 1 || !strings.Contains(late[0], "transfers") {
		t.Errorf("late transfer = %v, want one transfer finding", late)
	}
}

func TestWaitSessionDeadline(t *testing.T) {
	for _, tc := range []struct {
		name          string
		waitSeconds   *int
		callerTimeout time.Duration
	}{
		{name: "default wait"},
		{name: "positive wait", waitSeconds: new(1)},
		{name: "zero wait", waitSeconds: new(0)},
		{name: "zero wait with earlier caller deadline", waitSeconds: new(0), callerTimeout: 200 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			handler := connect.NewUnaryHandler(sandrunv1connect.DevSessionServiceGetDevSessionProcedure,
				func(ctx context.Context, _ *connect.Request[sandrunv1.GetDevSessionRequest]) (*connect.Response[sandrunv1.GetDevSessionResponse], error) {
					if calls.Add(1) != 1 {
						return nil, connect.NewError(connect.CodeInternal, errors.New("unexpected second lookup"))
					}
					<-ctx.Done()
					return nil, ctx.Err()
				})
			upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.callerTimeout > 0 {
					timeout := r.Header.Get("Connect-Timeout-Ms")
					ms, err := strconv.ParseInt(timeout, 10, 64)
					if err != nil || ms <= 0 || ms > tc.callerTimeout.Milliseconds() {
						t.Errorf("GetDevSession timeout = %q ms, want at most %v", timeout, tc.callerTimeout)
					}
				}
				// Stall until the client cancels the request.
				r.Header.Del("Connect-Timeout-Ms")
				handler.ServeHTTP(w, r)
			}))
			upstream.Config.Protocols = new(http.Protocols)
			upstream.Config.Protocols.SetUnencryptedHTTP2(true)
			upstream.Start()
			t.Cleanup(upstream.Close)
			h := newHarness(t, Config{maxWait: 500 * time.Millisecond, Client: func(context.Context) (*sandrun.Client, error) {
				return sandrun.New(sandrun.Options{BaseURL: upstream.URL, APIKey: "test-key"})
			}})
			if tc.callerTimeout > 0 {
				ctx, cancel := context.WithTimeout(t.Context(), tc.callerTimeout)
				defer cancel()
				_, _, err := h.server.waitSession(ctx, nil, waitSessionArgs{
					SessionID: "test-session", WaitSeconds: tc.waitSeconds,
				})
				if err == nil || !strings.HasPrefix(err.Error(), "deadline_exceeded:") || ctx.Err() != context.DeadlineExceeded {
					t.Errorf("wait_session = %v, caller context = %v", err, ctx.Err())
				}
			} else {
				// The outer MCP context stays live past the tool deadline.
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				args := map[string]any{"session_id": "test-session"}
				if tc.waitSeconds != nil {
					args["wait_seconds"] = *tc.waitSeconds
				}
				result, err := h.session.CallTool(ctx, &mcp.CallToolParams{Name: "wait_session", Arguments: args})
				if err != nil {
					t.Fatal(err)
				}
				var message string
				if len(result.Content) > 0 {
					if content, ok := result.Content[0].(*mcp.TextContent); ok {
						message = content.Text
					}
				}
				if !result.IsError || !strings.HasPrefix(message, "deadline_exceeded:") {
					t.Errorf("wait_session = %q (isError %v), want deadline_exceeded tool error", message, result.IsError)
				}
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("GetDevSession calls = %d, want 1", got)
			}
		})
	}
}

func TestWaitSessionDeadlineDuringClientSetup(t *testing.T) {
	t.Parallel()
	const cap = 2 * time.Second
	for _, tc := range []struct {
		name         string
		waitSeconds  *int
		callerEndsAt time.Duration
		cancelCaller bool
		code         connect.Code
	}{
		{name: "default wait", code: connect.CodeDeadlineExceeded},
		{name: "positive wait", waitSeconds: new(1), code: connect.CodeDeadlineExceeded},
		{name: "zero wait", waitSeconds: new(0), code: connect.CodeDeadlineExceeded},
		{name: "earlier caller deadline", waitSeconds: new(0), callerEndsAt: 500 * time.Millisecond, code: connect.CodeDeadlineExceeded},
		{name: "caller cancellation", waitSeconds: new(1), cancelCaller: true, code: connect.CodeCanceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				c := waitSessionTestClient(t, func(*http.Request) (*http.Response, error) {
					calls++
					return waitSessionResponse("retry", sandrunv1.RequestState_REQUEST_STATE_RUNNING)
				})
				entered, release := make(chan struct{}), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(release) })
				defer unblock()
				blockSetup := sync.OnceFunc(func() {
					close(entered)
					<-release // Simulate a credential read that ignores cancellation.
				})
				s := New(Config{maxWait: cap, Client: func(context.Context) (*sandrun.Client, error) {
					blockSetup()
					return c, nil
				}})
				defer s.Close()

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.callerEndsAt > 0 {
					var cancelDeadline context.CancelFunc
					ctx, cancelDeadline = context.WithTimeout(ctx, tc.callerEndsAt)
					defer cancelDeadline()
				}
				returned := make(chan error, 1)
				go func() {
					_, _, err := s.waitSession(ctx, nil, waitSessionArgs{SessionID: "expired", WaitSeconds: tc.waitSeconds})
					returned <- err
				}()
				synctest.Wait()
				select {
				case <-entered:
				default:
					t.Fatal("wait_session did not enter client setup")
				}

				switch {
				case tc.cancelCaller:
					cancel()
				case tc.callerEndsAt > 0:
					time.Sleep(tc.callerEndsAt)
				case tc.waitSeconds != nil && *tc.waitSeconds > 0:
					time.Sleep(time.Duration(*tc.waitSeconds) * time.Second)
				default:
					time.Sleep(cap)
				}
				synctest.Wait()
				select {
				case err := <-returned:
					if err == nil || !strings.HasPrefix(err.Error(), tc.code.String()+":") {
						t.Errorf("wait_session error = %v, want %s", err, tc.code)
					}
				default:
					t.Fatal("wait_session did not return while client setup was blocked")
				}

				unblock()
				synctest.Wait()
				if calls != 0 {
					t.Fatalf("expired wait sent %d lookups", calls)
				}
				_, got, err := s.waitSession(t.Context(), nil, waitSessionArgs{SessionID: "retry", WaitSeconds: new(0)})
				if err != nil || got.Session.SessionID != "retry" || calls != 1 {
					t.Errorf("retry = %+v, %v, with %d lookups, want the live session and one lookup", got, err, calls)
				}
			})
		})
	}
}

func TestWaitSessionSharesSetupAndLookupDeadline(t *testing.T) {
	t.Parallel()
	const (
		toolCap   = 5 * time.Second
		setupTime = time.Second
	)
	for _, tc := range []struct {
		name        string
		waitSeconds *int
		callerLimit time.Duration
		state       sandrunv1.RequestState
		wantState   string
		wantCalls   int
		wantElapsed time.Duration
	}{
		{name: "default wait retains queued state", state: sandrunv1.RequestState_REQUEST_STATE_QUEUED, wantState: "queued", wantCalls: 2, wantElapsed: toolCap},
		{name: "positive wait retains starting state", waitSeconds: new(4), state: sandrunv1.RequestState_REQUEST_STATE_STARTING, wantState: "starting", wantCalls: 2, wantElapsed: 4 * time.Second},
		{name: "earlier caller deadline returns error after queued state", callerLimit: 4 * time.Second, state: sandrunv1.RequestState_REQUEST_STATE_QUEUED, wantCalls: 2, wantElapsed: 4 * time.Second},
		{name: "zero wait makes one lookup", waitSeconds: new(0), state: sandrunv1.RequestState_REQUEST_STATE_QUEUED, wantState: "queued", wantCalls: 1, wantElapsed: setupTime},
		{name: "running returns immediately", state: sandrunv1.RequestState_REQUEST_STATE_RUNNING, wantState: "running", wantCalls: 1, wantElapsed: setupTime},
		{name: "terminal returns immediately", state: sandrunv1.RequestState_REQUEST_STATE_FAILED, wantState: "failed", wantCalls: 1, wantElapsed: setupTime},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				budget := toolCap
				if tc.waitSeconds != nil && *tc.waitSeconds > 0 {
					budget = time.Duration(*tc.waitSeconds) * time.Second
				}
				ctx := t.Context()
				if tc.callerLimit > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.callerLimit)
					defer cancel()
					budget = min(budget, tc.callerLimit)
				}
				deadline := start.Add(budget)
				calls := 0
				c := waitSessionTestClient(t, func(r *http.Request) (*http.Response, error) {
					if got, ok := r.Context().Deadline(); !ok || !got.Equal(deadline) {
						t.Errorf("lookup deadline = %v (set %t), want %v", got, ok, deadline)
					}
					calls++
					if calls == 1 {
						return waitSessionResponse("test", tc.state)
					}
					<-r.Context().Done()
					return nil, r.Context().Err()
				})
				s := New(Config{maxWait: toolCap, Client: func(ctx context.Context) (*sandrun.Client, error) {
					if got, ok := ctx.Deadline(); !ok || !got.Equal(deadline) {
						t.Errorf("setup deadline = %v (set %t), want %v", got, ok, deadline)
					}
					time.Sleep(setupTime)
					return c, nil
				}})
				defer s.Close()

				_, got, err := s.waitSession(ctx, nil, waitSessionArgs{SessionID: "test", WaitSeconds: tc.waitSeconds})
				if tc.callerLimit > 0 {
					if err == nil || !strings.HasPrefix(err.Error(), "deadline_exceeded:") || got.Session.SessionID != "" {
						t.Errorf("wait_session = %+v, %v, want a caller deadline error", got, err)
					}
				} else if err != nil || got.Session.State != tc.wantState {
					t.Errorf("wait_session = %+v, %v, want %q state", got, err, tc.wantState)
				}
				if elapsed := time.Since(start); elapsed != tc.wantElapsed || calls != tc.wantCalls {
					t.Errorf("wait_session used %v and %d lookups, want %v and %d lookups", elapsed, calls, tc.wantElapsed, tc.wantCalls)
				}
			})
		})
	}
}

func TestWaitSessionDiscardsLookupFinishedAfterContextEnds(t *testing.T) {
	t.Parallel()
	const toolCap = 5 * time.Second
	for _, tc := range []struct {
		name        string
		waitSeconds *int
		cancel      bool
		code        connect.Code // zero value means success is expected
	}{
		{name: "zero wait success after deadline", waitSeconds: new(0), code: connect.CodeDeadlineExceeded},
		{name: "zero wait success after cancellation", waitSeconds: new(0), cancel: true, code: connect.CodeCanceled},
		{name: "zero wait on-time success", waitSeconds: new(0)},
		{name: "positive wait on-time success", waitSeconds: new(1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				// The context ends while the decoded response body closes, after the HTTP and
				// Connect layers have run their own context checks, so only waitSession can
				// discard the late success.
				c := waitSessionTestClient(t, func(*http.Request) (*http.Response, error) {
					res, err := waitSessionResponse("late", sandrunv1.RequestState_REQUEST_STATE_RUNNING)
					if err != nil {
						return nil, err
					}
					res.Body = closeHookBody{ReadCloser: res.Body, onClose: func() {
						switch {
						case tc.cancel:
							cancel()
						case tc.code != 0:
							time.Sleep(toolCap + time.Second)
						}
					}}
					return res, nil
				})
				s := New(Config{maxWait: toolCap, Client: func(context.Context) (*sandrun.Client, error) { return c, nil }})
				defer s.Close()

				_, got, err := s.waitSession(ctx, nil, waitSessionArgs{SessionID: "late", WaitSeconds: tc.waitSeconds})
				if tc.code == 0 {
					if err != nil || got.Session.SessionID != "late" {
						t.Errorf("wait_session = %+v, %v, want the live session", got, err)
					}
					return
				}
				if err == nil || !strings.HasPrefix(err.Error(), tc.code.String()+":") || got.Session.SessionID != "" {
					t.Errorf("wait_session = %+v, %v, want a %s error and no session", got, err, tc.code)
				}
			})
		})
	}
}

// TestWaitSessionRejectsLookupHandledAtDeadline covers a lookup that is
// handled at or after the effective deadline while the context timer has not
// run yet, so ctx.Err() is still nil. The caller's lateClockContext deadline
// is earlier than the tool wait, so no local timer exists for it.
func TestWaitSessionRejectsLookupHandledAtDeadline(t *testing.T) {
	t.Parallel()
	const (
		toolCap       = 5 * time.Second
		callerLimit   = time.Second
		peerErrorCode = connect.CodeInternal
	)
	for _, tc := range []struct {
		name        string
		waitSeconds *int
		handleAfter time.Duration // time the transport takes to answer
		fail        bool          // the transport answers with a peer error
		wantCode    connect.Code  // zero value means the live session is expected
	}{
		{name: "zero wait success before the deadline", waitSeconds: new(0), handleAfter: callerLimit - time.Nanosecond},
		{name: "zero wait success at the deadline", waitSeconds: new(0), handleAfter: callerLimit, wantCode: connect.CodeDeadlineExceeded},
		{name: "zero wait success after the deadline", waitSeconds: new(0), handleAfter: callerLimit + time.Nanosecond, wantCode: connect.CodeDeadlineExceeded},
		{name: "zero wait peer error before the deadline", waitSeconds: new(0), handleAfter: callerLimit - time.Nanosecond, fail: true, wantCode: peerErrorCode},
		{name: "zero wait peer error at the deadline", waitSeconds: new(0), handleAfter: callerLimit, fail: true, wantCode: connect.CodeDeadlineExceeded},
		{name: "positive wait first reply at the deadline", waitSeconds: new(1), handleAfter: callerLimit, wantCode: connect.CodeDeadlineExceeded},
		{name: "positive wait first reply before the deadline", waitSeconds: new(1), handleAfter: callerLimit - time.Nanosecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := lateClockContext{Context: t.Context(), deadline: time.Now().Add(callerLimit)}
				c := waitSessionTestClient(t, func(*http.Request) (*http.Response, error) {
					time.Sleep(tc.handleAfter)
					if tc.fail {
						return waitSessionErrorResponse(peerErrorCode)
					}
					// A RUNNING session ends a positive wait at once, so an accepted
					// on-time reply is the only way for the session to be returned.
					return waitSessionResponse("late", sandrunv1.RequestState_REQUEST_STATE_RUNNING)
				})
				s := New(Config{maxWait: toolCap, Client: func(context.Context) (*sandrun.Client, error) { return c, nil }})
				defer s.Close()

				_, got, err := s.waitSession(ctx, nil, waitSessionArgs{SessionID: "late", WaitSeconds: tc.waitSeconds})
				if tc.wantCode == 0 {
					if err != nil || got.Session.SessionID != "late" {
						t.Errorf("wait_session = %+v, %v, want the live session", got, err)
					}
					return
				}
				if err == nil || !strings.HasPrefix(err.Error(), tc.wantCode.String()+":") || got.Session.SessionID != "" {
					t.Errorf("wait_session = %+v, %v, want a %s error and no session", got, err, tc.wantCode)
				}
			})
		})
	}
}

// TestWaitSessionPeerDeadlineKeepsLastState covers the end of a positive
// wait_session wait when the peer, not the local timer, reports the deadline.
// Connect advertises the remaining time as whole milliseconds, rounded down,
// so the peer's deadline can come up to peerDeadlineSlack before the tool's.
func TestWaitSessionPeerDeadlineKeepsLastState(t *testing.T) {
	t.Parallel()
	const (
		// The default wait. Lookup 1 answers at once and lookup 2 starts after
		// the 2 s poll interval, with 500.5 ms left (advertised as 500 ms).
		toolCap      = 2*time.Second + 500*time.Millisecond + 500*time.Microsecond
		pollInterval = 2 * time.Second
	)
	for _, tc := range []struct {
		name        string
		callerLimit time.Duration // zero means no caller deadline
		lookup2     func(r *http.Request) (*http.Response, error)
		wantState   string // empty means an error is expected
		wantCode    connect.Code
	}{
		{
			name: "peer deadline within the rounding slack",
			lookup2: func(r *http.Request) (*http.Response, error) {
				if got := r.Header.Get("Connect-Timeout-Ms"); got != "500" {
					t.Errorf("Connect-Timeout-Ms = %q, want 500", got)
				}
				time.Sleep(500 * time.Millisecond)
				return waitSessionErrorResponse(connect.CodeDeadlineExceeded)
			},
			wantState: "queued",
		},
		{
			name: "ordinary local deadline",
			lookup2: func(r *http.Request) (*http.Response, error) {
				<-r.Context().Done()
				return nil, r.Context().Err()
			},
			wantState: "queued",
		},
		{
			name: "peer deadline well before the budget",
			lookup2: func(*http.Request) (*http.Response, error) {
				time.Sleep(100 * time.Millisecond)
				return waitSessionErrorResponse(connect.CodeDeadlineExceeded)
			},
			wantCode: connect.CodeDeadlineExceeded,
		},
		{
			name: "unrelated peer error within the rounding slack",
			lookup2: func(*http.Request) (*http.Response, error) {
				time.Sleep(500 * time.Millisecond)
				return waitSessionErrorResponse(connect.CodeInternal)
			},
			wantCode: connect.CodeInternal,
		},
		{
			// The caller's deadline is 0.5 ms before the tool deadline, so the peer
			// reports it inside the same rounding window.
			name:        "earlier caller deadline within the rounding slack",
			callerLimit: toolCap - 500*time.Microsecond,
			lookup2: func(*http.Request) (*http.Response, error) {
				time.Sleep(500*time.Millisecond - 500*time.Microsecond)
				return waitSessionErrorResponse(connect.CodeDeadlineExceeded)
			},
			wantCode: connect.CodeDeadlineExceeded,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				if tc.callerLimit > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.callerLimit)
					defer cancel()
				}
				start := time.Now()
				calls := 0
				c := waitSessionTestClient(t, func(r *http.Request) (*http.Response, error) {
					calls++
					if calls == 1 {
						return waitSessionResponse("test", sandrunv1.RequestState_REQUEST_STATE_QUEUED)
					}
					if got := time.Since(start); got != pollInterval {
						t.Errorf("lookup %d started at %v, want %v", calls, got, pollInterval)
					}
					return tc.lookup2(r)
				})
				s := New(Config{maxWait: toolCap, Client: func(context.Context) (*sandrun.Client, error) { return c, nil }})
				defer s.Close()

				_, got, err := s.waitSession(ctx, nil, waitSessionArgs{SessionID: "test"})
				if tc.wantState != "" {
					if err != nil || got.Session.State != tc.wantState {
						t.Errorf("wait_session = %+v, %v, want the %q state", got, err, tc.wantState)
					}
					return
				}
				if err == nil || !strings.HasPrefix(err.Error(), tc.wantCode.String()+":") || got.Session.SessionID != "" {
					t.Errorf("wait_session = %+v, %v, want a %s error and no session", got, err, tc.wantCode)
				}
			})
		})
	}
}

// lateClockContext is a live context whose deadline has passed, as when a
// lookup finishes after the deadline but before the context's timer runs.
type lateClockContext struct {
	context.Context
	deadline time.Time
}

func (c lateClockContext) Deadline() (time.Time, bool) { return c.deadline, true }

func TestWaitDeadlineReached(t *testing.T) {
	t.Parallel()
	peerTimeout := connect.NewWireError(connect.CodeDeadlineExceeded, errors.New("deadline"))
	for _, tc := range []struct {
		name     string
		ctx      func(t *testing.T, deadline time.Time) context.Context
		deadline time.Time
		err      error
		want     bool
	}{
		{
			name:     "absolute deadline passed and local timer not yet fired",
			deadline: time.Now().Add(-time.Millisecond),
			ctx: func(t *testing.T, deadline time.Time) context.Context {
				return lateClockContext{Context: t.Context(), deadline: deadline}
			},
			err:  context.DeadlineExceeded,
			want: true,
		},
		{
			name:     "peer deadline just before the local deadline",
			deadline: time.Now().Add(peerDeadlineSlack / 2),
			ctx: func(t *testing.T, deadline time.Time) context.Context {
				return lateClockContext{Context: t.Context(), deadline: deadline}
			},
			err:  peerTimeout,
			want: true,
		},
		{
			name:     "peer deadline well before the local deadline",
			deadline: time.Now().Add(time.Minute),
			ctx: func(t *testing.T, deadline time.Time) context.Context {
				return lateClockContext{Context: t.Context(), deadline: deadline}
			},
			err: peerTimeout,
		},
		{
			name:     "earlier caller deadline within the slack",
			deadline: time.Now().Add(peerDeadlineSlack / 2),
			ctx: func(t *testing.T, deadline time.Time) context.Context {
				return lateClockContext{Context: t.Context(), deadline: deadline.Add(-peerDeadlineSlack / 4)}
			},
			err: peerTimeout,
		},
		{
			name:     "unrelated error at the deadline",
			deadline: time.Now().Add(-time.Millisecond),
			ctx: func(t *testing.T, deadline time.Time) context.Context {
				return lateClockContext{Context: t.Context(), deadline: deadline}
			},
			err: connect.NewWireError(connect.CodeInternal, errors.New("internal")),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := waitDeadlineReached(tc.ctx(t, tc.deadline), tc.deadline, tc.err); got != tc.want {
				t.Errorf("waitDeadlineReached = %t, want %t", got, tc.want)
			}
		})
	}
}

func waitSessionErrorResponse(code connect.Code) (*http.Response, error) {
	status := http.StatusInternalServerError
	if code == connect.CodeDeadlineExceeded {
		status = http.StatusRequestTimeout
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"code":"` + code.String() + `","message":"peer"}`)),
	}, nil
}

// closeHookBody runs onClose when the response body closes.
type closeHookBody struct {
	io.ReadCloser
	onClose func()
}

func (b closeHookBody) Close() error {
	err := b.ReadCloser.Close()
	b.onClose()
	return err
}

func waitSessionTestClient(t *testing.T, transport toolDeadlineTransport) *sandrun.Client {
	t.Helper()
	c, err := sandrun.New(sandrun.Options{BaseURL: "http://sandrun.test", APIKey: "test-key", HTTPClient: &http.Client{Transport: transport}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func waitSessionResponse(id string, state sandrunv1.RequestState) (*http.Response, error) {
	body, err := proto.Marshal(&sandrunv1.GetDevSessionResponse{DevSession: &sandrunv1.DevSession{DevSessionId: id, State: state}})
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/proto"}},
		Body:       io.NopCloser(bytes.NewReader(body)),
	}, nil
}

func TestExecTimeoutRange(t *testing.T) {
	needPOSIX(t)
	h := newHarness(t, Config{})
	args := map[string]any{"session_id": h.running(), "command": []string{"sh", "-c", "exit 0"}}

	for _, seconds := range []string{"-1", "9223372037", "18446744074", "9223372036.0000000001", "1.0000000000000000001"} {
		args["timeout_seconds"] = json.RawMessage(seconds)
		if text, isErr := h.call("exec", args, nil); !isErr || !strings.HasPrefix(text, "invalid_argument:") || !strings.Contains(text, "timeout_seconds") {
			t.Errorf("timeout_seconds %s = %q, isError = %v", seconds, text, isErr)
		}
		if got := len(h.srv.ExecRequests()); got != 0 {
			t.Fatalf("timeout_seconds %s sent %d exec requests", seconds, got)
		}
	}

	args["timeout_seconds"] = int64(9223372036)
	if text, isErr := h.call("exec", args, nil); isErr {
		t.Fatalf("maximum timeout: %s", text)
	}
	requests := h.srv.ExecRequests()
	if len(requests) != 1 {
		t.Fatalf("got %d exec requests, want 1", len(requests))
	}
	if got := requests[0].GetTimeout().AsDuration(); got != 9223372036*time.Second {
		t.Fatalf("maximum timeout = %v, want 9223372036 seconds", got)
	}

	args["timeout_seconds"] = 0
	if text, isErr := h.call("exec", args, nil); isErr {
		t.Fatalf("zero timeout: %s", text)
	}
	delete(args, "timeout_seconds")
	if text, isErr := h.call("exec", args, nil); isErr {
		t.Fatalf("omitted timeout: %s", text)
	}
	requests = h.srv.ExecRequests()
	if len(requests) != 3 {
		t.Fatalf("got %d exec requests, want 3", len(requests))
	}
	for _, request := range requests[1:] {
		if request.GetTimeout() != nil {
			t.Errorf("zero or omitted timeout sent %v, want absent field", request.GetTimeout())
		}
	}
}

func TestExecWithinAndBeyondWait(t *testing.T) {
	needPOSIX(t)
	h := newHarness(t, Config{})
	id := h.running()

	var r execResult
	text, isErr := h.call("exec", map[string]any{"session_id": id, "command": []string{"sh", "-c", "echo hello; echo oops >&2; exit 4"}}, &r)
	if isErr || r.Running || r.ExitCode == nil || *r.ExitCode != 4 || r.Stdout.Text != "hello\n" || r.Stderr.Text != "oops\n" {
		t.Fatalf("short exec = %q %+v", text, r)
	}
	if r.NextStdoutOffset != 6 || r.Stdout.Omitted != nil {
		t.Fatalf("offsets %+v", r)
	}

	// A command that runs longer than the wait keeps running. The command
	// blocks until the test creates the release file, so the first response
	// is Running no matter how late the handler is scheduled.
	release := filepath.Join(h.ws, "release")
	script := `echo begin; while [ ! -f "$1" ]; do sleep 0.02; done; echo finish`
	text, isErr = h.call("exec", map[string]any{"session_id": id, "command": []string{"sh", "-c", script, "sh", release}, "wait_seconds": 0}, &r)
	if isErr || !r.Running || r.ExecID == "" || r.ExitCode != nil {
		t.Fatalf("long exec = %q %+v", text, r)
	}
	if err := os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var out execResult
	var all strings.Builder
	all.WriteString(r.Stdout.Text)
	so, se := r.NextStdoutOffset, r.NextStderrOffset
	for range 10 {
		text, isErr = h.call("exec_output", map[string]any{"session_id": id, "exec_id": r.ExecID, "stdout_offset": so, "stderr_offset": se, "wait_seconds": 5}, &out)
		if isErr {
			t.Fatalf("exec_output: %s", text)
		}
		all.WriteString(out.Stdout.Text)
		so, se = out.NextStdoutOffset, out.NextStderrOffset
		if !out.Running {
			break
		}
	}
	if out.Running || out.ExitCode == nil || *out.ExitCode != 0 || all.String() != "begin\nfinish\n" {
		t.Fatalf("exec_output end = %+v, output %q", out, all.String())
	}

	// A timeout stops the command.
	if _, isErr := h.call("exec", map[string]any{"session_id": id, "command": []string{"sleep", "10"}, "timeout_seconds": 1}, &r); isErr || !r.TimedOut {
		t.Fatalf("timeout exec = %+v", r)
	}
}

func TestRunWithWaitReturnsBeforeSDKCleanup(t *testing.T) {
	const (
		execID = "test-exec"
		wait   = 20 * time.Millisecond
	)
	tests := []struct {
		name         string
		stdoutOffset int64
		stderrOffset int64
		events       []sandrun.ExecEvent
		want         execResult
	}{
		{name: "unconfirmed"},
		{
			name: "started",
			events: []sandrun.ExecEvent{
				{Kind: sandrun.ExecEventStarted, ExecID: execID},
				{Kind: sandrun.ExecEventStderr, ExecID: execID, Data: []byte("log")},
			},
			want: execResult{
				ExecID: execID, Running: true, NextStderrOffset: 3, Stderr: Output{Text: "log", To: 3},
			},
		},
		{
			name:         "attach output",
			stdoutOffset: 12,
			stderrOffset: 34,
			events:       []sandrun.ExecEvent{{Kind: sandrun.ExecEventStdout, ExecID: execID, Offset: 12, Data: []byte("hi")}},
			want: execResult{
				ExecID: execID, Running: true, NextStdoutOffset: 14, NextStderrOffset: 34,
				Stdout: Output{Text: "hi", From: 12, To: 14}, Stderr: Output{From: 34, To: 34},
			},
		},
		{
			name:         "attach missing range",
			stdoutOffset: 12,
			stderrOffset: 34,
			events: []sandrun.ExecEvent{{
				Kind: sandrun.ExecEventOutputTruncated, ExecID: execID,
				MissingStdout: sandrun.ByteRange{From: 12, To: 16},
			}},
			want: execResult{
				ExecID: execID, Running: true, NextStdoutOffset: 16, NextStderrOffset: 34,
				Stdout: Output{From: 12, To: 16}, Stderr: Output{From: 34, To: 34},
				OutputTruncated: []Truncated{{MissingStdout: &sandrun.ByteRange{From: 12, To: 16}}},
			},
		},
	}
	for _, tc := range tests {
		run := func(t *testing.T) {
			s := New(Config{maxWait: wait})
			defer s.Close()
			col := newCollector(tc.stdoutOffset, tc.stderrOffset)
			if len(tc.want.OutputTruncated) > 0 {
				// Leave room for the collector to append in place after the response.
				col.truncated = make([]Truncated, 0, 2)
			}
			canceled, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
			releaseSDK := sync.OnceFunc(func() { close(release) })
			defer func() {
				releaseSDK()
				<-finished
			}()
			returned := make(chan execOutcome, 1)
			go func() {
				res, err := s.runWithWait(context.Background(), wait, col, func(ctx context.Context) (*sandrun.ExecResult, error) {
					defer close(finished)
					for _, ev := range tc.events {
						_ = col.on(ev)
					}
					<-ctx.Done()
					close(canceled)
					<-release
					_ = col.on(sandrun.ExecEvent{
						Kind: sandrun.ExecEventOutputTruncated, ExecID: execID,
						MissingStderr: sandrun.ByteRange{From: 37, To: 40},
					})
					return nil, ctx.Err()
				})
				returned <- execOutcome{res, err}
			}()
			<-canceled
			var o execOutcome
			select {
			case o = <-returned:
			case <-time.After(100 * time.Millisecond):
				t.Fatal("tool still waiting while SDK cleanup is blocked")
			}
			if len(tc.events) == 0 {
				if o.res != nil || !errors.Is(o.err, errExecUnconfirmed) {
					t.Fatalf("unconfirmed call returned %+v, %v", o.res, o.err)
				}
				return
			}
			if o.res != nil || o.err != nil {
				t.Fatalf("confirmed call returned %+v, %v", o.res, o.err)
			}
			got := col.result(execID, o.res)
			releaseSDK()
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("result = %+v, want %+v", got, tc.want)
			}
			<-finished
			if len(got.OutputTruncated) > 0 && &got.OutputTruncated[0] == &col.truncated[0] {
				t.Error("response shares its truncation slice with the collector")
			}
		}
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, run)
		})
	}
}

// TestRunWithWaitStopsOnCallerCancellation cancels the caller while
// runWithWait is blocked in a known phase. synctest.Wait returns only when the
// goroutine is durably blocked in that phase's select, so the "during grace"
// case cannot take the initial-wait path that a wait of 0 would otherwise
// allow when the timer and the canceled context are both ready.
func TestRunWithWaitStopsOnCallerCancellation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		wait time.Duration
	}{
		{name: "during wait", wait: MaxWait},
		{name: "during grace", wait: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := New(Config{})
				defer s.Close()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				started, release := make(chan struct{}), make(chan struct{})
				defer close(release)
				returned := make(chan error, 1)
				start := time.Now()
				go func() {
					_, err := s.runWithWait(ctx, tc.wait, newCollector(0, 0), func(ctx context.Context) (*sandrun.ExecResult, error) {
						close(started)
						<-release
						return nil, ctx.Err()
					})
					returned <- err
				}()
				<-started
				// The runWithWait goroutine is now durably blocked in the select
				// of the phase under test with its virtual timer pending.
				synctest.Wait()
				cancel()
				err := <-returned
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled caller received %v", err)
				}
				if elapsed := time.Since(start); elapsed != 0 {
					t.Fatalf("canceled caller returned after %v of virtual time, want 0 (confirmation grace %v)", elapsed, confirmationGrace)
				}
			})
		})
	}
}

func TestRunWithWaitUsesRemainingAbsoluteBudget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const (
			cap          = 800 * time.Millisecond
			setupElapsed = 600 * time.Millisecond
		)
		s := New(Config{maxWait: cap})
		defer s.Close()
		ctx, cancel := context.WithTimeout(t.Context(), cap)
		defer cancel()

		// Model client initialization consuming most of the absolute budget.
		time.Sleep(setupElapsed)
		remaining := remainingWait(ctx, MaxWait)
		if want := cap - setupElapsed - responseMargin; remaining != want {
			t.Fatalf("remaining wait = %v, want %v", remaining, want)
		}
		start := time.Now()
		_, err := s.runWithWait(ctx, 0, newCollector(0, 0), func(ctx context.Context) (*sandrun.ExecResult, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		if !errors.Is(err, errExecUnconfirmed) {
			t.Fatalf("unconfirmed exec result = %v, want exec confirmation deadline", err)
		}
		if elapsed := time.Since(start); elapsed != remaining {
			t.Fatalf("confirmation grace took %v, want remaining budget %v", elapsed, remaining)
		}
	})
}

// TestRunWithWaitAfterToolDeadline models a slow runner: the tool deadline
// expires before runWithWait sees the end of its own wait, and the stream
// fails because of that deadline. Each select order must give the outcome
// of an expired wait, not the deadline error of the stream.
func TestRunWithWaitAfterToolDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		confirmed bool
		streamErr func(error) error
		want      error
	}{
		{
			name:      "blocked token source",
			streamErr: func(err error) error { return fmt.Errorf("sandrun: token source: %w", err) },
			want:      errExecUnconfirmed,
		},
		{
			name:      "stream deadline before the start event",
			streamErr: func(err error) error { return connect.NewError(connect.CodeDeadlineExceeded, err) },
			want:      errExecUnconfirmed,
		},
		{
			name:      "stream deadline after the start event",
			confirmed: true,
			streamErr: func(err error) error { return connect.NewError(connect.CodeDeadlineExceeded, err) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := New(Config{maxWait: time.Second})
			t.Cleanup(s.Close)
			// The select order is random, so repeat the call.
			for range 200 {
				ctx, cancel := context.WithDeadlineCause(t.Context(), time.Now().Add(-time.Millisecond), errToolDeadline)
				col := newCollector(0, 0)
				if tc.confirmed {
					_ = col.on(sandrun.ExecEvent{Kind: sandrun.ExecEventStarted, ExecID: "test-exec"})
				}
				res, err := s.runWithWait(ctx, 0, col, func(sctx context.Context) (*sandrun.ExecResult, error) {
					<-sctx.Done()
					return nil, tc.streamErr(sctx.Err())
				})
				cancel()
				if res != nil || !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
					t.Fatalf("runWithWait after the tool deadline = %v, %v; want nil, %v", res, err, tc.want)
				}
			}
		})
	}
}

// TestRunWithWaitPeerDeadline checks which deadline the peer's error
// represents. Connect rounds down to whole milliseconds. The peer can
// return its error before the local timer fires.
func TestRunWithWaitPeerDeadline(t *testing.T) {
	t.Parallel()
	peerErr := &sandrun.ExecStreamError{
		ExecID: "test-exec",
		Err:    connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded),
	}
	for _, tc := range []struct {
		name        string
		confirmed   bool
		early       time.Duration
		callerEarly time.Duration
		want        error
	}{
		{name: "unconfirmed", early: time.Millisecond, want: errExecUnconfirmed},
		{name: "unconfirmed less than a millisecond early", early: 100 * time.Microsecond, want: errExecUnconfirmed},
		{name: "confirmed", confirmed: true, early: time.Millisecond},
		{name: "early upstream", early: 2 * time.Millisecond, want: peerErr},
		{name: "earlier caller deadline", early: 600*time.Millisecond + 500*time.Microsecond, callerEarly: 600 * time.Millisecond, want: peerErr},
		{name: "nearby caller deadline", confirmed: true, early: 300 * time.Microsecond, callerEarly: 200 * time.Microsecond, want: peerErr},
		{name: "expired caller deadline", confirmed: true, callerEarly: 200 * time.Microsecond, want: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				const cap = 800 * time.Millisecond
				s := New(Config{maxWait: cap})
				defer s.Close()
				ctx := t.Context()
				if tc.callerEarly > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, cap-tc.callerEarly)
					defer cancel()
				}
				col := newCollector(0, 0)
				if tc.confirmed {
					_ = col.on(sandrun.ExecEvent{Kind: sandrun.ExecEventStarted, ExecID: "test-exec"})
				}
				handler := func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, *sandrun.ExecResult, error) {
					handOffToolDeadline(ctx)
					// Keep the wait timer out of the way so the peer error decides the result.
					res, err := s.runWithWait(ctx, 2*cap, col, func(ctx context.Context) (*sandrun.ExecResult, error) {
						select {
						case <-time.After(cap - tc.early):
							return nil, peerErr
						case <-ctx.Done():
							return nil, ctx.Err()
						}
					})
					return nil, res, err
				}
				_, res, err := withToolDeadline(cap, handler)(ctx, nil, noArgs{})
				if res != nil || !errors.Is(err, tc.want) {
					t.Fatalf("runWithWait with a peer deadline %v early = %v, %v; want nil, %v", tc.early, res, err, tc.want)
				}
			})
		})
	}
}

func TestRunWithWaitBeforeToolDeadlineTimerFires(t *testing.T) {
	t.Parallel()
	s := New(Config{maxWait: time.Second})
	t.Cleanup(s.Close)
	for _, tc := range []struct {
		name      string
		confirmed bool
		want      error
	}{
		{name: "unconfirmed", want: errExecUnconfirmed},
		{name: "confirmed", confirmed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The clock has passed the tool deadline. The timer has yet to cancel the context.
			ctx := context.WithValue(t.Context(), toolDeadlineKey{}, time.Now().Add(-time.Millisecond))
			col := newCollector(0, 0)
			if tc.confirmed {
				_ = col.on(sandrun.ExecEvent{Kind: sandrun.ExecEventStarted, ExecID: "test-exec"})
			}
			res, err := s.runWithWait(ctx, time.Second, col, func(context.Context) (*sandrun.ExecResult, error) {
				return nil, connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded)
			})
			if res != nil || !errors.Is(err, tc.want) {
				t.Fatalf("runWithWait before the timer fires = %v, %v; want nil, %v", res, err, tc.want)
			}
		})
	}
}

// TestToolDeadlineWaitsForHandedOffHandler checks that a handler that
// handed off the deadline returns its own outcome even when it returns
// after the deadline, while a handler blocked before the handoff does not
// delay the deadline error.
func TestToolDeadlineWaitsForHandedOffHandler(t *testing.T) {
	t.Parallel()
	const wait = time.Second
	handlerOutcome := errors.New("handler outcome")
	for _, tc := range []struct {
		name     string
		handOff  bool
		want     string
		duration time.Duration
	}{
		{name: "handed off", handOff: true, want: handlerOutcome.Error(), duration: wait + 50*time.Millisecond},
		{name: "blocked before the handoff", want: "deadline_exceeded: context deadline exceeded", duration: wait},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				release, finished := make(chan struct{}), make(chan struct{})
				handler := func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, execResult, error) {
					defer close(finished)
					if tc.handOff {
						handOffToolDeadline(ctx)
						<-ctx.Done()
						// A late timer: the handler sees the end of its wait
						// after the tool deadline.
						time.Sleep(50 * time.Millisecond)
					} else {
						<-release // A local credential read that ignores cancellation.
					}
					return nil, execResult{}, handlerOutcome
				}
				start := time.Now()
				_, _, err := withToolDeadline(wait, handler)(t.Context(), nil, noArgs{})
				elapsed := time.Since(start)
				close(release)
				<-finished
				if err == nil || err.Error() != tc.want {
					t.Errorf("tool error = %v, want %q", err, tc.want)
				}
				if elapsed != tc.duration {
					t.Errorf("tool returned after %v, want %v", elapsed, tc.duration)
				}
			})
		})
	}
}

// reportedDeadlineContext reports a deadline that never delivers its error,
// like a caller context whose timer has not fired when the handler returns.
type reportedDeadlineContext struct {
	context.Context
	deadline time.Time
}

func (c reportedDeadlineContext) Deadline() (time.Time, bool) { return c.deadline, true }

// TestToolDeadlineResultPolicy checks that withToolDeadline applies one
// result policy whichever receive of its select runs: a completed result
// survives the tool deadline, the earlier caller deadline or cancellation
// wins, and a pending call returns at expiry.
func TestToolDeadlineResultPolicy(t *testing.T) {
	t.Parallel()
	const (
		wait = 2 * time.Second
		// The select order is random, so repeat the call.
		repeats = 50
	)
	created := sessionResult{Session: Session{SessionID: "test-session", State: "QUEUED"}}
	for _, tc := range []struct {
		name string
		// callerCtx derives the caller context of the call from the test context.
		callerCtx func(context.Context) (context.Context, context.CancelFunc)
		// finishAfter is when the handler returns the created session. A
		// negative value blocks the handler until the test ends.
		finishAfter time.Duration
		// cancelAfter cancels the caller context after this duration when positive.
		cancelAfter time.Duration
		wantResult  bool
		wantErr     string
		wantElapsed time.Duration
	}{
		{
			name:        "completed before the tool deadline",
			finishAfter: wait - time.Millisecond,
			wantResult:  true,
			wantElapsed: wait - time.Millisecond,
		},
		{
			name:        "pending at the tool deadline",
			finishAfter: -1,
			wantErr:     "deadline_exceeded:",
			wantElapsed: wait,
		},
		{
			name: "completed before an earlier caller deadline",
			callerCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, time.Second)
			},
			finishAfter: 500 * time.Millisecond,
			wantResult:  true,
			wantElapsed: 500 * time.Millisecond,
		},
		{
			name: "completed at an earlier caller deadline",
			callerCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, time.Second)
			},
			finishAfter: time.Second,
			wantErr:     "deadline_exceeded:",
			wantElapsed: time.Second,
		},
		{
			name: "pending at an earlier caller deadline",
			callerCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, time.Second)
			},
			finishAfter: -1,
			wantErr:     "deadline_exceeded:",
			wantElapsed: time.Second,
		},
		{
			name: "completed after an earlier caller deadline",
			callerCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, time.Second)
			},
			finishAfter: 1500 * time.Millisecond,
			wantErr:     "deadline_exceeded:",
			wantElapsed: time.Second,
		},
		{
			name: "completed before a reported caller deadline",
			callerCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return reportedDeadlineContext{Context: ctx, deadline: time.Now().Add(time.Second)}, func() {}
			},
			finishAfter: 500 * time.Millisecond,
			wantResult:  true,
			wantElapsed: 500 * time.Millisecond,
		},
		{
			name: "completed at a reported caller deadline before its error is published",
			callerCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return reportedDeadlineContext{Context: ctx, deadline: time.Now().Add(time.Second)}, func() {}
			},
			finishAfter: time.Second,
			wantErr:     "deadline_exceeded:",
			wantElapsed: time.Second,
		},
		{
			name:        "caller cancellation",
			callerCtx:   func(ctx context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(ctx) },
			finishAfter: -1,
			cancelAfter: 500 * time.Millisecond,
			wantErr:     "canceled:",
			wantElapsed: 500 * time.Millisecond,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				for range repeats {
					release := make(chan struct{})
					handler := func(context.Context, *mcp.CallToolRequest, noArgs) (*mcp.CallToolResult, sessionResult, error) {
						if tc.finishAfter < 0 {
							<-release // Work that ignores the context.
						} else {
							time.Sleep(tc.finishAfter)
						}
						return nil, created, nil
					}
					ctx, cancel := t.Context(), context.CancelFunc(func() {})
					if tc.callerCtx != nil {
						ctx, cancel = tc.callerCtx(ctx)
					}
					if tc.cancelAfter > 0 {
						time.AfterFunc(tc.cancelAfter, cancel)
					}
					start := time.Now()
					_, res, err := withToolDeadline(wait, handler)(ctx, nil, noArgs{})
					elapsed := time.Since(start)
					cancel()
					close(release)
					// Let a handler that outlives the tool deadline return.
					time.Sleep(wait)
					synctest.Wait()
					switch {
					case tc.wantResult && (err != nil || res != created):
						t.Fatalf("tool = %+v, %v; want the created session %+v", res, err, created)
					case !tc.wantResult && (err == nil || !strings.HasPrefix(err.Error(), tc.wantErr) || res != sessionResult{}):
						t.Fatalf("tool = %+v, %v; want an error with prefix %q", res, err, tc.wantErr)
					}
					if elapsed != tc.wantElapsed {
						t.Fatalf("tool returned after %v, want %v", elapsed, tc.wantElapsed)
					}
				}
			})
		})
	}
}

// TestAwaitToolOutcomeBufferedResult checks that a result that completed
// before the end of the context is returned whichever receive of the select
// runs. Both receives are ready, so the select order is random: repeat.
func TestAwaitToolOutcomeBufferedResult(t *testing.T) {
	t.Parallel()
	created := sessionResult{Session: Session{SessionID: "test-session", State: "QUEUED"}}
	for _, tc := range []struct {
		name string
		// ended derives the context of the call, which has ended, and the
		// caller context from the tool deadline.
		ended      func(completed time.Time) (ctx, caller context.Context, cancel context.CancelFunc)
		completion func(now time.Time) time.Time
		wantResult bool
		wantErr    string
	}{
		{
			name: "tool deadline",
			ended: func(time.Time) (context.Context, context.Context, context.CancelFunc) {
				ctx, cancel := context.WithDeadlineCause(t.Context(), time.Now().Add(-time.Millisecond), errToolDeadline)
				return ctx, t.Context(), cancel
			},
			completion: func(now time.Time) time.Time { return now.Add(-10 * time.Millisecond) },
			wantResult: true,
		},
		{
			name: "earlier caller deadline with a timely result",
			ended: func(time.Time) (context.Context, context.Context, context.CancelFunc) {
				caller, cancelCaller := context.WithDeadline(t.Context(), time.Now().Add(-time.Millisecond))
				ctx, cancel := context.WithDeadlineCause(caller, time.Now().Add(time.Hour), errToolDeadline)
				return ctx, caller, func() { cancel(); cancelCaller() }
			},
			completion: func(now time.Time) time.Time { return now.Add(-10 * time.Millisecond) },
			wantResult: true,
		},
		{
			name: "earlier caller deadline with a late result",
			ended: func(time.Time) (context.Context, context.Context, context.CancelFunc) {
				caller, cancelCaller := context.WithDeadline(t.Context(), time.Now().Add(-time.Millisecond))
				ctx, cancel := context.WithDeadlineCause(caller, time.Now().Add(time.Hour), errToolDeadline)
				return ctx, caller, func() { cancel(); cancelCaller() }
			},
			completion: func(now time.Time) time.Time { return now.Add(time.Millisecond) },
			wantErr:    "deadline_exceeded:",
		},
		{
			name: "caller cancellation",
			ended: func(time.Time) (context.Context, context.Context, context.CancelFunc) {
				caller, cancelCaller := context.WithCancel(t.Context())
				cancelCaller()
				ctx, cancel := context.WithDeadlineCause(caller, time.Now().Add(time.Hour), errToolDeadline)
				return ctx, caller, cancel
			},
			completion: func(now time.Time) time.Time { return now.Add(-10 * time.Millisecond) },
			wantErr:    "canceled:",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for range 200 {
				ctx, caller, cancel := tc.ended(time.Now())
				done := make(chan toolOutcome[sessionResult], 1)
				done <- toolOutcome[sessionResult]{output: created, completed: tc.completion(time.Now())}
				_, res, err := awaitToolOutcome(ctx, caller, done, &toolDeadlineHandoff{ch: make(chan struct{})})
				cancel()
				switch {
				case tc.wantResult && (err != nil || res != created):
					t.Fatalf("tool = %+v, %v; want the created session %+v", res, err, created)
				case !tc.wantResult && (err == nil || !strings.HasPrefix(err.Error(), tc.wantErr) || res != sessionResult{}):
					t.Fatalf("tool = %+v, %v; want an error with prefix %q", res, err, tc.wantErr)
				}
			}
		})
	}
}

type execStreamFixture struct {
	sandrunv1connect.UnimplementedDevSessionServiceHandler
	get    func(context.Context, *sandrunv1.GetDevSessionRequest) (*sandrunv1.GetDevSessionResponse, error)
	start  func(*sandrunv1.ExecDevSessionRequest, *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error
	attach func(context.Context, *sandrunv1.AttachDevSessionExecRequest, *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error
}

func (f execStreamFixture) GetDevSession(ctx context.Context, req *connect.Request[sandrunv1.GetDevSessionRequest]) (*connect.Response[sandrunv1.GetDevSessionResponse], error) {
	if f.get == nil {
		return f.UnimplementedDevSessionServiceHandler.GetDevSession(ctx, req)
	}
	res, err := f.get(ctx, req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

func (f execStreamFixture) ExecDevSession(_ context.Context, req *connect.Request[sandrunv1.ExecDevSessionRequest], stream *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error {
	return f.start(req.Msg, stream)
}

func (f execStreamFixture) AttachDevSessionExec(ctx context.Context, req *connect.Request[sandrunv1.AttachDevSessionExecRequest], stream *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
	return f.attach(ctx, req.Msg, stream)
}

func TestExecOutputExactOffsets(t *testing.T) {
	t.Parallel()

	attached := make(chan [2]int64, 16)
	_, handler := sandrunv1connect.NewDevSessionServiceHandler(execStreamFixture{
		attach: func(_ context.Context, req *sandrunv1.AttachDevSessionExecRequest, stream *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
			attached <- [2]int64{req.GetStdoutOffset(), req.GetStderrOffset()}
			return stream.Send(&sandrunv1.AttachDevSessionExecResponse{
				Event: &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Exited{
					Exited: &sandrunv1.DevSessionExecExited{Status: &sandrunv1.DevSessionExecExited_ExitCode{}},
				}},
			})
		},
	})
	upstream := httptest.NewUnstartedServer(handler)
	upstream.Config.Protocols = new(http.Protocols)
	upstream.Config.Protocols.SetUnencryptedHTTP2(true)
	upstream.Start()
	t.Cleanup(upstream.Close)
	h := newHarness(t, Config{Client: func(context.Context) (*sandrun.Client, error) {
		return sandrun.New(sandrun.Options{BaseURL: upstream.URL, APIKey: "test-key"})
	}})

	for _, tc := range []struct {
		name    string
		offsets string
		want    [2]int64
		bad     string
	}{
		{name: "around 2^53", offsets: `,"stdout_offset":9007199254740993,"stderr_offset":9007199254740991`, want: [2]int64{9007199254740993, 9007199254740991}},
		{name: "int64 limit", offsets: `,"stdout_offset":9223372036854775807,"stderr_offset":9223372036854775806`, want: [2]int64{9223372036854775807, 9223372036854775806}},
		{name: "integral decimal and exponent", offsets: `,"stdout_offset":9007199254740993.0,"stderr_offset":9.223372036854775807e18`, want: [2]int64{9007199254740993, 9223372036854775807}},
		{name: "omitted", offsets: `,"stderr_offset":7`, bad: "stdout_offset"},
		{name: "both omitted", bad: "stderr_offset"},
		{name: "zero", offsets: `,"stdout_offset":0,"stderr_offset":0`},
		{name: "signed zero", offsets: `,"stdout_offset":-0,"stderr_offset":-0.0e2`},
		{name: "fraction near integer", offsets: `,"stdout_offset":1.00000000000000001,"stderr_offset":0`, bad: "stdout_offset"},
		{name: "fraction underflows float64", offsets: `,"stdout_offset":0,"stderr_offset":1e-1000`, bad: "stderr_offset"},
		{name: "negative", offsets: `,"stdout_offset":-1,"stderr_offset":0`, bad: "stdout_offset"},
		{name: "overflow", offsets: `,"stdout_offset":0,"stderr_offset":9223372036854775808`, bad: "stderr_offset"},
		{name: "string", offsets: `,"stdout_offset":"1","stderr_offset":0`, bad: "stdout_offset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := json.RawMessage(`{"session_id":"test-session","exec_id":"test-exec"` + tc.offsets + `}`)
			res, err := h.session.CallTool(t.Context(), &mcp.CallToolParams{Name: "exec_output", Arguments: args})
			if err != nil {
				t.Fatal(err)
			}
			if tc.bad != "" {
				select {
				case got := <-attached:
					t.Errorf("invalid input reached Attach with offsets %v", got)
				default:
				}
				if !res.IsError || len(res.Content) != 1 {
					t.Fatalf("result = %+v, want invalid_argument for %s", res, tc.bad)
				}
				msg, ok := res.Content[0].(*mcp.TextContent)
				if !ok || !strings.HasPrefix(msg.Text, "invalid_argument:") || !strings.Contains(msg.Text, tc.bad) {
					t.Fatalf("content = %+v, want invalid_argument for %s", res.Content[0], tc.bad)
				}
				return
			}
			if res.IsError {
				t.Fatalf("exec_output error = %v", res.Content[0].(*mcp.TextContent).Text)
			}
			select {
			case got := <-attached:
				if got != tc.want {
					t.Fatalf("Attach offsets = %v, want %v", got, tc.want)
				}
				t.Logf("Attach offsets = %v", got)
			default:
				t.Fatal("exec_output did not call Attach")
			}
		})
	}
}

func TestExecStreamErrorRecovery(t *testing.T) {
	const sessionID = "test-session"
	keepalive := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Keepalive{Keepalive: &sandrunv1.DevSessionExecKeepalive{}}}
	started := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Started{Started: &sandrunv1.DevSessionExecStarted{}}}
	stdout := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stdout{Stdout: &sandrunv1.DevSessionExecOutput{Data: []byte("hi")}}}
	stderr := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stderr{Stderr: &sandrunv1.DevSessionExecOutput{Data: []byte("!")}}}
	exited := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Exited{Exited: &sandrunv1.DevSessionExecExited{Status: &sandrunv1.DevSessionExecExited_ExitCode{ExitCode: 0}}}}

	for _, tc := range []struct {
		name        string
		startEvents []*sandrunv1.DevSessionExecEvent
		attachCode  connect.Code
		wantUnknown bool
		recover     bool
	}{
		{name: "unconfirmed", startEvents: []*sandrunv1.DevSessionExecEvent{keepalive}, attachCode: connect.CodeNotFound, wantUnknown: true},
		{name: "confirmed", startEvents: []*sandrunv1.DevSessionExecEvent{started, stdout, stderr}, attachCode: connect.CodePermissionDenied, recover: true},
		{name: "immediate rejection"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var execID atomic.Pointer[string]
			var starts, attaches atomic.Int32
			fixture := execStreamFixture{
				start: func(req *sandrunv1.ExecDevSessionRequest, stream *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error {
					starts.Add(1)
					id := req.GetExecId()
					execID.Store(&id)
					if len(tc.startEvents) == 0 {
						return connect.NewError(connect.CodeFailedPrecondition, errors.New("session is not running"))
					}
					for _, event := range tc.startEvents {
						if err := stream.Send(&sandrunv1.ExecDevSessionResponse{Event: event}); err != nil {
							return err
						}
					}
					return nil
				},
				attach: func(_ context.Context, req *sandrunv1.AttachDevSessionExecRequest, stream *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
					attempt := attaches.Add(1)
					if id := execID.Load(); id == nil || req.GetExecId() != *id || req.GetDevSessionId() != sessionID {
						t.Errorf("attach request = %v", req)
					}
					if attempt == 1 {
						var wantStdout, wantStderr int64
						if tc.recover {
							wantStdout, wantStderr = 2, 1
						}
						if req.GetStdoutOffset() != wantStdout || req.GetStderrOffset() != wantStderr {
							t.Errorf("internal attach offsets = (%d, %d), want (%d, %d)", req.GetStdoutOffset(), req.GetStderrOffset(), wantStdout, wantStderr)
						}
						return connect.NewError(tc.attachCode, errors.New("attach rejected"))
					}
					if req.GetStdoutOffset() != 0 || req.GetStderrOffset() != 0 {
						t.Errorf("replay attach offsets = (%d, %d), want (0, 0)", req.GetStdoutOffset(), req.GetStderrOffset())
					}
					for _, event := range []*sandrunv1.DevSessionExecEvent{started, stdout, stderr, exited} {
						if err := stream.Send(&sandrunv1.AttachDevSessionExecResponse{Event: event}); err != nil {
							return err
						}
					}
					return nil
				},
			}
			_, handler := sandrunv1connect.NewDevSessionServiceHandler(fixture)
			upstream := httptest.NewUnstartedServer(handler)
			upstream.Config.Protocols = new(http.Protocols)
			upstream.Config.Protocols.SetUnencryptedHTTP2(true)
			upstream.Start()
			t.Cleanup(upstream.Close)
			h := newHarness(t, Config{Client: func(context.Context) (*sandrun.Client, error) {
				return sandrun.New(sandrun.Options{BaseURL: upstream.URL, APIKey: "test-key"})
			}})
			message, isErr := h.call("exec", map[string]any{
				"session_id": sessionID, "command": []string{"true"}, "wait_seconds": 10,
			}, nil)
			t.Cleanup(func() {
				if got := starts.Load(); got != 1 {
					t.Errorf("start RPC count = %d, want 1", got)
				}
			})
			if len(tc.startEvents) == 0 {
				if !isErr || message != "failed_precondition: session is not running" || attaches.Load() != 0 {
					t.Fatalf("immediate failure = %v %q, attach count = %d", isErr, message, attaches.Load())
				}
				return
			}
			if !isErr || !strings.HasPrefix(message, tc.attachCode.String()+": attach rejected\n") || attaches.Load() != 1 {
				t.Fatalf("exec error = %v %q, attach count = %d", isErr, message, attaches.Load())
			}
			_, recovery, _ := strings.Cut(message, "\n")
			beforeID, afterID, found := strings.Cut(recovery, "for exec_id ")
			reportedID, _, hasEnd := strings.Cut(afterID, ".")
			if id := execID.Load(); beforeID == "" || !found || !hasEnd || id == nil || reportedID == "" || reportedID != *id {
				t.Fatalf("exec error %q does not report the original ID", message)
			}
			if strings.Contains(message, "outcome is unknown") != tc.wantUnknown ||
				!strings.Contains(message, "exec_output with the same session_id and exec_id, stdout_offset 0, and stderr_offset 0") {
				t.Fatalf("exec error lacks expected outcome or recovery wording: %q", message)
			}
			if tc.recover {
				var out execResult
				text, isErr := h.call("exec_output", map[string]any{
					"session_id": sessionID, "exec_id": reportedID, "stdout_offset": 0, "stderr_offset": 0, "wait_seconds": 10,
				}, &out)
				if isErr || out.ExecID != reportedID || out.Running || out.ExitCode == nil || *out.ExitCode != 0 ||
					out.Stdout.Text != "hi" || out.Stderr.Text != "!" || out.NextStdoutOffset != 2 || out.NextStderrOffset != 1 || attaches.Load() != 2 {
					t.Fatalf("exec_output result = %q %+v, attach count = %d", text, out, attaches.Load())
				}
			}
		})
	}
}

func TestExecOutputAttachConfirmation(t *testing.T) {
	const (
		execID       = "test-exec"
		stdoutOffset = 12
		stderrOffset = 34
		maxWait      = time.Second + 200*time.Millisecond
		deadline     = "deadline_exceeded: exec_output did not confirm exec test-exec before the wait expired. Retry with the same exec_id, stdout_offset 12, and stderr_offset 34."
	)
	keepalive := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Keepalive{Keepalive: &sandrunv1.DevSessionExecKeepalive{}}}
	output := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Stdout{
		Stdout: &sandrunv1.DevSessionExecOutput{Offset: stdoutOffset, Data: []byte("hi")},
	}}
	truncated := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_OutputTruncated{
		OutputTruncated: &sandrunv1.DevSessionExecOutputTruncated{StdoutOffset: 16, StderrOffset: stderrOffset},
	}}
	exited := &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Exited{
		Exited: &sandrunv1.DevSessionExecExited{Status: &sandrunv1.DevSessionExecExited_ExitCode{ExitCode: 7}},
	}}
	exitCode := int64(7)
	tests := []struct {
		name       string
		wait       int
		events     []*sandrunv1.DevSessionExecEvent
		code       connect.Code
		wantErr    string
		running    bool
		stdout     string
		stdoutNext int64
		missing    *sandrun.ByteRange
		exit       *int64
	}{
		{name: "silent wait", wait: 1, wantErr: deadline},
		{name: "silent poll", wantErr: deadline},
		{name: "keepalive wait", wait: 1, events: []*sandrunv1.DevSessionExecEvent{keepalive}, wantErr: deadline},
		{name: "keepalive poll", events: []*sandrunv1.DevSessionExecEvent{keepalive}, wantErr: deadline},
		{name: "missing", code: connect.CodeNotFound, wantErr: "not_found: attach rejected"},
		{name: "denied", code: connect.CodePermissionDenied, wantErr: "permission_denied: attach rejected"},
		{name: "running", events: []*sandrunv1.DevSessionExecEvent{output}, running: true, stdout: "hi", stdoutNext: 14},
		{name: "truncated", events: []*sandrunv1.DevSessionExecEvent{truncated}, running: true, stdoutNext: 16, missing: &sandrun.ByteRange{From: 12, To: 16}},
		{name: "exited silently", events: []*sandrunv1.DevSessionExecEvent{exited}, stdoutNext: stdoutOffset, exit: &exitCode},
		{name: "exited with output", wait: 1, events: []*sandrunv1.DevSessionExecEvent{output, exited}, stdout: "hi", stdoutNext: 14, exit: &exitCode},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, handler := sandrunv1connect.NewDevSessionServiceHandler(execStreamFixture{attach: func(ctx context.Context, req *sandrunv1.AttachDevSessionExecRequest, stream *connect.ServerStream[sandrunv1.AttachDevSessionExecResponse]) error {
				if req.GetExecId() != execID || req.GetStdoutOffset() != stdoutOffset || req.GetStderrOffset() != stderrOffset {
					t.Errorf("attach request = %v", req)
				}
				if tc.code != 0 {
					return connect.NewError(tc.code, errors.New("attach rejected"))
				}
				for _, event := range tc.events {
					if err := stream.Send(&sandrunv1.AttachDevSessionExecResponse{Event: event}); err != nil {
						return err
					}
				}
				if tc.exit != nil {
					return nil
				}
				<-ctx.Done()
				return ctx.Err()
			}})
			upstream := httptest.NewUnstartedServer(handler)
			upstream.Config.Protocols = new(http.Protocols)
			upstream.Config.Protocols.SetUnencryptedHTTP2(true)
			upstream.Start()
			t.Cleanup(upstream.Close)
			h := newHarness(t, Config{maxWait: maxWait, Client: func(context.Context) (*sandrun.Client, error) {
				return sandrun.New(sandrun.Options{BaseURL: upstream.URL, APIKey: "test-key"})
			}})
			var out execResult
			start := time.Now()
			message, isErr := h.call("exec_output", map[string]any{
				"session_id": "test-session", "exec_id": execID, "stdout_offset": stdoutOffset,
				"stderr_offset": stderrOffset, "wait_seconds": tc.wait,
			}, &out)
			if elapsed := time.Since(start); elapsed > maxWait+time.Second {
				t.Errorf("attach took %v, cap is %v", elapsed, maxWait)
			}
			if tc.wantErr != "" {
				if !isErr || message != tc.wantErr {
					t.Fatalf("attach error = %v %q, want %q", isErr, message, tc.wantErr)
				}
				return
			}
			if isErr || out.ExecID != execID || out.Running != tc.running || !reflect.DeepEqual(out.ExitCode, tc.exit) {
				t.Fatalf("attach result = %q %+v", message, out)
			}
			if out.Stdout != (Output{Text: tc.stdout, From: stdoutOffset, To: tc.stdoutNext}) ||
				out.Stderr != (Output{From: stderrOffset, To: stderrOffset}) ||
				out.NextStdoutOffset != tc.stdoutNext || out.NextStderrOffset != stderrOffset {
				t.Fatalf("attach output and offsets = %+v", out)
			}
			if tc.missing != nil && !reflect.DeepEqual(out.OutputTruncated, []Truncated{{MissingStdout: tc.missing}}) {
				t.Fatalf("attach truncation = %+v", out.OutputTruncated)
			}
		})
	}
}

func TestExecOutputWindowAndOffsets(t *testing.T) {
	needPOSIX(t)
	h := newHarness(t, Config{})
	id := h.running()
	// 100000 bytes of stdout: the result keeps 8 KiB + 24 KiB and states
	// the omitted range.
	cmd := []string{"sh", "-c", "i=0; while [ $i -lt 1000 ]; do printf '%099d\\n' $i; i=$((i+1)); done"}
	var r execResult
	text, isErr := h.call("exec", map[string]any{"session_id": id, "command": cmd}, &r)
	if isErr || r.ExitCode == nil {
		t.Fatalf("exec = %q", text)
	}
	if r.Stdout.To != 100000 || r.Stdout.Omitted == nil {
		t.Fatalf("window = from %d to %d omitted %v", r.Stdout.From, r.Stdout.To, r.Stdout.Omitted)
	}
	if *r.Stdout.Omitted != (sandrun.ByteRange{From: headBytes, To: 100000 - tailBytes}) {
		t.Fatalf("omitted = %+v", *r.Stdout.Omitted)
	}
	if !strings.HasPrefix(r.Stdout.Text, strings.Repeat("0", 99)+"\n") || !strings.HasSuffix(r.Stdout.Text, "000000999\n") {
		t.Fatal("window text lacks the head or the tail")
	}
	// The omitted range can be read again from its offset.
	var out execResult
	if text, isErr := h.call("exec_output", map[string]any{"session_id": id, "exec_id": r.ExecID, "stdout_offset": r.Stdout.Omitted.From, "stderr_offset": 0}, &out); isErr {
		t.Fatalf("exec_output: %s", text)
	}
	if out.Stdout.From != headBytes || out.Stdout.To != 100000 || out.ExitCode == nil {
		t.Fatalf("exec_output from offset = %+v", out.Stdout)
	}
	if out.Stdout.Omitted == nil || out.Stdout.Omitted.From != 2*headBytes {
		t.Fatalf("exec_output window %+v", out.Stdout.Omitted)
	}

	// Output that the guest no longer keeps is reported.
	h.srv.OutputKeepBytes = 100
	if _, isErr := h.call("exec", map[string]any{"session_id": id, "command": cmd}, &r); isErr {
		t.Fatal("exec")
	}
	if text, isErr := h.call("exec_output", map[string]any{"session_id": id, "exec_id": r.ExecID, "stdout_offset": 0, "stderr_offset": 0}, &out); isErr || len(out.OutputTruncated) == 0 {
		t.Fatalf("truncated = %q %+v", text, out.OutputTruncated)
	}
	if m := out.OutputTruncated[0].MissingStdout; m == nil || m.From != 0 || m.To != 100000-100 {
		t.Fatalf("missing = %+v", m)
	}
	if out.Stdout != (Output{Text: strings.Repeat("0", 96) + "999\n", To: 100000}) || out.NextStdoutOffset != 100000 {
		t.Fatalf("short retained output = %+v, next = %d", out.Stdout, out.NextStdoutOffset)
	}

	for _, stream := range []string{"stdout", "stderr"} {
		t.Run(stream+" truncated prefix", func(t *testing.T) {
			h := newHarness(t, Config{})
			h.srv.OutputKeepBytes = 65536
			id := h.running()
			script := `emit() { i=0; while [ "$i" -lt 1024 ]; do printf '%04d%0123d\n' "$i" 0; i=$((i+1)); done; }; `
			if stream == "stderr" {
				script += "printf short; emit >&2"
			} else {
				script += "printf short >&2; emit"
			}
			var run execResult
			if msg, bad := h.call("exec", map[string]any{"session_id": id, "command": []string{"sh", "-c", script}}, &run); bad || run.ExitCode == nil || *run.ExitCode != 0 {
				t.Fatalf("exec: %s", msg)
			}
			args := map[string]any{"session_id": id, "exec_id": run.ExecID, "stdout_offset": 0, "stderr_offset": 0}
			var result execResult
			if msg, bad := h.call("exec_output", args, &result); bad || result.ExitCode == nil {
				t.Fatalf("exec_output: %s", msg)
			}
			preview, other := result.Stdout, result.Stderr
			next, otherNext := result.NextStdoutOffset, result.NextStderrOffset
			missing := &sandrun.ByteRange{From: 0, To: 65536}
			wantTruncated := Truncated{MissingStdout: missing}
			if stream == "stderr" {
				preview, other = other, preview
				next, otherNext = otherNext, next
				wantTruncated = Truncated{MissingStderr: missing}
			}
			if !reflect.DeepEqual(result.OutputTruncated, []Truncated{wantTruncated}) {
				t.Fatalf("truncated = %+v, want %+v", result.OutputTruncated, wantTruncated)
			}
			wantOmitted := sandrun.ByteRange{From: 73728, To: 106496}
			if preview.From != 0 || preview.To != 131072 || next != 131072 || preview.Omitted == nil || *preview.Omitted != wantOmitted {
				t.Fatalf("%s from = %d, to = %d, next = %d, omitted = %+v", stream, preview.From, preview.To, next, preview.Omitted)
			}
			if other != (Output{Text: "short", To: 5}) || otherNext != 5 {
				t.Fatalf("other stream = %+v, next = %d", other, otherNext)
			}
			args[stream+"_offset"] = preview.Omitted.From
			if msg, bad := h.call("exec_output", args, &result); bad || len(result.OutputTruncated) != 0 {
				t.Fatalf("resume: %s, truncated = %+v", msg, result.OutputTruncated)
			}
			resumed := result.Stdout
			if stream == "stderr" {
				resumed = result.Stderr
			}
			if resumed.From != 73728 || !strings.HasPrefix(resumed.Text, "0576") {
				t.Fatalf("resumed %s does not start at byte 73728", stream)
			}
		})
	}
}

func TestExecOutputWindowAndOffsetsWithGaps(t *testing.T) {
	for _, tc := range []struct {
		name     string
		before   int
		after    int
		wantText string
		wantOmit *sandrun.ByteRange
	}{
		{
			name:     "gap in head",
			before:   3000,
			after:    40000,
			wantText: strings.Repeat("a", 3000) + strings.Repeat("b", 5192) + "\n[... output omitted ...]\n" + strings.Repeat("b", 24576),
			wantOmit: &sandrun.ByteRange{From: 55192, To: 65424},
		},
		{
			name:     "gap in tail",
			before:   28192,
			after:    20000,
			wantText: strings.Repeat("a", 8192) + "\n[... output omitted ...]\n" + strings.Repeat("b", 20000),
			wantOmit: &sandrun.ByteRange{From: 8192, To: 50000},
		},
		{
			name:     "all received bytes kept",
			before:   3000,
			after:    20000,
			wantText: strings.Repeat("a", 3000) + strings.Repeat("b", 20000),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const afterOffset = 50000
			c := newCollector(0, 7)
			missing := sandrun.ByteRange{From: int64(tc.before), To: afterOffset}
			for _, ev := range []sandrun.ExecEvent{
				{Kind: sandrun.ExecEventStdout, Data: []byte(strings.Repeat("a", tc.before))},
				{Kind: sandrun.ExecEventOutputTruncated, MissingStdout: missing},
				{Kind: sandrun.ExecEventStdout, Offset: afterOffset, Data: []byte(strings.Repeat("b", tc.after))},
			} {
				if err := c.on(ev); err != nil {
					t.Fatal(err)
				}
			}
			r := c.result("exec", nil)
			wantNext := int64(afterOffset + tc.after)
			if r.Stdout.From != 0 || r.Stdout.To != wantNext || r.NextStdoutOffset != wantNext || !reflect.DeepEqual(r.Stdout.Omitted, tc.wantOmit) {
				t.Fatalf("stdout from = %d, to = %d, next = %d, omitted = %+v, want omitted = %+v", r.Stdout.From, r.Stdout.To, r.NextStdoutOffset, r.Stdout.Omitted, tc.wantOmit)
			}
			if r.Stdout.Text != tc.wantText {
				t.Fatal("stdout preview differs from the expected text")
			}
			if r.Stderr != (Output{From: 7, To: 7}) || r.NextStderrOffset != 7 || !reflect.DeepEqual(r.OutputTruncated, []Truncated{{MissingStdout: &missing}}) {
				t.Fatalf("stderr = %+v, next = %d, truncated = %+v", r.Stderr, r.NextStderrOffset, r.OutputTruncated)
			}
		})
	}
}

func TestExecOutputWindowUTF8Boundaries(t *testing.T) {
	prefix := strings.Repeat("a", headBytes-1)
	for _, tc := range []struct {
		name          string
		events        []sandrun.ExecEvent
		wantStdout    Output
		wantStderr    Output
		wantTruncated []Truncated
	}{
		{
			name: "stdout gap with adjacent stderr",
			events: []sandrun.ExecEvent{
				{Kind: sandrun.ExecEventStdout, Data: []byte{0xC3}},
				{Kind: sandrun.ExecEventStderr, Data: []byte{0xC3}},
				{Kind: sandrun.ExecEventOutputTruncated, MissingStdout: sandrun.ByteRange{From: 1, To: 3}},
				{Kind: sandrun.ExecEventStdout, Offset: 3, Data: []byte{0xA9}},
				{Kind: sandrun.ExecEventStderr, Offset: 1, Data: []byte{0xA9}},
			},
			wantStdout:    Output{Text: "��", To: 4},
			wantStderr:    Output{Text: "é", To: 2},
			wantTruncated: []Truncated{{MissingStdout: &sandrun.ByteRange{From: 1, To: 3}}},
		},
		{
			name: "stderr gap with adjacent stdout",
			events: []sandrun.ExecEvent{
				{Kind: sandrun.ExecEventStderr, Data: []byte{0xC2}},
				{Kind: sandrun.ExecEventStdout, Data: []byte{0xC2}},
				{Kind: sandrun.ExecEventOutputTruncated, MissingStderr: sandrun.ByteRange{From: 1, To: 3}},
				{Kind: sandrun.ExecEventStderr, Offset: 3, Data: []byte{0xA9}},
				{Kind: sandrun.ExecEventStdout, Offset: 1, Data: []byte{0xA9}},
			},
			wantStdout:    Output{Text: "©", To: 2},
			wantStderr:    Output{Text: "��", To: 4},
			wantTruncated: []Truncated{{MissingStderr: &sandrun.ByteRange{From: 1, To: 3}}},
		},
		{
			name: "gap between head and tail",
			events: []sandrun.ExecEvent{
				{Kind: sandrun.ExecEventStdout, Data: []byte(prefix + "\xC2")},
				{Kind: sandrun.ExecEventOutputTruncated, MissingStdout: sandrun.ByteRange{From: headBytes, To: headBytes + 2}},
				{Kind: sandrun.ExecEventStdout, Offset: headBytes + 2, Data: []byte{0xA9}},
			},
			wantStdout:    Output{Text: prefix + "��", To: headBytes + 3},
			wantTruncated: []Truncated{{MissingStdout: &sandrun.ByteRange{From: headBytes, To: headBytes + 2}}},
		},
		{
			name: "adjacent head and tail",
			events: []sandrun.ExecEvent{
				{Kind: sandrun.ExecEventStdout, Data: []byte(prefix + "\xC2")},
				{Kind: sandrun.ExecEventStdout, Offset: headBytes, Data: []byte{0xA9}},
			},
			wantStdout: Output{Text: prefix + "©", To: headBytes + 1},
		},
		{
			name: "leading gap",
			events: []sandrun.ExecEvent{
				{Kind: sandrun.ExecEventOutputTruncated, MissingStdout: sandrun.ByteRange{To: 3}},
				{Kind: sandrun.ExecEventStdout, Offset: 3, Data: []byte{0xC2, 0xA9}},
			},
			wantStdout:    Output{Text: "©", To: 5},
			wantTruncated: []Truncated{{MissingStdout: &sandrun.ByteRange{To: 3}}},
		},
		{
			name: "multiple gaps in head",
			events: []sandrun.ExecEvent{
				{Kind: sandrun.ExecEventStdout, Data: []byte{0xC2}},
				{Kind: sandrun.ExecEventOutputTruncated, MissingStdout: sandrun.ByteRange{From: 1, To: 3}},
				{Kind: sandrun.ExecEventStdout, Offset: 3, Data: []byte{0xA9}},
				{Kind: sandrun.ExecEventOutputTruncated, MissingStdout: sandrun.ByteRange{From: 4, To: 6}},
				{Kind: sandrun.ExecEventStdout, Offset: 6, Data: []byte{0xC2, 0xA9}},
			},
			wantStdout: Output{Text: "��©", To: 8},
			wantTruncated: []Truncated{
				{MissingStdout: &sandrun.ByteRange{From: 1, To: 3}},
				{MissingStdout: &sandrun.ByteRange{From: 4, To: 6}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCollector(0, 0)
			for _, ev := range tc.events {
				if err := c.on(ev); err != nil {
					t.Fatal(err)
				}
			}
			r := c.result("exec", nil)
			if r.Stdout.Text != tc.wantStdout.Text || r.Stderr.Text != tc.wantStderr.Text {
				t.Error("preview text differs from the expected text")
			}
			if r.Stdout.From != tc.wantStdout.From || r.Stdout.To != tc.wantStdout.To || r.NextStdoutOffset != tc.wantStdout.To || r.Stdout.Omitted != nil {
				t.Errorf("stdout from = %d, to = %d, next = %d, omitted = %+v", r.Stdout.From, r.Stdout.To, r.NextStdoutOffset, r.Stdout.Omitted)
			}
			if r.Stderr.From != tc.wantStderr.From || r.Stderr.To != tc.wantStderr.To || r.NextStderrOffset != tc.wantStderr.To || r.Stderr.Omitted != nil {
				t.Errorf("stderr from = %d, to = %d, next = %d, omitted = %+v", r.Stderr.From, r.Stderr.To, r.NextStderrOffset, r.Stderr.Omitted)
			}
			if !reflect.DeepEqual(r.OutputTruncated, tc.wantTruncated) {
				t.Errorf("truncated = %+v, want %+v", r.OutputTruncated, tc.wantTruncated)
			}
		})
	}
}

func TestExecPassEnvGuestPrecedence(t *testing.T) {
	const sessionID = "test-session"
	const configured = "synthetic-operator-value"
	for _, tc := range []struct {
		name       string
		guestOS    sandrunv1.GuestOs
		value      string
		noAlias    bool
		lookupErr  error
		waitLookup bool
		wantError  string
	}{
		{name: "Windows", guestOS: sandrunv1.GuestOs_GUEST_OS_WINDOWS, value: configured},
		{name: "Windows empty", guestOS: sandrunv1.GuestOs_GUEST_OS_WINDOWS},
		{name: "Linux", guestOS: sandrunv1.GuestOs_GUEST_OS_LINUX, value: configured},
		{name: "macOS", guestOS: sandrunv1.GuestOs_GUEST_OS_MACOS, value: configured},
		{name: "exact match alone", value: configured, noAlias: true},
		{name: "lookup rejected", value: configured,
			lookupErr: connect.NewError(connect.CodePermissionDenied, errors.New("session lookup rejected")),
			wantError: "permission_denied: session lookup rejected"},
		{name: "unspecified OS", value: configured, wantError: "failed_precondition: cannot determine the dev session guest OS"},
		{name: "unknown OS", guestOS: sandrunv1.GuestOs(100), value: configured,
			wantError: "failed_precondition: cannot determine the dev session guest OS"},
		{name: "lookup timeout", value: configured, waitLookup: true,
			wantError: "deadline_exceeded: the dev session guest OS lookup did not finish"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			toolEnv := map[string]string{"BUILD_MODE": "tool-exact", "KEEP": "1", "UNSET": "tool-unset", "unset": "tool-distinct"}
			if !tc.noAlias {
				toolEnv["build_mode"] = "tool-lower"
				toolEnv["Build_Mode"] = "tool-mixed"
			}
			wantEnv := maps.Clone(toolEnv)
			wantEnv["BUILD_MODE"] = tc.value
			delete(wantEnv, "UNSET")
			if tc.guestOS == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
				delete(wantEnv, "build_mode")
				delete(wantEnv, "Build_Mode")
			}

			var h *harness
			var lookups, execs atomic.Int32
			lookupCanceled := make(chan struct{})
			fixture := execStreamFixture{
				get: func(ctx context.Context, req *sandrunv1.GetDevSessionRequest) (*sandrunv1.GetDevSessionResponse, error) {
					lookups.Add(1)
					if req.GetOrganizationId() != h.org || req.GetDevSessionId() != sessionID {
						t.Errorf("lookup received unexpected organization or session: %v", req)
					}
					if tc.waitLookup {
						<-ctx.Done()
						close(lookupCanceled)
						return nil, ctx.Err()
					}
					if tc.lookupErr != nil {
						return nil, tc.lookupErr
					}
					return &sandrunv1.GetDevSessionResponse{DevSession: &sandrunv1.DevSession{GuestOs: tc.guestOS}}, nil
				},
				start: func(req *sandrunv1.ExecDevSessionRequest, stream *connect.ServerStream[sandrunv1.ExecDevSessionResponse]) error {
					execs.Add(1)
					if !tc.noAlias && lookups.Load() != 1 {
						t.Error("exec did not follow the guest OS lookup")
					}
					if !maps.Equal(req.GetEnv(), wantEnv) {
						t.Errorf("exec environment = %v, want %v", req.GetEnv(), wantEnv)
					}
					return stream.Send(&sandrunv1.ExecDevSessionResponse{Event: &sandrunv1.DevSessionExecEvent{
						Event: &sandrunv1.DevSessionExecEvent_Exited{Exited: &sandrunv1.DevSessionExecExited{
							Status: &sandrunv1.DevSessionExecExited_ExitCode{ExitCode: 0},
						}},
					}})
				},
			}
			_, handler := sandrunv1connect.NewDevSessionServiceHandler(fixture)
			upstream := httptest.NewUnstartedServer(handler)
			upstream.Config.Protocols = new(http.Protocols)
			upstream.Config.Protocols.SetUnencryptedHTTP2(true)
			upstream.Start()
			t.Cleanup(upstream.Close)
			cfg := Config{
				Client: func(context.Context) (*sandrun.Client, error) {
					return sandrun.New(sandrun.Options{BaseURL: upstream.URL, APIKey: "test-key"})
				},
				PassEnv: []string{"BUILD_MODE", "UNSET"},
				LookupEnv: func(name string) (string, bool) {
					return tc.value, name == "BUILD_MODE"
				},
			}
			if tc.waitLookup {
				cfg.maxWait = 500 * time.Millisecond
			}
			h = newHarness(t, cfg)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var out execResult
			message, isErr := h.callContext(ctx, "exec", map[string]any{
				"session_id": sessionID, "command": []string{"true"}, "env": toolEnv,
			}, &out)
			if strings.Contains(message, configured) {
				t.Fatal("configured value appears in the tool result")
			}
			var wantLookups int32 = 1
			if tc.noAlias {
				wantLookups = 0
			}
			if got := lookups.Load(); got != wantLookups {
				t.Errorf("session lookups = %d, want %d", got, wantLookups)
			}
			if tc.wantError != "" {
				if !isErr || !strings.HasPrefix(message, tc.wantError) || execs.Load() != 0 {
					t.Fatalf("result = %v %q, exec requests = %d", isErr, message, execs.Load())
				}
				if tc.waitLookup {
					select {
					case <-lookupCanceled:
					case <-ctx.Done():
						t.Fatal("exec did not cancel the pending lookup")
					}
				}
				return
			}
			if isErr || execs.Load() != 1 || out.ExitCode == nil || *out.ExitCode != 0 ||
				!slices.Equal(out.MissingEnv, []string{"UNSET"}) {
				t.Fatalf("result = %v %q %+v, exec requests = %d", isErr, message, out, execs.Load())
			}
		})
	}
}

func TestPassEnvValuesNeverInResults(t *testing.T) {
	needPOSIX(t)
	// The fake guest inherits the test process environment. Setenv registers
	// cleanup so the original value is restored after the test.
	t.Setenv("MISSING_TOKEN", "")
	if err := os.Unsetenv("MISSING_TOKEN"); err != nil {
		t.Fatal(err)
	}
	const secret = "s3cr3t-value-for-test"
	env := map[string]string{"NPM_TOKEN": secret, "EMPTY_TOKEN": ""}
	h := newHarness(t, Config{
		PassEnv:   []string{"NPM_TOKEN", "MISSING_TOKEN", "EMPTY_TOKEN"},
		LookupEnv: func(k string) (string, bool) { v, ok := env[k]; return v, ok },
	})
	id := h.running()
	var r execResult
	text, isErr := h.call("exec", map[string]any{
		"session_id": id,
		"command":    []string{"sh", "-c", `test "$NPM_TOKEN" = "` + secret + `" && echo ok; test -z "${MISSING_TOKEN+x}" && echo unset`},
		"env": map[string]string{
			"NPM_TOKEN":     "agent-value",
			"MISSING_TOKEN": "agent-missing-value",
			"EMPTY_TOKEN":   "agent-empty-value",
			"BUILD_MODE":    "agent-mode",
		},
	}, &r)
	if isErr {
		t.Fatalf("exec = %q %+v", text, r)
	}
	if strings.Contains(text, secret) {
		t.Fatal("the --pass-env value appears in the tool result")
	}
	if !slices.Equal(r.MissingEnv, []string{"MISSING_TOKEN"}) {
		t.Fatalf("missing_env = %v", r.MissingEnv)
	}
	reqs := h.srv.ExecRequests()
	requestEnv := reqs[len(reqs)-1].GetEnv()
	if requestEnv["NPM_TOKEN"] != secret {
		t.Fatal("the --pass-env value did not reach the guest")
	}
	if _, ok := requestEnv["MISSING_TOKEN"]; ok {
		t.Fatal("the exec request contains the unset --pass-env variable")
	}
	if v, ok := requestEnv["EMPTY_TOKEN"]; !ok || v != "" {
		t.Fatal("the exec request does not contain the empty --pass-env value")
	}
	if requestEnv["BUILD_MODE"] != "agent-mode" {
		t.Fatal("the exec request did not retain the tool-supplied value")
	}
	if r.Stdout.Text != "ok\nunset\n" {
		t.Fatalf("stdout = %q", r.Stdout.Text)
	}
	// A tool call cannot read the value back through the output either
	// except by printing it itself; the server adds nothing of it.
	res, _ := h.session.ListTools(context.Background(), nil)
	b, _ := json.Marshal(res)
	if strings.Contains(string(b), secret) {
		t.Fatal("the --pass-env value appears in the tool list")
	}
}

func newTransferRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	// Git setup and the SDK's Git subprocesses share the test environment.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("GIT_CONFIG_PARAMETERS", "")

	repo := t.TempDir()
	// Variables such as GIT_DIR, GIT_WORK_TREE and GIT_INDEX_FILE (set by Git
	// hooks and worktree tools) would redirect setup and the SDK's Git
	// subprocesses to another repository.
	listCmd := exec.Command("git", "-C", repo, "rev-parse", "--local-env-vars")
	listed, err := listCmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse --local-env-vars: %v", err)
	}
	for _, name := range strings.Fields(string(listed)) {
		if _, set := os.LookupEnv(name); set {
			// Register restoration with testing.T before unsetting the variable.
			t.Setenv(name, "")
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
		}
	}
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q", "--template=")
	// Git can read the default XDG ignore file without a global config.
	run("config", "--local", "core.excludesFile", os.DevNull)
	return repo
}

func TestSyncAndDownloadThroughTransferStatus(t *testing.T) {
	needPOSIX(t)
	repo := newTransferRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "main.c"), []byte("int main(){}"), 0o644); err != nil {
		t.Fatal(err)
	}
	type transferGate struct {
		arrived chan struct{}
		release <-chan struct{}
	}
	var activeGate atomic.Pointer[transferGate]
	transport := toolDeadlineTransport(func(req *http.Request) (*http.Response, error) {
		// Both SDK transfers look up the running session before moving any files.
		if gate := activeGate.Load(); gate != nil && req.URL.Path == sandrunv1connect.DevSessionServiceGetDevSessionProcedure {
			select {
			case gate.arrived <- struct{}{}:
			default:
			}
			select {
			case <-gate.release:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		return http.DefaultTransport.RoundTrip(req)
	})
	var h *harness
	h = newHarness(t, Config{WorkDir: repo, Client: func(context.Context) (*sandrun.Client, error) {
		return sandrun.New(sandrun.Options{BaseURL: h.srv.URL, APIKey: h.srv.APIKey,
			HTTPClient: &http.Client{Transport: transport}})
	}})
	id := h.running()

	runTransfer := func(kind string, args map[string]any) transferResult {
		t.Helper()
		paused, resume := context.WithCancel(t.Context())
		defer resume()
		gate := &transferGate{arrived: make(chan struct{}, 1), release: paused.Done()}
		activeGate.Store(gate)
		defer activeGate.Store(nil)

		startCtx, cancelStart := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancelStart()
		var initial transferResult
		text, isErr := h.callContext(startCtx, kind, args, &initial)
		if isErr || initial.TransferID == "" || initial.Kind != kind || !initial.Running ||
			initial.Progress == nil || initial.Sync != nil || initial.Download != nil {
			t.Fatalf("%s start = %q %+v, want a running transfer with progress only", kind, text, initial)
		}
		select {
		case <-gate.arrived:
		case <-startCtx.Done():
			t.Fatalf("%s did not reach GetDevSession: %v", kind, startCtx.Err())
		}
		resume()

		statusCtx, cancelStatus := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancelStatus()
		var terminal transferResult
		text, isErr = h.callContext(statusCtx, "transfer_status", map[string]any{"transfer_id": initial.TransferID}, &terminal)
		if isErr || terminal.TransferID != initial.TransferID || terminal.Kind != kind || terminal.Running || terminal.Progress != nil {
			t.Fatalf("%s transfer_status = %q %+v, want the terminal result for %s", kind, text, terminal, initial.TransferID)
		}
		return terminal
	}

	synced := runTransfer("sync", map[string]any{"session_id": id, "wait_seconds": 0})
	if synced.Sync == nil || synced.Sync.Uploaded != 1 || synced.Download != nil {
		t.Fatalf("sync result = %+v, want one uploaded file", synced)
	}
	if b, err := os.ReadFile(filepath.Join(h.ws, "main.c")); err != nil || string(b) != "int main(){}" {
		t.Fatal("the sync did not copy the file")
	}

	if err := os.WriteFile(filepath.Join(h.ws, "a.out"), []byte("built"), 0o755); err != nil {
		t.Fatal(err)
	}
	downloaded := runTransfer("download", map[string]any{
		"session_id": id, "guest_path": "a.out", "local_path": "out/a.out", "wait_seconds": 0,
	})
	localPath := filepath.Join(repo, "out/a.out")
	if downloaded.Download == nil || downloaded.Download.Files != 1 || downloaded.Download.LocalPath != localPath || downloaded.Sync != nil {
		t.Fatalf("download result = %+v, want one file at %s", downloaded, localPath)
	}
	if b, err := os.ReadFile(localPath); err != nil || string(b) != "built" {
		t.Fatalf("downloaded file = %q, err = %v, want %q", b, err, "built")
	}
	if text, isErr := h.call("transfer_status", map[string]any{"transfer_id": "missing"}, nil); !isErr || !strings.HasPrefix(text, "not_found") {
		t.Fatalf("unknown transfer = %q", text)
	}

	// A failed transfer reports its error with the Connect code.
	h.srv.SetSessionState(id, sandrunv1.RequestState_REQUEST_STATE_STARTING)
	if text, isErr := h.call("sync", map[string]any{"session_id": id}, nil); !isErr || !strings.HasPrefix(text, "failed_precondition") {
		t.Fatalf("sync of a starting session = %q", text)
	}
}

func TestAwaitTransferStopsOnServerCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Config{})
		pending := &transfer{id: "pending", done: make(chan struct{})}
		result := make(chan error, 1)
		start := time.Now()
		go func() {
			_, err := s.awaitTransfer(t.Context(), pending, MaxWait)
			result <- err
		}()

		synctest.Wait()
		s.Close()
		if err := <-result; err == nil || !strings.HasPrefix(err.Error(), "canceled:") {
			t.Fatalf("awaitTransfer error = %v, want canceled", err)
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("awaitTransfer took %v, want immediate cancellation", elapsed)
		}
	})
}

func TestTransferStatusWhileSyncUploads(t *testing.T) {
	needPOSIX(t)
	repo := newTransferRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), bytes.Repeat([]byte("a"), sandrun.ChunkSize+1), 0o644); err != nil {
		t.Fatal(err)
	}

	secondWrite := make(chan struct{})
	paused, resume := context.WithCancel(t.Context())
	defer resume()
	var writes atomic.Int32
	transport := toolDeadlineTransport(func(req *http.Request) (*http.Response, error) {
		// At the second write, the SDK has reported the first archive chunk.
		if req.URL.Path == sandrunv1connect.DevSessionServiceWriteDevSessionFileProcedure && writes.Add(1) == 2 {
			close(secondWrite)
			select {
			case <-paused.Done():
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		return http.DefaultTransport.RoundTrip(req)
	})
	var h *harness
	h = newHarness(t, Config{WorkDir: repo, Client: func(context.Context) (*sandrun.Client, error) {
		return sandrun.New(sandrun.Options{BaseURL: h.srv.URL, APIKey: h.srv.APIKey,
			HTTPClient: &http.Client{Transport: transport}})
	}})
	id := h.running()
	var transfer transferResult
	if text, isErr := h.call("sync", map[string]any{"session_id": id, "wait_seconds": 0}, &transfer); isErr || !transfer.Running || transfer.TransferID == "" {
		t.Fatalf("sync = %q %+v", text, transfer)
	}
	select {
	case <-secondWrite:
	case <-time.After(5 * time.Second):
		t.Fatal("sync did not reach its second archive chunk")
	}

	var status struct {
		Running  bool                       `json:"running"`
		Progress map[string]json.RawMessage `json:"progress"`
	}
	args := map[string]any{"transfer_id": transfer.TransferID, "wait_seconds": 0}
	if text, isErr := h.call("transfer_status", args, &status); isErr || !status.Running {
		t.Fatalf("transfer_status = %q %+v", text, status)
	}
	if string(status.Progress["phase"]) != `"uploading"` || string(status.Progress["bytes_done"]) != strconv.Itoa(sandrun.ChunkSize) {
		t.Fatalf("upload progress = %s", status.Progress)
	}
	if _, ok := status.Progress["bytes_total"]; ok {
		t.Fatalf("upload progress has bytes_total: %s", status.Progress)
	}
	resume()
	if text, isErr := h.call("transfer_status", map[string]any{"transfer_id": transfer.TransferID}, &transfer); isErr || transfer.Running || transfer.Sync == nil || transfer.Sync.Uploaded != 1 {
		t.Fatalf("completed transfer_status = %q %+v", text, transfer)
	}
}

func TestErrorMapping(t *testing.T) {
	h := newHarness(t, Config{})
	if text, isErr := h.call("create_session", map[string]any{"profile": "missing"}, nil); !isErr || !strings.HasPrefix(text, "not_found") {
		t.Fatalf("missing profile = %q", text)
	}
	// The per-user dev session limit.
	ctx := context.Background()
	c, _ := sandrun.New(sandrun.Options{BaseURL: h.srv.URL, APIKey: h.srv.AccessToken})
	one := int32(1)
	if _, err := c.Organizations().UpdateOrganizationSettings(ctx, connect.NewRequest(&sandrunv1.UpdateOrganizationSettingsRequest{
		OrganizationId: h.org, Settings: &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: &one}, UpdateMask: fieldMask("max_dev_sessions_per_user"),
	})); err != nil {
		t.Fatal(err)
	}
	id := h.running()
	if text, isErr := h.call("create_session", map[string]any{"profile": "linux"}, nil); !isErr || !strings.HasPrefix(text, "resource_exhausted") {
		t.Fatalf("limit = %q", text)
	}
	h.srv.SetSessionState(id, sandrunv1.RequestState_REQUEST_STATE_QUEUED)
	if text, isErr := h.call("exec", map[string]any{"session_id": id, "command": []string{"true"}}, nil); !isErr || !strings.HasPrefix(text, "failed_precondition") {
		t.Fatalf("exec in a queued session = %q", text)
	}
	var d sessionResult
	if text, isErr := h.call("delete_session", map[string]any{"session_id": id}, &d); isErr || d.Session.State != "canceled" || d.Session.EndReason != "canceled_by_user" {
		t.Fatalf("delete = %q %+v", text, d)
	}
	var l listSessionsResult
	if _, isErr := h.call("list_sessions", map[string]any{"include_ended": true}, &l); isErr || len(l.Sessions) != 1 {
		t.Fatalf("list = %+v", l)
	}
	if text, isErr := h.call("exec", map[string]any{"session_id": id, "command": []string{}}, nil); !isErr || !strings.HasPrefix(text, "invalid_argument") {
		t.Fatalf("empty command = %q", text)
	}

	// Without a credential, every tool tells the user what to do.
	noCred := newHarness(t, Config{Client: func(context.Context) (*sandrun.Client, error) {
		return nil, errors.New("not signed in: run 'sandrun login' or set SANDRUN_API_KEY")
	}})
	for _, tool := range []string{"list_profiles", "list_sessions"} {
		if text, isErr := noCred.call(tool, map[string]any{}, nil); !isErr || !strings.Contains(text, "sandrun login") || !strings.Contains(text, "SANDRUN_API_KEY") {
			t.Fatalf("%s without credential = %q", tool, text)
		}
	}
	var p listProfilesResult
	if _, isErr := h.call("list_profiles", map[string]any{}, &p); isErr || len(p.Profiles) != 1 || p.Profiles[0].GuestOS != "linux" || p.Profiles[0].MaxQueueWait != "30m0s" {
		t.Fatalf("profiles = %+v", p)
	}
}

func fieldMask(paths ...string) *fieldmaskpb.FieldMask { return &fieldmaskpb.FieldMask{Paths: paths} }

// TestExecStartUnconfirmed checks that an exec whose start is not
// confirmed before the wait passes is an error, not a running exec. A
// token source that blocks, like a slow Logto refresh, holds the exec
// request until the stream is canceled.
func TestExecStartUnconfirmed(t *testing.T) {
	var block atomic.Bool
	var srv *sandruntest.Server
	h := newHarness(t, Config{maxWait: time.Second, Client: func(context.Context) (*sandrun.Client, error) {
		return sandrun.New(sandrun.Options{BaseURL: srv.URL, TokenSource: func(ctx context.Context) (string, error) {
			if block.Load() {
				<-ctx.Done()
				return "", ctx.Err()
			}
			return srv.AccessToken, nil
		}})
	}})
	srv = h.srv
	id := h.running()
	block.Store(true)
	text, isErr := h.call("exec", map[string]any{"session_id": id, "command": []string{"true"}, "wait_seconds": 1}, nil)
	if !isErr || !strings.HasPrefix(text, "deadline_exceeded") || !strings.Contains(text, "did not confirm its start") {
		t.Fatalf("unconfirmed exec = %q %v", text, isErr)
	}
	if n := len(h.srv.ExecRequests()); n != 0 {
		t.Fatalf("exec requests = %d", n)
	}
}
