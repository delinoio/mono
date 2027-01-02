// SPDX-License-Identifier: Apache-2.0

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/go/byoa/agent"
	"github.com/delinoio/mono/go/byoa/byoatest"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

type message = byoatest.Message

const pipelineScript = "cat a | wc -l\nprintf done"

func TestMain(m *testing.M) {
	byoatest.Main(m, map[string]func([]string){"codex": appServer})
}

// appServer is a short version of `codex app-server`. The prompt selects what
// a turn does, and BYOA_FAKE_ACCOUNT the account.
func appServer(arguments []string) {
	if arguments[0] == "--version" {
		fmt.Println("codex-cli 0.179.0")
		return
	}
	stream := byoatest.NewStream()
	replyLog := os.Getenv("BYOA_FAKE_REPLY_LOG")
	unsubscribed := 0
	notify := func(method string, params message) { stream.Write(message{"method": method, "params": params}) }
	item := func(method string, value message) {
		notify(method, message{"threadId": "thread", "turnId": "turn", "item": value})
	}
	done := func(status string, failure any) {
		notify("turn/completed", message{"threadId": "thread", "turn": message{"id": "turn", "status": status, "error": failure}})
	}
	for {
		request := stream.Read()
		if request == nil {
			return
		}
		params, _ := request["params"].(message)
		reply := func(result message) { stream.Write(message{"id": request["id"], "result": result}) }
		switch request["method"] {
		case nil:
			if failure, rejected := request["error"].(message); rejected {
				// The driver rejected a request. Only the run of "other" asks this way.
				text, _ := failure["message"].(string)
				notify("item/completed", message{"threadId": "other", "turnId": "turn", "item": message{"type": "agentMessage", "id": "answer", "text": "rejected: " + text}})
				notify("turn/completed", message{"threadId": "other", "turn": message{"id": "turn", "status": "completed"}})
				continue
			}
			// The answer to the approval request.
			answer, _ := json.Marshal(request["result"])
			if replyLog != "" {
				if file, err := os.OpenFile(replyLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
					_, _ = file.Write(append(answer, '\n'))
					_ = file.Close()
				}
			}
			notify("serverRequest/resolved", message{"threadId": "thread", "requestId": request["id"]})
			item("item/completed", message{"type": "agentMessage", "id": "answer", "text": string(answer)})
			if strings.Contains(string(answer), "cancel") {
				done("interrupted", nil)
			} else {
				done("completed", nil)
			}
		case "initialize":
			reply(message{})
		case "account/read":
			var account message
			_ = json.Unmarshal([]byte(os.Getenv("BYOA_FAKE_ACCOUNT")), &account)
			reply(account)
		case "account/rateLimits/read":
			reply(message{"rateLimits": message{
				"primary": message{"usedPercent": 100, "resetsAt": 1000}, "secondary": message{"usedPercent": 40, "resetsAt": 2000},
			}})
		case "account/login/start":
			reply(message{"loginId": "login", "authUrl": "https://example.com/login", "verificationUrl": "https://example.com/code", "userCode": "AB-12"})
			if params["type"] == "chatgpt" {
				notify("account/login/completed", message{"loginId": "login", "success": true})
			}
		case "account/login/cancel":
			reply(message{"status": "canceled"})
		case "config/read":
			reply(message{"config": message{"model": "default-model"}})
		case "thread/start":
			if params["cwd"] == "/other" {
				reply(message{"model": "new-model", "thread": message{"id": "other"}})
				continue
			}
			reply(message{"model": "new-model", "thread": message{"id": "thread"}})
		case "thread/resume":
			if params["threadId"] != "thread" {
				stream.Write(message{"id": request["id"], "error": message{"code": -32600, "message": "no thread"}})
				continue
			}
			reply(message{"model": "old-model", "thread": message{"id": "thread"}})
		case "thread/unsubscribe":
			unsubscribed++
			reply(message{"status": "unsubscribed"})
		case "turn/interrupt":
			reply(message{})
			done("interrupted", nil)
		case "turn/start":
			if params["input"].([]any)[0].(message)["text"] == "silent" {
				continue
			}
			reply(message{"turn": message{"id": "turn"}})
			switch prompt := params["input"].([]any)[0].(message)["text"]; prompt {
			case "settings":
				delete(params, "input")
				settings, _ := json.Marshal(params)
				item("item/completed", message{"type": "agentMessage", "id": "a", "text": string(settings)})
				done("completed", nil)
			case "work":
				notify("item/agentMessage/delta", message{"threadId": "thread", "itemId": "a", "delta": "he"})
				notify("item/agentMessage/delta", message{"threadId": "other", "itemId": "a", "delta": "ignored"})
				notify("item/agentMessage/delta", message{"threadId": "thread", "itemId": "a", "delta": "llo"})
				item("item/completed", message{"type": "agentMessage", "id": "a", "text": "hello"})
				notify("item/reasoning/summaryTextDelta", message{"threadId": "thread", "itemId": "r", "delta": "why", "summaryIndex": 1})
				item("item/started", message{"type": "fileChange", "id": "f", "status": "inProgress", "changes": []message{
					{"path": "/new", "kind": message{"type": "add"}, "diff": "x\n"}, {"path": "/old", "kind": message{"type": "update"}, "diff": "@@ -1 +1 @@\n-a\n+b\n"},
				}})
				item("item/completed", message{
					"type": "commandExecution", "id": "c", "status": "declined", "command": "/bin/sh -c 'cat a'", "aggregatedOutput": "out",
					"commandActions": []message{{"type": "read", "command": "cat a", "path": "/a"}},
				})
				item("item/completed", message{"type": "mcpToolCall", "id": "m", "status": "completed", "server": "s", "tool": "t",
					"result": message{"content": []message{{"type": "text", "text": "answer"}}}})
				item("item/completed", message{"type": "contextCompaction", "id": "x"})
				done("completed", nil)
			case "approve script", "approve terminal input":
				command := "/bin/bash -lc '" + pipelineScript + "'"
				actions := []message{{"type": "read", "command": "cat a", "path": "/a"}}
				itemCommand, itemActions := command, actions
				if prompt == "approve terminal input" {
					itemCommand, itemActions = "python3", nil
					command, actions = "write_stdin --session-id 1 'hello\n'", nil
				}
				item("item/started", message{
					"type": "commandExecution", "id": "c", "command": itemCommand, "commandActions": itemActions,
				})
				stream.Write(message{"id": 90, "method": "item/commandExecution/requestApproval", "params": message{
					"threadId": "thread", "itemId": "c", "command": command, "commandActions": actions,
					"availableDecisions": []any{"accept", "decline"},
				}})
			case "decline first", "decline session", "decline end", "decline amendment end", "decline last end", "cancel last end", "fit check":
				name := prompt.(string)
				decisions := map[string][]any{
					"decline first":         {"decline", "accept"},
					"decline session":       {"decline", "acceptForSession", "accept"},
					"decline end":           {"decline", "accept"},
					"decline amendment end": {"decline", message{"acceptWithExecpolicyAmendment": message{"execpolicy_amendment": []string{"rm"}}}},
					"decline last end":      {"accept", "acceptForSession", "decline"},
					"cancel last end":       {"accept", message{"acceptWithExecpolicyAmendment": message{"execpolicy_amendment": []string{"rm"}}}, "cancel"},
				}[name]
				if name == "fit check" {
					for range 17 {
						decisions = append(decisions, "decline", "accept")
					}
				}
				stream.Write(message{"id": 90, "method": "item/commandExecution/requestApproval", "params": message{
					"threadId": "thread", "itemId": "c", "command": "rm a", "reason": "why",
					"availableDecisions": decisions,
				}})
				if strings.HasSuffix(name, " end") {
					done("completed", nil)
				}
			case "file change end":
				stream.Write(message{"id": 90, "method": "item/fileChange/requestApproval", "params": message{"threadId": "thread", "itemId": "f"}})
				done("completed", nil)
			case "approve", "subagent", "known subagent":
				thread := "thread"
				if prompt != "approve" {
					thread = "child"
				}
				if prompt == "subagent" {
					notify("thread/started", message{"thread": message{"id": "child", "parentThreadId": "thread"}})
				}
				stream.Write(message{"id": 90, "method": "item/commandExecution/requestApproval", "params": message{
					"threadId": thread, "itemId": "c", "command": "rm a", "reason": "why",
					"availableDecisions": []any{"accept", message{"acceptWithExecpolicyAmendment": message{"execpolicy_amendment": []string{"rm"}}}, "cancel"},
				}})
			case "orphan":
				// The subagent stays alive after the run ends.
				notify("thread/started", message{"thread": message{"id": "orphan", "parentThreadId": "thread"}})
				done("completed", nil)
			case "late request":
				stream.Write(message{"id": 94, "method": "item/commandExecution/requestApproval", "params": message{
					"threadId": "orphan", "itemId": "c", "command": "rm a", "availableDecisions": []any{"accept", "cancel"},
				}})
			case "withdraw":
				stream.Write(message{"id": 91, "method": "item/fileChange/requestApproval", "params": message{"threadId": "thread", "itemId": "f"}})
				notify("serverRequest/resolved", message{"threadId": "thread", "requestId": 91})
			case "permissions", "permissions with reason", "permissions with long reason", "permissions over limit":
				files := message{
					"write": []string{"/data"}, "entries": []message{
						{"access": "write", "path": message{"type": "path", "path": "/data"}},
						{"access": "read", "path": message{"type": "special", "value": message{"kind": "root"}}},
					},
				}
				reason := ""
				switch prompt {
				case "permissions with reason":
					reason = "Save the output."
				case "permissions with long reason":
					reason = "Save the output. " + strings.Repeat("a", 100<<10)
				case "permissions over limit":
					paths := make([]string, 400)
					for i := range paths {
						paths[i] = fmt.Sprintf("/data/%d/%s", i, strings.Repeat("a", 80))
					}
					files = message{"write": paths}
				}
				stream.Write(message{"id": 93, "method": "item/permissions/requestApproval", "params": message{
					"threadId": "thread", "itemId": "p", "reason": reason,
					"permissions": message{"network": message{"enabled": true}, "fileSystem": files},
				}})
			case "subscriptions":
				item("item/completed", message{"type": "agentMessage", "id": "a", "text": fmt.Sprint(unsubscribed)})
				done("completed", nil)
			case "withdraw subagent":
				notify("thread/started", message{"thread": message{"id": "child", "parentThreadId": "thread"}})
				stream.Write(message{"id": 92, "method": "item/fileChange/requestApproval", "params": message{"threadId": "child", "itemId": "f"}})
				notify("turn/completed", message{"threadId": "child", "turn": message{"id": "turn", "status": "completed"}})
				notify("serverRequest/resolved", message{"threadId": "child", "requestId": 92})
			case "subagent file change":
				notify("thread/started", message{"thread": message{"id": "child", "parentThreadId": "thread"}})
				notify("item/started", message{"threadId": "child", "turnId": "turn", "item": message{
					"type": "fileChange", "id": "f", "status": "inProgress", "changes": []message{
						{"path": "/child", "kind": message{"type": "update"}, "diff": "@@ -1 +1 @@\n-a\n+b\n"},
					},
				}})
				stream.Write(message{"id": 95, "method": "item/fileChange/requestApproval", "params": message{"threadId": "child", "itemId": "f"}})
			case "shared parent", "shared child":
				notify("thread/started", message{"thread": message{"id": "child", "parentThreadId": "thread"}})
				item("item/started", message{"type": "fileChange", "id": "f", "status": "inProgress", "changes": []message{
					{"path": "/parent", "kind": message{"type": "update"}, "diff": "@@ -1 +1 @@\n-p\n+q\n"},
				}})
				notify("item/started", message{"threadId": "child", "turnId": "turn", "item": message{
					"type": "fileChange", "id": "f", "status": "inProgress", "changes": []message{
						{"path": "/child", "kind": message{"type": "update"}, "diff": "@@ -1 +1 @@\n-a\n+b\n"},
					},
				}})
				thread := "thread"
				if prompt == "shared child" {
					thread = "child"
				}
				stream.Write(message{"id": 95, "method": "item/fileChange/requestApproval", "params": message{"threadId": thread, "itemId": "f"}})
			case "limit":
				done("failed", message{"codexErrorInfo": "usageLimitExceeded"})
			case "detailed":
				done("failed", message{"codexErrorInfo": message{"httpConnectionFailed": message{}}})
			case "unauthorized":
				done("failed", message{"codexErrorInfo": "unauthorized"})
			case "exit":
				os.Exit(1)
			}
		}
	}
}

