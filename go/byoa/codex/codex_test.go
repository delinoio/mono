// SPDX-License-Identifier: Apache-2.0

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/go/byoa/agent"
	"github.com/delinoio/mono/go/byoa/byoatest"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

type message = byoatest.Message

const pipelineScript = "cat a | wc -l\nprintf done"
const parentFileDiff = "@@ -1 +1 @@\n-old parent\n+new parent\n"
const childFileDiff = "@@ -1 +1 @@\n-old child\n+new child\n"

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
			switch request["id"] {
			case float64(97), float64(98), float64(99), float64(100):
				threadID := "other"
				if request["id"] != float64(98) {
					threadID = "thread"
				}
				raw, _ := json.Marshal(request["result"])
				answer := string(raw)
				if failure, rejected := request["error"].(message); rejected {
					answer = fmt.Sprint("rejected: ", failure["message"])
				}
				notify("item/completed", message{"threadId": threadID, "turnId": "turn", "item": message{"type": "agentMessage", "id": "answer", "text": answer}})
				notify("turn/completed", message{"threadId": threadID, "turn": message{"id": "turn", "status": "completed"}})
				if request["id"] == float64(97) {
					notify("turn/completed", message{"threadId": "other", "turn": message{"id": "turn", "status": "completed"}})
				}
				continue
			}
			if failure, rejected := request["error"].(message); rejected {
				// The driver rejected a request. Only the run of "other" asks this way.
				text, _ := failure["message"].(string)
				notify("item/completed", message{"threadId": "other", "turnId": "turn", "item": message{"type": "agentMessage", "id": "answer", "text": "rejected: " + text}})
				notify("turn/completed", message{"threadId": "other", "turn": message{"id": "turn", "status": "completed"}})
				continue
			}
			// The answer to the approval request.
			answer, _ := json.Marshal(request["result"])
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
			notify("turn/started", message{"threadId": params["threadId"], "turn": message{"id": "turn", "status": "inProgress"}})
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
			case "approve", "subagent":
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
			case "spawn child", "spawn child and finish":
				item("item/completed", message{
					"type": "collabAgentToolCall", "tool": "spawnAgent", "status": "completed", "id": "spawn",
					"senderThreadId": "thread", "receiverThreadIds": []string{"spawned-child"},
				})
				if prompt == "spawn child and finish" {
					done("completed", nil)
				}
			case "parallel child edit", "late child edit", "late child edit in resumed thread":
				requestID := 97
				switch prompt {
				case "late child edit":
					requestID = 98
				case "late child edit in resumed thread":
					requestID = 99
				}
				notify("item/started", message{"threadId": "spawned-child", "turnId": "child-turn", "item": message{
					"type": "fileChange", "id": "f", "changes": []message{
						{"path": "/private/source", "kind": message{"type": "update", "move_path": "/private/destination"}, "diff": childFileDiff},
					},
				}})
				stream.Write(message{"id": requestID, "method": "item/fileChange/requestApproval", "params": message{
					"threadId": "spawned-child", "turnId": "child-turn", "itemId": "f",
				}})
			case "early child edit", "stale child turn", "V2 child edit", "V2 child interaction", "stale V2 child spawn":
				const child = "new-child"
				switch prompt {
				case "early child edit", "stale child turn":
					// The child starts before the parent receives the spawn result.
					notify("thread/started", message{"thread": message{"id": child, "parentThreadId": "thread"}})
					rootTurnID := "turn"
					if prompt == "stale child turn" {
						rootTurnID = "previous-turn"
					}
					notify("turn/started", message{"threadId": child, "turn": message{"id": "child-turn", "rootTurnId": rootTurnID}})
				default:
					kind, turnID := "started", "turn"
					switch prompt {
					case "V2 child interaction":
						kind = "interacted"
					case "stale V2 child spawn":
						turnID = "previous-turn"
					}
					notify("item/completed", message{"threadId": "thread", "turnId": turnID, "item": message{
						"type": "subAgentActivity", "kind": kind, "agentThreadId": child, "id": "activity",
					}})
				}
				notify("item/started", message{"threadId": child, "turnId": "child-turn", "item": message{
					"type": "fileChange", "id": "f", "changes": []message{
						{"path": "/child", "kind": message{"type": "update"}, "diff": childFileDiff},
					},
				}})
				stream.Write(message{"id": 100, "method": "item/fileChange/requestApproval", "params": message{
					"threadId": child, "turnId": "child-turn", "itemId": "f",
				}})
			case "late request":
				stream.Write(message{"id": 94, "method": "item/commandExecution/requestApproval", "params": message{
					"threadId": "orphan", "itemId": "c", "command": "rm a", "availableDecisions": []any{"accept", "cancel"},
				}})
			case "approve parent edit", "approve parent edit in later turn",
				"approve child edit", "approve child edit without item", "approve child edit in later turn":
				notify("thread/started", message{"thread": message{"id": "child", "parentThreadId": "thread"}})
				parentItemTurn := "turn"
				if prompt == "approve parent edit in later turn" {
					parentItemTurn = "previous-turn"
				}
				parentEdit := message{"type": "fileChange", "id": "f", "changes": []message{
					{"path": "/parent", "kind": message{"type": "update"}, "diff": parentFileDiff},
				}}
				notify("item/started", message{"threadId": "thread", "turnId": parentItemTurn, "item": parentEdit})
				childEdit := message{"type": "fileChange", "id": "f", "changes": []message{
					{"path": "/child", "kind": message{"type": "update"}, "diff": childFileDiff},
				}}
				threadID, turnID := "child", "child-turn"
				switch prompt {
				case "approve parent edit", "approve parent edit in later turn":
					threadID, turnID = "thread", "turn"
					notify("item/started", message{"threadId": "child", "turnId": "child-turn", "item": childEdit})
				case "approve child edit":
					notify("item/started", message{"threadId": "child", "turnId": "child-turn", "item": childEdit})
				case "approve child edit in later turn":
					notify("item/started", message{"threadId": "child", "turnId": "child-previous-turn", "item": childEdit})
					notify("turn/completed", message{"threadId": "child", "turn": message{"id": "child-previous-turn", "status": "interrupted"}})
				}
				stream.Write(message{"id": 95, "method": "item/fileChange/requestApproval", "params": message{
					"threadId": threadID, "turnId": turnID, "itemId": "f",
				}})
				if prompt == "approve child edit" {
					notify("item/completed", message{"threadId": "child", "turnId": "child-turn", "item": childEdit})
				}
			case "approve child move", "approve child edit and move":
				notify("thread/started", message{"thread": message{"id": "child", "parentThreadId": "thread"}})
				diff := ""
				if prompt == "approve child edit and move" {
					diff = childFileDiff
				}
				notify("item/started", message{"threadId": "child", "turnId": "child-turn", "item": message{
					"type": "fileChange", "id": "f", "changes": []message{
						{"path": "/source", "kind": message{"type": "update", "move_path": "/outside/destination"}, "diff": diff},
					},
				}})
				stream.Write(message{"id": 96, "method": "item/fileChange/requestApproval", "params": message{
					"threadId": "child", "turnId": "child-turn", "itemId": "f",
				}})
			case "withdraw":
				stream.Write(message{"id": 91, "method": "item/fileChange/requestApproval", "params": message{"threadId": "thread", "itemId": "f"}})
				notify("serverRequest/resolved", message{"threadId": "thread", "requestId": 91})
			case "permissions":
				stream.Write(message{"id": 93, "method": "item/permissions/requestApproval", "params": message{
					"threadId": "thread", "itemId": "p", "permissions": message{"network": message{"enabled": true}, "fileSystem": message{
						"write": []string{"/data"}, "entries": []message{
							{"access": "write", "path": message{"type": "path", "path": "/data"}},
							{"access": "read", "path": message{"type": "special", "value": message{"kind": "root"}}},
						},
					}},
				}})
			case "subscriptions":
				item("item/completed", message{"type": "agentMessage", "id": "a", "text": fmt.Sprint(unsubscribed)})
				done("completed", nil)
			case "withdraw subagent":
				notify("thread/started", message{"thread": message{"id": "child", "parentThreadId": "thread"}})
				stream.Write(message{"id": 92, "method": "item/fileChange/requestApproval", "params": message{"threadId": "child", "itemId": "f"}})
				notify("turn/completed", message{"threadId": "child", "turn": message{"id": "turn", "status": "completed"}})
				notify("serverRequest/resolved", message{"threadId": "child", "requestId": 92})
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

