// SPDX-License-Identifier: Apache-2.0

package acp

import (
	"encoding/json"
	"strconv"

	"github.com/delinoio/mono/oss/byoa/acp/wire"
	"github.com/delinoio/mono/oss/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"google.golang.org/protobuf/proto"
)

// session converts the messages of one active run. Only the read loop uses
// its fields.
type session struct {
	client *client
	sink   agent.Sink
	calls  map[string]*byoav1.ToolCall
	// textKind and textNumber give an ID to the chunks of an agent that sends
	// no message ID. Another kind of update starts a new text.
	textKind   string
	textNumber int
}

func newSession(c *client, sink agent.Sink) *session {
	return &session{client: c, sink: sink, calls: map[string]*byoav1.ToolCall{}}
}

type toolUpdate struct {
	ID        string          `json:"toolCallId"`
	Title     string          `json:"title"`
	Kind      string          `json:"kind"`
	Status    string          `json:"status"`
	RawInput  json.RawMessage `json:"rawInput"`
	Locations []struct {
		Path string `json:"path"`
	} `json:"locations"`
	Content []struct {
		Type    string `json:"type"`
		Content struct {
			Text string `json:"text"`
		} `json:"content"`
		Path    string  `json:"path"`
		OldText *string `json:"oldText"`
		NewText string  `json:"newText"`
	} `json:"content"`
}