func newDriver(t *testing.T) *Driver {
	d := New(byoatest.Use(t, "codex"), byoatest.Log())
	t.Cleanup(d.Close)
	return d
}

func TestProcessLogHasVersion(t *testing.T) { //nolint:paralleltest // Not parallel: byoatest.Use changes the process environment.
	var log byoatest.ProcessLog
	d := New(byoatest.Use(t, "codex"), log.Log())
	t.Cleanup(d.Close)
	if result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "work"}, nil); result.Err != nil {
		t.Fatal(result.Err)
	}
	// Close waits for the end of the shared process.
	d.Close()
	log.Expect(t, "0.179.0")
}

func TestStatus(t *testing.T) {
	for account, want := range map[string]string{
		`{"account":{"type":"chatgpt","email":"a@example.com","planType":"plus"}}`: "LOGIN_STATE_LOGGED_IN ACCOUNT_KIND_SUBSCRIPTION a@example.com plus",
		`{"account":{"type":"apiKey"}}`:                                            "LOGIN_STATE_LOGGED_IN ACCOUNT_KIND_API_KEY  ",
		`{"account":null,"requiresOpenaiAuth":true}`:                               "LOGIN_STATE_LOGGED_OUT ACCOUNT_KIND_UNSPECIFIED  ",
		`{"account":null,"requiresOpenaiAuth":false}`:                              "LOGIN_STATE_LOGGED_IN ACCOUNT_KIND_OTHER  ",
	} {
		t.Run(want, func(t *testing.T) {
			t.Setenv("BYOA_FAKE_ACCOUNT", account)
			status := newDriver(t).Status(t.Context())
			got := fmt.Sprint(status.GetLoginState(), status.GetAccount().GetKind(), " ", status.GetAccount().GetDisplayName(), " ", status.GetAccount().GetPlanName())
			got = strings.Replace(got, "ACCOUNT", " ACCOUNT", 1)
			if strings.Join(strings.Fields(got), " ") != strings.Join(strings.Fields(want), " ") || status.GetVersion() != "0.179.0" {
				t.Errorf("status = %q (%v)", got, status)
			}
		})
	}
}

