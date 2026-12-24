// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/delinoio/mono/oss/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// fakeDriver runs a function for each turn and each login.
type fakeDriver struct {
	run    func(ctx context.Context, request agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error)
	login  func(ctx context.Context, progress func(*byoav1.LoginProgress)) error
	closed bool
}

func (d *fakeDriver) Agent() byoav1.Agent { return byoav1.Agent_AGENT_CODEX }
func (d *fakeDriver) Status(context.Context) *byoav1.AgentStatus {
	return &byoav1.AgentStatus{Agent: byoav1.Agent_AGENT_CODEX, LoginState: byoav1.LoginState_LOGIN_STATE_LOGGED_IN}
}
func (d *fakeDriver) Login(ctx context.Context, _ byoav1.LoginMethod, progress func(*byoav1.LoginProgress)) error {
	return d.login(ctx, progress)
}
func (d *fakeDriver) Logout(context.Context) error { return nil }
func (d *fakeDriver) Close()                       { d.closed = true }
func (d *fakeDriver) Run(ctx context.Context, request agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error) {
	return d.run(ctx, request, sink)
}

func newEngine(t *testing.T, policy Policy, driver *fakeDriver) *Engine {
	t.Helper()
	e, err := New(policy, []agent.Driver{driver}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func ask(dir string) *byoav1.StartRunRequest {
	return &byoav1.StartRunRequest{Agent: byoav1.Agent_AGENT_CODEX, Prompt: "hi", WorkingDirectory: dir, PermissionMode: byoav1.PermissionMode_PERMISSION_MODE_ASK}
}

func code(err error) byoav1.ErrorCode {
	if err == nil {
		return byoav1.ErrorCode_ERROR_CODE_UNSPECIFIED
	}
	return agent.AsError(err).Code
}

func TestPolicy(t *testing.T) {
	root := t.TempDir()
	allowed, outside := filepath.Join(root, "allowed"), filepath.Join(root, "allowed-not")
	inner := filepath.Join(allowed, "inner")
	for _, dir := range []string{inner, outside} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(allowed, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(allowed, "link")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
	}
	driver := &fakeDriver{run: func(context.Context, agent.RunRequest, agent.Sink) (byoav1.RunOutcome, error) {
		return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
	}}
	e := newEngine(t, Policy{AllowedDirectories: []string{allowed}}, driver)
	start := func(change func(*byoav1.StartRunRequest)) byoav1.ErrorCode {
		request := ask(inner)
		change(request)
		_, err := e.StartRun(t.Context(), "1", request, func(*byoav1.RunEvent) {})
		return code(err)
	}
	for name, tc := range map[string]struct {
		change func(*byoav1.StartRunRequest)
		want   byoav1.ErrorCode
	}{
		"inner directory":   {func(*byoav1.StartRunRequest) {}, byoav1.ErrorCode_ERROR_CODE_UNSPECIFIED},
		"root":              {func(r *byoav1.StartRunRequest) { r.WorkingDirectory = allowed }, byoav1.ErrorCode_ERROR_CODE_UNSPECIFIED},
		"same prefix":       {func(r *byoav1.StartRunRequest) { r.WorkingDirectory = outside }, byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED},
		"parent":            {func(r *byoav1.StartRunRequest) { r.WorkingDirectory = root }, byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED},
		"dot dot":           {func(r *byoav1.StartRunRequest) { r.WorkingDirectory = allowed + "/../allowed-not" }, byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED},
		"relative":          {func(r *byoav1.StartRunRequest) { r.WorkingDirectory = "." }, byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST},
		"missing":           {func(r *byoav1.StartRunRequest) { r.WorkingDirectory = filepath.Join(allowed, "no") }, byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST},
		"file":              {func(r *byoav1.StartRunRequest) { r.WorkingDirectory = file }, byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST},
		"no prompt":         {func(r *byoav1.StartRunRequest) { r.Prompt = "" }, byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST},
		"unknown mode":      {func(r *byoav1.StartRunRequest) { r.PermissionMode = 0 }, byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST},
		"auto approve":      {func(r *byoav1.StartRunRequest) { r.PermissionMode = byoav1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE }, byoav1.ErrorCode_ERROR_CODE_AUTO_APPROVE_NOT_ALLOWED},
		"unknown agent":     {func(r *byoav1.StartRunRequest) { r.Agent = 0 }, byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST},
		"agent not enabled": {func(r *byoav1.StartRunRequest) { r.Agent = byoav1.Agent_AGENT_CLAUDE_CODE }, byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE},
		"link to the outside": {func(r *byoav1.StartRunRequest) {
			if runtime.GOOS == "windows" {
				r.WorkingDirectory = outside
				return
			}
			r.WorkingDirectory = link
		}, byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED},
	} {
		if got := start(tc.change); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

func TestNoAllowedDirectoryPermitsNoRun(t *testing.T) {
	e := newEngine(t, Policy{}, &fakeDriver{})
	if _, err := e.StartRun(t.Context(), "1", ask(t.TempDir()), nil); code(err) != byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED {
		t.Fatalf("error %v", err)
	}
}

func TestPermissionAnswers(t *testing.T) {
	dir := t.TempDir()
	request := &byoav1.PermissionRequest{
		PermissionRequestId: "vendor",
		ToolCall:            &byoav1.ToolCall{ToolCallId: "call", Command: "rm x"},
		Options: []*byoav1.PermissionOption{
			{OptionId: "n", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE},
			{OptionId: "always", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS},
			{OptionId: "y", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE},
		},
	}
	type decision struct {
		option   string
		answered bool
	}
	var got []decision
	driver := &fakeDriver{run: func(ctx context.Context, _ agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error) {
		if err := sink.Started("session", "model"); err != nil {
			return 0, err
		}
		option, answered := sink.Permission(ctx, request)
		got = append(got, decision{option, answered})
		// The agent closes the second request.
		closing, cancel := context.WithCancel(ctx)
		cancel2 := time.AfterFunc(10*time.Millisecond, cancel)
		defer cancel2.Stop()
		option, answered = sink.Permission(closing, request)
		got = append(got, decision{option, answered})
		return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
	}}
	e := newEngine(t, Policy{AllowedDirectories: []string{dir}, AllowAutoApprove: true}, driver)

	var events []*byoav1.RunEvent
	answer := func(run, id, option string) byoav1.ErrorCode {
		return code(e.AnswerPermission(&byoav1.AnswerPermissionRequest{RunId: run, PermissionRequestId: id, OptionId: option}))
	}
	done := make(chan struct{})
	_, err := e.StartRun(t.Context(), "run", ask(dir), func(event *byoav1.RunEvent) {
		events = append(events, event)
		if asked := event.GetPermissionRequest(); asked != nil && asked.GetPermissionRequestId() == "1" {
			go func() {
				defer close(done)
				for name, tc := range map[string][3]string{
					"run":    {"other", "1", "y"},
					"id":     {"run", "9", "y"},
					"option": {"run", "1", "other"},
				} {
					if got := answer(tc[0], tc[1], tc[2]); got != byoav1.ErrorCode_ERROR_CODE_NOT_FOUND {
						t.Errorf("unknown %s: %v", name, got)
					}
				}
				if got := answer("run", "1", "y"); got != 0 {
					t.Errorf("answer: %v", got)
				}
				if got := answer("run", "1", "y"); got != byoav1.ErrorCode_ERROR_CODE_NOT_FOUND {
					t.Errorf("second answer: %v", got)
				}
			}()
		}
	})
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (decision{"y", true}) || got[1] != (decision{"", false}) {
		t.Errorf("decisions %v", got)
	}
	var kinds []string
	for i, event := range events {
		if event.GetSequence() != uint32(i+1) {
			t.Errorf("event %d has the sequence %d", i, event.GetSequence())
		}
		switch e := event.GetEvent().(type) {
		case *byoav1.RunEvent_Started:
			kinds = append(kinds, "started")
		case *byoav1.RunEvent_PermissionRequest:
			kinds = append(kinds, "request")
			if first := e.PermissionRequest.GetOptions()[0].GetOptionId(); first != "y" {
				t.Errorf("first option %q, want the one that allows once", first)
			}
		case *byoav1.RunEvent_PermissionResolved:
			kinds = append(kinds, "resolved:"+e.PermissionResolved.GetOptionId())
		}
	}
	if want := "started request resolved:y request resolved:"; strings.Join(kinds, " ") != want {
		t.Errorf("events %v, want %s", kinds, want)
	}

	// Automatic approval allows once and sends no event.
	got, events = nil, nil
	auto := ask(dir)
	auto.PermissionMode = byoav1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
	if _, err := e.StartRun(t.Context(), "run", auto, func(event *byoav1.RunEvent) { events = append(events, event) }); err != nil {
		t.Fatal(err)
	}
	if got[0] != (decision{"y", true}) || len(events) != 1 {
		t.Errorf("automatic decisions %v, %d events", got, len(events))
	}
	request.Options = request.Options[:2]
	got = nil
	if _, err := e.StartRun(t.Context(), "run", auto, func(*byoav1.RunEvent) {}); err != nil {
		t.Fatal(err)
	}
	if got[0].answered {
		t.Error("automatic approval used an option that does not allow once")
	}
}

func TestOneActiveRunForEachSession(t *testing.T) {
	dir := t.TempDir()
	started, finish := make(chan struct{}), make(chan struct{})
	driver := &fakeDriver{run: func(_ context.Context, request agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error) {
		if err := sink.Started("session", ""); err != nil {
			return 0, err
		}
		if request.Prompt == "long" {
			close(started)
			<-finish
		}
		return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
	}}
	e := newEngine(t, Policy{AllowedDirectories: []string{dir}}, driver)
	long := ask(dir)
	long.Prompt = "long"
	first := make(chan error, 1)
	go func() {
		_, err := e.StartRun(t.Context(), "1", long, func(*byoav1.RunEvent) {})
		first <- err
	}()
	<-started
	second := ask(dir)
	second.SessionId = "session"
	if _, err := e.StartRun(t.Context(), "2", second, func(*byoav1.RunEvent) {}); code(err) != byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST {
		t.Errorf("second run: %v", err)
	}
	close(finish)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if _, err := e.StartRun(t.Context(), "3", second, func(*byoav1.RunEvent) {}); err != nil {
		t.Errorf("run after the end: %v", err)
	}
}

func TestOneLoginForEachAgent(t *testing.T) {
	started := make(chan struct{})
	driver := &fakeDriver{login: func(ctx context.Context, _ func(*byoav1.LoginProgress)) error {
		close(started)
		<-ctx.Done()
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_LOGIN_FAILED, "late error")
	}}
	e := newEngine(t, Policy{}, driver)
	request := &byoav1.LoginRequest{Agent: byoav1.Agent_AGENT_CODEX, Method: byoav1.LoginMethod_LOGIN_METHOD_BROWSER}
	ctx, cancel := context.WithCancel(t.Context())
	first := make(chan error, 1)
	go func() {
		_, err := e.Login(ctx, request, nil)
		first <- err
	}()
	<-started
	if _, err := e.Login(t.Context(), request, nil); code(err) != byoav1.ErrorCode_ERROR_CODE_LOGIN_IN_PROGRESS {
		t.Errorf("second login: %v", err)
	}
	cancel()
	if err := <-first; code(err) != byoav1.ErrorCode_ERROR_CODE_CANCELLED {
		t.Errorf("cancelled login: %v", err)
	}
}

func TestEventsStayBelowTheLineLimit(t *testing.T) {
	// JSON writes this character as six bytes.
	long := strings.Repeat("\x01", 3<<20)
	call := &byoav1.ToolCall{ToolCallId: "1", Title: long, Command: long, Output: long + "end"}
	for range 100_000 {
		call.Paths = append(call.Paths, "")
	}
	call.Paths = append(call.Paths, long)
	for range 10 {
		call.Diffs = append(call.Diffs, &byoav1.FileDiff{Path: "a", UnifiedDiff: long})
	}
	fitted := fitToolCall(call)
	line, err := protojson.Marshal(fitted)
	if err != nil {
		t.Fatal(err)
	}
	if len(line) > 4<<20 {
		t.Errorf("tool call has %d bytes", len(line))
	}
	if !fitted.GetTruncated() || !strings.HasSuffix(fitted.GetOutput(), "end") {
		t.Error("the output has no end or no truncation mark")
	}
	if len(call.GetOutput()) != len(long)+3 {
		t.Error("the driver's tool call changed")
	}
	if small := fitToolCall(&byoav1.ToolCall{Output: "ok"}); small.GetTruncated() {
		t.Error("a short tool call is marked as truncated")
	}

	text := strings.Repeat("한", maxTextChunk) + "\xff"
	var joined strings.Builder
	for part := range splitText(text) {
		if len(part) > maxTextChunk || !utf8.ValidString(part) {
			t.Fatalf("part with %d bytes, valid %v", len(part), utf8.ValidString(part))
		}
		joined.WriteString(part)
	}
	if joined.String() != strings.ToValidUTF8(text, "\uFFFD") {
		t.Error("the parts are not the text")
	}
}

// Many progress updates of one tool call become few events, and the last state
// always arrives.
func TestToolCallProgressIsLimited(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		var outputs []string
		driver := &fakeDriver{run: func(_ context.Context, _ agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error) {
			output := ""
			report := func(status byoav1.ToolCallStatus) {
				sink.ToolCall(&byoav1.ToolCall{ToolCallId: "1", Status: status, Output: output})
			}
			for range 100 {
				output += "x"
				report(byoav1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS)
				time.Sleep(time.Millisecond)
			}
			time.Sleep(time.Second)
			synctest.Wait()
			if last := outputs[len(outputs)-1]; last != output {
				t.Errorf("after a pause the client has %d bytes, want %d", len(last), len(output))
			}
			output += "end"
			report(byoav1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED)
			return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
		}}
		e := newEngine(t, Policy{AllowedDirectories: []string{dir}}, driver)
		_, err := e.StartRun(t.Context(), "1", ask(dir), func(event *byoav1.RunEvent) { outputs = append(outputs, event.GetToolCall().GetOutput()) })
		if err != nil {
			t.Fatal(err)
		}
		if len(outputs) > 4 || !strings.HasSuffix(outputs[len(outputs)-1], "end") {
			t.Errorf("%d events", len(outputs))
		}
	})
}

func TestCloseStopsTheDrivers(t *testing.T) {
	driver := &fakeDriver{}
	newEngine(t, Policy{}, driver).Close()
	if !driver.closed {
		t.Error("the driver is open")
	}
}
