// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/delinoio/mono/oss/byoa/internal/fakeagent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

func TestMain(m *testing.M) {
	fakeagent.Main(m, map[string]func([]string){"byoa": func(arguments []string) {
		os.Exit((&app{stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr}).run(context.Background(), arguments))
	}, "claude": func(arguments []string) {
		switch arguments[0] {
		case "--version":
			fmt.Println("2.1.352 (Claude Code)")
			return
		case "auth":
			fmt.Println(`{"loggedIn":false}`)
			return
		}
		stream := fakeagent.NewStream()
		for message := stream.Read(); message != nil; message = stream.Read() {
			switch message["type"] {
			case "user":
				stream.Write(fakeagent.Message{"type": "system", "subtype": "init", "session_id": "s1", "model": "m"},
					fakeagent.Message{"type": "assistant", "message": fakeagent.Message{"id": "a", "content": message["message"].(fakeagent.Message)["content"]}},
					fakeagent.Message{"type": "control_request", "request_id": "p", "request": fakeagent.Message{
						"subtype": "can_use_tool", "tool_name": "Bash", "tool_use_id": "t", "input": fakeagent.Message{"command": "rm a"},
					}})
			case "control_response":
				answer, _ := json.Marshal(message["response"])
				stream.Write(fakeagent.Message{"type": "assistant", "message": fakeagent.Message{"id": "b", "content": []fakeagent.Message{
					{"type": "text", "text": fmt.Sprint(strings.Contains(string(answer), `"allow"`))},
				}}}, fakeagent.Message{"type": "result", "subtype": "success"})
			}
		}
	}})
}

// runApp runs a command with an empty HOME and PATH, so that it finds no real
// agent.
func runApp(t *testing.T, input string, arguments ...string) (code int, stdout, stderr string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", home)
	stdin := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(stdin, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(stdin)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var out, diagnostics bytes.Buffer
	code = (&app{stdin: file, stdout: &out, stderr: &diagnostics}).run(t.Context(), arguments)
	return code, out.String(), diagnostics.String()
}

func TestUsageErrors(t *testing.T) {
	for _, arguments := range [][]string{
		{}, {"unknown"}, {"status", "extra"}, {"login"}, {"logout"}, {"run"}, {"run", " "}, {"serve"}, {"serve", "--stdio", "extra"},
		{"status", "--agent-path", "unknown=/a"}, {"run", "--model", "--x", "prompt"},
	} {
		if code, stdout, stderr := runApp(t, "", arguments...); code != exitUsage || stdout != "" || stderr == "" {
			t.Errorf("%q: code %d, stdout %q, stderr %q", arguments, code, stdout, stderr)
		}
	}
	for _, arguments := range [][]string{{"--help"}, {"version"}, {"run", "--help"}} {
		if code, _, _ := runApp(t, "", arguments...); code != exitOK {
			t.Errorf("%q: code %d", arguments, code)
		}
	}
}

func TestStatusListsAllAgents(t *testing.T) {
	path := fakeagent.Use(t, "claude")
	code, stdout, stderr := runApp(t, "", "status", "--agent-path", "claude-code="+path)
	if code != exitOK || stderr != "" {
		t.Fatalf("code %d, stderr %q", code, stderr)
	}
	for _, name := range []string{"codex", "grok", "antigravity", "opencode"} {
		// A real agent can be in a system directory such as /usr/local/bin.
		if !strings.Contains(stdout, name) {
			t.Errorf("status does not have %s:\n%s", name, stdout)
		}
	}
	if !strings.Contains(stdout, "logged out, run: claude auth login") {
		t.Errorf("status:\n%s", stdout)
	}
}

func TestLoginNamesTheCommandOfTheAgent(t *testing.T) {
	code, _, stderr := runApp(t, "", "login", "claude-code")
	if code != exitFailure || !strings.Contains(stderr, "claude auth login") {
		t.Fatalf("code %d, stderr %q", code, stderr)
	}
}

func TestRunPrintsAnswerAndRejectsWithoutTerminal(t *testing.T) {
	path := fakeagent.Use(t, "claude")
	code, stdout, stderr := runApp(t, "say \x1b[31mthis", "run", "--agent", "claude-code", "--agent-path", "claude-code="+path, "--dir", t.TempDir(), "-")
	if code != exitOK || stdout != "say [31mthis\nfalse\n" {
		t.Fatalf("code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	for _, want := range []string{"asks for permission: rm a", "Rejected", "Session: s1"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr %q does not have %q", stderr, want)
		}
	}
	if code, stdout, _ = runApp(t, "", "run", "--auto-approve", "--agent", "claude-code", "--agent-path", "claude-code="+path, "--dir", t.TempDir(), "go"); code != exitOK || stdout != "go\ntrue\n" {
		t.Fatalf("automatic run: code %d, stdout %q", code, stdout)
	}
}

