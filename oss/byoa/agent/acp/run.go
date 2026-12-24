// SPDX-License-Identifier: Apache-2.0

package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/oss/byoa/agent"
	"github.com/delinoio/mono/oss/byoa/internal/diff"
	"github.com/delinoio/mono/oss/byoa/internal/process"
	"github.com/delinoio/mono/oss/byoa/internal/rpc"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// turn is the active run of a session.
type turn struct {
	sink agent.Sink
	ctx  context.Context

	mu          sync.Mutex
	closed      bool
	permissions sync.WaitGroup
	calls       map[string]*byoav1.ToolCall
	// textID names the text that the next chunk without a message ID belongs
	// to. A chunk of another kind or a tool call starts a new text.
	texts    int
	textKind string
	// rejected is true after the user rejected an action.
	rejected bool
}

type configOption struct {
	ID       string          `json:"id"`
	Category string          `json:"category"`
	Current  json.RawMessage `json:"currentValue"`
}

type sessionResult struct {
	SessionID     string         `json:"sessionId"`
	ConfigOptions []configOption `json:"configOptions"`
}

// Run implements agent.Driver.
func (d *Driver) Run(ctx context.Context, request agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error) {
	pool := d.ask
	if request.AutoApprove {
		pool = d.auto
	}
	lease, err := pool.Acquire(ctx, false)
	if err != nil {
		return 0, err
	}
	defer lease.Release()
	c := lease.Client

	runCtx, stop := context.WithCancel(ctx)
	t := &turn{sink: sink, ctx: runCtx, calls: map[string]*byoav1.ToolCall{}}
	session, err := d.open(ctx, c, request)
	if err != nil {
		stop()
		return 0, err
	}
	defer func() {
		c.unfollow(session.SessionID)
		stop()
		t.close()
		c.closeSession(session.SessionID)
	}()
	model, err := d.selectModel(ctx, c, session, request)
	if err != nil {
		return 0, err
	}
	if d.profile.opened != nil {
		d.profile.opened(c, session.SessionID)
	}
	if err := sink.Started(session.SessionID, model); err != nil {
		return 0, err
	}
	// Updates before the prompt, such as the history of the session, are not
	// events of this run.
	c.follow(session.SessionID, t)

	// The agent reports the end of a cancelled turn as the result of the
	// prompt, so the end of ctx does not end this call.
	prompt, abandon := context.WithCancel(context.WithoutCancel(ctx))
	defer abandon()
	var result struct {
		StopReason string `json:"stopReason"`
	}
	ended := make(chan error, 1)
	go func() {
		ended <- c.conn.Call(prompt, "session/prompt", map[string]any{
			"sessionId": session.SessionID,
			"prompt":    []any{map[string]any{"type": "text", "text": request.Prompt}},
		}, &result)
	}()
	select {
	case err = <-ended:
	case <-ctx.Done():
		stop()
		c.conn.Notify("session/cancel", map[string]any{"sessionId": session.SessionID})
		timer := time.NewTimer(agent.CancelTimeout)
		defer timer.Stop()
		select {
		case <-ended:
		case <-timer.C:
			lease.Abandon(process.StopCancelTimeout)
		}
		return 0, ctx.Err()
	}
	if err != nil {
		return 0, d.convertError(ctx, err, "failed the turn")
	}
	switch result.StopReason {
	case "end_turn":
		return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
	case "max_tokens", "max_turn_requests":
		return byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED, nil
	case "refusal":
		return byoav1.RunOutcome_RUN_OUTCOME_REFUSED, nil
	case "cancelled":
		// Some agents end the turn when the user rejects an action.
		if t.wasRejected() {
			return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
		}
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "%s cancelled the turn", d.profile.command)
	default:
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "%s ended the turn without a known reason", d.profile.command)
	}
}

// open starts or continues a session.
func (d *Driver) open(ctx context.Context, c *client, request agent.RunRequest) (sessionResult, error) {
	params := map[string]any{"cwd": request.WorkingDirectory, "mcpServers": []any{}}
	if d.profile.sessionMeta != nil {
		params["_meta"] = d.profile.sessionMeta
	}
	var result sessionResult
	if request.SessionID == "" {
		if err := c.conn.Call(ctx, "session/new", params, &result); err != nil {
			return result, d.convertError(ctx, err, "did not start a session")
		}
		if result.SessionID == "" {
			return result, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "%s started no session", d.profile.command)
		}
		return result, nil
	}
	params["sessionId"] = request.SessionID
	method := "session/load"
	if c.initialize.Capabilities.Session.Resume != nil {
		method = "session/resume"
	}
	err := c.conn.Call(ctx, method, params, &result)
	result.SessionID = request.SessionID
	var refused *rpc.Error
	if errors.As(err, &refused) && refused.Code != codeAuthRequired {
		return result, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_NOT_FOUND, "%s cannot continue the session", d.profile.command)
	}
	if err != nil {
		return result, d.convertError(ctx, err, "did not continue the session")
	}
	return result, nil
}