func (s *session) update(params json.RawMessage) {
	var notification struct {
		Update json.RawMessage `json:"update"`
	}
	var header struct {
		Kind      string `json:"sessionUpdate"`
		MessageID string `json:"messageId"`
	}
	if json.Unmarshal(params, &notification) != nil || json.Unmarshal(notification.Update, &header) != nil {
		return
	}
	switch header.Kind {
	case "agent_message_chunk", "agent_thought_chunk":
		var chunk struct {
			Content struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(notification.Update, &chunk) != nil {
			return
		}
		textID := header.MessageID
		if textID == "" {
			if s.textKind != header.Kind {
				s.textKind = header.Kind
				s.textNumber++
			}
			textID = "text-" + strconv.Itoa(s.textNumber)
		}
		if header.Kind == "agent_message_chunk" {
			s.sink.Message(textID, chunk.Content.Text)
		} else {
			s.sink.Reasoning(textID, chunk.Content.Text)
		}
	case "tool_call", "tool_call_update":
		s.textKind = ""
		var update toolUpdate
		if json.Unmarshal(notification.Update, &update) != nil || update.ID == "" {
			return
		}
		s.sink.ToolCall(s.merge(update))
	}
}

// merge applies an update to the state of a tool call. An update has only the
// fields that changed.
func (s *session) merge(update toolUpdate) *byoav1.ToolCall {
	call := &byoav1.ToolCall{
		ToolCallId: update.ID, Kind: byoav1.ToolKind_TOOL_KIND_OTHER,
		Status: byoav1.ToolCallStatus_TOOL_CALL_STATUS_PENDING,
	}
	if known := s.calls[update.ID]; known != nil {
		call = proto.Clone(known).(*byoav1.ToolCall)
	}
	if update.Title != "" {
		call.Title = update.Title
	}
	if update.Kind != "" {
		call.Kind = toolKind(update.Kind)
	}
	switch update.Status {
	case "pending":
		call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_PENDING
	case "in_progress":
		call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_IN_PROGRESS
	case "completed":
		call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED
	case "failed":
		call.Status = byoav1.ToolCallStatus_TOOL_CALL_STATUS_FAILED
	}
	if call.GetKind() == byoav1.ToolKind_TOOL_KIND_EXECUTE {
		if command := commandOf(update.RawInput); command != "" {
			call.Command, call.Title = command, command
		} else if call.GetCommand() != "" {
			call.Title = call.GetCommand()
		}
	} else if len(update.Locations) > 0 {
		// The location of a command is its working directory, not a file.
		call.Paths = nil
		for _, location := range update.Locations {
			call.Paths = append(call.Paths, location.Path)
		}
	}
	if update.Content != nil {
		var output string
		var diffs []*byoav1.FileDiff
		for _, content := range update.Content {
			switch content.Type {
			case "content":
				if output != "" && content.Content.Text != "" {
					output += "\n"
				}
				output += content.Content.Text
			case "diff":
				diff := agent.AddedFileDiff(content.NewText)
				if content.OldText != nil {
					diff = agent.ReplacedTextDiff(*content.OldText, content.NewText)
				}
				diffs = append(diffs, &byoav1.FileDiff{Path: content.Path, UnifiedDiff: diff})
			}
		}
		if len(diffs) > 0 {
			call.Diffs = diffs
			if len(call.GetPaths()) == 0 {
				for _, diff := range diffs {
					call.Paths = append(call.Paths, diff.GetPath())
				}
			}
		}
		// Before a tool runs, the text describes the action and is not output.
		if call.GetStatus() != byoav1.ToolCallStatus_TOOL_CALL_STATUS_PENDING {
			call.Output = output
		}
	}
	s.calls[update.ID] = call
	return call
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

// commandOf reads the command from the input of a tool, whose format ACP does
// not define. Grok and OpenCode use `command`, Antigravity `CommandLine`.
func commandOf(raw json.RawMessage) string {
	var input struct {
		Command     string `json:"command"`
		CommandLine string `json:"CommandLine"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &input) != nil {
		return ""
	}
	if input.Command != "" {
		return input.Command
	}
	return input.CommandLine
}

func (s *session) permission(message agent.Incoming) {
	s.textKind = ""
	var params struct {
		ToolCall toolUpdate `json:"toolCall"`
		Options  []struct {
			ID   string `json:"optionId"`
			Name string `json:"name"`
			Kind string `json:"kind"`
		} `json:"options"`
	}
	if json.Unmarshal(message.Params, &params) != nil || params.ToolCall.ID == "" {
		s.client.ReplyError(message.ID, agent.RPCInvalidParams, "invalid params")
		return
	}
	request := &byoav1.PermissionRequest{ToolCall: s.merge(params.ToolCall)}
	for _, option := range params.Options {
		if option.ID == "" {
			continue
		}
		request.Options = append(request.Options, &byoav1.PermissionOption{
			OptionId: option.ID, Label: option.Name, Kind: optionKind(option.Kind),
		})
	}
	if len(request.GetOptions()) == 0 {
		// Without an option, the user cannot answer.
		s.client.ReplyError(message.ID, agent.RPCInvalidParams, "the request has no option")
		return
	}
	// ACP has no message that withdraws a request.
	s.sink.Permission(request, func(optionID string) {
		if optionID == "" {
			s.client.Reply(message.ID, cancelledOutcome())
			return
		}
		s.client.Reply(message.ID, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": optionID}})
	})
}

// Approval selects an ACP option with the same policy as agent.Execution.
// An explicit empty option ID remains distinct from a missing option.
func Approval(options []wire.PermissionOption) (string, bool) {
	choices := make([]*byoav1.PermissionOption, len(options))
	for i, option := range options {
		choices[i] = &byoav1.PermissionOption{OptionId: option.OptionID, Kind: optionKind(option.Kind)}
	}
	grant := agent.Approval(choices)
	return grant.GetOptionId(), grant != nil
}

func optionKind(kind string) byoav1.PermissionOptionKind {
	switch kind {
	case wire.PermissionAllowOnce:
		return byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE
	case wire.PermissionAllowAlways:
		return byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS
	case wire.PermissionRejectOnce:
		return byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE
	case wire.PermissionRejectAlways:
		return byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ALWAYS
	default:
		return byoav1.PermissionOptionKind_PERMISSION_OPTION_KIND_UNSPECIFIED
	}
}
