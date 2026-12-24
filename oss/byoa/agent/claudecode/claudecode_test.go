// SPDX-License-Identifier: Apache-2.0

package claudecode

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/delinoio/mono/oss/byoa/agent"
	"github.com/delinoio/mono/oss/byoa/internal/agenttest"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

type object = agenttest.Object

func TestMain(m *testing.M) { agenttest.Main(m, claude) }

// claude is a small Claude Code. The scenario selects the turn.
func claude(c *agenttest.Conn) {
	if len(os.Args) > 1 && os.Args[1] == "auth" {
		status := map[string]string{
			"plan":       `{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"a@example.com","subscriptionType":"max"}`,
			"key":        `{"loggedIn":true,"authMethod":"api_key"}`,
			"cloud":      `{"loggedIn":true,"authMethod":"third_party"}`,
			"logged out": `{"loggedIn":false,"authMethod":"none"}`,
			"broken":     `error`,
		}[c.Scenario]
		fmt.Println(status)
		if c.Scenario == "logged out" {
			os.Exit(1)
		}
		return
	}
	if os.Getenv("CLAUDECODE") != "" {
		c.Log("nested")
	}
	system := func() {
		c.Write(object{"type": "system", "subtype": "init", "session_id": "s1", "model": "m"})
	}
	assistant := func(id string, parent any, blocks ...any) {
		c.Write(object{"type": "assistant", "parent_tool_use_id": parent, "message": object{"id": id, "content": blocks}})
	}
	toolResult := func(id string, content any, failed bool) {
		c.Write(object{"type": "user", "parent_tool_use_id": nil, "message": object{"content": []any{object{"type": "tool_result", "tool_use_id": id, "content": content, "is_error": failed}}}})
	}
	stream := func(event object) {
		c.Write(object{"type": "stream_event", "parent_tool_use_id": nil, "event": event})
	}
	result := func(subtype string, failed bool, stop any) {
		c.Write(object{"type": "result", "subtype": subtype, "is_error": failed, "stop_reason": stop, "result": "secret"})
	}
	ask := func(id, tool string, input object, extra object) {
		request := object{"subtype": "can_use_tool", "tool_name": tool, "tool_use_id": id, "input": input}
		for name, value := range extra {
			request[name] = value
		}
		c.Write(object{"type": "control_request", "request_id": id, "request": request})
	}
	answers := 0
	for {
		message, ok := c.Read()
		if !ok {
			return
		}
		switch message["type"] {
		case "control_request":
			request := message["request"].(object)
			if request["subtype"] == "interrupt" {
				c.Log("interrupt")
				result("error_during_execution", true, nil)
				continue
			}
			c.Write(object{"type": "control_response", "response": object{"subtype": "success", "request_id": message["request_id"], "response": object{}}})
		case "control_response":
			c.LogJSON("answer", message["response"])
			if answers++; c.Scenario == "permissions" && answers == 5 || c.Scenario == "withdrawn" {
				result("success", false, "end_turn")
			}
		case "user":
			c.LogJSON("prompt", message["message"])
			if c.Scenario == "missing session" {
				result("error_during_execution", true, nil)
				os.Exit(1)
			}
			system()
			switch c.Scenario {
			case "events":
				stream(object{"type": "message_start", "message": object{"id": "m1"}})
				stream(object{"type": "content_block_delta", "index": 0, "delta": object{"type": "thinking_delta", "thinking": "think"}})
				stream(object{"type": "content_block_delta", "index": 1, "delta": object{"type": "text_delta", "text": "hello"}})
				assistant("m1", nil, object{"type": "text", "text": "hello"})
				assistant("m1", nil, object{"type": "tool_use", "id": "t1", "name": "Edit", "input": object{"file_path": "/w/a", "old_string": "x", "new_string": "y"}})
				assistant("sub", "t1", object{"type": "text", "text": "subagent"})
				toolResult("t1", "ok", false)
				assistant("m1", nil, object{"type": "tool_use", "id": "t2", "name": "mcp__s__t", "input": object{"a": 1}})
				toolResult("t2", []any{object{"type": "text", "text": "broken"}}, true)
				assistant("m2", nil, object{"type": "text", "text": "not streamed"})
				result("success", false, "end_turn")
			case "permissions":
				ask("p1", "Bash", object{"command": "rm x"}, object{"permission_suggestions": []any{object{"type": "addRules"}}, "decision_reason": "why"})
				ask("p2", "Write", object{"file_path": "/w/a", "content": "x"}, nil)
				ask("p3", "AskUserQuestion", object{}, nil)
				c.Write(object{"type": "control_request", "request_id": "p4", "request": object{"subtype": "elicitation"}})
				c.Write(object{"type": "control_request", "request_id": "p5", "request": object{"subtype": "hook_callback"}})
			case "withdrawn":
				ask("p1", "Bash", object{"command": "rm x"}, nil)
				c.Write(object{"type": "control_cancel_request", "request_id": "p1"})
			case "cancel":
				ask("p1", "Bash", object{"command": "rm x"}, nil)
			case "limit":
				c.Write(object{"type": "rate_limit_event", "rate_limit_info": object{"status": "rejected", "resetsAt": 500}})
				c.Write(object{"type": "assistant", "error": "rate_limit", "message": object{"id": "e", "content": []any{object{"type": "text", "text": "limit"}}}})
				result("success", true, nil)
			case "crash":
				os.Exit(1)
			case "error_max_turns":
				result("error_max_turns", true, nil)
			case "refusal", "max_tokens":
				result("success", false, c.Scenario)
			default:
				c.Write(object{"type": "assistant", "error": c.Scenario, "message": object{"id": "e", "content": []any{}}})
				result("success", true, nil)
			}
		}
	}
}