func TestLogin(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	d := newDriver(t)
	var progress []*byoav1.LoginProgress
	collect := func(p *byoav1.LoginProgress) { progress = append(progress, p) }
	if err := d.Login(t.Context(), byoav1.LoginMethod_LOGIN_METHOD_BROWSER, collect); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	err := d.Login(ctx, byoav1.LoginMethod_LOGIN_METHOD_DEVICE_CODE, func(p *byoav1.LoginProgress) { collect(p); cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled login = %v", err)
	}
	if len(progress) != 2 || progress[0].GetBrowser().GetUrl() != "https://example.com/login" || progress[1].GetDeviceCode().GetUserCode() != "AB-12" {
		t.Fatalf("progress = %v", progress)
	}
}

func TestRunEvents(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	result := byoatest.Execute(t.Context(), newDriver(t), agent.RunRequest{Prompt: "work"}, nil)
	if result.Err != nil || result.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatal(result.Outcome, result.Err)
	}
	result.Expect(t,
		`started thread new-model`,
		`message a "he"`,
		`message a "llo"`,
		`reasoning r#1 "why"`,
		`tool f EDIT IN_PROGRESS "/new, /old" paths=/new,/old diff="@@ -0,0 +1,1 @@\n+x\n" diff="@@ -1 +1 @@\n-a\n+b\n"`,
		`tool c READ FAILED "cat a" paths=/a output="out"`,
		`tool m OTHER COMPLETED "s: t" output="answer"`,
	)
}

