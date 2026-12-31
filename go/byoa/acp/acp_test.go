// SPDX-License-Identifier: Apache-2.0

package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/delinoio/mono/go/byoa/agent"
	"github.com/delinoio/mono/go/byoa/byoatest"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

type message = byoatest.Message

func TestMain(m *testing.M) {
	byoatest.Main(m, map[string]func([]string){"acp": server})
}

// server is a short ACP agent. BYOA_FAKE_ACCOUNT is its account: "none",
// "key" or "user".
func server(arguments []string) {
	account := os.Getenv("BYOA_FAKE_ACCOUNT")
	switch strings.Join(arguments, " ") {
	case "--version":
		version := os.Getenv("BYOA_FAKE_VERSION")
		if version == "" {
			version = "9.9.9"
		}
		fmt.Println(version)
		return
	case "login --status":
		if account == "none" {
			os.Exit(1)
		}
		fmt.Println("Signed in as a@example.com (Google OAuth).")
		return
	case "login --device-auth":
		fmt.Print("\nTo sign in, open this URL in your browser:\n\n  https://example.com/device?user_code=X\n\nConfirm this code in your browser:\n\n  AB12-CD34\n")
		return
	case "login":
		fmt.Print("Opening your browser to sign in with Google...\nvisit:\n\n  https://example.com/auth\n")
		if account == "none" {
			os.Exit(1)
		}
		return
	case "logout":
		return
	}
	method := map[string]any{"none": nil, "key": "xai.api_key", "user": "grok.com"}[account]
	stream := byoatest.NewStream()
	modelOption := func(current string) []message {
		return []message{{"id": "model", "category": "model", "type": "select", "currentValue": current, "options": []message{
			{"value": "small"}, {"name": "group", "options": []message{{"value": "large"}}},
		}}}
	}
	settings := []string{}
	var prompt any
	for request := stream.Read(); request != nil; request = stream.Read() {
		params, _ := request["params"].(message)
		reply := func(result message) {
			stream.Write(message{"jsonrpc": "2.0", "id": request["id"], "result": result})
		}
		update := func(value message) {
			stream.Write(message{"jsonrpc": "2.0", "method": "session/update", "params": message{"sessionId": params["sessionId"], "update": value}})
		}
		if name, _ := request["method"].(string); strings.HasPrefix(name, "session/") && name != "session/prompt" {
			detail, _ := json.Marshal(params)
			settings = append(settings, name+string(detail))
		}
		switch request["method"] {
		case "initialize":
			var resume, closing any = message{}, message{}
			if os.Getenv("BYOA_FAKE_CAPABILITIES") == "null" {
				resume, closing = nil, nil
			}
			reply(message{"protocolVersion": 1, "_meta": message{"defaultAuthMethodId": method}, "agentCapabilities": message{
				"loadSession": true, "sessionCapabilities": message{"resume": resume, "close": closing},
			}})
		case "session/new":
			if account == "none" {
				stream.Write(message{"jsonrpc": "2.0", "id": request["id"], "error": message{"code": -32000, "message": "auth"}})
				continue
			}
			model := "small"
			if params["cwd"] == "/large" {
				model = "large"
			}
			reply(message{"sessionId": "new", "modes": message{"currentModeId": "accept-edits"}, "configOptions": modelOption(model)})
		case "session/resume", "session/load":
			if params["sessionId"] == "missing" {
				stream.Write(message{"jsonrpc": "2.0", "id": request["id"], "error": message{"code": -32002, "message": "missing"}})
				continue
			}
			reply(message{"modes": message{"currentModeId": "default"}, "configOptions": modelOption("large")})
		case "session/set_config_option", "session/set_mode", "session/close":
			reply(message{})
		case "session/cancel":
			stream.Write(message{"jsonrpc": "2.0", "id": prompt, "result": message{"stopReason": "cancelled"}})
		case nil:
			// The answer to the permission request.
			answer, _ := json.Marshal(request["result"])
			params = message{"sessionId": "new"}
			update(message{"sessionUpdate": "agent_message_chunk", "messageId": "answer", "content": message{"type": "text", "text": string(answer)}})
			reason := "end_turn"
			if strings.Contains(string(answer), "stop") {
				reason = "cancelled"
			}
			stream.Write(message{"jsonrpc": "2.0", "id": prompt, "result": message{"stopReason": reason}})
		case "session/prompt":
			prompt = request["id"]
			switch params["prompt"].([]any)[0].(message)["text"] {
			case "settings":
				update(message{"sessionUpdate": "agent_message_chunk", "messageId": "a", "content": message{"text": strings.Join(settings, "\n") + os.Getenv("OPENCODE_PERMISSION") + os.Getenv("OPENCODE_CONFIG_CONTENT")}})
			case "work":
				for _, value := range []message{
					{"sessionUpdate": "agent_thought_chunk", "content": message{"text": "hm"}},
					{"sessionUpdate": "agent_message_chunk", "content": message{"text": "he"}},
					{"sessionUpdate": "agent_message_chunk", "content": message{"text": "llo"}},
					{"sessionUpdate": "usage_update"},
					{"sessionUpdate": "tool_call", "toolCallId": "t", "title": "run", "rawInput": message{"command": "ls"}},
					{"sessionUpdate": "tool_call_update", "toolCallId": "t", "kind": "execute", "title": "Execute ls", "rawInput": message{"command": "ls"},
						"locations": []message{{"path": "/work"}}, "content": []message{{"type": "content", "content": message{"text": "describes the action"}}}},
					{"sessionUpdate": "tool_call_update", "toolCallId": "t", "status": "completed", "content": []message{{"type": "content", "content": message{"text": "a"}}}},
					{"sessionUpdate": "tool_call", "toolCallId": "e", "title": "File a", "kind": "edit", "status": "in_progress",
						"content": []message{{"type": "diff", "path": "/a", "oldText": "x\n", "newText": "y\n"}}},
					{"sessionUpdate": "agent_message_chunk", "content": message{"text": "done"}},
				} {
					update(value)
				}
			case "ask":
				stream.Write(message{"jsonrpc": "2.0", "id": "p", "method": "session/request_permission", "params": message{
					"sessionId": "new", "toolCall": message{"toolCallId": "t", "title": "x", "kind": "execute", "rawInput": message{"CommandLine": "rm a"}},
					"options": []message{{"optionId": "ok", "name": "Yes", "kind": "allow_once"}, {"optionId": "stop", "name": "No", "kind": "reject_once"}},
				}})
				continue
			case "unauthorized":
				stream.Write(message{"jsonrpc": "2.0", "id": prompt, "error": message{"code": -32603, "message": "x", "data": message{"http_status": 401}}})
				continue
			case "limit":
				reply(message{"stopReason": "max_tokens"})
				continue
			}
			reply(message{"stopReason": "end_turn"})
		}
	}
}

