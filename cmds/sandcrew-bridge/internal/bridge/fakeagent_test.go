// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
)

// fakeAgent is an ACP agent that runs in the test process and talks
// JSON-RPC over pipes, like the adapter process. The prompt text selects
// the behavior of a turn:
//
//   - "all-updates": sends one session update of every kind, then ends the
//     turn with end_turn.
//   - "permission": asks for permission and ends the turn after the answer.
//   - "block": ends the turn with cancelled after session/cancel.
//   - "block until two cancels": ends the turn with cancelled after two
//     session/cancel notifications for this prompt.
//   - "wait": ends the turn with end_turn after release is closed.
//   - "null result", "missing stop reason", "null stop reason", "empty stop reason", and
//     "valid stop reason": answer with the corresponding prompt result.
//   - "malformed permission requests": sends session/request_permission
//     requests without a valid tool call or without options, then one valid
//     request, and ends the turn with end_turn.
//   - "close stdin": closes stdin after release, then requests permission.
//   - "close stdout": closes stdout after release and keeps running.
//   - "exit": sends a final update and ends the process with exit code 7.
//   - "exit access violation": ends the process with the Windows exit code
//     0xC0000005, which a Windows agent reports as 3221225477.
//   - anything else: answers with one agent message.
//
// A session/prompt request whose params do not decode, or that has no prompt
// block, gets an invalid params error instead of a turn.
//
// windowsAccessViolationExitCode is the exit code of a Windows process that
// ends with STATUS_ACCESS_VIOLATION (0xC0000005). os.ProcessState.ExitCode
// returns it unsigned on a 64-bit Windows host.
const windowsAccessViolationExitCode = 0xC0000005

const blockUntilTwoCancelsPrompt = "block until two cancels"

type fakeAgent struct {
	t testing.TB

	toClient   *io.PipeWriter
	fromClient *io.PipeReader
	clientOut  *io.PipeReader
	clientIn   *io.PipeWriter

	writeMu sync.Mutex

	mu      sync.Mutex
	methods []string
	// promptOrder records, in order, the receipt of each session/prompt and
	// the completion of each "wait" turn.
	promptOrder   []string
	authMethodIDs []string
	setModes      []string
	setOptions    []map[string]any
	permissions   []map[string]any
	// requestErrorCodes holds the code of each error response that the
	// bridge sent to a request of the agent, in order.
	requestErrorCodes []int
	modes             []string
	currentMode       string
	modelValue        string
	fast              bool
	nextID            int
	responses         map[string]chan json.RawMessage
	// activeCancel is closed by session/cancel and belongs to the latest
	// session/prompt; it is nil once enough cancels consumed it.
	activeCancel chan struct{}
	// cancelsLeft is the number of session/cancel notifications that the
	// latest session/prompt still needs before activeCancel closes.
	cancelsLeft  int
	release      chan struct{}
	exited       chan struct{}
	scannerDone  chan struct{}
	exitOnce     sync.Once
	exitCode     int
	exitSignal   string
	withoutModes bool
	modeOption   string
	// modeValues replaces the quiet and quick values of the MODE option.
	modeValues []string
	// booleanMode makes modeOption a boolean option instead of a select.
	booleanMode bool
	// killDelay delays the process exit after Kill.
	killDelay time.Duration
	// holdMethod is observed on methodHeld without sending a reply. The test
	// fails if the agent receives it again.
	holdMethod string
	// exitOnMethod ends the process, with exit code 9 and no reply, when the
	// agent receives this method.
	exitOnMethod string
	// resumeCapability overrides the `sessionCapabilities.resume` value of
	// the initialize reply when set; the default is an empty object.
	resumeCapability any
	methodHeld       chan struct{}
	// onSessionNew runs before the session/new answer.
	onSessionNew func()
	// beforeExit runs in the "exit" prompt right before the process ends.
	beforeExit func()
	// afterSessionNew runs right after the session/new answer is written,
	// so a notification it sends follows the reply on the wire.
	afterSessionNew func()
	// rejectModes are offered modes that session/set_mode rejects.
	rejectModes []string
	// incompleteReplyMode gets a response without a result or error.
	incompleteReplyMode string
	sessionNewError     string
	fallbackModes       map[string]string
	configReply         func(id json.RawMessage, params map[string]any)
	// sessionModes replaces the modes of the session/new answer when set.
	sessionModes any
	// sessionConfigOptions replaces the options of the session/new answer
	// when set.
	sessionConfigOptions []map[string]any
}

