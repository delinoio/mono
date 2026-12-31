// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