func TestProcessLogHasVersion(t *testing.T) {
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

func TestLogin(t *testing.T) {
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

func TestRunEvents(t *testing.T) {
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

func TestRunSendsAllSettings(t *testing.T) {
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

func TestRunPermissionShowsRequestedAccess(t *testing.T) {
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

func TestRunEndsSubscription(t *testing.T) {
	d := newDriver(t)
	for _, want := range []string{`message a "0"`, `message a "1"`} {
		if result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "subscriptions"}, nil); len(result.Events) != 2 || result.Events[1] != want {
			t.Fatalf("events = %q, error = %v, want %s", result.Events, result.Err, want)
		}
	}
}

func TestRunPermission(t *testing.T) {
	request := `permission c EXECUTE UNSPECIFIED "rm a" reason=why [accept:ALLOW_ONCE:Allow once] ` +
		`[rule-1:ALLOW_ALWAYS:Always allow commands that start with "rm"] [cancel:REJECT_ONCE:Reject and stop]`
	for _, test := range []struct {
		prompt, option, answer string
		outcome                byoav1.RunOutcome
	}{
		{"approve", "accept", `{"decision":"accept"}`, byoav1.RunOutcome_RUN_OUTCOME_COMPLETED},
		{"subagent", "rule-1", `{"decision":{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["rm"]}}}`, byoav1.RunOutcome_RUN_OUTCOME_COMPLETED},
		{"approve", "cancel", `{"decision":"cancel"}`, byoav1.RunOutcome_RUN_OUTCOME_REJECTED},
	} {
		t.Run(test.prompt+" "+test.option, func(t *testing.T) {
			result := byoatest.Execute(t.Context(), newDriver(t), agent.RunRequest{Prompt: test.prompt}, func(string) string { return test.option })
			if result.Err != nil || result.Outcome != test.outcome {
				t.Fatal(result.Outcome, result.Err)
			}
			result.Expect(t, "started thread new-model", request, "resolved "+test.option, fmt.Sprintf("message answer %q", test.answer))
		})
	}
}

func TestRunCommandApprovalShowsRequestedCommand(t *testing.T) {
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

func TestRunFileChangeApprovalMatchesThreadAndTurn(t *testing.T) {
	const options = " [accept:ALLOW_ONCE:Allow once] [acceptForSession:ALLOW_ALWAYS:Always allow in this session] [decline:REJECT_ONCE:Reject]"
	const missing = `f EDIT UNSPECIFIED "Edit files (byoa cannot show the changes)"`
	parentEdit := fmt.Sprintf(`f EDIT IN_PROGRESS "/parent" paths=/parent diff=%q`, parentFileDiff)
	for _, test := range []struct {
		prompt, permission string
	}{
		{"approve parent edit", parentEdit},
		{"approve parent edit in later turn", missing},
		{"approve child edit", fmt.Sprintf(`f EDIT IN_PROGRESS "/child" paths=/child diff=%q`, childFileDiff)},
		{"approve child edit without item", missing},
		{"approve child edit in later turn", missing},
	} {
		t.Run(test.prompt, func(t *testing.T) {
			result := byoatest.Execute(t.Context(), newDriver(t), agent.RunRequest{Prompt: test.prompt}, func(string) string { return "accept" })
			if result.Err != nil || result.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
				t.Fatal(result.Outcome, result.Err)
			}
			result.Expect(t, "started thread new-model", "tool "+parentEdit, "permission "+test.permission+options,
				"resolved accept", fmt.Sprintf("message answer %q", `{"decision":"accept"}`))
		})
	}
}

func TestRunSubagentMoveApprovalShowsBothPaths(t *testing.T) {
	const options = " [accept:ALLOW_ONCE:Allow once] [acceptForSession:ALLOW_ALWAYS:Always allow in this session] [decline:REJECT_ONCE:Reject]"
	for _, test := range []struct {
		prompt, diff string
	}{
		{"approve child move", ""},
		{"approve child edit and move", childFileDiff},
	} {
		t.Run(test.prompt, func(t *testing.T) {
			result := byoatest.Execute(t.Context(), newDriver(t), agent.RunRequest{Prompt: test.prompt}, func(string) string { return "accept" })
			if result.Err != nil || result.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
				t.Fatal(result.Outcome, result.Err)
			}
			permission := fmt.Sprintf(`permission f EDIT IN_PROGRESS "/source, /outside/destination" paths=/source,/outside/destination diff=%q`, test.diff)
			result.Expect(t, "started thread new-model", permission+options, "resolved accept",
				fmt.Sprintf("message answer %q", `{"decision":"accept"}`))
		})
	}
}

func TestRuleLabel(t *testing.T) {
	if got := ruleLabel([]string{"/bin/zsh", "-lc", "echo hi"}); got != "Always allow this command" {
		t.Error(got)
	}
}

func TestRunRoutesSpawnedChildApprovalToItsParent(t *testing.T) {
	d := newDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	spawned := make(chan struct{})
	parentDone := make(chan byoatest.Result, 1)
	go func() {
		parentDone <- byoatest.Execute(ctx, d, agent.RunRequest{Prompt: "spawn child"}, func(event string) string {
			if strings.HasPrefix(event, "tool spawn ") {
				close(spawned)
			}
			return "accept"
		})
	}()
	select {
	case <-spawned:
	case result := <-parentDone:
		t.Fatalf("parent run ended before spawn: %+v", result)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	other := byoatest.Execute(ctx, d, agent.RunRequest{Prompt: "parallel child edit", Directory: "/other"}, nil)
	if other.Err != nil || other.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatal(other.Outcome, other.Err)
	}
	other.Expect(t, "started other new-model")
	parent := <-parentDone
	if parent.Err != nil || parent.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatal(parent.Outcome, parent.Err)
	}
	permission := fmt.Sprintf(`permission f EDIT IN_PROGRESS "/private/source, /private/destination" paths=/private/source,/private/destination diff=%q`, childFileDiff)
	parent.Expect(t, "started thread new-model", `tool spawn OTHER COMPLETED "spawnAgent"`,
		permission+" [accept:ALLOW_ONCE:Allow once] [acceptForSession:ALLOW_ALWAYS:Always allow in this session] [decline:REJECT_ONCE:Reject]",
		"resolved accept", fmt.Sprintf("message answer %q", `{"decision":"accept"}`))
}

func TestRunRejectsSpawnedChildApprovalAfterParentEnds(t *testing.T) {
	for _, test := range []struct {
		name, prompt, directory, session, started string
		autoApprove                               bool
	}{
		{"unrelated", "late child edit", "/other", "", "started other new-model", false},
		{"unrelated auto-approve", "late child edit", "/other", "", "started other new-model", true},
		{"resumed", "late child edit in resumed thread", "", "thread", "started thread default-model", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := newDriver(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			first := byoatest.Execute(ctx, d, agent.RunRequest{Prompt: "spawn child and finish"}, nil)
			if first.Err != nil || first.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
				t.Fatal(first.Outcome, first.Err)
			}
			result := byoatest.Execute(ctx, d, agent.RunRequest{
				Prompt: test.prompt, Directory: test.directory, SessionID: test.session, AutoApprove: test.autoApprove,
			}, func(string) string { return "accept" })
			if result.Err != nil || result.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
				t.Fatal(result.Outcome, result.Err)
			}
			result.Expect(t, test.started, `message answer "rejected: no run is active for this request"`)
		})
	}
}