func TestRunSendsAllSettings(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	d := newDriver(t)
	ask := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "settings", Directory: "/work", SessionID: "thread"}, nil)
	if len(ask.Events) != 2 || ask.Events[0] != "started thread default-model" {
		t.Fatalf("a resumed run must select the default model: %q", ask.Events)
	}
	for _, want := range []string{`\"approvalPolicy\":\"untrusted\"`, `workspaceWrite`, `\"approvalsReviewer\":\"user\"`, `\"cwd\":\"/work\"`, `\"model\":\"default-model\"`} {
		if !strings.Contains(ask.Events[1], want) {
			t.Errorf("settings %s do not have %s", ask.Events[1], want)
		}
	}
	automatic := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "settings", SessionID: "thread", Model: "other", AutoApprove: true}, nil)
	for _, want := range []string{`\"approvalPolicy\":\"never\"`, `dangerFullAccess`, `\"model\":\"other\"`} {
		if !strings.Contains(automatic.Events[1], want) {
			t.Errorf("settings %s do not have %s", automatic.Events[1], want)
		}
	}
}

func TestRunPermissionShowsRequestedAccess(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	result := byoatest.Execute(t.Context(), newDriver(t), agent.RunRequest{Prompt: "permissions"}, func(string) string { return "decline" })
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	result.Expect(t, "started thread new-model",
		`permission p OTHER UNSPECIFIED "Use additional permissions" reason=Requested access: network, write /data, read {"kind":"root"} `+
			`[turn:ALLOW_ONCE:Allow once] [session:ALLOW_ALWAYS:Always allow in this session] [decline:REJECT_ONCE:Reject]`,
		"resolved decline", `message answer "{\"permissions\":{},\"scope\":\"turn\"}"`)
	if got := describePermissions(json.RawMessage(`{"future":1}`)); got != `{"future":1}` {
		t.Errorf("unknown format = %s", got)
	}
}

