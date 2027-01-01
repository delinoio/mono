// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/byoa/internal/version"
	"github.com/delinoio/mono/go/byoa/agent"
	"github.com/delinoio/mono/go/byoa/byoatest"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestMain(m *testing.M) {
	byoatest.Main(m, map[string]func([]string){"codex": codexWithPersistentRule, "byoa": func(arguments []string) {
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
		stream := byoatest.NewStream()
		for message := stream.Read(); message != nil; message = stream.Read() {
			switch message["type"] {
			case "user":
				stream.Write(byoatest.Message{"type": "system", "subtype": "init", "session_id": "s1", "model": "m"},
					byoatest.Message{"type": "assistant", "message": byoatest.Message{"id": "a", "content": message["message"].(byoatest.Message)["content"]}},
					byoatest.Message{"type": "control_request", "request_id": "p", "request": byoatest.Message{
						"subtype": "can_use_tool", "tool_name": "Bash", "tool_use_id": "t", "input": byoatest.Message{"command": "rm a"},
					}})
			case "control_response":
				answer, _ := json.Marshal(message["response"])
				stream.Write(byoatest.Message{"type": "assistant", "message": byoatest.Message{"id": "b", "content": []byoatest.Message{
					{"type": "text", "text": fmt.Sprint(strings.Contains(string(answer), `"allow"`))},
				}}}, byoatest.Message{"type": "result", "subtype": "success"})
			}
		}
	}})
}