func newFakeAgent(t testing.TB) *fakeAgent {
	clientOut, toClient := io.Pipe()
	fromClient, clientIn := io.Pipe()
	f := &fakeAgent{
		t:           t,
		toClient:    toClient,
		fromClient:  fromClient,
		clientOut:   clientOut,
		clientIn:    clientIn,
		modes:       []string{"default", "bypassPermissions", "plan"},
		currentMode: "default",
		modelValue:  "sonnet",
		responses:   make(map[string]chan json.RawMessage),
		release:     make(chan struct{}),
		exited:      make(chan struct{}),
		scannerDone: make(chan struct{}),
	}
	// The bridge can fail before it takes ownership of the fake process.
	// The wait for serve keeps its assertions inside the test.
	t.Cleanup(func() {
		f.exit(-1, "terminated")
		<-f.scannerDone
	})
	go f.serve()
	return f
}

// Process implementation.

func (f *fakeAgent) Stdin() io.WriteCloser { return f.clientIn }
func (f *fakeAgent) Stdout() io.Reader     { return f.clientOut }

func (f *fakeAgent) Wait() agent.Exit {
	<-f.exited
	return agent.Exit{Code: f.exitCode, Signal: f.exitSignal}
}

func (f *fakeAgent) Kill() <-chan struct{} {
	if f.killDelay > 0 {
		// Like a process group whose tools stop only after the escalation.
		go func() {
			time.Sleep(f.killDelay)
			f.exit(-1, "killed")
		}()
		return f.exited
	}
	f.exit(-1, "terminated")
	return f.exited
}

func (f *fakeAgent) exit(code int, signal string) {
	f.exitOnce.Do(func() {
		f.exitCode, f.exitSignal = code, signal
		f.toClient.Close()
		f.fromClient.Close()
		close(f.exited)
	})
}

type rpc struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

func (f *fakeAgent) send(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	_, _ = f.toClient.Write(append(data, '\n'))
}

func (f *fakeAgent) sendRaw(line string) {
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	_, _ = f.toClient.Write([]byte(line + "\n"))
}

func (f *fakeAgent) reply(id json.RawMessage, result any) {
	f.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (f *fakeAgent) replyError(id json.RawMessage, code int, message string) {
	f.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}

func (f *fakeAgent) update(update map[string]any) {
	f.send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "fake-session", "update": update}})
}

// request sends a request to the client and waits for the result.
func (f *fakeAgent) request(method string, params any) json.RawMessage {
	f.mu.Lock()
	f.nextID++
	id := fmt.Sprintf("agent-%d", f.nextID)
	ch := make(chan json.RawMessage, 1)
	f.responses[id] = ch
	f.mu.Unlock()
	f.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	select {
	case result := <-ch:
		return result
	case <-f.exited:
		return nil
	}
}