func TestRunPermissionPreservesRequestedAccessBeforeReason(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	const prefix = `permission p OTHER UNSPECIFIED "Use additional permissions" reason=Requested access: network, write /data, read {"kind":"root"}` +
		"\n\nSave the output."
	const permissions = `{"fileSystem":{"entries":[{"access":"write","path":{"path":"/data","type":"path"}},{"access":"read","path":{"type":"special","value":{"kind":"root"}}}],"write":["/data"]},"network":{"enabled":true}}`
	for _, test := range []struct{ prompt, scope string }{
		{"permissions with reason", "turn"},
		{"permissions with long reason", "session"},
	} {
		t.Run(test.prompt, func(t *testing.T) {
			result := byoatest.Execute(t.Context(), newDriver(t), agent.RunRequest{Prompt: test.prompt}, func(string) string { return test.scope })
			if result.Err != nil || result.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
				t.Fatal(result.Outcome, result.Err)
			}
			if len(result.Events) != 4 {
				t.Fatalf("got %d events, want 4", len(result.Events))
			}
			if !strings.HasPrefix(result.Events[1], prefix) {
				t.Errorf("permission event does not put the complete access list before the reason")
			}
			if want := fmt.Sprintf("message answer %q", fmt.Sprintf(`{"permissions":%s,"scope":%q}`, permissions, test.scope)); result.Events[3] != want {
				t.Errorf("approval reply = %q, want %q", result.Events[3], want)
			}
		})
	}
}

func TestRunPermissionOverLimitGrantsNothing(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	result := byoatest.Execute(t.Context(), newDriver(t), agent.RunRequest{Prompt: "permissions over limit"}, func(text string) string {
		if strings.HasPrefix(text, "permission ") {
			t.Error("oversized access list prompted for approval")
		}
		return "decline"
	})
	if result.Err != nil || result.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatal(result.Outcome, result.Err)
	}
	if len(result.Events) != 2 {
		t.Fatalf("got %d events, want a started event and the empty reply", len(result.Events))
	}
	result.Expect(t, "started thread new-model", `message answer "{\"permissions\":{},\"scope\":\"turn\"}"`)
}

func TestRunEndsSubscription(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	d := newDriver(t)
	for _, want := range []string{`message a "0"`, `message a "1"`} {
		if result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "subscriptions"}, nil); len(result.Events) != 2 || result.Events[1] != want {
			t.Fatalf("events = %q, error = %v, want %s", result.Events, result.Err, want)
		}
	}
}

func TestRunPermission(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	const request = `permission c EXECUTE UNSPECIFIED "rm a" reason=why [accept:ALLOW_ONCE:Allow once] [cancel:REJECT_ONCE:Reject and stop]`
	for _, test := range []struct {
		prompt, option, answer string
		outcome                byoav1.RunOutcome
		request                string
	}{
		{"approve", "accept", `{"decision":"accept"}`, byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, request},
		{"subagent", "accept", `{"decision":"accept"}`, byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, request},
		{"approve", "cancel", `{"decision":"cancel"}`, byoav1.RunOutcome_RUN_OUTCOME_REJECTED, request},
		{
			"decline first", "accept", `{"decision":"accept"}`, byoav1.RunOutcome_RUN_OUTCOME_COMPLETED,
			`permission c EXECUTE UNSPECIFIED "rm a" reason=why [decline:REJECT_ONCE:Reject] [accept:ALLOW_ONCE:Allow once]`,
		},
		{
			"decline first", "decline", `{"decision":"decline"}`, byoav1.RunOutcome_RUN_OUTCOME_COMPLETED,
			`permission c EXECUTE UNSPECIFIED "rm a" reason=why [decline:REJECT_ONCE:Reject] [accept:ALLOW_ONCE:Allow once]`,
		},
		{
			"decline session", "acceptForSession", `{"decision":"acceptForSession"}`, byoav1.RunOutcome_RUN_OUTCOME_COMPLETED,
			`permission c EXECUTE UNSPECIFIED "rm a" reason=why [decline:REJECT_ONCE:Reject] [acceptForSession:ALLOW_ALWAYS:Always allow in this session] [accept:ALLOW_ONCE:Allow once]`,
		},
	} {
		t.Run(test.prompt+" "+test.option, func(t *testing.T) {
			result := byoatest.Execute(t.Context(), newDriver(t), agent.RunRequest{Prompt: test.prompt}, func(string) string { return test.option })
			if result.Err != nil || result.Outcome != test.outcome {
				t.Fatal(result.Outcome, result.Err)
			}
			result.Expect(t, "started thread new-model", test.request, "resolved "+test.option, fmt.Sprintf("message answer %q", test.answer))
		})
	}
}

