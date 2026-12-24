// SPDX-License-Identifier: Apache-2.0

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/oss/byoa/internal/diff"
	"github.com/delinoio/mono/oss/byoa/internal/rpc"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// itemState is what the run already knows about an item.
type itemState struct {
	call *byoav1.ToolCall
	// streamed is true after a text part, so that the complete text at the end
	// of the item is not sent again.
	streamed bool
}

// item has the fields of all item types that the driver converts.
type item struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Text string `json:"text"`

	Summary []string `json:"summary"`

	Command          string          `json:"command"`
	CommandActions   []commandAction `json:"commandActions"`
	AggregatedOutput string          `json:"aggregatedOutput"`
	Status           string          `json:"status"`

	Changes []change `json:"changes"`

	Server string `json:"server"`
	Tool   string `json:"tool"`
	Result *struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`

	Query string `json:"query"`
	Path  string `json:"path"`
}

type commandAction struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

type change struct {
	Path string `json:"path"`
	Kind struct {
		Type string `json:"type"`
	} `json:"kind"`
	Diff string `json:"diff"`
}

func (t *turn) state(id string) *itemState {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.items[id]
	if state == nil {
		state = &itemState{}
		t.items[id] = state
	}
	return state
}

// notify handles an event of the thread. The reader of the connection calls
// it, so the events of a turn are in order.
func (t *turn) notify(thread, method string, raw json.RawMessage) {
	var params struct {
		ItemID       string     `json:"itemId"`
		Delta        string     `json:"delta"`
		SummaryIndex int        `json:"summaryIndex"`
		ContentIndex int        `json:"contentIndex"`
		Item         item       `json:"item"`
		Changes      []change   `json:"changes"`
		Turn         completion `json:"turn"`
		RequestID    any        `json:"requestId"`
	}
	if json.Unmarshal(raw, &params) != nil {
		return
	}
	if method == "serverRequest/resolved" {
		t.mu.Lock()
		closeRequest := t.open[fmt.Sprint(params.RequestID)]
		t.mu.Unlock()
		if closeRequest != nil {
			closeRequest()
		}
		return
	}
	// The work of a subagent is part of the tool call that started it.
	if thread != t.thread {
		return
	}
	switch method {
	case "turn/completed":
		select {
		case t.ended <- params.Turn:
		default:
		}
	case "item/agentMessage/delta", "item/plan/delta":
		t.state(params.ItemID).streamed = true
		t.sink.Message(params.ItemID, params.Delta)
	case "item/reasoning/summaryTextDelta":
		t.state(params.ItemID).streamed = true
		t.sink.Reasoning(fmt.Sprintf("%s-summary-%d", params.ItemID, params.SummaryIndex), params.Delta)
	case "item/reasoning/textDelta":
		t.state(params.ItemID).streamed = true
		t.sink.Reasoning(fmt.Sprintf("%s-text-%d", params.ItemID, params.ContentIndex), params.Delta)
	case "item/started":
		t.item(params.Item, false)
	case "item/completed":
		t.item(params.Item, true)
	case "item/commandExecution/outputDelta":
		if state := t.state(params.ItemID); state.call != nil {
			call := proto.CloneOf(state.call)
			call.Output += params.Delta
			t.report(state, call)
		}
	case "item/fileChange/patchUpdated":
		if state := t.state(params.ItemID); state.call != nil {
			call := proto.CloneOf(state.call)
			setChanges(call, params.Changes)
			t.report(state, call)
		}
	}
}

func (t *turn) report(state *itemState, call *byoav1.ToolCall) {
	t.mu.Lock()
	state.call = call
	t.mu.Unlock()
	t.sink.ToolCall(call)
}

func (t *turn) item(i item, completed bool) {
	state := t.state(i.ID)
	switch i.Type {
	case "agentMessage", "plan":
		if completed && !state.streamed {
			t.sink.Message(i.ID, i.Text)
		}
		return
	case "reasoning":
		if completed && !state.streamed {
			for index, text := range i.Summary {
				t.sink.Reasoning(fmt.Sprintf("%s-summary-%d", i.ID, index), text)
			}
		}
		return
	}
	call := toolCall(i)
	if call == nil {
		return
	}
	call.Status = toolStatus(i.Status, completed)
	if call.Output == "" {
		call.Output = state.call.GetOutput()
	}
	t.report(state, call)
}

func toolStatus(status string, completed bool) byoav1.ToolCallStatus {
	switch {
	case status == "failed" || status == "declined":
		return byoav1.ToolCallStatus_TOOL_CALL_STATUS_FAILED
	case completed:
		return byoav1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED
	default:
		return byoav1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS
	}
}

// toolCall converts an item without its status. It returns nil for an item
// that is not a tool call.
func toolCall(i item) *byoav1.ToolCall {
	call := &byoav1.ToolCall{ToolCallId: i.ID, Kind: byoav1.ToolKind_TOOL_KIND_OTHER}
	switch i.Type {
	case "commandExecution":
		call.Title, call.Command, call.Output = i.Command, i.Command, i.AggregatedOutput
		call.Kind = commandKind(i.CommandActions)
		for _, action := range i.CommandActions {
			if action.Path != "" {
				call.Paths = append(call.Paths, action.Path)
			}
		}
	case "fileChange":
		call.Title, call.Kind = "Edit files", byoav1.ToolKind_TOOL_KIND_EDIT
		setChanges(call, i.Changes)
	case "mcpToolCall":
		call.Title = i.Server + ": " + i.Tool
		if i.Result != nil {
			var parts []string
			for _, content := range i.Result.Content {
				if content.Text != "" {
					parts = append(parts, content.Text)
				}
			}
			call.Output = strings.Join(parts, "\n")
		}
		if i.Error != nil {
			call.Output = i.Error.Message
		}
	case "dynamicToolCall", "collabAgentToolCall":
		call.Title = i.Tool
	case "webSearch":
		call.Title, call.Kind = i.Query, byoav1.ToolKind_TOOL_KIND_FETCH
		if call.Title == "" {
			call.Title = "Search the web"
		}
	case "imageView":
		call.Title, call.Kind, call.Paths = "View image", byoav1.ToolKind_TOOL_KIND_READ, []string{i.Path}
	default:
		return nil
	}
	return call
}

func commandKind(actions []commandAction) byoav1.ToolKind {
	kind := byoav1.ToolKind_TOOL_KIND_UNSPECIFIED
	for _, action := range actions {
		var next byoav1.ToolKind
		switch action.Type {
		case "read":
			next = byoav1.ToolKind_TOOL_KIND_READ
		case "listFiles", "search":
			next = byoav1.ToolKind_TOOL_KIND_SEARCH
		default:
			return byoav1.ToolKind_TOOL_KIND_EXECUTE
		}
		if kind == byoav1.ToolKind_TOOL_KIND_UNSPECIFIED {
			kind = next
		} else if kind != next {
			return byoav1.ToolKind_TOOL_KIND_EXECUTE
		}
	}
	if kind == byoav1.ToolKind_TOOL_KIND_UNSPECIFIED {
		return byoav1.ToolKind_TOOL_KIND_EXECUTE
	}
	return kind
}

func setChanges(call *byoav1.ToolCall, changes []change) {
	call.Paths, call.Diffs = nil, nil
	for _, c := range changes {
		call.Paths = append(call.Paths, c.Path)
		// Codex reports the complete text of a new or removed file.
		switch c.Kind.Type {
		case "add":
			call.Diffs = append(call.Diffs, diff.Added(c.Path, c.Diff))
		case "delete":
			call.Diffs = append(call.Diffs, diff.Deleted(c.Path, c.Diff))
		default:
			call.Diffs = append(call.Diffs, &byoav1.FileDiff{Path: c.Path, UnifiedDiff: c.Diff})
		}
	}
}

// The option IDs of a permission request.
const (
	optionAllow   = "allow"
	optionSession = "allow_session"
	optionReject  = "reject"
)

func options(session bool) []*byoav1.PermissionOption {
	list := []*byoav1.PermissionOption{{OptionId: optionAllow, Label: "Allow once", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE}}
	if session {
		list = append(list, &byoav1.PermissionOption{OptionId: optionSession, Label: "Allow for this session", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS})
	}
	return append(list, &byoav1.PermissionOption{OptionId: optionReject, Label: "Reject", Kind: byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE})
}

// decline returns the answer that rejects a request, or nil for a request that
// byoa does not know.
func decline(method string) any {
	switch method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		return map[string]any{"decision": "decline"}
	case "item/permissions/requestApproval":
		return map[string]any{"permissions": map[string]any{}, "scope": "turn"}
	case "item/tool/requestUserInput":
		return map[string]any{"answers": map[string]any{}}
	case "mcpServer/elicitation/request":
		return map[string]any{"action": "decline", "content": nil, "_meta": nil}
	default:
		return nil
	}
}

type approvalParams struct {
	ItemID      string                     `json:"itemId"`
	Reason      string                     `json:"reason"`
	Command     string                     `json:"command"`
	Actions     []commandAction            `json:"commandActions"`
	Permissions map[string]json.RawMessage `json:"permissions"`
	Network     *struct {
		Host string `json:"host"`
	} `json:"networkApprovalContext"`

	Message    string `json:"message"`
	ServerName string `json:"serverName"`
	Meta       struct {
		Kind string `json:"codex_approval_kind"`
	} `json:"_meta"`
}

// approval returns a function that asks the user and returns the answer for
// Codex. It returns nil for a request that is not a permission request.
func (t *turn) approval(request *rpc.Request) func() any {
	var params approvalParams
	if json.Unmarshal(request.Params, &params) != nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var call *byoav1.ToolCall
	if state := t.items[params.ItemID]; state != nil && state.call != nil {
		call = proto.CloneOf(state.call)
	} else {
		call = &byoav1.ToolCall{ToolCallId: params.ItemID, Kind: byoav1.ToolKind_TOOL_KIND_OTHER}
	}
	call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_PENDING

	// The answer for each option. The other cases reject.
	allow, session := any(map[string]any{"decision": "accept"}), any(map[string]any{"decision": "acceptForSession"})
	switch request.Method {
	case "item/commandExecution/requestApproval":
		if params.Command != "" {
			call.Title, call.Command, call.Kind = params.Command, params.Command, commandKind(params.Actions)
		}
		if params.Network != nil {
			call.Title, call.Kind = "Connect to "+params.Network.Host, byoav1.ToolKind_TOOL_KIND_FETCH
		}
	case "item/fileChange/requestApproval":
		if call.GetTitle() == "" {
			call.Title, call.Kind = "Edit files", byoav1.ToolKind_TOOL_KIND_EDIT
		}
	case "item/permissions/requestApproval":
		granted := map[string]json.RawMessage{}
		for name, value := range params.Permissions {
			if string(value) != "null" {
				granted[name] = value
			}
		}
		call.Title = "Use additional permissions"
		if details, err := json.Marshal(granted); err == nil {
			call.Output = string(details)
		}
		allow = map[string]any{"permissions": granted, "scope": "turn"}
		session = map[string]any{"permissions": granted, "scope": "session"}
	case "mcpServer/elicitation/request":
		// Codex uses this request also for the permission of an MCP tool call.
		if params.Meta.Kind != "mcp_tool_call" {
			return nil
		}
		call.Title = params.ServerName
		params.Reason = params.Message
		allow, session = map[string]any{"action": "accept", "content": nil, "_meta": nil}, nil
	default:
		return nil
	}

	ctx, cancel := context.WithCancel(t.ctx)
	id := requestKey(request.ID)
	t.open[id] = cancel
	return func() any {
		defer func() {
			t.mu.Lock()
			delete(t.open, id)
			t.mu.Unlock()
			cancel()
		}()
		option, answered := t.sink.Permission(ctx, &byoav1.PermissionRequest{ToolCall: call, Reason: params.Reason, Options: options(session != nil)})
		switch {
		case answered && option == optionAllow:
			return allow
		case answered && option == optionSession && session != nil:
			return session
		default:
			return decline(request.Method)
		}
	}
}

// requestKey is the text of a request ID, which is a number or a text.
func requestKey(raw json.RawMessage) string {
	var id any
	_ = json.Unmarshal(raw, &id)
	return fmt.Sprint(id)
}
