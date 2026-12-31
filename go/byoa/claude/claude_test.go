// SPDX-License-Identifier: Apache-2.0

package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/go/byoa/agent"
	"github.com/delinoio/mono/go/byoa/byoatest"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

type line = byoatest.Message

func TestMain(m *testing.M) {
	byoatest.Main(m, map[string]func([]string){"claude": printMode})
}

// printMode is a short version of Claude Code. The prompt selects the turn.
func printMode(arguments []string) {
	switch arguments[0] {
	case "--version":
		fmt.Println("2.1.352 (Claude Code)")
		return
	case "auth":
		fmt.Println(os.Getenv("BYOA_FAKE_ACCOUNT"))
		if strings.Contains(os.Getenv("BYOA_FAKE_ACCOUNT"), "false") {
			os.Exit(1)
		}
		return
	}
	if os.Getenv("BYOA_FAKE_DEAF") != "" {
		time.Sleep(time.Hour)
	}
	stream := byoatest.NewStream()
	assistant := func(id string, content ...line) {
		stream.Write(line{"type": "assistant", "message": line{"id": id, "content": content}})
	}
	result := func(subtype string, extra line) {
		value := line{"type": "result", "subtype": subtype, "is_error": subtype != "success"}
		for key, field := range extra {
			value[key] = field
		}
		stream.Write(value)
	}
	if index := slices.Index(arguments, "--resume"); index >= 0 {
		switch arguments[index+1] {
		case "missing":
			result("error_during_execution", line{"startup_failure_reason": "resume_target_not_found"})
			os.Exit(1)
		case "missing-old":
			result("error_during_execution", nil)
			os.Exit(1)
		case "invalid-settings":
			result("error_during_execution", line{"startup_failure_reason": "config_file_invalid"})
			os.Exit(1)
		}
	}
	for request := stream.Read(); request != nil; request = stream.Read() {
		switch request["type"] {
		case "control_request":
			if request["request"].(line)["subtype"] == "interrupt" {
				result("error_during_execution", nil)
			}
		case "control_response":
			answer, _ := json.Marshal(request["response"].(line)["response"])
			assistant("answer", line{"type": "text", "text": string(answer)})
			result("success", nil)
		case "user":
			stream.Write(line{"type": "system", "subtype": "init", "session_id": "session", "model": "model"})
			text := request["message"].(line)["content"].([]any)[0].(line)["text"]
			ask := func(tool string, input any, extra line, suggestions ...line) {
				request := line{"subtype": "can_use_tool", "tool_name": tool, "tool_use_id": "t", "input": input, "permission_suggestions": suggestions}
				for key, value := range extra {
					request[key] = value
				}
				stream.Write(line{"type": "control_request", "request_id": "p", "request": request})
			}
			switch text {
			case "arguments":
				assistant("a", line{"type": "text", "text": strings.Join(arguments, " ")})
				result("success", nil)
			case "work":
				event := func(parent any, value line) {
					stream.Write(line{"type": "stream_event", "parent_tool_use_id": parent, "event": value})
				}
				event(nil, line{"type": "message_start", "message": line{"id": "m"}})
				event(nil, line{"type": "content_block_delta", "index": 0, "delta": line{"type": "thinking_delta", "thinking": "why"}})
				event("sub", line{"type": "content_block_delta", "index": 0, "delta": line{"type": "text_delta", "text": "ignored"}})
				event(nil, line{"type": "content_block_delta", "index": 1, "delta": line{"type": "text_delta", "text": "hello"}})
				assistant("m", line{"type": "text", "text": "hello"})
				assistant("m", line{"type": "tool_use", "id": "e", "name": "Edit", "input": line{"file_path": "/a", "old_string": "x", "new_string": "y"}})
				stream.Write(line{
					"type": "user", "message": line{"content": []line{{"type": "tool_result", "tool_use_id": "e", "content": "ok"}}},
					"tool_use_result": line{"structuredPatch": []line{{"oldStart": 7, "oldLines": 1, "newStart": 7, "newLines": 1, "lines": []string{"-x", "+y"}}}},
				})
				assistant("m", line{"type": "tool_use", "id": "b", "name": "Bash", "input": line{"command": "false"}})
				stream.Write(line{"type": "user", "message": line{"content": []line{
					{"type": "tool_result", "tool_use_id": "b", "is_error": true, "content": []line{{"type": "text", "text": "exit 1"}}},
				}}})
				assistant("m", line{"type": "tool_use", "id": "mcp", "name": "mcp__fixture__echo", "input": line{"text": "hello"}})
				assistant("m", line{"type": "tool_use", "id": "n", "name": "NotebookEdit", "input": line{"notebook_path": "/a.ipynb", "new_source": "print(1)\n"}})
				result("success", nil)
			case "command":
				ask("Bash", line{"command": "rm a"}, nil,
					line{"type": "addRules", "behavior": "allow", "destination": "localSettings", "rules": []line{{"toolName": "Bash"}}},
					line{"type": "setMode", "mode": "acceptEdits", "destination": "session"})
			case "edit":
				ask("Write", line{"file_path": "/a", "content": "x\n"}, nil, line{"type": "setMode", "mode": "acceptEdits", "destination": "userSettings"})
			case "read":
				ask("Read", line{"file_path": "/a", "offset": 1}, nil)
			case "mcp":
				ask("mcp__fixture__echo", json.RawMessage(`{ "text": "hello", "count": 2 }`), nil)
			case "large-mcp":
				ask("mcp__fixture__echo", line{"text": strings.Repeat("a", 4<<20)}, nil)
			case "notebook":
				ask("NotebookEdit", line{"notebook_path": "/a.ipynb", "new_source": "print(1)\n", "edit_mode": "insert", "cell_id": "sample"}, line{"decision_reason": "Claude asks."})
			case "replace-all":
				ask("Edit", line{"file_path": "/a", "old_string": "x\n", "new_string": "y\n", "replace_all": true}, line{"decision_reason": "Claude asks."})
			case "multiple-grants":
				ask("Bash", line{"command": "npm run demo"}, nil,
					line{"type": "addRules", "behavior": "allow", "destination": "localSettings", "rules": []line{
						{"toolName": "Bash", "ruleContent": "npm run:*"}, {"toolName": "Read"},
					}},
					line{"type": "addDirectories", "destination": "projectSettings", "directories": []string{"/x", "/y"}})
			case "suppressed":
				ask("Bash", line{"command": "npm run demo"}, line{"suppress_always_allow_rule": true},
					line{"type": "addRules", "behavior": "allow", "rules": []line{{"toolName": "Bash", "ruleContent": "npm run:*"}}})
			case "plain":
				ask("Unknown", line{}, nil)
			case "withdraw":
				ask("Unknown", line{}, nil)
				stream.Write(line{"type": "control_cancel_request", "request_id": "p"})
			case "limit":
				stream.Write(line{"type": "rate_limit_event", "rate_limit_info": line{"status": "rejected", "resetsAt": 1000}})
				stream.Write(line{"type": "assistant", "error": "rate_limit", "message": line{"id": "x", "content": []line{{"type": "text", "text": "limit"}}}})
				result("success", line{"is_error": true})
			case "login":
				stream.Write(line{"type": "assistant", "error": "authentication_failed", "message": line{"id": "x"}})
				result("success", line{"is_error": true})
			case "refuse":
				result("success", line{"stop_reason": "refusal"})
			case "turns":
				result("error_max_turns", nil)
			case "exit":
				os.Exit(1)
			}
		}
	}
}