// selectModel sets the model of the run and returns the active model.
func (d *Driver) selectModel(ctx context.Context, c *client, session sessionResult, request agent.RunRequest) (string, error) {
	model := request.Model
	if model == "" && request.SessionID != "" {
		// A continued session keeps its model. Only Grok Build reports its
		// default model.
		model = c.initialize.Meta.ModelState.CurrentModelID
	}
	for _, option := range session.ConfigOptions {
		if option.Category != "model" && option.ID != "model" {
			continue
		}
		var current string
		_ = json.Unmarshal(option.Current, &current)
		if model == "" || model == current {
			return current, nil
		}
		err := c.conn.Call(ctx, "session/set_config_option", map[string]any{"sessionId": session.SessionID, "configId": option.ID, "value": model}, nil)
		if err == nil {
			return model, nil
		}
		var refused *rpc.Error
		if errors.As(err, &refused) && request.Model != "" {
			return "", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "%s does not know the model", d.profile.command)
		}
		return "", d.convertError(ctx, err, "did not select the model")
	}
	if request.Model != "" {
		return "", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE, "%s cannot select a model", d.profile.command)
	}
	return "", nil
}

// closeSession frees the memory of the session in the agent. The agent keeps
// the session on the disk.
func (c *client) closeSession(id string) {
	if c.initialize.Capabilities.Session.Close == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	_ = c.conn.Call(ctx, "session/close", map[string]any{"sessionId": id}, nil)
}

type block struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolContent struct {
	Type    string  `json:"type"`
	Content block   `json:"content"`
	Path    string  `json:"path"`
	OldText *string `json:"oldText"`
	NewText string  `json:"newText"`
}

// toolFields are the fields of a tool call. A field that is nil did not
// change.
type toolFields struct {
	ToolCallID string  `json:"toolCallId"`
	Title      *string `json:"title"`
	Kind       *string `json:"kind"`
	Status     *string `json:"status"`
	// Content is a list for a tool call and one block for a text chunk.
	Content   json.RawMessage `json:"content"`
	Locations []struct {
		Path string `json:"path"`
	} `json:"locations"`
	RawInput json.RawMessage `json:"rawInput"`
}

type update struct {
	toolFields
	Event     string `json:"sessionUpdate"`
	MessageID string `json:"messageId"`
}

// update handles an event of the session. The reader of the connection calls
// it, so the events are in order.
func (t *turn) update(u update) {
	switch u.Event {
	case "agent_message_chunk", "agent_thought_chunk":
		var content block
		if json.Unmarshal(u.Content, &content) != nil || content.Type != "text" || content.Text == "" {
			return
		}
		id := t.textID(u.Event, u.MessageID)
		if u.Event == "agent_message_chunk" {
			t.sink.Message(id, content.Text)
		} else {
			t.sink.Reasoning(id, content.Text)
		}
	case "tool_call", "tool_call_update":
		if u.ToolCallID == "" {
			return
		}
		t.mu.Lock()
		t.textKind = ""
		call := t.mergeLocked(u.toolFields)
		t.mu.Unlock()
		t.sink.ToolCall(call)
	}
}

func (t *turn) textID(kind, message string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if message != "" {
		// A message and its reasoning can have the same ID.
		t.textKind = ""
		return strings.TrimSuffix(strings.TrimPrefix(kind, "agent_"), "_chunk") + "-" + message
	}
	if t.textKind != kind {
		t.textKind = kind
		t.texts++
	}
	return fmt.Sprintf("text-%d", t.texts)
}

// mergeLocked applies the changed fields and returns a copy of the complete
// state.
func (t *turn) mergeLocked(fields toolFields) *byoav1.ToolCall {
	call := t.calls[fields.ToolCallID]
	if call == nil {
		call = &byoav1.ToolCall{
			ToolCallId: fields.ToolCallID,
			Kind:       byoav1.ToolKind_TOOL_KIND_OTHER,
			Status:     byoav1.ToolCallStatus_TOOL_CALL_STATUS_PENDING,
		}
		t.calls[fields.ToolCallID] = call
	}
	merge(call, fields)
	return proto.CloneOf(call)
}