func use(t *testing.T, account string, create func(string, *slog.Logger) *Driver) *Driver {
	t.Helper()
	path := byoatest.Use(t, "acp")
	t.Setenv("BYOA_FAKE_ACCOUNT", account)
	d := create(path, byoatest.Log())
	t.Cleanup(d.Close)
	return d
}

func TestStatus(t *testing.T) { //nolint:paralleltest // Not parallel: use changes the process environment.
	for _, test := range []struct {
		name, account string
		create        func(string, *slog.Logger) *Driver
		login         byoav1.LoginState
		kind          byoav1.AccountKind
		user          string
	}{
		{"grok", "none", NewGrok, byoav1.LoginState_LOGIN_STATE_LOGGED_OUT, 0, ""},
		{"grok", "key", NewGrok, byoav1.LoginState_LOGIN_STATE_LOGGED_IN, byoav1.AccountKind_ACCOUNT_KIND_API_KEY, ""},
		{"grok", "user", NewGrok, byoav1.LoginState_LOGIN_STATE_LOGGED_IN, byoav1.AccountKind_ACCOUNT_KIND_SUBSCRIPTION, ""},
		{"antigravity", "none", NewAntigravity, byoav1.LoginState_LOGIN_STATE_LOGGED_OUT, 0, ""},
		{"antigravity", "user", NewAntigravity, byoav1.LoginState_LOGIN_STATE_LOGGED_IN, byoav1.AccountKind_ACCOUNT_KIND_SUBSCRIPTION, "a@example.com"},
		{"opencode", "none", NewOpenCode, byoav1.LoginState_LOGIN_STATE_LOGGED_IN, byoav1.AccountKind_ACCOUNT_KIND_OTHER, ""},
	} {
		t.Run(test.name+" "+test.account, func(t *testing.T) {
			status := use(t, test.account, test.create).Status(t.Context())
			if status.GetLoginState() != test.login || status.GetAccount().GetKind() != test.kind || status.GetAccount().GetDisplayName() != test.user {
				t.Errorf("status = %v", status)
			}
		})
	}
}

