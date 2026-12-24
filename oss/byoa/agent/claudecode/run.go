// SPDX-License-Identifier: Apache-2.0

package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/oss/byoa/agent"
	"github.com/delinoio/mono/oss/byoa/internal/process"
	"github.com/delinoio/mono/oss/byoa/internal/rpc"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// arguments returns the command line of a run.
func arguments(request agent.RunRequest) []string {
	args := []string{
		"--print",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		// The mode in the settings of the user can approve every action.
		"--permission-mode", "default",
		"--permission-prompt-tool", "stdio",
		// With --print, Claude Code shows no trust dialog. The settings of the
		// project could then allow actions and run hooks before the user trusts
		// the directory, so the run uses only the settings of the user.
		"--setting-sources", "user",
	}
	if request.Model != "" {
		args = append(args, "--model", request.Model)
	}
	if request.SessionID != "" {
		args = append(args, "--resume", request.SessionID)
	}
	return args
}

// turn is one run with its process.
type turn struct {
	ctx  context.Context
	sink agent.Sink

	writeMu sync.Mutex
	stdin   io.Writer

	started  bool
	streamed map[string]bool
	// message is the ID of the message that the stream events belong to.
	message string
	// failure is the error kind of the last message.
	failure string
	resetAt time.Time

	mu          sync.Mutex
	closed      bool
	calls       map[string]*byoav1.ToolCall
	open        map[string]context.CancelFunc
	permissions sync.WaitGroup
}

type result struct {
	Subtype    string `json:"subtype"`
	IsError    bool   `json:"is_error"`
	StopReason string `json:"stop_reason"`
}

// Run implements agent.Driver.
func (d *Driver) Run(ctx context.Context, request agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error) {
	found, err := d.finder.FindSupported(ctx)
	if err != nil {
		return 0, err
	}
	p, err := d.start(process.Options{
		Path:   found.Path,
		Args:   arguments(request),
		Env:    environment(found.Path),
		Dir:    request.WorkingDirectory,
		Logger: d.logger.With("version", found.Version),
	})
	if err != nil {
		return 0, err
	}
	reason := process.StopFinished
	// The stop waits for the exit, so that a later run finds the complete
	// session on the disk.
	defer func() { d.stop(p, reason) }()

	runCtx, stop := context.WithCancel(ctx)
	t := &turn{
		ctx: runCtx, sink: sink, stdin: p.Stdin,
		streamed: map[string]bool{}, calls: map[string]*byoav1.ToolCall{}, open: map[string]context.CancelFunc{},
	}
	defer func() {
		stop()
		t.close()
	}()

	type end struct {
		result *result
		err    error
	}
	ended := make(chan end, 1)
	go func() {
		result, err := t.read(p.Stdout)
		ended <- end{result, err}
	}()
	// A write blocks when claude does not read, so it has its own goroutine. It
	// ends at the latest when the process stops.
	go func() {
		t.write(controlRequest("initialize", map[string]any{"subtype": "initialize"}))
		t.write(map[string]any{
			"type": "user", "session_id": "", "parent_tool_use_id": nil,
			"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": request.Prompt}}},
		})
	}()

	var got end
	select {
	case got = <-ended:
	case <-ctx.Done():
		stop()
		go t.write(controlRequest("interrupt", map[string]any{"subtype": "interrupt"}))
		timer := time.NewTimer(agent.CancelTimeout)
		defer timer.Stop()
		select {
		case <-ended:
		case <-timer.C:
			reason = process.StopCancelTimeout
		}
		return 0, ctx.Err()
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if got.err != nil {
		reason = process.StopFailed
		return 0, got.err
	}
	if got.result == nil || !t.started && got.result.IsError {
		if request.SessionID != "" && !t.started {
			return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_NOT_FOUND, "claude cannot continue the session")
		}
		if got.result == nil {
			return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "claude ended unexpectedly")
		}
	}
	return t.outcome(*got.result)
}