func merge(call *byoav1.ToolCall, fields toolFields) {
	if fields.Title != nil {
		call.Title = *fields.Title
	}
	if fields.Kind != nil {
		call.Kind = toolKind(*fields.Kind)
	}
	if fields.Status != nil {
		call.Status = toolStatus(*fields.Status)
	}
	if len(fields.Locations) > 0 {
		call.Paths = nil
		for _, location := range fields.Locations {
			if location.Path != "" {
				call.Paths = append(call.Paths, location.Path)
			}
		}
	}
	var input struct {
		Command json.RawMessage `json:"command"`
	}
	if json.Unmarshal(fields.RawInput, &input) == nil {
		if command := commandText(input.Command); command != "" {
			call.Command = command
		}
	}
	var content []toolContent
	if json.Unmarshal(fields.Content, &content) != nil || content == nil {
		return
	}
	// A present list replaces the earlier one.
	call.Diffs = nil
	var output []string
	for _, part := range content {
		switch part.Type {
		case "content":
			if part.Content.Type == "text" {
				output = append(output, part.Content.Text)
			}
		case "diff":
			if part.OldText == nil {
				call.Diffs = append(call.Diffs, diff.Added(part.Path, part.NewText))
			} else {
				call.Diffs = append(call.Diffs, diff.Changed(part.Path, *part.OldText, part.NewText))
			}
		}
	}
	call.Output = strings.Join(output, "\n")
}

// commandText reads a command that is a text or a list of arguments.
func commandText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var arguments []string
	_ = json.Unmarshal(raw, &arguments)
	return strings.Join(arguments, " ")
}

func toolKind(kind string) byoav1.ToolKind {
	switch kind {
	case "read":
		return byoav1.ToolKind_TOOL_KIND_READ
	case "edit", "delete", "move":
		return byoav1.ToolKind_TOOL_KIND_EDIT
	case "search":
		return byoav1.ToolKind_TOOL_KIND_SEARCH
	case "execute":
		return byoav1.ToolKind_TOOL_KIND_EXECUTE
	case "fetch":
		return byoav1.ToolKind_TOOL_KIND_FETCH
	default:
		return byoav1.ToolKind_TOOL_KIND_OTHER
	}
}

func toolStatus(status string) byoav1.ToolCallStatus {
	switch status {
	case "in_progress":
		return byoav1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS
	case "completed":
		return byoav1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED
	case "failed":
		return byoav1.ToolCallStatus_TOOL_CALL_STATUS_FAILED
	default:
		return byoav1.ToolCallStatus_TOOL_CALL_STATUS_PENDING
	}
}

type permissionParams struct {
	SessionID string     `json:"sessionId"`
	ToolCall  toolFields `json:"toolCall"`
	Options   []struct {
		OptionID string `json:"optionId"`
		Name     string `json:"name"`
		Kind     string `json:"kind"`
	} `json:"options"`
}

var optionKinds = map[string]byoav1.PermissionOptionKind{
	"allow_once":    byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE,
	"allow_always":  byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS,
	"reject_once":   byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE,
	"reject_always": byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ALWAYS,
}

var cancelledOutcome = map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}

func selectedOutcome(option string) map[string]any {
	return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": option}}
}

// askPermission answers the request later. It returns false after the end of
// the run.
func (t *turn) askPermission(request *rpc.Request, params permissionParams) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	call := t.mergeLocked(params.ToolCall)
	asked := &byoav1.PermissionRequest{ToolCall: call}
	rejection := ""
	for _, option := range params.Options {
		kind, known := optionKinds[option.Kind]
		if !known {
			// The user cannot know what the option does.
			continue
		}
		if kind == byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE {
			rejection = option.OptionID
		}
		asked.Options = append(asked.Options, &byoav1.PermissionOption{OptionId: option.OptionID, Label: option.Name, Kind: kind})
	}
	t.permissions.Go(func() {
		option, answered := t.sink.Permission(t.ctx, asked)
		if !answered || isRejection(asked, option) {
			t.mu.Lock()
			t.rejected = true
			t.mu.Unlock()
		}
		switch {
		case answered:
			request.Reply(selectedOutcome(option))
		case t.ctx.Err() == nil && rejection != "":
			request.Reply(selectedOutcome(rejection))
		default:
			request.Reply(cancelledOutcome)
		}
	})
	return true
}

func isRejection(asked *byoav1.PermissionRequest, id string) bool {
	for _, option := range asked.GetOptions() {
		if option.GetOptionId() == id {
			return option.GetKind() == byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE || option.GetKind() == byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ALWAYS
		}
	}
	return false
}

func (t *turn) wasRejected() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rejected
}

func (t *turn) close() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.permissions.Wait()
}
