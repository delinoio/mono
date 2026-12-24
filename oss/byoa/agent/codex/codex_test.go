// SPDX-License-Identifier: Apache-2.0

package codex

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/delinoio/mono/oss/byoa/agent"
	"github.com/delinoio/mono/oss/byoa/internal/agenttest"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

type object = agenttest.Object

func TestMain(m *testing.M) { agenttest.Main(m, server) }

// server is a small app-server. The scenario selects the turn.
func server(c *agenttest.Conn) {
	thread := "thread-1"
	event := func(method string, fields object) {
		params := object{"threadId": thread, "turnId": "turn-1"}
		for name, value := range fields {
			params[name] = value
		}
		c.Notify(method, params)
	}
	end := func(status string, info any) {
		turn := object{"id": "turn-1", "status": status}
		if info != nil {
			turn["error"] = object{"message": "secret", "codexErrorInfo": info}
		}
		event("turn/completed", object{"turn": turn})
	}
	answers, wanted := 0, map[string]int{"permissions": 9, "resolved": 1}
	for {
		request, ok := c.Read()
		if !ok {
			return
		}
		params, _ := request["params"].(object)
		switch request["method"] {
		case "initialize", "config/read", "account/login/cancel", "account/logout":
			c.Log("call " + request["method"].(string))
			c.Reply(request, object{"config": object{"model": "configured"}})
		case "account/read":
			var account any
			switch c.Scenario {
			case "chatgpt":
				account = object{"type": "chatgpt", "email": "a@example.com", "planType": "plus"}
			case "key":
				account = object{"type": "apiKey"}
			}
			c.Reply(request, object{"account": account, "requiresOpenaiAuth": c.Scenario != "other provider"})
		case "account/rateLimits/read":
			c.Reply(request, object{"rateLimits": object{"primary": object{"usedPercent": 100, "resetsAt": 500}, "secondary": object{"usedPercent": 50, "resetsAt": 900}}})
		case "account/login/start":
			// The completion can arrive directly after the reply.
			if params["type"] == "chatgpt" {
				c.Reply(request, object{"type": "chatgpt", "loginId": "l", "authUrl": "https://auth.example.com"})
			} else {
				c.Reply(request, object{"type": "chatgptDeviceCode", "loginId": "l", "verificationUrl": "https://auth.example.com/device", "userCode": "AB-CD"})
			}
			if c.Scenario != "login waits" {
				c.Notify("account/login/completed", object{"loginId": "other", "success": true})
				c.Notify("account/login/completed", object{"loginId": "l", "success": c.Scenario == "login succeeds"})
			}
		case "thread/start", "thread/resume":
			c.LogJSON(request["method"].(string), params)
			if params["threadId"] == "missing" {
				c.Fail(request, -32600, nil)
				continue
			}
			c.Reply(request, object{"thread": object{"id": thread}, "model": "m"})
		case "turn/interrupt":
			c.LogJSON("turn/interrupt", params)
			c.Reply(request, object{})
			if c.Scenario == "cancel" {
				end("interrupted", nil)
			}
		case "turn/start":
			c.LogJSON("turn/start", params)
			c.Reply(request, object{"turn": object{"id": "turn-1"}})
			playTurn(c, event, end)
		default:
			if request["method"] == nil {
				c.LogJSON("answer", []any{request["id"], request["result"], request["error"]})
				if answers++; answers == wanted[c.Scenario] {
					end("completed", nil)
				}
			}
		}
	}
}