func TestRunChildApprovalWithTurnLineageOrV2Spawn(t *testing.T) {
	for _, test := range []struct {
		prompt string
		owned  bool
	}{
		{"early child edit", true},
		{"V2 child edit", true},
		{"stale child turn", false},
		{"V2 child interaction", false},
		{"stale V2 child spawn", false},
	} {
		t.Run(test.prompt, func(t *testing.T) {
			d := newDriver(t)
			first := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "work"}, nil)
			if first.Err != nil || first.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
				t.Fatal(first.Outcome, first.Err)
			}
			result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: test.prompt, SessionID: "thread"}, func(string) string { return "accept" })
			if result.Err != nil || result.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
				t.Fatal(result.Outcome, result.Err)
			}
			if !test.owned {
				result.Expect(t, "started thread default-model", `message answer "rejected: no run is active for this request"`)
				return
			}
			const options = " [accept:ALLOW_ONCE:Allow once] [acceptForSession:ALLOW_ALWAYS:Always allow in this session] [decline:REJECT_ONCE:Reject]"
			permission := fmt.Sprintf(`permission f EDIT IN_PROGRESS "/child" paths=/child diff=%q`, childFileDiff)
			result.Expect(t, "started thread default-model", permission+options, "resolved accept",
				fmt.Sprintf("message answer %q", `{"decision":"accept"}`))
		})
	}
}