// codexWithPersistentRule offers the same command approval in every turn.
func codexWithPersistentRule(arguments []string) {
	if arguments[0] == "--version" {
		fmt.Println("codex-cli 0.179.0")
		return
	}
	type message = byoatest.Message
	stream := byoatest.NewStream()
	for request := stream.Read(); request != nil; request = stream.Read() {
		reply := func(result message) { stream.Write(message{"id": request["id"], "result": result}) }
		switch request["method"] {
		case "initialize", "thread/unsubscribe":
			reply(message{})
		case "thread/start":
			reply(message{"thread": message{"id": "thread"}, "model": "model"})
		case "turn/start":
			reply(message{"turn": message{"id": "turn"}})
			stream.Write(message{"id": 90, "method": "item/commandExecution/requestApproval", "params": message{
				"threadId": "thread", "itemId": "command", "command": "echo hi",
				"availableDecisions": []any{"accept", message{"acceptWithExecpolicyAmendment": message{"execpolicy_amendment": []string{"echo"}}}, "cancel"},
			}})
		case nil:
			stream.Write(message{"method": "turn/completed", "params": message{
				"threadId": "thread", "turn": message{"id": "turn", "status": "completed"},
			}})
		}
	}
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

func TestUsageErrors(t *testing.T) { //nolint:paralleltest // Not parallel: runApp changes the process environment.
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

func TestUnknownAgentIsAUsageError(t *testing.T) { //nolint:paralleltest // Not parallel: runApp changes the process environment.
	for _, arguments := range [][]string{
		{"run", "--agent", "bogus", "prompt"}, {"login", "bogus"}, {"logout", "bogus"},
	} {
		code, stdout, stderr := runApp(t, "", arguments...)
		if code != exitUsage || stdout != "" || !strings.Contains(stderr, `unknown agent "bogus"`) {
			t.Errorf("%q: code %d, stdout %q, stderr %q", arguments, code, stdout, stderr)
		}
	}
}

func TestRunAcceptsTheSessionIDsOfTheProtocol(t *testing.T) { //nolint:paralleltest // Not parallel: byoatest.Use changes the process environment.
	path := byoatest.Use(t, "claude")
	run := func(flag string, length int) (int, string) {
		code, _, stderr := runApp(t, "", "run", "--auto-approve", "--agent", "claude-code", "--agent-path", "claude-code="+path,
			"--dir", t.TempDir(), flag, strings.Repeat("x", length), "go")
		return code, stderr
	}
	for _, length := range []int{256, 257, 1024} {
		if code, stderr := run("--session", length); code != exitOK {
			t.Errorf("a session ID of %d bytes: code %d, stderr %q", length, code, stderr)
		}
	}
	for flag, length := range map[string]int{"--session": 1025, "--model": 257} {
		if code, stderr := run(flag, length); code != exitUsage || !strings.Contains(stderr, "the model or the session ID is malformed") {
			t.Errorf("%s of %d bytes: code %d, stderr %q", flag, length, code, stderr)
		}
	}
}

func TestHelpShowsTheDefaultLogLevelOfTheCommand(t *testing.T) { //nolint:paralleltest // Not parallel: runApp changes the process environment.
	for command, level := range map[string]string{"serve": "INFO", "run": "WARN"} {
		if _, _, stderr := runApp(t, "", command, "--help"); !strings.Contains(stderr, "(default "+level+")") {
			t.Errorf("%s: stderr %q", command, stderr)
		}
	}
}

func TestStatusHelpDescribesTheJSONOutput(t *testing.T) { //nolint:paralleltest // Not parallel: runApp changes the process environment.
	_, _, stderr := runApp(t, "", "status", "--help")
	if !strings.Contains(stderr, "print the status of each agent as JSON") {
		t.Errorf("stderr %q", stderr)
	}
}

// The release build rejects an executable that prints anything else.
func TestVersionPrintsOnlyTheVersion(t *testing.T) { //nolint:paralleltest // Not parallel: runApp changes the process environment.
	for _, argument := range []string{"version", "--version"} {
		if code, stdout, stderr := runApp(t, "", argument); code != exitOK || stdout != version.Version+"\n" || stderr != "" {
			t.Errorf("%s: code %d, stdout %q, stderr %q", argument, code, stdout, stderr)
		}
	}
}

func TestInterruptedCommandExitsWith130(t *testing.T) { //nolint:paralleltest // Not parallel: byoatest.Use changes the process environment.
	path := byoatest.Use(t, "claude")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, arguments := range [][]string{
		{"status"}, {"logout", "grok", "--agent-path", "grok=" + path}, {"login", "grok", "--agent-path", "grok=" + path},
		{"run", "--agent", "claude-code", "--agent-path", "claude-code=" + path, "--dir", t.TempDir(), "prompt"},
	} {
		var stderr bytes.Buffer
		if code := (&app{stdin: os.Stdin, stdout: io.Discard, stderr: &stderr}).run(ctx, arguments); code != exitInterrupted {
			t.Errorf("%q: code %d, stderr %q", arguments, code, stderr.String())
		}
	}
}

func TestStatusListsAllAgents(t *testing.T) { //nolint:paralleltest // Not parallel: byoatest.Use changes the process environment.
	path := byoatest.Use(t, "claude")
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

func TestLoginNamesTheCommandOfTheAgent(t *testing.T) { //nolint:paralleltest // Not parallel: runApp changes the process environment.
	code, _, stderr := runApp(t, "", "login", "claude-code")
	if code != exitFailure || !strings.Contains(stderr, "claude auth login") {
		t.Fatalf("code %d, stderr %q", code, stderr)
	}
}

func TestRunPrintsAnswerAndRejectsWithoutTerminal(t *testing.T) { //nolint:paralleltest // Not parallel: byoatest.Use changes the process environment.
	path := byoatest.Use(t, "claude")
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

func TestCodexPersistentRulesFlag(t *testing.T) { //nolint:paralleltest // Not parallel: byoatest.Use changes the process environment.
	path := "codex=" + byoatest.Use(t, "codex")
	for _, test := range []struct {
		name    string
		enabled bool
	}{
		{"default", false},
		{"opt-in", true},
	} {
		args := []string{"--agent-path", path, "--log-level", "warn"}
		if test.enabled {
			args = append(args, "--allow-codex-persistent-rules")
		}
		t.Run("run/"+test.name, func(t *testing.T) {
			stdin, err := os.Open(os.DevNull)
			if err != nil {
				t.Fatal(err)
			}
			defer stdin.Close()
			var output bytes.Buffer
			// EOF rejects the request after the terminal displays its options.
			command := &app{stdin: stdin, stdout: io.Discard, stderr: &output, interactive: true}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			arguments := append([]string{"run", "--no-color", "--dir", t.TempDir()}, args...)
			code := command.run(ctx, append(arguments, "prompt"))
			text := output.String()
			if code != exitOK || !strings.Contains(text, "1) Allow once") || !strings.Contains(text, "Reject and stop") || !strings.Contains(text, question) {
				t.Fatalf("exit %d, terminal output = %q", code, text)
			}
			const label = `2) Allow permanently for all Codex sessions and projects, also with extra arguments: commands that start with "echo"`
			if strings.Contains(text, label) != test.enabled {
				t.Errorf("permanent option enabled = %v, terminal output = %q", test.enabled, text)
			}
		})
		t.Run("serve/"+test.name, func(t *testing.T) {
			dir := t.TempDir()
			options := serveCodexPermission(t, append([]string{"serve", "--stdio", "--allow-dir", dir}, args...), dir)
			want := []string{"accept", "cancel"}
			if test.enabled {
				want = []string{"accept", "rule-1", "cancel"}
			}
			if !slices.Equal(options, want) {
				t.Errorf("option IDs = %q, want %q", options, want)
			}
		})
	}
}

func serveCodexPermission(t *testing.T, arguments []string, directory string) []string {
	t.Helper()
	stdin, client, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	output, stdout := io.Pipe()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = output.CloseWithError(ctx.Err()) })
	defer stop()
	ended := make(chan int, 1)
	go func() {
		ended <- (&app{stdin: stdin, stdout: stdout, stderr: io.Discard}).run(ctx, arguments)
		_ = stdout.Close()
	}()
	defer func() {
		_ = client.Close()
		_, _ = io.Copy(io.Discard, output)
		_ = output.Close()
		if code := <-ended; code != exitOK {
			t.Errorf("serve exit = %d", code)
		}
	}()
	encoder := json.NewEncoder(client)
	for _, message := range []byoatest.Message{
		{"id": "hello", "hello": byoatest.Message{"protocolVersion": byoatest.Message{"major": 1}}},
		{"id": "run", "startRun": byoatest.Message{
			"agent": "AGENT_CODEX", "permissionMode": "PERMISSION_MODE_ASK", "prompt": "prompt", "workingDirectory": directory,
		}},
	} {
		if err := encoder.Encode(message); err != nil {
			t.Fatal(err)
		}
	}
	decoder := json.NewDecoder(output)
	for {
		var line json.RawMessage
		if err := decoder.Decode(&line); err != nil {
			t.Fatal(err)
		}
		var message byoav1.ServerMessage
		if err := protojson.Unmarshal(line, &message); err != nil {
			t.Fatal(err)
		}
		if message.GetError() != nil || message.GetRun() != nil {
			t.Fatalf("serve ended before the approval request: %s", line)
		}
		if request := message.GetRunEvent().GetPermissionRequest(); request != nil {
			var ids []string
			for _, option := range request.GetOptions() {
				ids = append(ids, option.GetOptionId())
			}
			return ids
		}
	}
}

func TestIsTerminalRejectsRedirectedNullDevice(t *testing.T) {
	t.Parallel()
	const child = "BYOA_TEST_REDIRECTED_NULL_DEVICE"
	if os.Getenv(child) == "1" {
		if isTerminal(os.Stdin) || isTerminal(os.Stderr) {
			t.Fatal("redirected null device was reported as a terminal")
		}
		return
	}

	device, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()

	command := exec.Command(os.Args[0], "-test.run=^TestIsTerminalRejectsRedirectedNullDevice$")
	command.Env = append(os.Environ(), child+"=1")
	command.Stdin = device
	command.Stderr = device
	if err := command.Run(); err != nil {
		t.Fatalf("redirected null device child: %v", err)
	}

	regularFile, err := os.CreateTemp(t.TempDir(), "not-terminal")
	if err != nil {
		t.Fatal(err)
	}
	defer regularFile.Close()
	if isTerminal(regularFile) {
		t.Fatal("regular file was reported as a terminal")
	}

	pipe, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.Close()
	defer writer.Close()
	if isTerminal(pipe) {
		t.Fatal("pipe was reported as a terminal")
	}
}

func TestServeEndsNormallyWhenNobodyReadsStdout(t *testing.T) { //nolint:paralleltest // Not parallel: byoatest.Use changes the process environment.
	command := exec.Command(byoatest.Use(t, "byoa"), "serve", "--stdio")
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
	t.Parallel()
	stdin, open, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// The read of the prompt still runs when the test ends. On Windows, Close
	// of the reader waits for that read, so close the writer first: its end of
	// input ends the read. Deferred calls run in reverse order.
	defer stdin.Close()
	defer open.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if code := (&app{stdin: stdin, stdout: io.Discard, stderr: io.Discard}).run(ctx, []string{"run", "-"}); code != exitInterrupted {
		t.Errorf("code = %d", code)
	}
}

// lockedBuffer is an output that a test reads while the terminal writes.
type lockedBuffer struct {
	mu   sync.Mutex
	text strings.Builder
}

func (b *lockedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(data)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

// screen is a terminal whose stdout and stderr are one output.
type screen struct {
	*terminal
	t       *testing.T
	output  *lockedBuffer
	answers chan string
}

func newScreen(t *testing.T, input io.Reader) *screen {
	s := &screen{t: t, output: &lockedBuffer{}, answers: make(chan string, 8)}
	s.terminal = newTerminal(&printer{app: &app{stdout: s.output, stderr: s.output}, agent: "Agent"}, input, s.output,
		func(requestID, optionID string) {
			s.answers <- requestID + "=" + optionID
			s.resolve(requestID)
		})
	return s
}

func (s *screen) request(id string, options ...string) {
	request := &byoav1.PermissionRequest{PermissionRequestId: id, ToolCall: &byoav1.ToolCall{Title: "action " + id}}
	for _, option := range options {
		request.Options = append(request.Options, &byoav1.PermissionOption{OptionId: option, Label: option})
	}
	s.event(&byoav1.RunEvent{Event: &byoav1.RunEvent_PermissionRequest{PermissionRequest: request}})
}

func (s *screen) resolve(id string) {
	s.event(&byoav1.RunEvent{Event: &byoav1.RunEvent_PermissionResolved{
		PermissionResolved: &byoav1.PermissionResolved{PermissionRequestId: id},
	}})
}

func (s *screen) message(text string) {
	s.event(&byoav1.RunEvent{Event: &byoav1.RunEvent_MessageChunk{MessageChunk: &byoav1.TextChunk{TextId: text, Text: text}}})
}

// waitFor waits until the output ends with the text.
func (s *screen) waitFor(text string) {
	s.t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if strings.HasSuffix(s.output.String(), text) {
			return
		}
	}
	s.t.Fatalf("output %q does not end with %q", s.output.String(), text)
}

func (s *screen) expect(want string) {
	s.t.Helper()
	if got := s.output.String(); got != want {
		s.t.Errorf("output:\n%s\nwant:\n%s", got, want)
	}
}

const question = "Select an option: "

func TestOverlappingRequestsKeepTheirDescriptions(t *testing.T) {
	t.Parallel()
	input, keyboard := io.Pipe()
	defer keyboard.Close()
	s := newScreen(t, input)
	s.message("before")
	s.request("1", "yes", "no")
	s.waitFor(question)
	// These events arrive while the first question is open.
	s.message("between")
	s.request("2", "yes", "no")
	s.request("withdrawn", "yes")
	s.resolve("withdrawn")
	s.message("after")
	first := "before\nAgent asks for permission: action 1\n  1) yes\n  2) no\n" + question
	s.expect(first)
	// An invalid line asks again.
	_, _ = io.WriteString(keyboard, "nonsense\n")
	first += question
	s.waitFor(question + question)
	_, _ = io.WriteString(keyboard, "1\n")
	if answer := <-s.answers; answer != "1=yes" {
		t.Errorf("first answer = %q", answer)
	}
	second := first + "between\nAgent asks for permission: action 2\n  1) yes\n  2) no\n" + question
	s.waitFor("action 2\n  1) yes\n  2) no\n" + question)
	s.expect(second)
	_, _ = io.WriteString(keyboard, "2\n")
	if answer := <-s.answers; answer != "2=no" {
		t.Errorf("second answer = %q", answer)
	}
	s.end()
	s.expect(second + "after\n")
}

func TestLineWithoutAQuestionAnswersNothing(t *testing.T) {
	t.Parallel()
	input, keyboard := io.Pipe()
	s := newScreen(t, input)
	s.request("1", "yes")
	s.waitFor(question)
	s.resolve("1")
	s.waitFor("The request closed.\n")
	// Wait until the question gets no more lines. The pipe returns from an
	// empty write when the reader reads again, so it has handled the line
	// before. A second line could still reach the next question.
	for open := true; open; {
		s.mu.Lock()
		open = s.lines != nil
		s.mu.Unlock()
	}
	_, _ = io.WriteString(keyboard, "1\n")
	_, _ = keyboard.Write(nil)
	s.request("2", "yes")
	s.waitFor("action 2\n  1) yes\n" + question)
	// The end of the input rejects the open question.
	_ = keyboard.Close()
	if answer := <-s.answers; answer != "2=" {
		t.Errorf("answer = %q", answer)
	}
	s.end()
}

func TestLineTypedBeforeTheFirstQuestionAnswersNothing(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		early string
		// later is typed while the question is open. Without it the input ends.
		later, answer string
	}{
		"one line":      {early: "1\n", later: "2\n", answer: "1=no"},
		"two lines":     {early: "1\n2\n", later: "2\n", answer: "1=no"},
		"end of input":  {early: "1\n", answer: "1="},
		"no early line": {later: "1\n", answer: "1=yes"},
	} {
		t.Run(name, func(t *testing.T) {
			// Unlike io.Pipe, a pipe of the system keeps a line until the
			// terminal reads it, as a terminal device does.
			input, keyboard, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			// Deferred calls run in reverse order: the closed writer ends the
			// read, which Close of the reader waits for on Windows.
			defer input.Close()
			defer keyboard.Close()
			if _, err := io.WriteString(keyboard, test.early); err != nil {
				t.Fatal(err)
			}
			if test.later == "" {
				_ = keyboard.Close()
			}
			s := newScreen(t, input)
			s.request("1", "yes", "no")
			if test.later != "" {
				s.waitFor(question)
				if _, err := io.WriteString(keyboard, test.later); err != nil {
					t.Fatal(err)
				}
			}
			if answer := <-s.answers; answer != test.answer {
				t.Errorf("answer = %q, want %q", answer, test.answer)
			}
			s.end()
		})
	}
}

func TestWithoutAnInputEachRequestIsDescribedAndRejected(t *testing.T) {
	t.Parallel()
	s := newScreen(t, nil)
	s.request("1", "yes")
	s.request("2", "yes")
	for _, want := range []string{"1=", "2="} {
		if answer := <-s.answers; answer != want {
			t.Errorf("answer = %q, want %q", answer, want)
		}
	}
	s.end()
	const note = "Rejected, because the terminal cannot ask. Use --auto-approve to permit actions.\n"
	s.expect("Agent asks for permission: action 1\n" + note + "Agent asks for permission: action 2\n" + note)
}

// permissionDriver asks for one permission.
type permissionDriver struct {
	agent.Driver
	options []*byoav1.PermissionOption
}

func (d permissionDriver) Agent() byoav1.Agent { return byoav1.Agent_AGENT_GROK }

func (d permissionDriver) Run(_ context.Context, _ agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error) {
	answered := make(chan string, 1)
	sink.Permission(&byoav1.PermissionRequest{ToolCall: &byoav1.ToolCall{Title: "x"}, Options: d.options}, func(option string) { answered <- option })
	sink.Message("1", "answer="+<-answered)
	return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
}

func TestRunWithoutAUserEnds(t *testing.T) {
	t.Parallel()
	allow := &byoav1.PermissionOption{OptionId: "yes", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE}
	reject := &byoav1.PermissionOption{OptionId: "no", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE}
	for name, test := range map[string]struct {
		options []*byoav1.PermissionOption
		input   io.Reader
		stdout  string
		err     error
	}{
		"rejects":                      {[]*byoav1.PermissionOption{allow, reject}, nil, "answer=no\n", nil},
		"stops without a rejection":    {[]*byoav1.PermissionOption{allow}, nil, "answer=\n", errCannotReject},
		"stops at the end of an input": {[]*byoav1.PermissionOption{allow}, strings.NewReader(""), "answer=\n", errCannotReject},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout bytes.Buffer
			a := &app{stdout: &stdout, stderr: io.Discard}
			err := a.execute(t.Context(), permissionDriver{options: test.options}, agent.RunRequest{}, test.input)
			if !errors.Is(err, test.err) || stdout.String() != test.stdout {
				t.Errorf("error = %v, stdout = %q", err, stdout.String())
			}
		})
	}
}