func playTurn(c *agenttest.Conn, event func(string, object), end func(string, any)) {
	ask := func(id any, method string, params object) {
		params["threadId"] = "thread-1"
		c.Write(object{"id": id, "method": method, "params": params})
	}
	command := func(status, output string) object {
		return object{"type": "commandExecution", "id": "cmd", "command": "ls", "status": status, "aggregatedOutput": output, "commandActions": []any{object{"type": "listFiles"}}}
	}
	switch c.Scenario {
	case "events":
		c.Notify("item/agentMessage/delta", object{"threadId": "other", "itemId": "x", "delta": "not mine"})
		event("item/reasoning/summaryTextDelta", object{"itemId": "r", "delta": "think", "summaryIndex": 1})
		event("item/completed", object{"item": object{"type": "reasoning", "id": "r", "summary": []any{"a", "think"}, "content": []any{}}})
		event("item/started", object{"item": command("inProgress", "")})
		event("item/commandExecution/outputDelta", object{"itemId": "cmd", "delta": "a"})
		event("item/commandExecution/outputDelta", object{"itemId": "cmd", "delta": "b"})
		event("item/completed", object{"item": command("completed", "ab")})
		event("item/completed", object{"item": object{"type": "fileChange", "id": "file", "status": "declined", "changes": []any{
			object{"path": "/w/new", "kind": object{"type": "add"}, "diff": "x\n"},
			object{"path": "/w/old", "kind": object{"type": "update"}, "diff": "@@ -1 +1 @@\n-a\n+b\n"},
		}}})
		event("item/completed", object{"item": object{"type": "mcpToolCall", "id": "mcp", "server": "s", "tool": "t", "status": "failed", "error": object{"message": "broken"}}})
		event("item/completed", object{"item": object{"type": "userMessage", "id": "u", "content": []any{object{"type": "text", "text": "hi"}}}})
		event("item/agentMessage/delta", object{"itemId": "m", "delta": "hel"})
		event("item/agentMessage/delta", object{"itemId": "m", "delta": "lo"})
		event("item/completed", object{"item": object{"type": "agentMessage", "id": "m", "text": "hello"}})
		event("item/completed", object{"item": object{"type": "agentMessage", "id": "n", "text": "short"}})
		end("completed", nil)
	case "permissions":
		event("item/started", object{"item": command("inProgress", "")})
		// The threads of subagents belong to the same run.
		c.Notify("thread/started", object{"thread": object{"id": "child", "parentThreadId": "thread-1"}})
		c.Write(object{"id": 1, "method": "item/commandExecution/requestApproval", "params": object{"threadId": "child", "itemId": "c2", "command": "rm x", "reason": "why"}})
		ask(2, "item/fileChange/requestApproval", object{"itemId": "f"})
		ask(3, "item/permissions/requestApproval", object{"itemId": "p", "permissions": object{"network": object{"enabled": true}, "fileSystem": nil}})
		ask(4, "mcpServer/elicitation/request", object{"serverName": "s", "message": "Run t?", "_meta": object{"codex_approval_kind": "mcp_tool_call"}})
		ask(5, "mcpServer/elicitation/request", object{"serverName": "s", "message": "Your name?", "mode": "form"})
		ask(6, "item/tool/requestUserInput", object{"itemId": "q", "questions": []any{}})
		ask(7, "attestation/generate", object{})
		c.Write(object{"id": 8, "method": "item/commandExecution/requestApproval", "params": object{"threadId": "unknown"}})
		ask("last", "item/commandExecution/requestApproval", object{"itemId": "cmd"})
	case "resolved":
		ask(99, "item/commandExecution/requestApproval", object{"itemId": "cmd", "command": "ls"})
		event("serverRequest/resolved", object{"requestId": 99})
	case "cancel", "ignores cancel":
		ask(1, "item/commandExecution/requestApproval", object{"itemId": "cmd", "command": "ls"})
	case "crash":
		event("item/agentMessage/delta", object{"itemId": "m", "delta": "x"})
		panic("crash")
	default:
		kind, value, _ := strings.Cut(c.Scenario, ":")
		if kind == "object" {
			end("failed", object{value: object{"httpStatusCode": 500}})
			return
		}
		end("failed", value)
	}
}

func newDriver(t *testing.T, scenario string) (*Driver, *agenttest.Agent) {
	t.Helper()
	fake := agenttest.Install(t, scenario, minimumVersion)
	d := New(Options{Path: fake.Path, Logger: slog.New(slog.DiscardHandler)})
	t.Cleanup(d.Close)
	return d, fake
}

var start = agent.RunRequest{Prompt: "hi", WorkingDirectory: "/w"}