func TestRunRejectsResumingASubagentAsAnIndependentRun(t *testing.T) {
	d := newDriver(t)
	start := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "spawn child and finish"}, nil)
	if start.Err != nil || start.Outcome != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatal(start.Outcome, start.Err)
	}
	resumed := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: "work", SessionID: "spawned-child"}, nil)
	if resumed.Code() != byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST || len(resumed.Events) != 0 {
		t.Fatalf("resumed child: error = %v, events = %q", resumed.Err, resumed.Events)
	}
}

// A subagent can outlive the run that started it. Its late request must not
// reach an unrelated run.
func TestSubagentOwnershipRequiresAnActiveRun(t *testing.T) {
	first := &turn{threadID: "a", runID: 1, agentTurnID: "turn-a"}
	other := &turn{threadID: "b", runID: 2, agentTurnID: "turn-b"}
	resumed := &turn{threadID: "a", runID: 3, agentTurnID: "turn-c", resumed: true}
	c := &client{turns: map[string]*turn{"a": first, "b": other}, subagents: map[string]subagentOwner{}}
	c.recordTurnStart("early-child", "early-child-turn", "turn-a")
	if got := c.turnOf("early-child", true); got != first {
		t.Fatalf("early child's active run = %p, want %p", got, first)
	}
	c.recordSubagents("a", "turn-a", []string{"child"})
	c.recordSubagents("child", "child-turn", []string{"grandchild"})
	c.recordSubagents("b", "turn-b", []string{"child", "child-of-b"})
	c.recordSubagents("unknown", "other-turn", []string{"unrelated-child"})
	if got := c.turnOf("grandchild", true); got != first {
		t.Fatalf("grandchild's active run = %p, want %p", got, first)
	}
	delete(c.turns, "a")
	if got := c.turnOf("child", true); got != nil {
		t.Fatalf("ended child's run = %p, want nil", got)
	}
	if got := c.turnOf("unknown-thread", true); got != nil {
		t.Fatalf("unknown thread's run with only one active run = %p, want nil", got)
	}
	c.turns["a"] = resumed
	c.recordSubagents("a", "turn-a", []string{"late-spawn"})
	c.recordSubagents("a", "", []string{"unscoped-spawn"})
	c.recordSubagents("a", "turn-c", []string{"child", "new-spawn"})
	c.recordTurnStart("early-child", "late-child-turn", "turn-c")
	c.recordTurnStart("late-claimed-child", "late-child-turn", "turn-a")
	for _, test := range []struct {
		thread string
		want   *turn
	}{
		{"child", nil},
		{"early-child", nil},
		{"grandchild", nil},
		{"unrelated-child", nil},
		{"late-spawn", nil},
		{"unscoped-spawn", nil},
		{"late-claimed-child", nil},
		{"child-of-b", other},
		{"new-spawn", resumed},
	} {
		if got := c.turnOf(test.thread, true); got != test.want {
			t.Errorf("%s: turnOf = %p, want %p", test.thread, got, test.want)
		}
	}
}

// The request of a subagent of an ended run must not reach another run, whose
// user would see the wrong command, or whose auto-approval would allow it.
func TestRunRejectsLateRequestOfSubagent(t *testing.T) {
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

func TestRunWithdrawnPermission(t *testing.T) {
	d := newDriver(t)
	for _, prompt := range []string{"withdraw", "withdraw subagent"} {
		result := byoatest.Execute(t.Context(), d, agent.RunRequest{Prompt: prompt}, nil)
		if result.Err != nil || len(result.Events) != 4 || result.Events[2] != "resolved " {
			t.Fatalf("%s: events = %q, error = %v", prompt, result.Events, result.Err)
		}
	}
}

func TestRunErrors(t *testing.T) {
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
func TestRunWithoutTurnIDStopsProcess(t *testing.T) {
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

func TestRunCancelKeepsProcess(t *testing.T) {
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
