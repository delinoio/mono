// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Test the typed operations directly, including raw JSON number handling.
func New(cfg Config) *Server {
	return Register(mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil), cfg)
}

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
	return h.callContextT(h.t, ctx, name, args, out)
}

// callT is call, but it reports failures on t instead of the test that created
// the harness. A subtest passes its own t so that a failed call ends only that
// subtest. The session and its cleanup stay with the harness's test.
func (h *harness) callT(t *testing.T, name string, args map[string]any, out any) (string, bool) {
	t.Helper()
	return h.callContextT(t, context.Background(), name, args, out)
}

func (h *harness) callContextT(t *testing.T, ctx context.Context, name string, args map[string]any, out any) (string, bool) {
	t.Helper()
	res, err := h.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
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
			t.Fatalf("%s: decode %s: %v", name, b, err)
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	h := newHarness(t, Config{})
	id := h.running()
	if text, isErr := h.call("wait_session", map[string]any{"session_id": id, "wait_seconds": 51}, nil); !isErr || !strings.HasPrefix(text, "invalid_argument") {
		t.Fatalf("wait_seconds 51 = %q %v", text, isErr)
	}
	if text, isErr := h.call("wait_session", map[string]any{"session_id": id, "wait_seconds": -1}, nil); !isErr {
		t.Fatalf("wait_seconds -1 accepted: %q", text)
	}
	var r sessionResult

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
}

// TestWaitArguments checks which wait each wire value of wait_seconds selects.
// The fake session stays QUEUED for most of the default wait, so only a call
// that really waits that long observes RUNNING.
func TestWaitArguments(t *testing.T) {
	t.Parallel()
	// The default SDK poll interval is 2 s, so this is the last poll before
	// the 50 s deadline.
	const runningAfter = MaxWait - 2*time.Second
	for _, tc := range []struct {
		name string
		// wait is the raw JSON of wait_seconds. Empty omits the argument.
		wait         string
		singleLookup bool
	}{
		{name: "integer", wait: "50"},
		{name: "decimal", wait: "50.0"},
		{name: "scientific", wait: "5e1"},
		{name: "scientific with negative exponent", wait: "50000e-3"},
		{name: "null", wait: "null"},
		{name: "omitted"},
		{name: "zero", wait: "0", singleLookup: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var lookups atomic.Int32
				c := waitSessionTestClient(t, func(*http.Request) (*http.Response, error) {
					lookups.Add(1)
					state := sandrunv1.RequestState_REQUEST_STATE_QUEUED
					if time.Since(start) >= runningAfter {
						state = sandrunv1.RequestState_REQUEST_STATE_RUNNING
					}
					return waitSessionResponse("test-session", state)
				})
				s := New(Config{Client: func(context.Context) (*sandrun.Client, error) { return c, nil }})
				defer s.Close()
				serverTransport, clientTransport := mcp.NewInMemoryTransports()
				if _, err := s.Connect(t.Context(), serverTransport); err != nil {
					t.Fatal(err)
				}
				session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), clientTransport, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer session.Close()

				args := map[string]any{"session_id": "test-session"}
				if tc.wait != "" {
					args["wait_seconds"] = json.RawMessage(tc.wait)
				}
				h := &harness{t: t, session: session}
				var r sessionResult
				text, isErr := h.call("wait_session", args, &r)

				wantState, wantElapsed := "running", runningAfter
				wantLookups := int32(runningAfter/(2*time.Second)) + 1
				if tc.singleLookup {
					wantState, wantElapsed, wantLookups = "queued", 0, 1
				}
				if isErr || r.Session.State != wantState {
					t.Errorf("wait_session = %q (isError %v) %+v, want state %s", text, isErr, r, wantState)
				}
				if got := time.Since(start); got != wantElapsed {
					t.Errorf("wait_session took %v, want %v", got, wantElapsed)
				}
				if got := lookups.Load(); got != wantLookups {
					t.Errorf("GetDevSession calls = %d, want %d", got, wantLookups)
				}
			})
		})
	}
}

type toolDeadlineTransport func(*http.Request) (*http.Response, error)

func (f toolDeadlineTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestErrorMapping(t *testing.T) {
	t.Parallel()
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
	// A paused session reports its state and times, and accepts no command.
	h.srv.PauseSettleAfterGets = -1
	for _, tc := range []struct {
		state  sandrunv1.RequestState
		want   string
		resume bool
	}{
		{sandrunv1.RequestState_REQUEST_STATE_PAUSED, "paused", false},
		{sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED, "resume_queued", true},
	} {
		h.srv.SetSessionState(id, tc.state)
		var got sessionResult
		if text, isErr := h.call("get_session", map[string]any{"session_id": id}, &got); isErr || got.Session.State != tc.want || got.Session.PausedAt == "" ||
			(got.Session.ResumeQueuedAt != "") != tc.resume || got.Session.DeviceState != "online" {
			t.Fatalf("%s session = %q %+v", tc.want, text, got)
		}
		if text, isErr := h.call("exec", map[string]any{"session_id": id, "command": []string{"true"}}, nil); !isErr || !strings.HasPrefix(text, "failed_precondition") {
			t.Fatalf("exec in a %s session = %q", tc.want, text)
		}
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
		return nil, errors.New("not signed in: run 'delino login' or set SANDRUN_API_KEY")
	}})
	for _, tool := range []string{"list_profiles", "list_sessions"} {
		if text, isErr := noCred.call(tool, map[string]any{}, nil); !isErr || !strings.Contains(text, "delino login") || !strings.Contains(text, "SANDRUN_API_KEY") {
			t.Fatalf("%s without credential = %q", tool, text)
		}
	}
	var p listProfilesResult
	if _, isErr := h.call("list_profiles", map[string]any{}, &p); isErr || len(p.Profiles) != 1 || p.Profiles[0].GuestOS != "linux" || p.Profiles[0].MaxQueueWait != "30m0s" {
		t.Fatalf("profiles = %+v", p)
	}
}

func fieldMask(paths ...string) *fieldmaskpb.FieldMask { return &fieldmaskpb.FieldMask{Paths: paths} }

func TestCreateSessionRetry(t *testing.T) {
	t.Parallel()
	h := newHarness(t, Config{})
	for range 2 {
		if text, failed := h.call("create_session", map[string]any{"profile": "linux", "client_request_id": "0193a000-0000-7000-8000-000000000001"}, nil); failed {
			t.Fatal(text)
		}
	}
	if n := len(h.srv.Sessions()); n != 1 {
		t.Fatalf("got %d sessions", n)
	}
}
