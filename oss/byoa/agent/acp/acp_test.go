// SPDX-License-Identifier: Apache-2.0

package acp

import (
	"context"
	"encoding/json"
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

func TestMain(m *testing.M) { agenttest.Main(m, server) }

// server is a small ACP agent. The scenario selects its behavior.
func server(c *agenttest.Conn) {
	c.Log("config " + os.Getenv(configVariable))
	var prompt, login object
	urls := 0
	update := func(fields object) {
		c.Notify("session/update", object{"sessionId": "s1", "update": fields})
	}
	text := func(kind, id, value string) {
		fields := object{"sessionUpdate": kind, "content": object{"type": "text", "text": value}}
		if id != "" {
			fields["messageId"] = id
		}
		update(fields)
	}
	for {
		request, ok := c.Read()
		if !ok {
			return
		}
		params, _ := request["params"].(object)
		method, _ := request["method"].(string)
		switch method {
		case "initialize":
			capabilities := object{"loadSession": true, "sessionCapabilities": object{"close": object{}}}
			if c.Scenario != "load" {
				capabilities["sessionCapabilities"] = object{"close": object{}, "resume": object{}}
			}
			version, method := 1, any(nil)
			if c.Scenario == "grok 2" {
				method = "xai.api_key"
			}
			if c.Scenario == "new protocol" {
				version = 2
			}
			c.Reply(request, object{
				"protocolVersion": version, "agentCapabilities": capabilities,
				"authMethods": []any{object{"id": "xai.api_key"}, object{"id": "grok.com"}},
				"_meta":       object{"modelState": object{"currentModelId": "default-model"}, "defaultAuthMethodId": method},
			})
		case "session/new", "session/load", "session/resume":
			c.LogJSON(method, params)
			switch {
			case c.Scenario == "no login":
				c.Fail(request, -32000, nil)
				continue
			case params["sessionId"] == "missing":
				c.Fail(request, -32602, nil)
				continue
			case method == "session/load":
				text("agent_message_chunk", "old", "history")
			}
			c.Reply(request, object{"sessionId": "s1", "configOptions": []any{object{"id": "model", "category": "model", "currentValue": "session-model"}}})
		case "session/set_config_option":
			c.LogJSON(method, params)
			if params["value"] == "bad" {
				c.Fail(request, -32602, nil)
				continue
			}
			c.Reply(request, object{"configOptions": []any{}})
		case "session/close":
			c.Log("closed")
			c.Reply(request, object{})
		case "session/cancel":
			c.Log("cancelled")
			c.Reply(prompt, object{"stopReason": "cancelled"})
		case "_x.ai/yolo_mode_changed":
			c.LogJSON("mode", params)
		case "_x.ai/auth/info":
			info := object{"methodId": nil}
			switch c.Scenario {
			case "subscription":
				info = object{"methodId": "cached_token", "email": "a@example.com"}
			case "key":
				info = object{"methodId": "xai.api_key"}
			}
			c.Reply(request, info)
		case "authenticate":
			c.LogJSON(method, params)
			login = request
		case "_x.ai/auth/get_url":
			// The page is not ready at the first request.
			if urls++; urls == 1 {
				c.Reply(request, object{"auth_url": nil})
				continue
			}
			c.Reply(request, object{"auth_url": "https://accounts.example.com"})
			switch c.Scenario {
			case "login succeeds":
				c.Reply(login, object{})
			case "login fails":
				c.Fail(login, -32000, nil)
			}
		case "_x.ai/auth/cancel":
			c.LogJSON(method, params)
			c.Reply(request, object{"cancelled": true})
		case "_x.ai/auth/logout":
			c.Log("logout")
			c.Reply(request, object{"ok": true})
		case "session/prompt":
			prompt = request
			switch c.Scenario {
			case "events":
				text("user_message_chunk", "", "hi")
				text("agent_thought_chunk", "", "think")
				text("agent_message_chunk", "", "a")
				text("agent_message_chunk", "", "b")
				update(object{"sessionUpdate": "tool_call", "toolCallId": "t", "title": "Edit", "kind": "edit", "status": "pending"})
				update(object{"sessionUpdate": "tool_call_update", "toolCallId": "t", "status": "in_progress", "locations": []any{object{"path": "/w/a"}}, "rawInput": object{"command": []any{"ls", "-l"}}})
				update(object{"sessionUpdate": "tool_call_update", "toolCallId": "t", "status": "completed", "content": []any{
					object{"type": "content", "content": object{"type": "text", "text": "done"}},
					object{"type": "diff", "path": "/w/a", "oldText": "x\n", "newText": "y\n"},
					object{"type": "diff", "path": "/w/b", "newText": "z\n"},
				}})
				text("agent_message_chunk", "", "c")
				text("agent_message_chunk", "m", "d")
				update(object{"sessionUpdate": "future_event"})
				c.Reply(request, object{"stopReason": "end_turn"})
			case "permission", "cancel":
				update(object{"sessionUpdate": "tool_call", "toolCallId": "t", "title": "Run", "kind": "execute", "rawInput": object{"command": "rm x"}})
				c.Write(object{"jsonrpc": "2.0", "id": "p", "method": "session/request_permission", "params": object{
					"sessionId": "s1", "toolCall": object{"toolCallId": "t"},
					"options": []any{
						object{"optionId": "a", "name": "Always", "kind": "allow_always"},
						object{"optionId": "o", "name": "Once", "kind": "allow_once"},
						object{"optionId": "f", "name": "Future", "kind": "future_kind"},
						object{"optionId": "r", "name": "No", "kind": "reject_once"},
					},
				}})
			case "question":
				c.Write(object{"jsonrpc": "2.0", "id": "p", "method": "elicitation/create", "params": object{"sessionId": "s1"}})
			case "usage limit":
				c.Fail(request, -32003, object{"retryAfterMs": 60_000})
			case "login expired":
				c.Fail(request, -32000, nil)
			case "failure":
				c.Fail(request, -32603, nil)
			default:
				c.Reply(request, object{"stopReason": strings.TrimPrefix(c.Scenario, "stop:")})
			}
		case "":
			c.LogJSON("answer", []any{request["result"], request["error"]})
			if c.Scenario == "cancel" {
				continue
			}
			outcome, _ := json.Marshal(request["result"])
			reason := "end_turn"
			if strings.Contains(string(outcome), `"r"`) {
				// OpenCode ends the turn after a rejection.
				reason = "cancelled"
			}
			c.Reply(prompt, object{"stopReason": reason})
		}
	}
}

type constructor func(Options) *Driver

func newTestDriver(t *testing.T, create constructor, scenario string) (*Driver, *agenttest.Agent) {
	t.Helper()
	fake := agenttest.Install(t, scenario, "9.0.0")
	d := create(Options{Path: fake.Path, Logger: slog.New(slog.DiscardHandler)})
	t.Cleanup(d.Close)
	return d, fake
}

var start = agent.RunRequest{Prompt: "hi", WorkingDirectory: "/w"}

func TestEvents(t *testing.T) {
	d, fake := newTestDriver(t, NewGrok, "events")
	sink := &agenttest.Sink{}
	outcome, err := d.Run(t.Context(), start, sink.AsSink())
	if err != nil || outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatal(outcome, err)
	}
	want := []string{
		"started s1 session-model", "reasoning text-1 think", "message text-2 a", "message text-2 b",
		"tool t PENDING", "tool t IN_PROGRESS", "tool t COMPLETED", "message text-3 c", "message message-m d",
	}
	if !slices.Equal(sink.Events, want) {
		t.Errorf("events\n%s\nwant\n%s", strings.Join(sink.Events, "\n"), strings.Join(want, "\n"))
	}
	call := sink.ToolCalls[2]
	if call.GetTitle() != "Edit" || call.GetKind() != byoav1.ToolKind_TOOL_KIND_EDIT || call.GetCommand() != "ls -l" || call.GetOutput() != "done" || call.GetPaths()[0] != "/w/a" {
		t.Errorf("tool call %v", call)
	}
	if diffs := call.GetDiffs(); len(diffs) != 2 || !strings.Contains(diffs[0].GetUnifiedDiff(), "-x\n+y\n") || !strings.Contains(diffs[1].GetUnifiedDiff(), "/dev/null") {
		t.Errorf("diffs %v", call.GetDiffs())
	}
	if len(fake.Log(t, "closed")) != 1 {
		t.Error("the session is open after the run")
	}
}

