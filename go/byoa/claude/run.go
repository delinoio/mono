// SPDX-License-Identifier: Apache-2.0

package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/delinoio/mono/go/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"google.golang.org/protobuf/proto"
)

// run converts the messages of one process. Only the read loop uses its
// fields, except withdraw.
type run struct {
	process  *agent.Process
	sink     agent.Sink
	resumed  bool
	finished chan runResult

	started   bool
	messageID string
	// streamed has the message IDs whose text arrived in parts.
	streamed map[string]struct{}
	calls    map[string]*byoav1.ToolCall
	// limitReset is the reset time of a rejected usage limit.
	limitReached bool
	limitReset   time.Time
	// failure is the error of the last model request.
	failure string

	mu       sync.Mutex
	withdraw map[string]func()
}

type runResult struct {
	outcome byoav1.RunOutcome
	err     error
}

func newRun(process *agent.Process, sink agent.Sink, resumed bool) *run {
	return &run{
		process: process, sink: sink, resumed: resumed, finished: make(chan runResult, 1),
		streamed: map[string]struct{}{}, calls: map[string]*byoav1.ToolCall{}, withdraw: map[string]func(){},
	}
}

func (r *run) write(value any) error { return r.process.WriteJSON(value) }

func (r *run) read() {
	for {
		line, err := r.process.ReadLine()
		if err != nil {
			r.finish(0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "claude ended without a result"))
			return
		}
		var message message
		if json.Unmarshal(line, &message) != nil {
			continue
		}
		r.message(message)
	}
}

func (r *run) finish(outcome byoav1.RunOutcome, err error) {
	select {
	case r.finished <- runResult{outcome: outcome, err: err}:
	default:
	}
}