func newDriver(t *testing.T) *Driver { return New(byoatest.Use(t, "claude"), byoatest.Log()) }

func TestStatus(t *testing.T) {
	for account, want := range map[string]struct {
		login byoav1.LoginState
		kind  byoav1.AccountKind
		plan  string
	}{
		`{"loggedIn":true,"authMethod":"claude.ai","subscriptionType":"max"}`: {byoav1.LoginState_LOGIN_STATE_LOGGED_IN, byoav1.AccountKind_ACCOUNT_KIND_SUBSCRIPTION, "max"},
		`{"loggedIn":true,"authMethod":"api_key"}`:                            {byoav1.LoginState_LOGIN_STATE_LOGGED_IN, byoav1.AccountKind_ACCOUNT_KIND_API_KEY, ""},
		`{"loggedIn":true,"authMethod":"third_party"}`:                        {byoav1.LoginState_LOGIN_STATE_LOGGED_IN, byoav1.AccountKind_ACCOUNT_KIND_OTHER, ""},
		`{"loggedIn":false,"authMethod":"none"}`:                              {byoav1.LoginState_LOGIN_STATE_LOGGED_OUT, 0, ""},
		`not JSON`:                                                            {byoav1.LoginState_LOGIN_STATE_UNKNOWN, 0, ""},
	} {
		t.Run(account, func(t *testing.T) {
			t.Setenv("BYOA_FAKE_ACCOUNT", account)
			status := newDriver(t).Status(t.Context())
			if status.GetLoginState() != want.login || status.GetAccount().GetKind() != want.kind || status.GetAccount().GetPlanName() != want.plan {
				t.Errorf("status = %v", status)
			}
			if len(status.GetLoginMethods()) != 0 {
				t.Error("byoa must not offer the Claude login")
			}
		})
	}
}