func newDriver(t *testing.T, scenario string) (*Driver, *agenttest.Agent) {
	t.Helper()
	fake := agenttest.Install(t, scenario, minimumVersion)
	d := New(Options{Path: fake.Path, Logger: slog.New(slog.DiscardHandler)})
	t.Cleanup(d.Close)
	return d, fake
}

func request(t *testing.T) agent.RunRequest {
	return agent.RunRequest{Prompt: "hi", WorkingDirectory: t.TempDir()}
}

func TestStatus(t *testing.T) {
	for scenario, want := range map[string]string{
		"plan":       "LOGIN_STATE_LOGGED_IN ACCOUNT_KIND_SUBSCRIPTION a@example.com max",
		"key":        "LOGIN_STATE_LOGGED_IN ACCOUNT_KIND_API_KEY  ",
		"cloud":      "LOGIN_STATE_LOGGED_IN ACCOUNT_KIND_OTHER  ",
		"logged out": "LOGIN_STATE_LOGGED_OUT ACCOUNT_KIND_UNSPECIFIED  ",
		"broken":     "LOGIN_STATE_UNKNOWN ACCOUNT_KIND_UNSPECIFIED  ",
	} {
		t.Run(scenario, func(t *testing.T) {
			d, _ := newDriver(t, scenario)
			status := d.Status(t.Context())
			got := strings.Join([]string{status.GetLoginState().String(), status.GetAccount().GetKind().String(), status.GetAccount().GetDisplayName(), status.GetAccount().GetPlanName()}, " ")
			if got != want {
				t.Errorf("got %s, want %s", got, want)
			}
			if len(status.GetLoginMethods()) != 0 {
				t.Error("the driver offers a login")
			}
		})
	}
}

func TestNoLogin(t *testing.T) {
	d, _ := newDriver(t, "plan")
	if err := d.Login(t.Context(), byoav1.LoginMethod_LOGIN_METHOD_BROWSER, nil); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE {
		t.Errorf("login: %v", err)
	}
	if err := d.Logout(t.Context()); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE {
		t.Errorf("logout: %v", err)
	}
}

func TestEvents(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")
	d, fake := newDriver(t, "events")
	sink := &agenttest.Sink{}
	r := request(t)
	r.Model, r.SessionID = "opus", "s1"
	outcome, err := d.Run(t.Context(), r, sink.AsSink())
	if err != nil || outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatal(outcome, err)
	}
	want := []string{
		"started s1 m", "reasoning m1-0 think", "message m1-1 hello",
		"tool t1 IN_PROGRESS", "tool t1 COMPLETED", "tool t2 IN_PROGRESS", "tool t2 FAILED", "message m2-0 not streamed",
	}
	if !slices.Equal(sink.Events, want) {
		t.Errorf("events\n%s\nwant\n%s", strings.Join(sink.Events, "\n"), strings.Join(want, "\n"))
	}
	edit := sink.ToolCalls[1]
	if edit.GetOutput() != "ok" || edit.GetPaths()[0] != "/w/a" || !strings.Contains(edit.GetDiffs()[0].GetUnifiedDiff(), "-x\n+y\n") {
		t.Errorf("edit %v", edit)
	}
	if got := sink.ToolCalls[3].GetOutput(); got != "broken" {
		t.Errorf("tool error %q", got)
	}
	// The permission mode of the user and the settings of the project must not
	// apply.
	command := fake.Log(t, "start ")[0]
	for _, part := range []string{"--permission-mode default", "--setting-sources user", "--permission-prompt-tool stdio", "--model opus", "--resume s1"} {
		if !strings.Contains(command, part) {
			t.Errorf("command %q has no %q", command, part)
		}
	}
	if len(fake.Log(t, "nested")) != 0 {
		t.Error("claude got the variables of another session")
	}
	// The process ended before the run returned.
	if len(fake.Log(t, "end")) != 1 {
		t.Error("the process still runs")
	}
}