// message has the fields of all message types that the driver reads.
type message struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	// Parent is the tool call of the subagent that sent the message.
	Parent string `json:"parent_tool_use_id"`

	SessionID string `json:"session_id"`
	Model     string `json:"model"`

	Event   json.RawMessage `json:"event"`
	Message struct {
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Error         json.RawMessage `json:"error"`
	ToolUseResult json.RawMessage `json:"tool_use_result"`

	RequestID string `json:"request_id"`
	Request   struct {
		Subtype                 string            `json:"subtype"`
		ToolName                string            `json:"tool_name"`
		Input                   json.RawMessage   `json:"input"`
		ToolUseID               string            `json:"tool_use_id"`
		Reason                  string            `json:"decision_reason"`
		Suggestions             []json.RawMessage `json:"permission_suggestions"`
		SuppressAlwaysAllowRule bool              `json:"suppress_always_allow_rule"`
	} `json:"request"`

	RateLimit struct {
		Status   string  `json:"status"`
		ResetsAt float64 `json:"resetsAt"`
	} `json:"rate_limit_info"`

	IsError        bool   `json:"is_error"`
	StopReason     string `json:"stop_reason"`
	StartupFailure string `json:"startup_failure_reason"`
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

func (r *run) message(m message) {
	switch m.Type {
	case "system":
		if m.Subtype == "init" && !r.started {
			r.started = true
			r.sink.Started(m.SessionID, m.Model)
		}
	case "stream_event":
		// The text of a subagent is not part of the answer.
		if m.Parent == "" {
			r.stream(m.Event)
		}
	case "assistant":
		if m.Parent == "" {
			r.assistant(m)
		}
	case "user":
		if m.Parent == "" {
			r.toolResults(m)
		}
	case "rate_limit_event":
		r.limitReached = m.RateLimit.Status == "rejected"
		if r.limitReached && m.RateLimit.ResetsAt > 0 {
			r.limitReset = time.Unix(int64(m.RateLimit.ResetsAt), 0)
		}
	case "control_request":
		r.control(m)
	case "control_cancel_request":
		r.mu.Lock()
		withdraw := r.withdraw[m.RequestID]
		delete(r.withdraw, m.RequestID)
		r.mu.Unlock()
		if withdraw != nil {
			withdraw()
		}
	case "result":
		r.finish(r.result(m))
	}
}

func (r *run) stream(raw json.RawMessage) {
	var event struct {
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
	if json.Unmarshal(raw, &event) != nil {
		return
	}
	switch event.Type {
	case "message_start":
		r.messageID = event.Message.ID
	case "content_block_delta":
		textID := r.messageID + "#" + strconv.Itoa(event.Index)
		switch {
		case event.Delta.Type == "text_delta" && event.Delta.Text != "":
			r.streamed[r.messageID] = struct{}{}
			r.sink.Message(textID, event.Delta.Text)
		case event.Delta.Type == "thinking_delta" && event.Delta.Thinking != "":
			r.streamed[r.messageID] = struct{}{}
			r.sink.Reasoning(textID, event.Delta.Thinking)
		}
	}
}

func (r *run) assistant(m message) {
	var failure string
	if json.Unmarshal(m.Error, &failure) == nil && failure != "" {
		// The text of this message is the error, which the result reports.
		r.failure = failure
		return
	}
	r.failure = ""
	_, streamed := r.streamed[m.Message.ID]
	for i, block := range blocks(m.Message.Content) {
		textID := m.Message.ID + "#full" + strconv.Itoa(i)
		switch block.Type {
		case "text":
			if !streamed {
				r.sink.Message(textID, block.Text)
			}
		case "thinking":
			if !streamed {
				r.sink.Reasoning(textID, block.Thinking)
			}
		case "tool_use":
			call := toolCall(block.ID, block.Name, block.Input)
			call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS
			r.calls[block.ID] = call
			r.sink.ToolCall(call)
		}
	}
}

func (r *run) toolResults(m message) {
	for _, block := range blocks(m.Message.Content) {
		known := r.calls[block.ToolUseID]
		if block.Type != "tool_result" || known == nil {
			continue
		}
		call := proto.Clone(known).(*byoav1.ToolCall)
		call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED
		if block.IsError {
			call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_FAILED
		}
		var text string
		if json.Unmarshal(block.Content, &text) != nil {
			var texts []string
			for _, part := range blocks(block.Content) {
				if part.Type == "text" {
					texts = append(texts, part.Text)
				}
			}
			text = strings.Join(texts, "\n")
		}
		if call.GetKind() == byoav1.ToolKind_TOOL_KIND_EDIT && !block.IsError {
			// The result has the line numbers that the input does not have.
			if diff := patchDiff(m.ToolUseResult); diff != "" && len(call.GetDiffs()) == 1 {
				call.Diffs[0].UnifiedDiff = diff
			}
		} else {
			call.Output = text
		}
		r.calls[block.ToolUseID] = call
		r.sink.ToolCall(call)
	}
}

func blocks(raw json.RawMessage) []contentBlock {
	var result []contentBlock
	if json.Unmarshal(raw, &result) != nil {
		return nil
	}
	return result
}

func patchDiff(raw json.RawMessage) string {
	var result struct {
		Patch []struct {
			OldStart int      `json:"oldStart"`
			OldLines int      `json:"oldLines"`
			NewStart int      `json:"newStart"`
			NewLines int      `json:"newLines"`
			Lines    []string `json:"lines"`
		} `json:"structuredPatch"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &result) != nil {
		return ""
	}
	var diff strings.Builder
	for _, hunk := range result.Patch {
		fmt.Fprintf(&diff, "@@ -%d,%d +%d,%d @@\n", hunk.OldStart, hunk.OldLines, hunk.NewStart, hunk.NewLines)
		for _, line := range hunk.Lines {
			diff.WriteString(line + "\n")
		}
	}
	return diff.String()
}

// toolCall describes a built-in tool from its input.
func toolCall(id, name string, raw json.RawMessage) *byoav1.ToolCall {
	var input struct {
		Command     string `json:"command"`
		FilePath    string `json:"file_path"`
		Notebook    string `json:"notebook_path"`
		Path        string `json:"path"`
		Pattern     string `json:"pattern"`
		URL         string `json:"url"`
		Query       string `json:"query"`
		OldString   string `json:"old_string"`
		NewString   string `json:"new_string"`
		Content     string `json:"content"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(raw, &input)
	call := &byoav1.ToolCall{ToolCallId: id, Title: name, Kind: byoav1.ToolKind_TOOL_KIND_OTHER}
	path := input.FilePath
	if path == "" {
		path = input.Notebook
	}
	switch name {
	case "Bash", "PowerShell":
		call.Kind = byoav1.ToolKind_TOOL_KIND_EXECUTE
		call.Title, call.Command = input.Command, input.Command
	case "Read":
		call.Kind = byoav1.ToolKind_TOOL_KIND_READ
		call.Title = path
	case "Edit", "Write", "NotebookEdit":
		call.Kind = byoav1.ToolKind_TOOL_KIND_EDIT
		call.Title = path
		diff := agent.ReplacedTextDiff(input.OldString, input.NewString)
		if name == "Write" {
			// The input does not say whether the file exists.
			diff = agent.AddedFileDiff(input.Content)
		}
		if diff != "" {
			call.Diffs = []*byoav1.FileDiff{{Path: path, UnifiedDiff: diff}}
		}
	case "Glob", "Grep":
		call.Kind = byoav1.ToolKind_TOOL_KIND_SEARCH
		call.Title, path = input.Pattern, input.Path
	case "WebFetch":
		call.Kind = byoav1.ToolKind_TOOL_KIND_FETCH
		call.Title = input.URL
	case "WebSearch":
		call.Kind = byoav1.ToolKind_TOOL_KIND_FETCH
		call.Title = input.Query
	case "Task", "Agent":
		call.Title = input.Description
	}
	if call.GetTitle() == "" {
		call.Title = name
	}
	if path != "" {
		call.Paths = []string{path}
	}
	return call
}

// permissionToolCall describes inputs that the user needs before approving an action.
func permissionToolCall(id, name string, raw json.RawMessage, reason string) (*byoav1.ToolCall, string) {
	call := toolCall(id, name, raw)
	call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_PENDING
	var details []string
	switch name {
	case "NotebookEdit":
		var input struct {
			NewSource string `json:"new_source"`
			EditMode  string `json:"edit_mode"`
			CellID    string `json:"cell_id"`
		}
		_ = json.Unmarshal(raw, &input)
		if diff := agent.AddedFileDiff(input.NewSource); diff != "" {
			call.Diffs = []*byoav1.FileDiff{{Path: call.GetTitle(), UnifiedDiff: diff}}
		}
		if input.EditMode != "" {
			details = append(details, fmt.Sprintf("Notebook edit mode: %q.", input.EditMode))
		}
		if input.CellID != "" {
			details = append(details, fmt.Sprintf("Cell ID: %q.", input.CellID))
		}
	case "Edit":
		var input struct {
			ReplaceAll bool `json:"replace_all"`
		}
		_ = json.Unmarshal(raw, &input)
		if input.ReplaceAll {
			details = append(details, "Replaces all occurrences.")
		}
	case "Bash", "PowerShell", "Read", "Write", "Glob", "Grep", "WebFetch", "WebSearch", "Task", "Agent":
	default:
		var compact bytes.Buffer
		if json.Compact(&compact, raw) == nil {
			call.Title = name + " " + compact.String()
		}
	}
	if reason != "" {
		details = append(details, reason)
	}
	return call, strings.Join(details, " ")
}

const (
	optionAllow  = "allow"
	optionAlways = "always"
	optionReject = "reject"
)

// control answers a request of Claude Code or forwards it to the user.
func (r *run) control(m message) {
	if m.Request.Subtype != "can_use_tool" {
		_ = r.write(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "error", "request_id": m.RequestID, "error": "byoa does not support this request",
		}})
		return
	}
	call, reason := permissionToolCall(m.Request.ToolUseID, m.Request.ToolName, m.Request.Input, m.Request.Reason)
	request := &byoav1.PermissionRequest{ToolCall: call, Reason: reason, Options: []*byoav1.PermissionOption{
		{OptionId: optionAllow, Label: "Allow once", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE},
	}}
	var updates []map[string]any
	if !m.Request.SuppressAlwaysAllowRule {
		var label string
		updates, label = runUpdates(m.Request.Suggestions)
		if len(updates) > 0 {
			request.Options = append(request.Options, &byoav1.PermissionOption{
				OptionId: optionAlways, Label: label, Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS,
			})
		}
	}
	request.Options = append(request.Options, &byoav1.PermissionOption{
		OptionId: optionReject, Label: "Reject", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE,
	})
	withdraw := r.sink.Permission(request, func(optionID string) {
		r.mu.Lock()
		delete(r.withdraw, m.RequestID)
		r.mu.Unlock()
		// Older versions need updatedInput also when the input did not change.
		decision := map[string]any{"behavior": "allow", "updatedInput": m.Request.Input}
		switch optionID {
		case optionAllow:
		case optionAlways:
			decision["updatedPermissions"] = updates
		case optionReject:
			decision = map[string]any{"behavior": "deny", "message": "The user rejected this action."}
		default:
			decision = map[string]any{"behavior": "deny", "message": "The user stopped the run.", "interrupt": true}
		}
		_ = r.write(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "success", "request_id": m.RequestID, "response": decision,
		}})
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	r.withdraw[m.RequestID] = withdraw
}

// runUpdates returns the suggested permission rules for the rest of the run
// and their label. The suggestions can name the settings files of the user.
// BYOA keeps them in the process, so that an application never changes these
// files.
func runUpdates(suggestions []json.RawMessage) ([]map[string]any, string) {
	var updates []map[string]any
	var grants []string
	for _, raw := range suggestions {
		var suggestion map[string]any
		if json.Unmarshal(raw, &suggestion) != nil {
			continue
		}
		switch suggestion["type"] {
		case "addRules":
			if suggestion["behavior"] != "allow" {
				continue
			}
			rules, ok := suggestion["rules"].([]any)
			if !ok {
				return nil, ""
			}
			for _, rule := range rules {
				description := describeRule(rule)
				if description == "" {
					return nil, ""
				}
				grants = append(grants, description)
			}
		case "addDirectories":
			directories, ok := suggestion["directories"].([]any)
			if !ok {
				return nil, ""
			}
			for _, entry := range directories {
				directory, _ := entry.(string)
				if directory == "" {
					return nil, ""
				}
				grants = append(grants, "access to directory "+strconv.Quote(directory))
			}
		case "setMode":
			// A command suggests a rule and the edit mode. Take the mode only
			// when it is the only suggestion, which is the case for an edit.
			if suggestion["mode"] != "acceptEdits" || len(suggestions) != 1 {
				continue
			}
			suggestion["destination"] = "session"
			return []map[string]any{suggestion}, "Allow all edits in this run"
		default:
			continue
		}
		suggestion["destination"] = "session"
		updates = append(updates, suggestion)
	}
	if len(grants) == 0 {
		return nil, ""
	}
	label := "Always allow " + strings.Join(grants, "; ") + " in this run"
	if len(label) > agent.MaximumPermissionOptionLabel {
		return nil, ""
	}
	return updates, label
}

func describeRule(value any) string {
	rule, _ := value.(map[string]any)
	tool, _ := rule["toolName"].(string)
	if tool == "" {
		return ""
	}
	content, exists := rule["ruleContent"]
	if !exists || content == "" {
		return "all " + tool + " actions"
	}
	pattern, ok := content.(string)
	if !ok {
		return ""
	}
	return tool + "(" + strconv.Quote(pattern) + ")"
}

func (r *run) result(m message) (byoav1.RunOutcome, error) {
	// An older version gives no reason. Another reason, such as an invalid
	// settings file, does not mean that the session is missing.
	if m.StartupFailure == "resume_target_not_found" || m.StartupFailure == "" && r.resumed && !r.started {
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_NOT_FOUND, "claude cannot open the session in this directory")
	}
	if m.StopReason == "refusal" {
		return byoav1.RunOutcome_RUN_OUTCOME_REFUSED, nil
	}
	switch m.Subtype {
	case "error_max_turns", "error_max_budget_usd":
		return byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED, nil
	}
	if !m.IsError && m.Subtype == "success" {
		return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
	}
	switch r.failure {
	case "authentication_failed", "oauth_org_not_allowed", "verification_required":
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_LOGIN_REQUIRED, "claude needs a login")
	case "billing_error":
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED, "claude reached a usage limit")
	case "model_not_found":
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "claude does not have this model")
	case "max_output_tokens":
		return byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED, nil
	}
	if r.limitReached {
		return 0, &agent.Error{
			Code: byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED, Message: "claude reached a usage limit", RetryTime: r.limitReset,
		}
	}
	return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "claude could not complete the turn")
}