func TestLogin(t *testing.T) { //nolint:paralleltest // Not parallel: use changes the process environment.
	var progress []*byoav1.LoginProgress
	collect := func(p *byoav1.LoginProgress) { progress = append(progress, p) }
	if err := use(t, "user", NewGrok).Login(t.Context(), byoav1.LoginMethod_LOGIN_METHOD_DEVICE_CODE, collect); err != nil {
		t.Fatal(err)
	}
	if err := use(t, "user", NewAntigravity).Login(t.Context(), byoav1.LoginMethod_LOGIN_METHOD_BROWSER, collect); err != nil {
		t.Fatal(err)
	}
	if len(progress) != 2 || progress[0].GetDeviceCode().GetUserCode() != "AB12-CD34" ||
		progress[0].GetDeviceCode().GetVerificationUrl() != "https://example.com/device?user_code=X" ||
		progress[1].GetBrowser().GetUrl() != "https://example.com/auth" || !progress[1].GetBrowser().GetOpenedByAgent() {
		t.Fatalf("progress = %v", progress)
	}
	for name, test := range map[string]struct {
		driver *Driver
		method byoav1.LoginMethod
		want   byoav1.ErrorCode
	}{
		"failed":             {use(t, "none", NewAntigravity), byoav1.LoginMethod_LOGIN_METHOD_BROWSER, byoav1.ErrorCode_ERROR_CODE_LOGIN_FAILED},
		"unsupported method": {use(t, "none", NewGrok), byoav1.LoginMethod_LOGIN_METHOD_BROWSER, byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE},
		"unsupported agent":  {use(t, "none", NewOpenCode), byoav1.LoginMethod_LOGIN_METHOD_BROWSER, byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE},
	} {
		if err := test.driver.Login(t.Context(), test.method, collect); agent.ProtoError(err).GetCode() != test.want {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRunEvents(t *testing.T) { //nolint:paralleltest // Not parallel: use changes the process environment.
	result := byoatest.Execute(t.Context(), use(t, "user", NewGrok), agent.RunRequest{Prompt: "work"}, nil)
	if result.Err != nil || result.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatal(result.Outcome, result.Err)
	}
	result.Expect(t,
		`started new small`,
		`reasoning text-1 "hm"`,
		`message text-2 "he"`,
		`message text-2 "llo"`,
		`tool t OTHER PENDING "run"`,
		`tool t EXECUTE PENDING "ls"`,
		`tool t EXECUTE COMPLETED "ls" output="a"`,
		`tool e EDIT IN_PROGRESS "File a" paths=/a diff="@@ -1,1 +1,1 @@\n-x\n+y\n"`,
		`message text-3 "done"`,
	)
}

func TestProcessLogHasVersion(t *testing.T) {
	for _, test := range []struct {
		name   string
		create func(string, *slog.Logger) *Driver
		// reported is the output of `--version`, and logged the expected value.
		reported, logged string
	}{
		{"grok", NewGrok, "9.9.9", "9.9.9"},
		{"antigravity", NewAntigravity, "9.9.9", "9.9.9"},
		{"opencode", NewOpenCode, "1.19.0", "1.19.0"},
		{"unknown version", NewGrok, "development build", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("BYOA_FAKE_VERSION", test.reported)
			t.Setenv("BYOA_FAKE_ACCOUNT", "user")
			// The rules of the developer must not fail the run of OpenCode.
			t.Setenv("OPENCODE_PERMISSION", "")
			var log byoatest.ProcessLog
			d := test.create(byoatest.Use(t, "acp"), log.Log())
			t.Cleanup(d.Close)
			if result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "work"}, nil); result.Err != nil {
				t.Fatal(result.Err)
			}
			// Close waits for the end of the shared processes.
			d.Close()
			log.Expect(t, test.logged)
		})
	}
}

