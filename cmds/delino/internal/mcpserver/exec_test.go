// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestExecTimeoutRange(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

func TestExecPassEnvGuestPrecedence(t *testing.T) {
	t.Parallel()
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

// TestExecStartUnconfirmed checks that an exec whose start is not
// confirmed before the wait passes is an error, not a running exec. A
// token source that blocks, like a slow Logto refresh, holds the exec
// request until the stream is canceled.
func TestExecStartUnconfirmed(t *testing.T) {
	t.Parallel()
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