func (f *fakeAgent) serve() {
	defer close(f.scannerDone)
	scanner := bufio.NewScanner(f.fromClient)
	scanner.Buffer(make([]byte, 0, 64<<10), 16<<20)
	held := false
	for scanner.Scan() {
		var m rpc
		if err := json.Unmarshal(scanner.Bytes(), &m); err != nil {
			f.t.Errorf("fake agent: malformed message from the bridge: %v", err)
			continue
		}
		if m.Method == "" {
			var id string
			_ = json.Unmarshal(m.ID, &id)
			f.mu.Lock()
			ch := f.responses[id]
			delete(f.responses, id)
			if len(m.Error) > 0 {
				var rpcErr struct {
					Code int `json:"code"`
				}
				_ = json.Unmarshal(m.Error, &rpcErr)
				f.requestErrorCodes = append(f.requestErrorCodes, rpcErr.Code)
			}
			f.mu.Unlock()
			if ch != nil {
				ch <- m.Result
			}
			continue
		}
		f.mu.Lock()
		f.methods = append(f.methods, m.Method)
		// Scope cancellation to the prompt in scan order, because handlers run
		// in their own goroutines: session/prompt installs a fresh channel,
		// and session/cancel closes it once, after the number of cancels that
		// the prompt needs, and ignores a later cancel.
		var promptCancel chan struct{}
		switch m.Method {
		case "session/prompt":
			promptCancel = make(chan struct{})
			f.activeCancel = promptCancel
			f.promptOrder = append(f.promptOrder, "received "+promptText(m.Params))
			f.cancelsLeft = 1
			if promptText(m.Params) == blockUntilTwoCancelsPrompt {
				f.cancelsLeft = 2
			}
		case "session/cancel":
			if f.activeCancel != nil {
				f.cancelsLeft--
				if f.cancelsLeft == 0 {
					close(f.activeCancel)
					f.activeCancel = nil
				}
			}
		}
		f.mu.Unlock()
		if m.Method == f.holdMethod {
			// Only this goroutine signals, so a repeat cannot close
			// methodHeld twice.
			if held {
				f.t.Errorf("fake agent: repeated held request %q", m.Method)
			} else {
				held = true
				close(f.methodHeld)
			}
			continue
		}
		go f.handle(m, promptCancel)
	}
}

func (f *fakeAgent) configOptions() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	options := []map[string]any{
		{
			"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": f.modelValue,
			"options": []map[string]any{
				{"group": "main", "name": "Main", "options": []map[string]any{{"value": "sonnet", "name": "Sonnet"}, {"value": "opus", "name": "Opus"}}},
			},
		},
		{"id": "fast", "name": "Fast", "category": "speed", "type": "boolean", "currentValue": f.fast},
	}
	switch {
	case f.booleanMode:
		options = append(options, booleanModeOption(f.modeOption == "true"))
	case f.modeOption != "":
		options = append(options, modeOptionWith(f.modeOption, f.modeValues...))
	}
	return options
}

func modeOption(current string) map[string]any { return modeOptionWith(current) }

// modeOptionWith returns the MODE select option with the given values, or
// quiet and quick when there are none.
func modeOptionWith(current string, values ...string) map[string]any {
	if len(values) == 0 {
		values = []string{"quiet", "quick"}
	}
	var choices []map[string]any
	for _, value := range values {
		choices = append(choices, map[string]any{"value": value, "name": strings.ToUpper(value[:1]) + value[1:]})
	}
	return map[string]any{
		"id": "mode", "name": "Mode", "category": "mode", "type": "select", "currentValue": current,
		"options": choices,
	}
}

func booleanModeOption(current bool) map[string]any {
	return map[string]any{"id": "mode", "name": "Mode", "category": "mode", "type": "boolean", "currentValue": current}
}

func (f *fakeAgent) modeState() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var available []map[string]any
	for _, id := range f.modes {
		available = append(available, map[string]any{"id": id, "name": strings.ToUpper(id[:1]) + id[1:]})
	}
	return map[string]any{"currentModeId": f.currentMode, "availableModes": available}
}