func TestLoginIsNotSupported(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	err := newDriver(t).Login(t.Context(), byoav1.LoginMethod_LOGIN_METHOD_BROWSER, nil)
	if agent.ProtoError(err).GetCode() != byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE {
		t.Fatal(err)
	}
}

func TestRunEvents(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	result := byoatest.Execute(t.Context(), newDriver(t), agent.RunRequest{Prompt: "work"}, nil)
	if result.Err != nil || result.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatal(result.Outcome, result.Err)
	}
	result.Expect(t,
		`started session model`,
		`reasoning m#0 "why"`,
		`message m#1 "hello"`,
		`tool e EDIT IN_PROGRESS "/a" paths=/a diff="@@ -1,1 +1,1 @@\n-x\n\\ No newline at end of file\n+y\n\\ No newline at end of file\n"`,
		`tool e EDIT COMPLETED "/a" paths=/a diff="@@ -7,1 +7,1 @@\n-x\n+y\n"`,
		`tool b EXECUTE IN_PROGRESS "false"`,
		`tool b EXECUTE FAILED "false" output="exit 1"`,
		`tool mcp OTHER IN_PROGRESS "mcp__fixture__echo"`,
		`tool n EDIT IN_PROGRESS "/a.ipynb" paths=/a.ipynb`,
	)
}

func TestProcessLogHasVersion(t *testing.T) { //nolint:paralleltest // Not parallel: byoatest.Use changes the process environment.
	var log byoatest.ProcessLog
	d := New(byoatest.Use(t, "claude"), log.Log())
	if result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "work"}, nil); result.Err != nil {
		t.Fatal(result.Err)
	}
	log.Expect(t, "2.1.352")
}

func TestRunArguments(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	d := newDriver(t)
	result := byoatest.Execute(t.Context(), d, agent.RunRequest{
		Prompt: "arguments", SessionID: "earlier", Model: "opus", AutoApprove: true,
	}, nil)
	for _, want := range []string{"--permission-mode default", "--permission-prompt-tool stdio", "--resume earlier", "--model opus"} {
		if !strings.Contains(result.Events[1], want) {
			t.Errorf("arguments %s do not have %s", result.Events[1], want)
		}
	}
	if strings.Contains(result.Events[1], "dangerously") {
		t.Error("an automatic run must keep the deny rules of the user")
	}
}