func TestRunPersistentRuleApproval(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	result := byoatest.Execute(t.Context(), newDriver(t), agent.RunRequest{
		Prompt: "subagent", AllowCodexPersistentRules: true,
	}, func(string) string { return "rule-1" })
	if result.Err != nil || result.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatal(result.Outcome, result.Err)
	}
	result.Expect(t, "started thread new-model",
		`permission c EXECUTE UNSPECIFIED "rm a" reason=why [accept:ALLOW_ONCE:Allow once] `+
			`[rule-1:ALLOW_ALWAYS:Allow permanently for all Codex sessions and projects, also with extra arguments: commands that start with "rm"] `+
			`[cancel:REJECT_ONCE:Reject and stop]`,
		"resolved rule-1", fmt.Sprintf("message answer %q", `{"decision":{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["rm"]}}}`))
}

// waitReply waits for an approval reply that the fake app-server recorded and
// returns the result that byoa sent.
func waitReply(t *testing.T, path string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if data, err := os.ReadFile(path); err == nil {
			if line, _, found := strings.Cut(string(data), "\n"); found {
				var reply map[string]any
				if err := json.Unmarshal([]byte(line), &reply); err != nil {
					t.Fatal(err)
				}
				return reply
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the fake app-server recorded no approval reply")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// An approval request that closes without a user answer must send a reject
// decision, even when Codex lists a reject option before an allow option.
func TestRunUnansweredApprovalRejects(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	for _, test := range []struct {
		name   string
		prompt string
		cancel bool
		want   string
	}{
		{name: "decline before accept, cancelled", prompt: "decline first", cancel: true},
		{name: "decline before accept, run ends", prompt: "decline end"},
		{name: "decline before an execpolicy amendment, run ends", prompt: "decline amendment end"},
		{name: "decline before acceptForSession and accept, cancelled", prompt: "decline session", cancel: true},
		{name: "request fails the fit check", prompt: "fit check"},
		{name: "existing order, run ends", prompt: "cancel last end", want: "cancel"},
		{name: "decline last, run ends", prompt: "decline last end", want: "decline"},
		{name: "file change, run ends", prompt: "file change end", want: "decline"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "replies")
			t.Setenv("BYOA_FAKE_REPLY_LOG", path)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := byoatest.Execute(ctx, newDriver(t), agent.RunRequest{Prompt: test.prompt, AllowCodexPersistentRules: true}, func(text string) string {
				if test.cancel && strings.HasPrefix(text, "permission") {
					cancel()
				}
				return ""
			})
			if test.cancel {
				if !errors.Is(result.Err, context.Canceled) {
					t.Fatalf("error = %v", result.Err)
				}
			} else if result.Err != nil {
				t.Fatalf("error = %v", result.Err)
			}
			reply := waitReply(t, path)
			decision, ok := reply["decision"].(string)
			if !ok || decision != "decline" && decision != "cancel" {
				t.Errorf("decision = %v", reply["decision"])
			}
			if test.want != "" && decision != test.want {
				t.Errorf("decision = %q, want %q", decision, test.want)
			}
			if text, err := json.Marshal(reply); err != nil || strings.Contains(string(text), "execpolicy_amendment") {
				t.Errorf("reply = %s, %v", text, err)
			}
		})
	}
}

func TestRunCommandApprovalShowsRequestedCommand(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	const options = " [accept:ALLOW_ONCE:Allow once] [decline:REJECT_ONCE:Reject]"
	for _, test := range []struct {
		prompt, option, tool, permission string
	}{
		{
			"approve script", "accept",
			fmt.Sprintf("tool c READ IN_PROGRESS %q paths=/a", pipelineScript),
			fmt.Sprintf("permission c EXECUTE IN_PROGRESS %q paths=/a", pipelineScript),
		},
		{
			"approve terminal input", "decline",
			`tool c EXECUTE IN_PROGRESS "python3"`,
			fmt.Sprintf("permission c EXECUTE IN_PROGRESS %q", "write_stdin --session-id 1 'hello\n'"),
		},
	} {
		t.Run(test.prompt, func(t *testing.T) {
			result := byoatest.Execute(t.Context(), newDriver(t), agent.RunRequest{Prompt: test.prompt}, func(string) string { return test.option })
			if result.Err != nil {
				t.Fatal(result.Err)
			}
			result.Expect(t, "started thread new-model", test.tool, test.permission+options, "resolved "+test.option,
				fmt.Sprintf("message answer %q", fmt.Sprintf(`{"decision":%q}`, test.option)))
		})
	}
}

func TestPersistentRuleLabel(t *testing.T) {
	t.Parallel()
	const want = `Allow permanently for all Codex sessions and projects, also with extra arguments: commands that start with "/bin/zsh -lc 'echo hi'"`
	if got := ruleLabel([]string{"/bin/zsh", "-lc", "echo hi"}); got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
}

func TestPersistentRuleLabelLimit(t *testing.T) {
	t.Parallel()
	const rule = `{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":[%q]}}`
	const labelStart = `Allow permanently for all Codex sessions and projects, also with extra arguments: commands that start with ""`
	atLimit := strings.Repeat("a", agent.MaximumPermissionOptionLabel-len(labelStart))
	options := commandChoices([]json.RawMessage{
		json.RawMessage(fmt.Sprintf(rule, atLimit[1:]+"é")),
		json.RawMessage(fmt.Sprintf(rule, atLimit)),
	}, true)
	if len(options) != 2 || options[0].option.GetOptionId() != "rule-1" || options[1].option.GetOptionId() != "cancel" {
		t.Fatalf("options = %v, want rule-1 and cancel", options)
	}
	if label := options[0].option.GetLabel(); len(label) != agent.MaximumPermissionOptionLabel {
		t.Errorf("label bytes = %d, want %d", len(label), agent.MaximumPermissionOptionLabel)
	}
}

// A later turn uses a subagent without a new announcement, also after byoa
// replaced the process.
func TestRunPermissionOfKnownSubagent(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	d := newDriver(t)
	for _, prompt := range []string{"known subagent", "subagent", "known subagent"} {
		result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: prompt}, func(string) string { return "accept" })
		if result.Err != nil || len(result.Events) != 4 {
			t.Fatalf("%s: events = %q, error = %v", prompt, result.Events, result.Err)
		}
	}
}