// outcome converts the result message.
func (t *turn) outcome(r result) (byoav1.RunOutcome, error) {
	switch r.Subtype {
	case "error_max_turns", "error_max_budget_usd":
		return byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED, nil
	}
	if !r.IsError && r.Subtype == "success" {
		switch r.StopReason {
		case "refusal":
			return byoav1.RunOutcome_RUN_OUTCOME_REFUSED, nil
		case "max_tokens":
			return byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED, nil
		}
		return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
	}
	switch t.failure {
	case "authentication_failed", "oauth_org_not_allowed", "account_on_hold", "verification_required", "cloud_credential_error":
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_LOGIN_REQUIRED, "claude needs a login")
	case "rate_limit", "billing_error":
		limit := agent.Errorf(byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED, "the usage limit is reached")
		limit.RetryTime = t.resetAt
		return 0, limit
	case "model_not_found":
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "claude does not know the model")
	case "max_output_tokens":
		return byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED, nil
	default:
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "the turn of claude failed")
	}
}

func controlRequest(id string, request map[string]any) map[string]any {
	return map[string]any{"type": "control_request", "request_id": id, "request": request}
}

func (t *turn) write(message any) {
	line, err := json.Marshal(message)
	if err != nil {
		panic(err) // the callers pass only types that always encode
	}
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	// After a failed write the process ended, and the reader reports it.
	_, _ = t.stdin.Write(append(line, '\n'))
}

// message has the fields of all messages that the driver reads.
type message struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	result

	SessionID string `json:"session_id"`
	Model     string `json:"model"`
	// Parent is set for a message of a subagent.
	Parent  *string         `json:"parent_tool_use_id"`
	Error   json.RawMessage `json:"error"`
	Message struct {
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Event     streamEvent `json:"event"`
	RateLimit struct {
		Status   string `json:"status"`
		ResetsAt int64  `json:"resetsAt"`
	} `json:"rate_limit_info"`

	RequestID string         `json:"request_id"`
	Request   controlPayload `json:"request"`
}

type streamEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message struct {
		ID string `json:"id"`
	} `json:"message"`
	Delta struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	} `json:"delta"`
}

type controlPayload struct {
	Subtype             string            `json:"subtype"`
	ToolName            string            `json:"tool_name"`
	ToolUseID           string            `json:"tool_use_id"`
	Input               json.RawMessage   `json:"input"`
	Reason              string            `json:"decision_reason"`
	Suggestions         []json.RawMessage `json:"permission_suggestions"`
	SuppressAlways      bool              `json:"suppress_always_allow_rule"`
	RequiresInteraction bool              `json:"requires_user_interaction"`
}

type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// read handles the messages until the result. It returns nil when the process
// ended without one.
func (t *turn) read(stdout io.Reader) (*result, error) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64<<10), rpc.MaxMessageSize)
	for scanner.Scan() {
		var m message
		if json.Unmarshal(scanner.Bytes(), &m) != nil {
			continue
		}
		switch m.Type {
		case "system":
			if m.Subtype == "init" && !t.started {
				if err := t.sink.Started(m.SessionID, m.Model); err != nil {
					return nil, err
				}
				t.started = true
			}
		case "stream_event":
			if m.Parent == nil {
				t.stream(m.Event)
			}
		case "assistant":
			var kind string
			if json.Unmarshal(m.Error, &kind) == nil && kind != "" {
				t.failure = kind
			}
			if m.Parent == nil {
				t.assistant(m.Message.ID, m.Message.Content)
			}
		case "user":
			if m.Parent == nil {
				t.toolResults(m.Message.Content)
			}
		case "rate_limit_event":
			if m.RateLimit.Status == "rejected" && m.RateLimit.ResetsAt > 0 {
				t.resetAt = time.Unix(m.RateLimit.ResetsAt, 0)
			}
		case "control_request":
			t.control(m.RequestID, m.Request)
		case "control_cancel_request":
			t.mu.Lock()
			closeRequest := t.open[m.RequestID]
			t.mu.Unlock()
			if closeRequest != nil {
				closeRequest()
			}
		case "result":
			end := m.result
			end.Subtype = m.Subtype
			return &end, nil
		}
	}
	return nil, nil
}