// Grok Build can start in a mode that approves actions without the user. The
// driver turns it off for new and for continued sessions.
func TestGrokAlwaysAsks(t *testing.T) {
	d, fake := newTestDriver(t, NewGrok, "stop:end_turn")
	for _, session := range []string{"", "s1"} {
		for _, auto := range []bool{false, true} {
			request := start
			request.SessionID, request.AutoApprove = session, auto
			if _, err := d.Run(t.Context(), request, (&agenttest.Sink{}).AsSink()); err != nil {
				t.Fatal(err)
			}
		}
	}
	opened := append(fake.Log(t, "session/new"), fake.Log(t, "session/resume")...)
	for _, params := range opened {
		if !strings.Contains(params, `"yoloMode":false`) || !strings.Contains(params, `"autoMode":false`) {
			t.Errorf("session without the mode: %s", params)
		}
	}
	modes := fake.Log(t, "mode")
	if len(opened) != 4 || len(modes) != 4 || !strings.Contains(modes[0], `"permission_mode":"ask"`) {
		t.Errorf("%d sessions, modes %v", len(opened), modes)
	}
	if got := fake.Log(t, "start "); len(got) != 1 || !strings.Contains(got[0], "--no-leader") {
		t.Errorf("processes %v", got)
	}
}

// OpenCode allows every action by default. Only a run that asks gets the
// additional rules, because they would replace a denial of the user.
func TestOpenCodeRules(t *testing.T) {
	t.Setenv(configVariable, `{"model":"m","permissions":[{"action":"shell","resource":"*","effect":"allow"}]}`)
	d, fake := newTestDriver(t, NewOpenCode, "stop:end_turn")
	for _, auto := range []bool{false, true, false} {
		request := start
		request.AutoApprove = auto
		if _, err := d.Run(t.Context(), request, (&agenttest.Sink{}).AsSink()); err != nil {
			t.Fatal(err)
		}
	}
	configs := fake.Log(t, "config")
	if len(configs) != 2 {
		t.Fatalf("%d processes, want one for each permission mode", len(configs))
	}
	if strings.Contains(configs[1], `"ask"`) {
		t.Errorf("automatic approval changes the rules: %s", configs[1])
	}
	var config struct {
		Model       string
		Permissions []struct{ Action, Resource, Effect string }
		Agents      map[string]struct {
			Permissions []struct{ Action, Resource, Effect string }
		}
	}
	if err := json.Unmarshal([]byte(configs[0]), &config); err != nil {
		t.Fatal(err)
	}
	if config.Model != "m" || len(config.Permissions) != 1+len(askActions) || len(config.Agents["build"].Permissions) != len(askActions) {
		t.Errorf("configuration %s", configs[0])
	}
	if last := config.Permissions[2]; last.Action != "shell" || last.Resource != "*" || last.Effect != "ask" {
		t.Errorf("rule %+v", last)
	}
	if got := askConfig("{ // comment\n}"); !strings.Contains(got, `"ask"`) {
		t.Errorf("configuration with a comment: %s", got)
	}
}