func TestRunPermission(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	d := newDriver(t)
	command := `permission t EXECUTE PENDING "rm a" [allow:ALLOW_ONCE:Allow once] [always:ALLOW_ALWAYS:Always allow all Bash actions in this run] [reject:REJECT_ONCE:Reject]`
	for _, test := range []struct{ prompt, option, request, answer string }{
		{"command", "allow", command, `{"behavior":"allow","updatedInput":{"command":"rm a"}}`},
		// The rule stays in the process, also when the suggestion names a file.
		{"command", "always", command, `{"behavior":"allow","updatedInput":{"command":"rm a"},` +
			`"updatedPermissions":[{"behavior":"allow","destination":"session","rules":[{"toolName":"Bash"}],"type":"addRules"}]}`},
		{"command", "reject", command, `{"behavior":"deny","message":"The user rejected this action."}`},
		{
			"edit", "always",
			`permission t EDIT PENDING "/a" paths=/a diff="@@ -0,0 +1,1 @@\n+x\n" [allow:ALLOW_ONCE:Allow once] [always:ALLOW_ALWAYS:Allow all edits in this run] [reject:REJECT_ONCE:Reject]`,
			`{"behavior":"allow","updatedInput":{"content":"x\n","file_path":"/a"},"updatedPermissions":[{"destination":"session","mode":"acceptEdits","type":"setMode"}]}`,
		},
		{"plain", "allow", `permission t OTHER PENDING "Unknown {}" [allow:ALLOW_ONCE:Allow once] [reject:REJECT_ONCE:Reject]`, `{"behavior":"allow","updatedInput":{}}`},
		{
			"read", "allow", `permission t READ PENDING "/a" paths=/a [allow:ALLOW_ONCE:Allow once] [reject:REJECT_ONCE:Reject]`,
			`{"behavior":"allow","updatedInput":{"file_path":"/a","offset":1}}`,
		},
		{
			"mcp", "allow", `permission t OTHER PENDING "mcp__fixture__echo {\"text\":\"hello\",\"count\":2}" [allow:ALLOW_ONCE:Allow once] [reject:REJECT_ONCE:Reject]`,
			`{"behavior":"allow","updatedInput":{"count":2,"text":"hello"}}`,
		},
		{
			"notebook", "allow",
			`permission t EDIT PENDING "/a.ipynb" paths=/a.ipynb diff="@@ -0,0 +1,1 @@\n+print(1)\n" reason=Notebook edit mode: "insert". Cell ID: "sample". Claude asks. [allow:ALLOW_ONCE:Allow once] [reject:REJECT_ONCE:Reject]`,
			`{"behavior":"allow","updatedInput":{"cell_id":"sample","edit_mode":"insert","new_source":"print(1)\n","notebook_path":"/a.ipynb"}}`,
		},
		{
			"replace-all", "allow",
			`permission t EDIT PENDING "/a" paths=/a diff="@@ -1,1 +1,1 @@\n-x\n+y\n" reason=Replaces all occurrences. Claude asks. [allow:ALLOW_ONCE:Allow once] [reject:REJECT_ONCE:Reject]`,
			`{"behavior":"allow","updatedInput":{"file_path":"/a","new_string":"y\n","old_string":"x\n","replace_all":true}}`,
		},
		{
			"multiple-grants", "always",
			`permission t EXECUTE PENDING "npm run demo" [allow:ALLOW_ONCE:Allow once] [always:ALLOW_ALWAYS:Always allow Bash("npm run:*"); all Read actions; access to directory "/x"; access to directory "/y" in this run] [reject:REJECT_ONCE:Reject]`,
			`{"behavior":"allow","updatedInput":{"command":"npm run demo"},"updatedPermissions":[` +
				`{"behavior":"allow","destination":"session","rules":[{"ruleContent":"npm run:*","toolName":"Bash"},{"toolName":"Read"}],"type":"addRules"},` +
				`{"destination":"session","directories":["/x","/y"],"type":"addDirectories"}]}`,
		},
		{
			"suppressed", "allow", `permission t EXECUTE PENDING "npm run demo" [allow:ALLOW_ONCE:Allow once] [reject:REJECT_ONCE:Reject]`,
			`{"behavior":"allow","updatedInput":{"command":"npm run demo"}}`,
		},
	} {
		t.Run(test.prompt+" "+test.option, func(t *testing.T) {
			result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: test.prompt}, func(string) string { return test.option })
			if result.Err != nil {
				t.Fatal(result.Err)
			}
			result.Expect(t, "started session model", test.request, "resolved "+test.option, fmt.Sprintf("message answer#full0 %q", test.answer))
		})
	}
}

func TestPermissionInputKeepsLineLimit(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var permission *byoav1.RunEvent
	execution := agent.NewExecution(newDriver(t), agent.RunRequest{Prompt: "large-mcp"}, func(event *byoav1.RunEvent) {
		if event.GetPermissionRequest() != nil {
			permission = event
			cancel()
		}
	})
	_, _ = execution.Run(ctx)
	call := permission.GetPermissionRequest().GetToolCall()
	if !call.GetTruncated() || !strings.HasPrefix(call.GetTitle(), "mcp__fixture__echo ") {
		t.Fatalf("expected a truncated tool call, got a %d-byte title with truncated=%t", len(call.GetTitle()), call.GetTruncated())
	}
	// Leave room for the server message around the event.
	if wire, err := protojson.Marshal(permission); err != nil || len(wire) > 4<<20-1<<10 {
		t.Fatalf("event has %d bytes, %v", len(wire), err)
	}
}