// settingsOf returns the session calls of a run, one on each line.
func settingsOf(t *testing.T, d *Driver, request agent.RunRequest) string {
	t.Helper()
	request.Prompt = "settings"
	result := byoatest.Execute(t.Context(), d, request, nil)
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	_, quoted, _ := strings.Cut(result.Events[1], "message a ")
	var text string
	if err := json.Unmarshal([]byte(quoted), &text); err != nil {
		t.Fatal(err)
	}
	return text
}

func TestRunSettings(t *testing.T) {
	t.Run("a mode of the user does not stay active", func(t *testing.T) {
		got := settingsOf(t, use(t, "user", NewAntigravity), agent.RunRequest{Directory: "/work", Model: "large"})
		want := []string{
			`session/new{"cwd":"/work","mcpServers":[]}`,
			`session/set_config_option{"configId":"model","sessionId":"new","value":"large"}`,
			`session/set_mode{"modeId":"default","sessionId":"new"}`,
		}
		if got != strings.Join(want, "\n") {
			t.Errorf("calls:\n%s", got)
		}
	})
	t.Run("a resumed session gets the default model", func(t *testing.T) {
		got := settingsOf(t, use(t, "user", NewGrok), agent.RunRequest{Directory: "/work", SessionID: "old"})
		want := []string{
			`session/new{"_meta":{"yoloMode":false},"cwd":"/work","mcpServers":[]}`,
			`session/close{"sessionId":"new"}`,
			`session/resume{"_meta":{"yoloMode":false},"cwd":"/work","mcpServers":[],"sessionId":"old"}`,
			`session/set_config_option{"configId":"model","sessionId":"old","value":"small"}`,
		}
		if got != strings.Join(want, "\n") {
			t.Errorf("calls:\n%s", got)
		}
	})
	for version, rules := range map[string]string{"1.19.0": openCodePermission, "2.6.7": `{"permissions":` + openCodeRules + "}"} {
		t.Run("opencode asks only without automatic approval in "+version, func(t *testing.T) {
			t.Setenv("BYOA_FAKE_VERSION", version)
			// The rules of the developer must not change the expected value.
			t.Setenv("OPENCODE_PERMISSION", "")
			t.Setenv("OPENCODE_CONFIG_CONTENT", "")
			d := use(t, "user", NewOpenCode)
			if got := settingsOf(t, d, agent.RunRequest{}); !strings.HasSuffix(got, rules) || !json.Valid([]byte(rules)) {
				t.Errorf("settings = %s", got)
			}
			if got := settingsOf(t, d, agent.RunRequest{AutoApprove: true}); strings.Contains(got, `"ask"`) {
				t.Errorf("settings = %s", got)
			}
		})
	}
}