func TestPermission(t *testing.T) {
	for name, tc := range map[string]struct {
		kind   byoav1.PermissionOptionKind
		answer string
	}{
		"allow":  {byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE, `"optionId":"o"`},
		"reject": {byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE, `"optionId":"r"`},
		// Without an answer, for example for automatic approval without a
		// suitable option, the action is rejected.
		"no answer": {byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ALWAYS, `"optionId":"r"`},
	} {
		t.Run(name, func(t *testing.T) {
			d, fake := newTestDriver(t, NewOpenCode, "permission")
			sink := &agenttest.Sink{Answer: agenttest.Choose(tc.kind)}
			outcome, err := d.Run(t.Context(), start, sink.AsSink())
			if err != nil || outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
				t.Fatal(outcome, err)
			}
			if got := fake.Log(t, "answer"); len(got) != 1 || !strings.Contains(got[0], tc.answer) {
				t.Errorf("answer %v, want %s", got, tc.answer)
			}
			asked := sink.Permission[0]
			if asked.GetToolCall().GetCommand() != "rm x" || len(asked.GetOptions()) != 3 {
				t.Errorf("request %v", asked)
			}
		})
	}
}

func TestQuestionIsDeclined(t *testing.T) {
	d, fake := newTestDriver(t, NewOpenCode, "question")
	if _, err := d.Run(t.Context(), start, (&agenttest.Sink{}).AsSink()); err != nil {
		t.Fatal(err)
	}
	if got := fake.Log(t, "answer"); !strings.Contains(got[0], "-32601") {
		t.Errorf("answer %v", got)
	}
}