func (f *fakeAgent) handle(m rpc, promptCancel chan struct{}) {
	if f.exitOnMethod != "" && m.Method == f.exitOnMethod {
		f.exit(9, "")
		return
	}
	switch m.Method {
	case "initialize":
		var resume any = map[string]any{}
		if f.resumeCapability != nil {
			resume = f.resumeCapability
		}
		f.reply(m.ID, map[string]any{
			"protocolVersion": 1,
			"agentCapabilities": map[string]any{
				"loadSession":         true,
				"sessionCapabilities": map[string]any{"resume": resume},
			},
			"authMethods": []map[string]any{{"id": "api-key", "name": "API key"}},
			"agentInfo":   map[string]any{"name": "fake-agent", "version": "9.9.9"},
		})
	case "authenticate":
		var params struct {
			MethodID string `json:"methodId"`
		}
		_ = json.Unmarshal(m.Params, &params)
		f.mu.Lock()
		f.authMethodIDs = append(f.authMethodIDs, params.MethodID)
		f.mu.Unlock()
		f.reply(m.ID, map[string]any{})
	case "session/new":
		if f.onSessionNew != nil {
			f.onSessionNew()
		}
		if f.sessionNewError != "" {
			f.replyError(m.ID, -32000, f.sessionNewError)
			return
		}
		result := map[string]any{"sessionId": "fake-session", "configOptions": f.configOptions()}
		if f.sessionConfigOptions != nil {
			result["configOptions"] = f.sessionConfigOptions
		}
		if !f.withoutModes {
			result["modes"] = f.modeState()
		}
		if f.sessionModes != nil {
			result["modes"] = f.sessionModes
		}
		f.reply(m.ID, result)
		if f.afterSessionNew != nil {
			f.afterSessionNew()
		}
	case "session/set_mode":
		var params struct {
			ModeID string `json:"modeId"`
		}
		_ = json.Unmarshal(m.Params, &params)
		f.mu.Lock()
		f.setModes = append(f.setModes, params.ModeID)
		incomplete := f.incompleteReplyMode == params.ModeID
		known := slices.Contains(f.modes, params.ModeID) && !slices.Contains(f.rejectModes, params.ModeID)
		fallback := f.fallbackModes[params.ModeID]
		if known && !incomplete {
			f.currentMode = params.ModeID
			if fallback != "" {
				f.currentMode = fallback
			}
		}
		f.mu.Unlock()
		if incomplete {
			f.send(map[string]any{"jsonrpc": "2.0", "id": m.ID})
			return
		}
		if !known {
			f.replyError(m.ID, -32602, "unknown mode")
			return
		}
		if fallback != "" {
			f.update(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": fallback})
		}
		f.reply(m.ID, map[string]any{})
	case "session/set_config_option":
		var params map[string]any
		_ = json.Unmarshal(m.Params, &params)
		f.mu.Lock()
		f.setOptions = append(f.setOptions, params)
		if f.configReply != nil {
			f.mu.Unlock()
			f.configReply(m.ID, params)
			return
		}
		ok := true
		switch params["configId"] {
		case "model":
			value, _ := params["value"].(string)
			if value != "sonnet" && value != "opus" {
				ok = false
			} else {
				f.modelValue = value
			}
		case "fast":
			value, isBool := params["value"].(bool)
			ok = isBool && params["type"] == "boolean"
			// Like the model branch, store only a validated value so a
			// rejected request leaves the visible speed unchanged.
			if ok {
				f.fast = value
			}
		default:
			ok = false
		}
		f.mu.Unlock()
		if !ok {
			f.replyError(m.ID, -32602, "invalid value")
			return
		}
		f.reply(m.ID, map[string]any{"configOptions": f.configOptions()})
	case "session/cancel":
		// Handled in the scan loop.
	case "session/prompt":
		text, err := firstPromptText(m.Params)
		if err != nil {
			f.replyError(m.ID, -32602, "fake agent: "+err.Error())
			return
		}
		f.prompt(m.ID, text, promptCancel)
	default:
		f.replyError(m.ID, -32601, "method not found")
	}
}

// promptText returns the first text block of session/prompt params, or an empty
// string when the params have none.
func promptText(raw json.RawMessage) string {
	text, _ := firstPromptText(raw)
	return text
}

// firstPromptText returns the first text block of session/prompt params. It
// reports params that do not decode and a prompt with no block.
func firstPromptText(raw json.RawMessage) (string, error) {
	var params struct {
		Prompt []struct {
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return "", fmt.Errorf("malformed session/prompt params: %w", err)
	}
	if len(params.Prompt) == 0 {
		return "", errors.New("session/prompt has no prompt block")
	}
	return params.Prompt[0].Text, nil
}

func (f *fakeAgent) prompt(id json.RawMessage, text string, cancelled <-chan struct{}) {
	switch text {
	case "null result":
		f.reply(id, nil)
	case "missing stop reason":
		f.reply(id, map[string]any{})
	case "null stop reason":
		f.reply(id, map[string]any{"stopReason": nil})
	case "empty stop reason":
		f.reply(id, map[string]any{"stopReason": ""})
	case "reply without outcome":
		f.send(map[string]any{"jsonrpc": "2.0", "id": id})
	case "error reply":
		f.replyError(id, -32603, "prompt failed")
	case "valid stop reason":
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "all-updates":
		f.update(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "replayed"}})
		f.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "hello"}})
		f.update(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "resource_link", "uri": "file:///w/a.go", "name": "a.go", "size": 12}})
		f.update(map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call-1", "title": "Edit a.go", "kind": "edit", "status": "pending",
			"content": []map[string]any{
				{"type": "diff", "path": "/w/a.go", "oldText": "a", "newText": "b"},
				{"type": "diff", "path": "/w/new.go", "newText": "c"},
				{"type": "terminal", "terminalId": "term-1"},
				{"type": "content", "content": map[string]any{"type": "image", "data": "AAAA", "mimeType": "image/png"}},
			},
			"locations": []map[string]any{{"path": "/w/a.go", "line": 3}},
			"rawInput":  map[string]any{"file": "a.go"},
		})
		f.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call-1", "status": "completed", "rawOutput": map[string]any{"ok": true}, "title": nil})
		f.update(map[string]any{"sessionUpdate": "plan", "entries": []map[string]any{{"content": "Step", "priority": "high", "status": "in_progress"}}})
		f.update(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "plan"})
		f.update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": f.configOptions()})
		f.update(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []map[string]any{{"name": "review", "description": "Review"}}})
		f.update(map[string]any{"sessionUpdate": "tool_call", "title": "no id"})
		f.sendRaw("this is not JSON")
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "bad-utf8":
		// Each update carries a raw 0xff byte inside a JSON string, which
		// encoding/json accepts but the event log encoder rejects.
		for _, update := range []string{
			"{\"sessionUpdate\":\"tool_call\",\"toolCallId\":\"c1\",\"title\":\"t\",\"rawOutput\":{\"out\":\"a\xffb\"}}",
			"{\"sessionUpdate\":\"tool_call_update\",\"toolCallId\":\"c1\",\"rawInput\":\"x\xffy\"}",
			"{\"sessionUpdate\":\"agent_thought_chunk\",\"content\":{\"type\":\"image\",\"data\":\"a\xffb\"}}",
			"{\"sessionUpdate\":\"brand_new\",\"detail\":\"a\xffb\"}",
		} {
			f.sendRaw(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"fake-session","update":` + update + `}}`)
		}
		f.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "after"}})
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "oversize output":
		// An ACP message below the 64 MiB ACP limit whose encoded event line
		// is above the 4 MiB event line limit: a tool output, an agent
		// message of multibyte text, and a raw JSON text that holds a control
		// character per byte (JSON escapes it to six bytes).
		f.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "big-1", "title": "Run", "rawInput": map[string]any{"cmd": "cat big"}})
		f.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "big-1", "status": "completed",
			"rawOutput": map[string]any{"out": strings.Repeat("a", 3<<20)},
			"content":   []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": strings.Repeat("b", 2<<20)}}},
		})
		f.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": strings.Repeat("\u00e9", 2<<20+100_000)}})
		f.update(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": strings.Repeat("\x01", 800_000)}})
		f.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "after"}})
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "oversize unboundable event":
		// Many small entries: no string is large, so no size cap helps.
		entries := make([]map[string]any, 50_000)
		for i := range entries {
			entries[i] = map[string]any{"content": "x", "priority": "high", "status": "pending"}
		}
		f.update(map[string]any{"sessionUpdate": "plan", "entries": entries})
		f.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "after"}})
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "malformed permission requests":
		validToolCall := map[string]any{"toolCallId": "call-3", "title": "Run ls", "kind": "execute"}
		validOptions := []map[string]any{{"optionId": "once", "name": "Once", "kind": "allow_once"}}
		for _, params := range []any{
			nil,
			map[string]any{},
			map[string]any{"sessionId": "fake-session", "options": validOptions},
			map[string]any{"sessionId": "fake-session", "toolCall": nil, "options": validOptions},
			map[string]any{"sessionId": "fake-session", "toolCall": map[string]any{"title": "no id"}, "options": validOptions},
			map[string]any{"sessionId": "fake-session", "toolCall": validToolCall},
			map[string]any{"sessionId": "fake-session", "toolCall": validToolCall, "options": nil},
			map[string]any{"sessionId": "fake-session", "toolCall": validToolCall, "options": []map[string]any{}},
		} {
			f.request("session/request_permission", params)
		}
		result := f.request("session/request_permission", map[string]any{
			"sessionId": "fake-session", "toolCall": validToolCall, "options": validOptions,
		})
		var answer map[string]any
		_ = json.Unmarshal(result, &answer)
		f.mu.Lock()
		f.permissions = append(f.permissions, answer)
		f.mu.Unlock()
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	case "permission", "close stdin":
		if text == "close stdin" {
			select {
			case <-f.release:
				f.fromClient.Close()
			case <-f.exited:
				return
			}
		}
		result := f.request("session/request_permission", map[string]any{
			"sessionId": "fake-session",
			"toolCall":  map[string]any{"toolCallId": "call-2", "title": "Run ls", "kind": "execute"},
			"options": []map[string]any{
				{"optionId": "reject", "name": "Reject", "kind": "reject_once"},
				{"optionId": "always", "name": "Always", "kind": "allow_always"},
				{"optionId": "once", "name": "Once", "kind": "allow_once"},
			},
		})
		var answer map[string]any
		_ = json.Unmarshal(result, &answer)
		f.mu.Lock()
		f.permissions = append(f.permissions, answer)
		f.mu.Unlock()
		reason := "end_turn"
		if outcome, _ := answer["outcome"].(map[string]any); outcome["outcome"] == "cancelled" {
			reason = "cancelled"
		}
		f.reply(id, map[string]any{"stopReason": reason})
	case "oversize permission":
		// A permission request whose tool call has so many small content
		// blocks that no string cap makes its event line fit.
		blocks := make([]map[string]any, 200_000)
		for i := range blocks {
			blocks[i] = map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "x"}}
		}
		result := f.request("session/request_permission", map[string]any{
			"sessionId": "fake-session",
			"toolCall":  map[string]any{"toolCallId": "call-big", "title": "Run ls", "kind": "execute", "content": blocks},
			"options":   []map[string]any{{"optionId": "once", "name": "Once", "kind": "allow_once"}},
		})
		var answer map[string]any
		_ = json.Unmarshal(result, &answer)
		f.mu.Lock()
		f.permissions = append(f.permissions, answer)
		f.mu.Unlock()
		reason := "end_turn"
		if outcome, _ := answer["outcome"].(map[string]any); outcome["outcome"] == "cancelled" {
			reason = "cancelled"
		}
		f.reply(id, map[string]any{"stopReason": reason})
	case "block", blockUntilTwoCancelsPrompt:
		select {
		case <-cancelled:
			f.reply(id, map[string]any{"stopReason": "cancelled"})
		case <-f.exited:
		}
	case "wait":
		select {
		case <-f.release:
			// Recorded before the reply, so a prompt that the client sends
			// after it reads the reply is always recorded later.
			f.mu.Lock()
			f.promptOrder = append(f.promptOrder, "completed wait")
			f.mu.Unlock()
			f.reply(id, map[string]any{"stopReason": "end_turn"})
		case <-f.exited:
		}
	case "close stdout":
		select {
		case <-f.release:
			f.toClient.Close()
		case <-f.exited:
		}
	case "exit":
		f.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "final update"}})
		if f.beforeExit != nil {
			f.beforeExit()
		}
		f.exit(7, "")
	case "exit access violation":
		f.exit(windowsAccessViolationExitCode, "")
	default:
		f.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "echo: " + text}})
		f.reply(id, map[string]any{"stopReason": "end_turn"})
	}
}

func (f *fakeAgent) snapshot() (methods, authIDs, setModes []string, setOptions, permissions []map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.methods), slices.Clone(f.authMethodIDs), slices.Clone(f.setModes), slices.Clone(f.setOptions), slices.Clone(f.permissions)
}

func (f *fakeAgent) promptOrderSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.promptOrder)
}

func (f *fakeAgent) requestErrors() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requestErrorCodes)
}

// errorRecorder collects the assertions of a fake agent so that a test can
// inspect them without failing.
type errorRecorder struct {
	testing.TB
	errors chan string
}

func (r errorRecorder) Errorf(format string, args ...any) {
	r.errors <- fmt.Sprintf(format, args...)
}

func TestFakeAgentReportsRepeatedHeldRequest(t *testing.T) {
	t.Parallel()

	recorder := errorRecorder{TB: t, errors: make(chan string, 2)}
	f := newFakeAgent(recorder)
	f.holdMethod = "initialize"
	f.methodHeld = make(chan struct{})
	send := func(id int, method string) {
		t.Helper()
		if _, err := fmt.Fprintf(f.Stdin(), `{"jsonrpc":"2.0","id":%d,"method":%q}`+"\n", id, method); err != nil {
			t.Fatal(err)
		}
	}
	send(1, "initialize")
	select {
	case <-f.methodHeld:
	case <-time.After(5 * time.Second):
		t.Fatal("the held request did not signal")
	}
	if len(recorder.errors) != 0 {
		t.Fatalf("a single held request reported %q", <-recorder.errors)
	}
	send(2, "initialize")
	// The first reply on the wire belongs to the request that is not held.
	send(3, "authenticate")
	lines := bufio.NewScanner(f.Stdout())
	if !lines.Scan() {
		t.Fatalf("no reply: %v", lines.Err())
	}
	var reply rpc
	if err := json.Unmarshal(lines.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if string(reply.ID) != "3" {
		t.Fatalf("first reply answers request %s, want 3", reply.ID)
	}
	select {
	case got := <-recorder.errors:
		if want := `fake agent: repeated held request "initialize"`; got != want {
			t.Fatalf("assertion %q, want %q", got, want)
		}
	default:
		t.Fatal("the repeated held request reported no assertion")
	}
}

func (f *fakeAgent) waitCancelled(t *testing.T) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		methods, _, _, _, _ := f.snapshot()
		if slices.Contains(methods, "session/cancel") {
			return
		}
		select {
		case <-deadline:
			t.Fatal("the agent received no session/cancel")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestFakeAgentRejectsPromptWithoutFirstBlock(t *testing.T) {
	t.Parallel()
	f := newFakeAgent(t)
	// A reply that never arrives ends the fake process, which fails the read.
	watchdog := time.AfterFunc(5*time.Second, func() { f.exit(-1, "terminated") })
	defer watchdog.Stop()

	replies := bufio.NewScanner(f.Stdout())
	send := func(request string) {
		t.Helper()
		if _, err := io.WriteString(f.Stdin(), request+"\n"); err != nil {
			t.Fatalf("write request: %v", err)
		}
	}
	receive := func() rpc {
		t.Helper()
		if !replies.Scan() {
			t.Fatalf("no reply from the fake agent: %v", replies.Err())
		}
		var m rpc
		if err := json.Unmarshal(replies.Bytes(), &m); err != nil {
			t.Fatalf("decode reply %q: %v", replies.Text(), err)
		}
		return m
	}

	for _, tc := range []struct {
		params, message string
	}{
		{``, "malformed session/prompt params"},
		{`,"params":"not an object"`, "malformed session/prompt params"},
		{`,"params":{"prompt":"not a list"}`, "malformed session/prompt params"},
		{`,"params":{}`, "session/prompt has no prompt block"},
		{`,"params":{"prompt":[]}`, "session/prompt has no prompt block"},
	} {
		send(`{"jsonrpc":"2.0","id":1,"method":"session/prompt"` + tc.params + `}`)
		var rpcErr struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		reply := receive()
		if err := json.Unmarshal(reply.Error, &rpcErr); err != nil {
			t.Fatalf("params %q: reply has no error: %v", tc.params, err)
		}
		if rpcErr.Code != -32602 || !strings.Contains(rpcErr.Message, tc.message) {
			t.Errorf("params %q: error = %d %q, want -32602 containing %q", tc.params, rpcErr.Code, rpcErr.Message, tc.message)
		}
	}

	send(`{"jsonrpc":"2.0","id":2,"method":"session/prompt","params":{"prompt":[{"type":"text","text":"hi"}]}}`)
	if update := receive(); update.Method != "session/update" || !strings.Contains(string(update.Params), "echo: hi") {
		t.Errorf("update = %q %s, want the echo of the prompt", update.Method, update.Params)
	}
	if reply := receive(); !strings.Contains(string(reply.Result), `"end_turn"`) {
		t.Errorf("result = %s, error = %s, want the end_turn stop reason", reply.Result, reply.Error)
	}
}