func (t *turn) stream(e streamEvent) {
	switch e.Type {
	case "message_start":
		t.message = e.Message.ID
	case "content_block_delta":
		id := blockID(t.message, e.Index)
		switch e.Delta.Type {
		case "text_delta":
			t.streamed[t.message] = true
			t.sink.Message(id, e.Delta.Text)
		case "thinking_delta":
			t.streamed[t.message] = true
			t.sink.Reasoning(id, e.Delta.Thinking)
		}
	}
}

// assistant handles a complete content block. Its text was streamed before,
// except for a message that claude itself writes, such as an API error.
func (t *turn) assistant(id string, raw json.RawMessage) {
	var blocks []contentBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return
	}
	for index, block := range blocks {
		switch block.Type {
		case "text":
			if !t.streamed[id] {
				t.sink.Message(blockID(id, index), block.Text)
			}
		case "tool_use", "server_tool_use":
			call := toolCall(block.ID, block.Name, block.Input)
			call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS
			t.report(call)
		}
	}
}

func (t *turn) toolResults(raw json.RawMessage) {
	var blocks []contentBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return
	}
	for _, block := range blocks {
		if block.Type != "tool_result" {
			continue
		}
		t.mu.Lock()
		known := t.calls[block.ToolUseID]
		t.mu.Unlock()
		if known == nil {
			continue
		}
		call := proto.CloneOf(known)
		call.Output = resultText(block.Content)
		call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED
		if block.IsError {
			call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_FAILED
		}
		t.report(call)
	}
}

func (t *turn) report(call *byoav1.ToolCall) {
	t.mu.Lock()
	t.calls[call.GetToolCallId()] = call
	t.mu.Unlock()
	t.sink.ToolCall(call)
}

const (
	optionAllow  = "allow"
	optionAlways = "allow_always"
	optionReject = "reject"
)

// control answers a request of claude. The reader calls it, so a permission
// request waits on another goroutine.
func (t *turn) control(id string, request controlPayload) {
	reply := func(response map[string]any) {
		t.write(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": id, "response": response}})
	}
	deny := func(text string) { reply(map[string]any{"behavior": "deny", "message": text}) }
	switch request.Subtype {
	case "can_use_tool":
	case "elicitation":
		t.later(func() { reply(map[string]any{"action": "decline"}) })
		return
	default:
		t.later(func() {
			t.write(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": id, "error": "byoa does not support this request"}})
		})
		return
	}
	if request.RequiresInteraction || request.ToolName == "AskUserQuestion" {
		// The tool is a question, and the protocol has no event for it.
		t.later(func() { deny("The user cannot answer questions in this application. Continue without an answer.") })
		return
	}
	ctx, cancel := context.WithCancel(t.ctx)
	t.mu.Lock()
	t.open[id] = cancel
	t.mu.Unlock()
	asked := permissionRequest(request)
	if !t.later(func() {
		defer func() {
			t.mu.Lock()
			delete(t.open, id)
			t.mu.Unlock()
			cancel()
		}()
		option, answered := t.sink.Permission(ctx, asked)
		switch {
		case answered && option == optionAllow:
			reply(map[string]any{"behavior": "allow", "updatedInput": request.Input})
		case answered && option == optionAlways:
			reply(map[string]any{"behavior": "allow", "updatedInput": request.Input, "updatedPermissions": request.Suggestions})
		default:
			deny("The user rejected this action.")
		}
	}) {
		cancel()
	}
}

// later runs fn on a goroutine that the end of the run waits for. It returns
// false after the end.
func (t *turn) later(fn func()) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.permissions.Go(fn)
	return true
}

func (t *turn) close() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.permissions.Wait()
}

func permissionRequest(request controlPayload) *byoav1.PermissionRequest {
	call := toolCall(request.ToolUseID, request.ToolName, request.Input)
	call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_PENDING
	options := []*byoav1.PermissionOption{{OptionId: optionAllow, Label: "Allow once", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE}}
	if len(request.Suggestions) > 0 && !request.SuppressAlways {
		options = append(options, &byoav1.PermissionOption{OptionId: optionAlways, Label: "Allow and do not ask again", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS})
	}
	options = append(options, &byoav1.PermissionOption{OptionId: optionReject, Label: "Reject", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE})
	return &byoav1.PermissionRequest{ToolCall: call, Reason: request.Reason, Options: options}
}