func TestCancel(t *testing.T) {
	d, fake := newTestDriver(t, NewGrok, "cancel")
	ctx, cancel := context.WithCancel(t.Context())
	sink := &agenttest.Sink{OnEvent: func(event string) {
		if event == "permission t" {
			cancel()
		}
	}}
	if _, err := d.Run(ctx, start, sink.AsSink()); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_CANCELLED {
		t.Fatalf("error %v", err)
	}
	if len(fake.Log(t, "cancelled")) != 1 || len(fake.Log(t, "end")) != 0 {
		t.Error("the turn is not cancelled or the process ended")
	}
}

func TestSessions(t *testing.T) {
	d, fake := newTestDriver(t, NewGrok, "load")
	request := start
	request.SessionID = "s1"
	sink := &agenttest.Sink{}
	// The unknown stop reason is not important here.
	_, _ = d.Run(t.Context(), request, sink.AsSink())
	if want := []string{"started s1 default-model"}; !slices.Equal(sink.Events, want) {
		t.Errorf("events %v, want %v without the history", sink.Events, want)
	}
	if got := fake.Log(t, "session/set_config_option"); len(got) != 1 || !strings.Contains(got[0], "default-model") {
		t.Errorf("model of a continued session: %v", got)
	}
	request.SessionID = "missing"
	if _, err := d.Run(t.Context(), request, sink.AsSink()); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Errorf("missing session: %v", err)
	}
	request = start
	request.Model = "bad"
	if _, err := d.Run(t.Context(), request, sink.AsSink()); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST {
		t.Errorf("unknown model: %v", err)
	}
}

func TestEnds(t *testing.T) {
	type want struct {
		outcome byoav1.RunOutcome
		code    byoav1.ErrorCode
	}
	for scenario, w := range map[string]want{
		"stop:max_tokens":        {outcome: byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED},
		"stop:max_turn_requests": {outcome: byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED},
		"stop:refusal":           {outcome: byoav1.RunOutcome_RUN_OUTCOME_REFUSED},
		"stop:cancelled":         {code: byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED},
		"stop:future":            {code: byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED},
		"usage limit":            {code: byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED},
		"login expired":          {code: byoav1.ErrorCode_ERROR_CODE_LOGIN_REQUIRED},
		"no login":               {code: byoav1.ErrorCode_ERROR_CODE_LOGIN_REQUIRED},
		"failure":                {code: byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED},
		"new protocol":           {code: byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED},
	} {
		t.Run(scenario, func(t *testing.T) {
			d, _ := newTestDriver(t, NewGrok, scenario)
			outcome, err := d.Run(t.Context(), start, (&agenttest.Sink{}).AsSink())
			if outcome != w.outcome || agenttest.Code(err) != w.code {
				t.Fatalf("got %v, %v", outcome, err)
			}
			if err != nil && strings.Contains(err.Error(), "secret") {
				t.Errorf("the error has the text of the agent: %v", err)
			}
			if w.code == byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED && agent.AsError(err).RetryTime.IsZero() {
				t.Error("no retry time")
			}
		})
	}
}