func TestServeEndsNormallyWhenNobodyReadsStdout(t *testing.T) {
	command := exec.Command(fakeagent.Use(t, "byoa"), "serve", "--stdio")
	stdin, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	_ = stdout.Close()
	// The answer to this line has no reader. stdin stays open.
	if _, err := io.WriteString(stdin, "x\n"); err != nil {
		t.Fatal(err)
	}
	if err := command.Wait(); err != nil {
		t.Fatalf("serve did not stop in order: %v", err)
	}
}

func TestRunStopsWhileItReadsThePrompt(t *testing.T) {
	stdin, open, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()
	defer stdin.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if code := (&app{stdin: stdin, stdout: io.Discard, stderr: io.Discard}).run(ctx, []string{"run", "-"}); code != exitInterrupted {
		t.Errorf("code = %d", code)
	}
}

func TestClosedRequestDoesNotTakeTheNextAnswer(t *testing.T) {
	input, terminal := io.Pipe()
	answers := newAsker(input, io.Discard)
	request := func(id string) *byoav1.PermissionRequest {
		return &byoav1.PermissionRequest{PermissionRequestId: id, Options: []*byoav1.PermissionOption{{OptionId: "yes"}, {OptionId: "no"}}}
	}
	got := make(chan string, 4)
	// The first request closes before it can ask, also when a line waits.
	answers.turn.Lock()
	answers.ask(request("1"), func(option string) { got <- "first " + option })
	answers.close("1")
	early := "nonsense"
	answers.kept = &early
	answers.turn.Unlock()
	answers.ask(request("2"), func(option string) { got <- "second " + option })
	if _, err := io.WriteString(terminal, "2\n"); err != nil {
		t.Fatal(err)
	}
	if answer := <-got; answer != "second no" {
		t.Errorf("answer = %q", answer)
	}
	answers.close("2")
	_ = terminal.Close()
	answers.ask(request("3"), func(option string) { got <- "third " + option })
	if answer := <-got; answer != "third " {
		t.Errorf("after the end of the input: %q", answer)
	}
}

func TestAgentTextCannotControlTheTerminal(t *testing.T) {
	// The labels and names come from the agent.
	hostile := "Reject\x1b[2K\r\n  2) Allow\u009b1A"
	const want = "Reject[2K   2) Allow1A"
	var output bytes.Buffer
	done := make(chan struct{})
	newAsker(strings.NewReader("1\n"), &output).ask(&byoav1.PermissionRequest{
		PermissionRequestId: "1", Options: []*byoav1.PermissionOption{{OptionId: "yes", Label: hostile}},
	}, func(string) { close(done) })
	<-done
	if got := output.String(); got != "  1) "+want+"\nSelect an option: " {
		t.Errorf("question = %q", got)
	}

	output.Reset()
	printer := &printer{app: &app{stdout: io.Discard, stderr: &output}, agent: "Agent"}
	printer.event(&byoav1.RunEvent{Event: &byoav1.RunEvent_Started{Started: &byoav1.RunStarted{SessionId: hostile, Model: hostile}}})
	printer.end()
	if got := output.String(); got != "Agent, "+want+"\nSession: "+want+"\n" {
		t.Errorf("notes = %q", got)
	}

	status := &byoav1.AgentStatus{LoginState: byoav1.LoginState_LOGIN_STATE_LOGGED_IN, Account: &byoav1.Account{DisplayName: hostile}}
	if got := describe(status, ""); got != "ready ("+want+")" {
		t.Errorf("status = %q", got)
	}
}

func TestAgentNamesMatchDrivers(t *testing.T) {
	drivers := (&app{}).drivers(fakeagent.Log())
	if len(drivers) != len(agentNames) || len(drivers) != len(byoav1.Agent_name)-1 {
		t.Fatalf("%d drivers, %d names, %d agents in the protocol", len(drivers), len(agentNames), len(byoav1.Agent_name)-1)
	}
	for i, driver := range drivers {
		if driver.Agent() != agentNames[i].agent {
			t.Errorf("driver %d is %s, name is %s", i, driver.Agent(), agentNames[i].name)
		}
	}
}