// A subagent can outlive the run that started it. Its late request must not
// reach an unrelated run.
func TestTurnOfSubagentOfEndedRun(t *testing.T) {
	t.Parallel()
	ended, other, third := &turn{}, &turn{}, &turn{}
	newClient := func(turns map[string]*turn) *client {
		return &client{
			turns:   turns,
			parents: map[string]string{"child": "a", "grandchild": "child", "child-of-b": "b", "unrelated-child": "unknown"},
			started: map[string]struct{}{"a": {}, "b": {}},
		}
	}
	for _, test := range []struct {
		name   string
		turns  map[string]*turn
		thread string
		want   *turn
	}{
		{"child of an ended run", map[string]*turn{"b": other}, "child", nil},
		{"grandchild of an ended run", map[string]*turn{"b": other}, "grandchild", nil},
		{"ended run itself", map[string]*turn{"b": other}, "a", nil},
		{"child of an ended run with two other runs", map[string]*turn{"b": other, "c": third}, "child", nil},
		{"child of an active run among others", map[string]*turn{"a": ended, "b": other}, "child", ended},
		{"grandchild of an active run", map[string]*turn{"a": ended, "b": other}, "grandchild", ended},
		{"child of the only active run", map[string]*turn{"b": other}, "child-of-b", other},
		{"unknown thread and one active run", map[string]*turn{"b": other}, "unknown-thread", other},
		{"child of a thread of an earlier process", map[string]*turn{"b": other}, "unrelated-child", other},
		{"unknown thread and two active runs", map[string]*turn{"b": other, "c": third}, "unknown-thread", nil},
	} {
		if got := newClient(test.turns).turnOf(test.thread, true); got != test.want {
			t.Errorf("%s: turnOf = %p, want %p", test.name, got, test.want)
		}
	}
}

// The request of a subagent of an ended run must not reach another run, whose
// user would see the wrong command, or whose auto-approval would allow it.
func TestRunRejectsLateRequestOfSubagent(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	d := newDriver(t)
	first := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "orphan"}, nil)
	if first.Err != nil || first.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatal(first.Outcome, first.Err)
	}
	for _, autoApprove := range []bool{false, true} {
		// A run that received the request waits for an answer of its own request, so
		// the timeout turns that failure into a result.
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		result := byoatest.Execute(ctx, d, agent.RunRequest{Prompt: "late request", Directory: "/other", AutoApprove: autoApprove},
			func(string) string { return "accept" })
		if result.Err != nil || result.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
			t.Fatal(result.Outcome, result.Err)
		}
		result.Expect(t, "started other new-model", `message answer "rejected: no run is active for this request"`)
	}
}

func TestRunWithdrawnPermission(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	d := newDriver(t)
	for _, prompt := range []string{"withdraw", "withdraw subagent"} {
		result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: prompt}, nil)
		if result.Err != nil || len(result.Events) != 4 || result.Events[2] != "resolved " ||
			!strings.Contains(result.Events[1], `EDIT UNSPECIFIED "Edit files (byoa cannot show the changes)"`) {
			t.Fatalf("%s: events = %q, error = %v", prompt, result.Events, result.Err)
		}
	}
}