func TestPermissions(t *testing.T) {
	for name, tc := range map[string]struct {
		kind        byoav1.PermissionOptionKind
		first, next string
	}{
		"once": {
			byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE,
			`{"request_id":"p1","response":{"behavior":"allow","updatedInput":{"command":"rm x"}},"subtype":"success"}`,
			`{"request_id":"p2","response":{"behavior":"allow","updatedInput":{"content":"x","file_path":"/w/a"}},"subtype":"success"}`,
		},
		"always": {
			byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS,
			`{"request_id":"p1","response":{"behavior":"allow","updatedInput":{"command":"rm x"},"updatedPermissions":[{"type":"addRules"}]},"subtype":"success"}`,
			// The second request has no suggestion, so it has no such option.
			`{"request_id":"p2","response":{"behavior":"deny","message":"The user rejected this action."},"subtype":"success"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, fake := newDriver(t, "permissions")
			sink := &agenttest.Sink{Answer: agenttest.Choose(tc.kind)}
			if _, err := d.Run(t.Context(), request(t), sink.AsSink()); err != nil {
				t.Fatal(err)
			}
			got := fake.Log(t, "answer")
			slices.SortFunc(got, func(a, b string) int {
				return strings.Compare(a[strings.Index(a, "request_id"):], b[strings.Index(b, "request_id"):])
			})
			if len(got) != 5 || got[0] != tc.first || got[1] != tc.next || !strings.Contains(got[2], "deny") || !strings.Contains(got[3], "decline") || !strings.Contains(got[4], "error") {
				t.Errorf("answers\n%s", strings.Join(got, "\n"))
			}
			if len(sink.Permission) != 2 {
				t.Errorf("%d requests, want 2 without the questions", len(sink.Permission))
			}
		})
	}
}

func TestWithdrawnPermission(t *testing.T) {
	d, _ := newDriver(t, "withdrawn")
	sink := &agenttest.Sink{}
	if _, err := d.Run(t.Context(), request(t), sink.AsSink()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(sink.Events, "permission closed") {
		t.Errorf("events %v", sink.Events)
	}
}

func TestCancel(t *testing.T) {
	d, fake := newDriver(t, "cancel")
	ctx, cancel := context.WithCancel(t.Context())
	sink := &agenttest.Sink{OnEvent: func(event string) {
		if event == "permission p1" {
			cancel()
		}
	}}
	if _, err := d.Run(ctx, request(t), sink.AsSink()); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_CANCELLED {
		t.Fatalf("error %v", err)
	}
	if len(fake.Log(t, "interrupt")) != 1 {
		t.Error("claude got no interrupt")
	}
}

func TestEnds(t *testing.T) {
	type want struct {
		outcome byoav1.RunOutcome
		code    byoav1.ErrorCode
	}
	for scenario, w := range map[string]want{
		"refusal":               {outcome: byoav1.RunOutcome_RUN_OUTCOME_REFUSED},
		"max_tokens":            {outcome: byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED},
		"error_max_turns":       {outcome: byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED},
		"limit":                 {code: byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED},
		"authentication_failed": {code: byoav1.ErrorCode_ERROR_CODE_LOGIN_REQUIRED},
		"model_not_found":       {code: byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST},
		"server_error":          {code: byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED},
		"crash":                 {code: byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED},
		"missing session":       {code: byoav1.ErrorCode_ERROR_CODE_NOT_FOUND},
	} {
		t.Run(scenario, func(t *testing.T) {
			d, _ := newDriver(t, scenario)
			r := request(t)
			if scenario == "missing session" {
				r.SessionID = "s9"
			}
			outcome, err := d.Run(t.Context(), r, (&agenttest.Sink{}).AsSink())
			if outcome != w.outcome || agenttest.Code(err) != w.code {
				t.Fatalf("got %v, %v", outcome, err)
			}
			if w.code == byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED && agent.AsError(err).RetryTime.Unix() != 500 {
				t.Errorf("retry time %v", agent.AsError(err).RetryTime)
			}
		})
	}
}