func TestPermissionDescribesTheCompleteAction(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	printer := &printer{app: &app{stdout: io.Discard, stderr: &output}, agent: "Agent"}
	printer.permission(&byoav1.PermissionRequest{Reason: "why", ToolCall: &byoav1.ToolCall{
		Title: "Edit\n  1) Allow", Command: "a\u202eb", Truncated: true,
		Diffs: []*byoav1.FileDiff{{Path: "/a", UnifiedDiff: "-x\n+y\n"}, {Path: "/b"}},
	}})
	const want = "Agent asks for permission: Edit\n  |   1) Allow\nCommand: ab\nReason: why\n" +
		"File: /a\n  | -x\n  | +y\nFile: /b\nThe action is too long. byoa shows only a part of it.\n"
	if got := output.String(); got != want {
		t.Errorf("description:\n%s\nwant:\n%s", got, want)
	}
}

func TestPermissionShowsEachPathOnce(t *testing.T) {
	t.Parallel()
	diff := &byoav1.FileDiff{Path: "/a"}
	for name, test := range map[string]struct {
		call *byoav1.ToolCall
		want string
	}{
		"no diff":        {&byoav1.ToolCall{Title: "Delete /ab", Paths: []string{"/a", "/a", "/b\n  1) c"}}, "Delete /ab\nPath: /a\nPath: /b   1) c\n"},
		"path of a diff": {&byoav1.ToolCall{Title: "Edit", Paths: []string{"/a", "/b"}, Diffs: []*byoav1.FileDiff{diff}}, "Edit\nPath: /b\nFile: /a\n"},
		"title":          {&byoav1.ToolCall{Title: "/a", Paths: []string{"/a"}}, "/a\n"},
		"title of all":   {&byoav1.ToolCall{Title: "/a, /b", Paths: []string{"/a", "/b"}}, "/a, /b\n"},
	} {
		var output bytes.Buffer
		(&printer{app: &app{stdout: io.Discard, stderr: &output}, agent: "Agent"}).permission(&byoav1.PermissionRequest{ToolCall: test.call})
		if got, want := output.String(), "Agent asks for permission: "+test.want; got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestToolCallReportsDirectoryFactsAfterItsStatus(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	printer := &printer{app: &app{stdout: io.Discard, stderr: &output}, agent: "Agent"}
	toolCall := func(directory string, outside bool) *byoav1.RunEvent {
		return &byoav1.RunEvent{Event: &byoav1.RunEvent_ToolCall{ToolCall: &byoav1.ToolCall{
			ToolCallId: "call", Title: "pwd", Kind: byoav1.ToolKind_TOOL_KIND_EXECUTE,
			Status:           byoav1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS,
			WorkingDirectory: directory, WorkingDirectoryOutsideRun: outside,
		}}}
	}
	printer.event(toolCall("", false))
	printer.event(toolCall("/outside", true))
	const want = "Run: pwd\nRun: pwd (/outside) (outside run directory)\n"
	if got := output.String(); got != want {
		t.Fatalf("tool call notes = %q, want %q", got, want)
	}
}

func TestToolCallReportsDirectoryFactsOnCompletedUpdate(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	printer := &printer{app: &app{stdout: io.Discard, stderr: &output}, agent: "Agent"}
	printer.event(&byoav1.RunEvent{Event: &byoav1.RunEvent_ToolCall{ToolCall: &byoav1.ToolCall{
		ToolCallId: "call", Title: "pwd", Kind: byoav1.ToolKind_TOOL_KIND_EXECUTE,
		Status: byoav1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED,
	}}})
	completed := &byoav1.RunEvent{Event: &byoav1.RunEvent_ToolCall{ToolCall: &byoav1.ToolCall{
		ToolCallId: "call", Title: "pwd", Kind: byoav1.ToolKind_TOOL_KIND_EXECUTE,
		Status:           byoav1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED,
		WorkingDirectory: "/outside", WorkingDirectoryOutsideRun: true,
	}}}
	printer.event(completed)
	printer.event(completed)
	const want = "Run: pwd (/outside) (outside run directory) (completed)\n"
	if got := output.String(); got != want {
		t.Fatalf("completed tool call notes = %q, want %q", got, want)
	}
}

func TestAgentTextCannotControlTheTerminal(t *testing.T) {
	t.Parallel()
	// The labels and names come from the agent.
	hostile := "Reject\x1b[2K\r\n  2) Allow\u009b1A"
	const want = "Reject[2K   2) Allow1A"
	input, keyboard := io.Pipe()
	defer keyboard.Close()
	s := newScreen(t, input)
	s.request("1", hostile)
	s.waitFor(question)
	_, _ = io.WriteString(keyboard, "1\n")
	<-s.answers
	s.end()
	s.expect("Agent asks for permission: action 1\n  1) " + want + "\n" + question)

	var output bytes.Buffer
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
	t.Parallel()
	drivers := (&app{}).drivers(byoatest.Log())
	if len(drivers) != len(agentNames) || len(drivers) != len(byoav1.Agent_name)-1 {
		t.Fatalf("%d drivers, %d names, %d agents in the protocol", len(drivers), len(agentNames), len(byoav1.Agent_name)-1)
	}
	for i, driver := range drivers {
		if driver.Agent() != agentNames[i].agent {
			t.Errorf("driver %d is %s, name is %s", i, driver.Agent(), agentNames[i].name)
		}
	}
}