func TestPermissionGrantLabelByteLimit(t *testing.T) {
	t.Parallel()
	const overhead = len(`Always allow Bash("") in this run`)
	const limit = 1 << 10
	prefix := strings.Repeat("é", (limit-overhead)/2) + strings.Repeat("x", (limit-overhead)%2)
	for _, extra := range []string{"", "x"} {
		raw, err := json.Marshal(line{"type": "addRules", "behavior": "allow", "rules": []line{{"toolName": "Bash", "ruleContent": prefix + extra}}})
		if err != nil {
			t.Fatal(err)
		}
		updates, label := runUpdates([]json.RawMessage{raw})
		if extra == "" && (len(updates) != 1 || len(label) != limit) {
			t.Errorf("at the limit, got %d updates and %d label bytes", len(updates), len(label))
		}
		if extra != "" && (len(updates) != 0 || label != "") {
			t.Errorf("above the limit, got %d updates and %d label bytes", len(updates), len(label))
		}
	}
}

func TestRunWithdrawnPermission(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	result := byoatest.Execute(t.Context(), newDriver(t), agent.RunRequest{Prompt: "withdraw"}, nil)
	if result.Err != nil || result.Events[2] != "resolved " {
		t.Fatalf("events = %q, error = %v", result.Events, result.Err)
	}
}

func TestRunResults(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	d := newDriver(t)
	for prompt, want := range map[string]struct {
		outcome byoav1.RunOutcome
		code    byoav1.ErrorCode
	}{
		"limit":  {0, byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED},
		"login":  {0, byoav1.ErrorCode_ERROR_CODE_LOGIN_REQUIRED},
		"exit":   {0, byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED},
		"refuse": {byoav1.RunOutcome_RUN_OUTCOME_REFUSED, 0},
		"turns":  {byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED, 0},
	} {
		result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: prompt}, nil)
		if result.Outcome != want.outcome || result.Code() != want.code {
			t.Errorf("%s: %v, %v", prompt, result.Outcome, result.Err)
		}
		if len(result.Events) != 1 {
			t.Errorf("%s: the text of an error is not a message: %q", prompt, result.Events)
		}
		var known *agent.Error
		if prompt == "limit" && (!errors.As(result.Err, &known) || !known.RetryTime.Equal(time.Unix(1000, 0))) {
			t.Errorf("limit: retry time of %v", result.Err)
		}
	}
	for session, want := range map[string]byoav1.ErrorCode{
		"missing":          byoav1.ErrorCode_ERROR_CODE_NOT_FOUND,
		"missing-old":      byoav1.ErrorCode_ERROR_CODE_NOT_FOUND,
		"invalid-settings": byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED,
	} {
		result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "work", SessionID: session}, nil)
		if result.Code() != want || len(result.Events) != 0 {
			t.Errorf("%s: %q, %v", session, result.Events, result.Err)
		}
	}
}

func TestRunCancelWhileClaudeDoesNotRead(t *testing.T) {
	t.Setenv("BYOA_FAKE_DEAF", "1")
	d := newDriver(t)
	d.cancelTimeout = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	started := time.Now()
	result := byoatest.Execute(ctx, d, agent.RunRequest{Prompt: strings.Repeat("x", 1<<20)}, nil)
	if !errors.Is(result.Err, context.Canceled) {
		t.Fatal(result.Err)
	}
	// The write alone gives up only after 30 seconds.
	if elapsed := time.Since(started); elapsed > 15*time.Second {
		t.Errorf("cancelled after %v", elapsed)
	}
}

func TestRunCancel(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	ctx, cancel := context.WithCancel(t.Context())
	result := byoatest.Execute(ctx, newDriver(t), agent.RunRequest{Prompt: "plain"}, func(text string) string {
		if strings.HasPrefix(text, "permission") {
			cancel()
		}
		return ""
	})
	if !errors.Is(result.Err, context.Canceled) {
		t.Fatal(result.Err)
	}
}