func TestStatus(t *testing.T) {
	for scenario, want := range map[string]string{
		"chatgpt":        "LOGIN_STATE_LOGGED_IN ACCOUNT_KIND_SUBSCRIPTION a@example.com plus",
		"key":            "LOGIN_STATE_LOGGED_IN ACCOUNT_KIND_API_KEY  ",
		"logged out":     "LOGIN_STATE_LOGGED_OUT ACCOUNT_KIND_UNSPECIFIED  ",
		"other provider": "LOGIN_STATE_LOGGED_IN ACCOUNT_KIND_OTHER  ",
	} {
		t.Run(scenario, func(t *testing.T) {
			d, _ := newDriver(t, scenario)
			status := d.Status(t.Context())
			got := strings.Join([]string{status.GetLoginState().String(), status.GetAccount().GetKind().String(), status.GetAccount().GetDisplayName(), status.GetAccount().GetPlanName()}, " ")
			if got != want || status.GetInstallState() != byoav1.InstallState_INSTALL_STATE_INSTALLED {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}
}

func TestLogin(t *testing.T) {
	var steps []*byoav1.LoginProgress
	progress := func(p *byoav1.LoginProgress) { steps = append(steps, p) }
	d, _ := newDriver(t, "login succeeds")
	if err := d.Login(t.Context(), byoav1.LoginMethod_LOGIN_METHOD_BROWSER, progress); err != nil {
		t.Fatal(err)
	}
	if err := d.Login(t.Context(), byoav1.LoginMethod_LOGIN_METHOD_DEVICE_CODE, progress); err != nil {
		t.Fatal(err)
	}
	if len(steps) != 2 || steps[0].GetBrowser().GetUrl() != "https://auth.example.com" || steps[1].GetDeviceCode().GetUserCode() != "AB-CD" {
		t.Errorf("steps %v", steps)
	}

	d, _ = newDriver(t, "login fails")
	if err := d.Login(t.Context(), byoav1.LoginMethod_LOGIN_METHOD_BROWSER, progress); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_LOGIN_FAILED {
		t.Errorf("rejected login: %v", err)
	}

	d, fake := newDriver(t, "login waits")
	ctx, cancel := context.WithCancel(t.Context())
	err := d.Login(ctx, byoav1.LoginMethod_LOGIN_METHOD_BROWSER, func(*byoav1.LoginProgress) { cancel() })
	if agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_CANCELLED {
		t.Errorf("cancelled login: %v", err)
	}
	if !slices.Contains(fake.Log(t, "call"), "account/login/cancel") {
		t.Error("codex did not get the cancellation")
	}
}

func TestEvents(t *testing.T) {
	d, fake := newDriver(t, "events")
	sink := &agenttest.Sink{}
	outcome, err := d.Run(t.Context(), start, sink.AsSink())
	if err != nil || outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatal(outcome, err)
	}
	want := []string{
		"started thread-1 m", "reasoning r-summary-1 think",
		"tool cmd IN_PROGRESS", "tool cmd IN_PROGRESS", "tool cmd IN_PROGRESS", "tool cmd COMPLETED",
		"tool file FAILED", "tool mcp FAILED", "message m hel", "message m lo", "message n short",
	}
	if !slices.Equal(sink.Events, want) {
		t.Errorf("events\n%s\nwant\n%s", strings.Join(sink.Events, "\n"), strings.Join(want, "\n"))
	}
	if call := sink.ToolCalls[2]; call.GetOutput() != "ab" || call.GetKind() != byoav1.ToolKind_TOOL_KIND_SEARCH || call.GetCommand() != "ls" {
		t.Errorf("command %v", call)
	}
	diffs := sink.ToolCalls[4].GetDiffs()
	if !strings.Contains(diffs[0].GetUnifiedDiff(), "--- /dev/null") || !strings.HasPrefix(diffs[1].GetUnifiedDiff(), "@@") {
		t.Errorf("diffs %v", diffs)
	}
	if sink.ToolCalls[5].GetOutput() != "broken" {
		t.Errorf("tool error %v", sink.ToolCalls[5])
	}
	turn := fake.Log(t, "turn/start")[0]
	for _, field := range []string{`"approvalPolicy":"untrusted"`, `"approvalsReviewer":"user"`, `"cwd":"/w"`} {
		if !strings.Contains(turn, field) {
			t.Errorf("turn/start %s has no %s", turn, field)
		}
	}
	if strings.Contains(turn, `"model"`) {
		t.Errorf("a new session must use the default model: %s", turn)
	}
}

func TestResume(t *testing.T) {
	d, fake := newDriver(t, "events")
	request := start
	request.SessionID = "thread-1"
	if _, err := d.Run(t.Context(), request, (&agenttest.Sink{}).AsSink()); err != nil {
		t.Fatal(err)
	}
	if got := fake.Log(t, "thread/resume")[0]; !strings.Contains(got, `"model":"configured"`) || !strings.Contains(got, `"sandbox":"workspace-write"`) {
		t.Errorf("thread/resume %s", got)
	}
	request.Model = "other"
	if _, err := d.Run(t.Context(), request, (&agenttest.Sink{}).AsSink()); err != nil {
		t.Fatal(err)
	}
	if got := fake.Log(t, "turn/start")[1]; !strings.Contains(got, `"model":"other"`) {
		t.Errorf("turn/start %s", got)
	}
	request.SessionID = "missing"
	if _, err := d.Run(t.Context(), request, (&agenttest.Sink{}).AsSink()); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Errorf("missing session: %v", err)
	}
	if got := fake.Log(t, "start "); len(got) != 1 {
		t.Errorf("%d processes, want 1", len(got))
	}
}

func TestPermissions(t *testing.T) {
	for name, tc := range map[string]struct {
		answer func(*byoav1.PermissionRequest) (string, bool)
		want   []string
	}{
		"allow": {agenttest.Choose(byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE), []string{
			`["last",{"decision":"accept"},null]`,
			`[1,{"decision":"accept"},null]`,
			`[2,{"decision":"accept"},null]`,
			`[3,{"permissions":{"network":{"enabled":true}},"scope":"turn"},null]`,
			`[4,{"_meta":null,"action":"accept","content":null},null]`,
		}},
		"session": {agenttest.Choose(byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS), []string{
			`["last",{"decision":"acceptForSession"},null]`,
			`[1,{"decision":"acceptForSession"},null]`,
			`[2,{"decision":"acceptForSession"},null]`,
			`[3,{"permissions":{"network":{"enabled":true}},"scope":"session"},null]`,
			// The option does not exist for a tool of an MCP server.
			`[4,{"_meta":null,"action":"decline","content":null},null]`,
		}},
		"reject": {agenttest.Choose(byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE), []string{
			`["last",{"decision":"decline"},null]`,
			`[1,{"decision":"decline"},null]`,
			`[2,{"decision":"decline"},null]`,
			`[3,{"permissions":{},"scope":"turn"},null]`,
			`[4,{"_meta":null,"action":"decline","content":null},null]`,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			d, fake := newDriver(t, "permissions")
			sink := &agenttest.Sink{Answer: tc.answer}
			if _, err := d.Run(t.Context(), start, sink.AsSink()); err != nil {
				t.Fatal(err)
			}
			// byoa answers questions without the user, and never leaves a request
			// open.
			want := append(slices.Clone(tc.want),
				`[5,{"_meta":null,"action":"decline","content":null},null]`,
				`[6,{"answers":{}},null]`,
				`[7,null,{"code":-32601,"message":"byoa does not support this request"}]`,
				`[8,{"decision":"decline"},null]`)
			got := fake.Log(t, "answer")
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("answers\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			if first := sink.Permission[0]; len(sink.Permission) != 5 || first.GetToolCall().GetCommand() == "" && first.GetToolCall().GetTitle() == "" {
				t.Errorf("requests %v", sink.Permission)
			}
		})
	}
}

func TestAgentClosesAPermissionRequest(t *testing.T) {
	d, _ := newDriver(t, "resolved")
	sink := &agenttest.Sink{}
	if _, err := d.Run(t.Context(), start, sink.AsSink()); err != nil {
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
		if strings.HasPrefix(event, "permission") {
			cancel()
		}
	}}
	if _, err := d.Run(ctx, start, sink.AsSink()); agenttest.Code(err) != byoav1.ErrorCode_ERROR_CODE_CANCELLED {
		t.Fatalf("error %v", err)
	}
	if got := fake.Log(t, "turn/interrupt"); len(got) != 1 || !strings.Contains(got[0], "turn-1") {
		t.Errorf("interrupts %v", got)
	}
	// The process stays for the next run.
	if len(fake.Log(t, "end")) != 0 {
		t.Error("the process ended")
	}
}