// A subagent file-change approval shows the paths and diff of the item that
// the subagent reported, and the item does not become a run event.
func TestRunPermissionOfSubagentFileChange(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	result := byoatest.Execute(t.Context(), newDriver(t), agent.RunRequest{Prompt: "subagent file change"}, func(string) string { return "accept" })
	if result.Err != nil || result.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatal(result.Outcome, result.Err)
	}
	result.Expect(t, "started thread new-model",
		`permission f EDIT IN_PROGRESS "/child" paths=/child diff="@@ -1 +1 @@\n-a\n+b\n" `+
			`[accept:ALLOW_ONCE:Allow once] [acceptForSession:ALLOW_ALWAYS:Always allow in this session] [decline:REJECT_ONCE:Reject]`,
		"resolved accept", `message answer "{\"decision\":\"accept\"}"`)
}

// A parent item and a subagent item with the same ID each keep their own
// paths and diff.
func TestRunPermissionSeparatesItemsWithSameID(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	for _, test := range []struct {
		prompt string
		path   string
		diff   string
	}{
		{"shared parent", "/parent", `@@ -1 +1 @@\n-p\n+q\n`},
		{"shared child", "/child", `@@ -1 +1 @@\n-a\n+b\n`},
	} {
		t.Run(test.prompt, func(t *testing.T) {
			result := byoatest.Execute(t.Context(), newDriver(t), agent.RunRequest{Prompt: test.prompt}, func(string) string { return "accept" })
			if result.Err != nil || result.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
				t.Fatal(result.Outcome, result.Err)
			}
			result.Expect(t, "started thread new-model",
				`tool f EDIT IN_PROGRESS "/parent" paths=/parent diff="@@ -1 +1 @@\n-p\n+q\n"`,
				`permission f EDIT IN_PROGRESS "`+test.path+`" paths=`+test.path+` diff="`+test.diff+`" `+
					`[accept:ALLOW_ONCE:Allow once] [acceptForSession:ALLOW_ALWAYS:Always allow in this session] [decline:REJECT_ONCE:Reject]`,
				"resolved accept", `message answer "{\"decision\":\"accept\"}"`)
		})
	}
}

func TestRunErrors(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	d := newDriver(t)
	for prompt, want := range map[string]byoav1.ErrorCode{
		"limit":        byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED,
		"detailed":     byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED,
		"unauthorized": byoav1.ErrorCode_ERROR_CODE_LOGIN_REQUIRED,
		"exit":         byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED,
	} {
		result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: prompt}, nil)
		if result.Code() != want {
			t.Errorf("%s: %v", prompt, result.Err)
		}
		var known *agent.Error
		if prompt == "limit" && (!errors.As(result.Err, &known) || !known.RetryTime.Equal(time.Unix(1000, 0))) {
			t.Errorf("limit: retry time of %v", result.Err)
		}
	}
	result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "work", SessionID: "missing"}, nil)
	if result.Code() != byoav1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Errorf("unknown session: %v", result.Err)
	}
}

// A turn without a known ID cannot be interrupted, so its process must end.
func TestRunWithoutTurnIDStopsProcess(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	for name, limit := range map[string]func(*Driver, context.CancelFunc){
		"timeout": func(d *Driver, _ context.CancelFunc) { d.startTimeout = 50 * time.Millisecond },
		"cancel": func(d *Driver, cancel context.CancelFunc) {
			d.cancelTimeout = 50 * time.Millisecond
			time.AfterFunc(50*time.Millisecond, cancel)
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDriver(t)
			c, release, err := d.pool.Acquire(t.Context(), false)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			limit(d, cancel)
			result := byoatest.Execute(ctx, d, agent.RunRequest{Prompt: "silent"}, nil)
			if result.Err == nil {
				t.Fatal("the run completed")
			}
			select {
			case <-c.Exited():
			default:
				t.Error("the process can still run the turn")
			}
		})
	}
}

func TestRunCancelKeepsProcess(t *testing.T) { //nolint:paralleltest // Not parallel: newDriver changes the process environment.
	d := newDriver(t)
	ctx, cancel := context.WithCancel(t.Context())
	result := byoatest.Execute(ctx, d, agent.RunRequest{Prompt: "approve"}, func(text string) string {
		if strings.HasPrefix(text, "permission") {
			cancel()
		}
		return ""
	})
	if !errors.Is(result.Err, context.Canceled) {
		t.Fatal(result.Err)
	}
	c, release, err := d.pool.Acquire(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	select {
	case <-c.Exited():
		t.Fatal("the cancellation stopped the process")
	default:
	}
}