func TestOpenCodeKeepsInheritedConfig(t *testing.T) {
	got, err := openCodeConfig(`{"model":"a/b","permissions":[{"action":"shell","resource":"*","effect":"allow"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	// The last rule has priority, so the rules of byoa are at the end.
	want := `{"model":"a/b","permissions":[{"action":"shell","resource":"*","effect":"allow"},` + openCodeRules[1:] + "}"
	if got != want {
		t.Errorf("config = %s\nwant %s", got, want)
	}
	t.Setenv("BYOA_FAKE_VERSION", "2.6.7")
	for _, invalid := range []string{"{// comment\n}", `{"permissions":{}}`, "[]"} {
		t.Setenv("OPENCODE_CONFIG_CONTENT", invalid)
		result := byoatest.Execute(t.Context(), use(t, "user", NewOpenCode), agent.RunRequest{Prompt: "work"}, nil)
		if result.Code() != byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED || len(result.Events) != 0 {
			t.Errorf("%s: events = %q, error = %v", invalid, result.Events, result.Err)
		}
	}
}

func TestOpenCodeKeepsInheritedPermission(t *testing.T) {
	t.Parallel()
	// byoa adds nothing to the value of the user after "read", so these rules
	// are the end of each merged value.
	const rest = `"glob":"allow","grep":"allow","list":"allow","lsp":"allow","skill":"allow","todowrite":"allow","question":"deny"}`
	const read = `"read":{"*":"allow","*.env":"ask","*.env.*":"ask","*.env.example":"allow"},`
	for name, test := range map[string]struct{ inherited, want string }{
		"none":       {"", openCodePermission},
		"blank":      {" \n", openCodePermission},
		"one action": {`"allow"`, openCodePermission},
		"empty":      {"{}", openCodePermission},
		// An "allow" of the user becomes "ask", because a configuration file can
		// put it after the "*" rule of byoa.
		"other names keep their order": {
			`{"edit":"allow","bash":"deny","webfetch":"ask"}`,
			`{"edit":"ask","bash":"deny","webfetch":"ask","*":"ask",` + read + rest,
		},
		"patterns keep their order": {
			`{"bash":{"rm *":"deny","git *":"allow","*":"ask"}}`,
			`{"bash":{"rm *":"deny","git *":"ask","*":"ask"},"*":"ask",` + read + rest,
		},
		"the rules of byoa replace those of the user": {
			`{"question":"allow","*":"allow","glob":{"secret/*":"deny"},"read":"deny"}`,
			openCodePermission,
		},
		"patterns of the same name": {
			`{"read":{"z/*":"deny","*":"deny","a/*":"allow"}}`,
			`{"*":"ask","read":{"z/*":"deny","a/*":"ask","*":"allow","*.env":"ask","*.env.*":"ask","*.env.example":"allow"},` + rest,
		},
		"a repeated name": {
			`{"b":"deny","a":"deny","b":"allow"}`,
			`{"b":"ask","a":"deny","*":"ask",` + read + rest,
		},
	} {
		got, err := openCodePermissions(test.inherited)
		if err != nil || got != test.want {
			t.Errorf("%s: permissions = %s, error = %v\nwant %s", name, got, err, test.want)
		}
	}
}

func TestOpenCode1AsksWithInheritedPermission(t *testing.T) {
	t.Setenv("BYOA_FAKE_VERSION", "1.19.0")
	t.Run("the agent gets the merged value", func(t *testing.T) {
		t.Setenv("OPENCODE_PERMISSION", `{"bash":"deny","edit":"allow"}`)
		d := use(t, "user", NewOpenCode)
		if got := settingsOf(t, d, agent.RunRequest{}); !strings.Contains(got, `{"bash":"deny","edit":"ask","*":"ask",`) {
			t.Errorf("settings = %s", got)
		}
		if got := settingsOf(t, d, agent.RunRequest{AutoApprove: true}); !strings.HasSuffix(got, `{"bash":"deny","edit":"allow"}`) {
			t.Errorf("settings = %s", got)
		}
	})
	t.Run("an invalid value does not run", func(t *testing.T) {
		for _, invalid := range []string{
			"not json", "{// comment\n}", "{} {}", "[]", "1", "null", `"yes"`,
			`{"bash":null}`, `{"bash":true}`, `{"bash":"yes"}`, `{"bash":{"*":{}}}`,
		} {
			t.Setenv("OPENCODE_PERMISSION", invalid)
			result := byoatest.Execute(t.Context(), use(t, "user", NewOpenCode), agent.RunRequest{Prompt: "work"}, nil)
			if result.Code() != byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED || len(result.Events) != 0 ||
				!strings.Contains(result.Err.Error(), "OPENCODE_PERMISSION") {
				t.Errorf("%s: events = %q, error = %v", invalid, result.Events, result.Err)
			}
		}
	})
}

func TestDefaultModelBelongsToDirectory(t *testing.T) { //nolint:paralleltest // Not parallel: use changes the process environment.
	d := use(t, "user", NewGrok)
	for _, test := range []struct{ directory, model string }{{"/small", "small"}, {"/large", "large"}, {"/small", "small"}} {
		for _, session := range []string{"", "old"} {
			result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "end", Directory: test.directory, SessionID: session}, nil)
			if result.Err != nil || !strings.HasSuffix(result.Events[0], " "+test.model) {
				t.Errorf("%s: events = %q, error = %v", test.directory, result.Events, result.Err)
			}
		}
	}
}

func TestNullCapabilitiesAreNotSupported(t *testing.T) {
	t.Setenv("BYOA_FAKE_CAPABILITIES", "null")
	got := settingsOf(t, use(t, "user", NewGrok), agent.RunRequest{Directory: "/work", SessionID: "old", Model: "large"})
	if want := `session/load{"_meta":{"yoloMode":false},"cwd":"/work","mcpServers":[],"sessionId":"old"}`; got != want {
		t.Errorf("calls:\n%s", got)
	}
}

func TestOpenCodeWithUnknownRulesDoesNotRun(t *testing.T) {
	t.Setenv("BYOA_FAKE_VERSION", "3.0.0")
	result := byoatest.Execute(t.Context(), use(t, "user", NewOpenCode), agent.RunRequest{Prompt: "work"}, nil)
	if result.Code() != byoav1.ErrorCode_ERROR_CODE_AGENT_INCOMPATIBLE {
		t.Fatal(result.Events, result.Err)
	}
}

func TestOpenCodeRefreshesVersionBeforeAsking(t *testing.T) {
	const (
		inheritedPermission = `{"bash":"deny"}`
		inheritedConfig     = `{"model":"a/b"}`
	)
	t.Setenv("OPENCODE_PERMISSION", inheritedPermission)
	t.Setenv("OPENCODE_CONFIG_CONTENT", inheritedConfig)
	t.Setenv("BYOA_FAKE_VERSION", "1.19.0")
	d := use(t, "user", NewOpenCode)
	if got := settingsOf(t, d, agent.RunRequest{}); !strings.Contains(got, `"bash":"deny","*":"ask"`) {
		t.Errorf("OpenCode 1 settings = %s", got)
	}

	// Change the selected version while keeping the executable file the same.
	t.Setenv("BYOA_FAKE_VERSION", "2.0.0")
	if got := d.Status(t.Context()).Version; got != "1.19.0" {
		t.Fatalf("cached version = %q, want 1.19.0", got)
	}
	if got := settingsOf(t, d, agent.RunRequest{}); !strings.Contains(got, `"bash":"deny","*":"ask"`) {
		t.Errorf("existing OpenCode 1 settings = %s", got)
	}
	d.ask.Retire()
	want := inheritedPermission + `{"model":"a/b","permissions":` + openCodeRules + "}"
	if got := settingsOf(t, d, agent.RunRequest{}); !strings.HasSuffix(got, want) {
		t.Errorf("OpenCode 2 settings = %s", got)
	}
	if got := d.Status(t.Context()).Version; got != "2.0.0" {
		t.Errorf("refreshed version = %q, want 2.0.0", got)
	}
	if got := settingsOf(t, d, agent.RunRequest{AutoApprove: true}); !strings.HasSuffix(got, inheritedPermission+inheritedConfig) {
		t.Errorf("automatic settings = %s", got)
	}
	d.ask.Retire()

	for _, version := range []string{"3.0.0", "development build", "1.18.0"} {
		t.Setenv("BYOA_FAKE_VERSION", version)
		result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "work"}, nil)
		if result.Code() != byoav1.ErrorCode_ERROR_CODE_AGENT_INCOMPATIBLE || len(result.Events) != 0 {
			t.Errorf("%s: events = %q, error = %v", version, result.Events, result.Err)
		}
	}
	t.Setenv("BYOA_FAKE_VERSION", "2.0.0")
	if got := settingsOf(t, d, agent.RunRequest{}); !strings.HasSuffix(got, want) {
		t.Errorf("recovered OpenCode 2 settings = %s", got)
	}
}

func TestRunPermission(t *testing.T) { //nolint:paralleltest // Not parallel: use changes the process environment.
	request := `permission t EXECUTE PENDING "rm a" [ok:ALLOW_ONCE:Yes] [stop:REJECT_ONCE:No]`
	for option, outcome := range map[string]byoav1.RunOutcome{
		"ok": byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, "stop": byoav1.RunOutcome_RUN_OUTCOME_REJECTED,
	} {
		result := byoatest.Execute(t.Context(), use(t, "user", NewGrok), agent.RunRequest{Prompt: "ask"}, func(string) string { return option })
		if result.Err != nil || result.Outcome != outcome {
			t.Fatal(result.Outcome, result.Err)
		}
		result.Expect(t, "started new small", request, "resolved "+option,
			fmt.Sprintf("message answer %q", `{"outcome":{"optionId":"`+option+`","outcome":"selected"}}`))
	}
}

func TestRunCancel(t *testing.T) { //nolint:paralleltest // Not parallel: use changes the process environment.
	ctx, cancel := context.WithCancel(t.Context())
	d := use(t, "user", NewGrok)
	result := byoatest.Execute(ctx, d, agent.RunRequest{Prompt: "ask"}, func(text string) string {
		if strings.HasPrefix(text, "permission") {
			cancel()
		}
		return ""
	})
	if !errors.Is(result.Err, context.Canceled) || !slices.Contains(result.Events, "resolved ") {
		t.Fatal(result.Events, result.Err)
	}
	if again := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "work"}, nil); again.Err != nil {
		t.Fatal(again.Err)
	}
}

func TestRunErrors(t *testing.T) { //nolint:paralleltest // Not parallel: use changes the process environment.
	d := use(t, "user", NewGrok)
	for name, test := range map[string]struct {
		request agent.RunRequest
		want    byoav1.ErrorCode
	}{
		"unauthorized": {agent.RunRequest{Prompt: "unauthorized"}, byoav1.ErrorCode_ERROR_CODE_LOGIN_REQUIRED},
		"session":      {agent.RunRequest{Prompt: "work", SessionID: "missing"}, byoav1.ErrorCode_ERROR_CODE_NOT_FOUND},
		"model":        {agent.RunRequest{Prompt: "work", Model: "none"}, byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST},
	} {
		if result := byoatest.Execute(t.Context(), d, test.request, nil); result.Code() != test.want {
			t.Errorf("%s: %v", name, result.Err)
		}
	}
	if result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "limit"}, nil); result.Outcome != byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED {
		t.Errorf("limit: %v, %v", result.Outcome, result.Err)
	}
	loggedOut := use(t, "none", NewGrok)
	if result := byoatest.Execute(t.Context(), loggedOut, agent.RunRequest{Prompt: "work"}, nil); result.Code() != byoav1.ErrorCode_ERROR_CODE_LOGIN_REQUIRED {
		t.Errorf("logged out: %v", result.Err)
	}
}