func TestErrors(t *testing.T) {
	type want struct {
		outcome byoav1.RunOutcome
		code    byoav1.ErrorCode
	}
	for scenario, w := range map[string]want{
		"text:contextWindowExceeded":        {outcome: byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED},
		"text:cyberPolicy":                  {outcome: byoav1.RunOutcome_RUN_OUTCOME_REFUSED},
		"text:usageLimitExceeded":           {code: byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED},
		"text:unauthorized":                 {code: byoav1.ErrorCode_ERROR_CODE_LOGIN_REQUIRED},
		"text:modelNotFound":                {code: byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST},
		"text:futureError":                  {code: byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED},
		"object:responseStreamDisconnected": {code: byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED},
		"crash":                             {code: byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED},
	} {
		t.Run(scenario, func(t *testing.T) {
			d, _ := newDriver(t, scenario)
			outcome, err := d.Run(t.Context(), start, (&agenttest.Sink{}).AsSink())
			if outcome != w.outcome || agenttest.Code(err) != w.code {
				t.Fatalf("got %v, %v", outcome, err)
			}
			if err != nil && strings.Contains(err.Error(), "secret") {
				t.Errorf("the error has the text of the agent: %v", err)
			}
			if w.code == byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED && agent.AsError(err).RetryTime.Unix() != 500 {
				t.Errorf("retry time %v", agent.AsError(err).RetryTime)
			}
		})
	}
}