func TestGrokAccount(t *testing.T) {
	for scenario, want := range map[string]string{
		"subscription": "LOGIN_STATE_LOGGED_IN ACCOUNT_KIND_SUBSCRIPTION a@example.com",
		"key":          "LOGIN_STATE_LOGGED_IN ACCOUNT_KIND_API_KEY ",
		"grok 2":       "LOGIN_STATE_LOGGED_IN ACCOUNT_KIND_API_KEY ",
		"logged out":   "LOGIN_STATE_LOGGED_OUT ACCOUNT_KIND_UNSPECIFIED ",
		"new protocol": "LOGIN_STATE_UNKNOWN ACCOUNT_KIND_UNSPECIFIED ",
	} {
		t.Run(scenario, func(t *testing.T) {
			d, _ := newTestDriver(t, NewGrok, scenario)
			status := d.Status(t.Context())
			got := strings.Join([]string{status.GetLoginState().String(), status.GetAccount().GetKind().String(), status.GetAccount().GetDisplayName()}, " ")
			if got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}
}

func TestGrokLogin(t *testing.T) {
	var pages []string
	progress := func(p *byoav1.LoginProgress) { pages = append(pages, p.GetBrowser().GetUrl()) }
	const browser = byoav1.LoginMethod_LOGIN_METHOD_BROWSER

	d, fake := newTestDriver(t, NewGrok, "login succeeds")
	if err := d.Login(t.Context(), browser, progress); err != nil {
		t.Fatal(err)
	}
	if got := fake.Log(t, "authenticate"); !strings.Contains(got[0], `"methodId":"grok.com"`) || !strings.Contains(got[0], `"force_interactive":true`) {
		t.Errorf("authenticate %v", got)
	}
	if err := d.Logout(t.Context()); err != nil || len(fake.Log(t, "logout")) != 1 {
		t.Errorf("logout: %v", err)
	}
	if err := d.Login(t.Context(), byoav1.LoginMethod_LOGIN_METHOD_DEVICE_CODE, progress); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE {
		t.Errorf("device code: %v", err)
	}

	d, _ = newTestDriver(t, NewGrok, "login fails")
	if err := d.Login(t.Context(), browser, func(*byoav1.LoginProgress) {}); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_LOGIN_FAILED {
		t.Errorf("failed login: %v", err)
	}

	d, fake = newTestDriver(t, NewGrok, "login waits")
	ctx, cancel := context.WithCancel(t.Context())
	err := d.Login(ctx, browser, func(p *byoav1.LoginProgress) { progress(p); cancel() })
	if agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_CANCELLED || len(fake.Log(t, "_x.ai/auth/cancel")) != 1 {
		t.Errorf("cancelled login: %v", err)
	}
	if len(pages) == 0 || pages[len(pages)-1] != "https://accounts.example.com" {
		t.Errorf("pages %v", pages)
	}
}

func TestOpenCodeManagesItsLogins(t *testing.T) {
	d, _ := newTestDriver(t, NewOpenCode, "stop:end_turn")
	status := d.Status(t.Context())
	if status.GetLoginState() != byoav1.LoginState_LOGIN_STATE_MANAGED_BY_AGENT || len(status.GetLoginMethods()) != 0 || slices.Contains(status.GetCapabilities(), byoav1.AgentCapability_AGENT_CAPABILITY_LOGOUT) {
		t.Errorf("status %v", status)
	}
	if err := d.Logout(t.Context()); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE {
		t.Errorf("logout: %v", err)
	}
}
