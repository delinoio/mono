// SPDX-License-Identifier: Apache-2.0

package acp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/delinoio/mono/go/byoa/acp/wire"
	"github.com/delinoio/mono/go/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"google.golang.org/protobuf/proto"
)

// session converts the messages of one active run. Only the read loop uses
// its fields.
type session struct {
	client    *client
	sink      agent.Sink
	directory string
	calls     map[string]*byoav1.ToolCall
	// textKind and textNumber give an ID to the chunks of an agent that sends
	// no message ID. Another kind of update starts a new text.
	textKind   string
	textNumber int
}

func newSession(c *client, sink agent.Sink, directory string) *session {
	return &session{client: c, sink: sink, directory: directory, calls: map[string]*byoav1.ToolCall{}}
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
		if directory, ok := executeDirectory(update.RawInput); ok {
			path, outside := resolveToolDirectory(s.directory, directory)
			setWorkingDirectory(call, path, outside)
		} else if path, outside, ok := chooseDirectory(s.directory, update.Locations); ok {
			setWorkingDirectory(call, path, outside)
		}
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

func executeDirectory(raw json.RawMessage) (string, bool) {
	var fields map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &fields) != nil {
		return "", false
	}
	for _, key := range []string{"cwd", "workdir", "Cwd"} {
		if value, ok := fields[key]; ok {
			var directory string
			if json.Unmarshal(value, &directory) == nil && directory != "" {
				return directory, true
			}
		}
	}
	return "", false
}

func chooseDirectory(runDirectory string, locations []struct {
	Path string `json:"path"`
}) (string, bool, bool) {
	var first string
	found := false
	for _, location := range locations {
		if location.Path == "" {
			continue
		}
		path, outside := resolveToolDirectory(runDirectory, location.Path)
		if !found {
			first = path
			found = true
		}
		if outside {
			return path, true, true
		}
	}
	return first, false, found
}

func resolveToolDirectory(runDirectory, value string) (string, bool) {
	if isUNCPath(runDirectory) {
		path := value
		if !filepath.IsAbs(path) {
			path = strings.TrimRight(runDirectory, string(filepath.Separator)) + string(filepath.Separator) + path
		}
		return path, true
	}
	if isUNCPath(value) {
		return value, true
	}
	if isWindowsCurrentDriveRootedPath(value) {
		return filepath.Clean(value), true
	}
	path := value
	if !filepath.IsAbs(path) {
		path = strings.TrimRight(runDirectory, string(filepath.Separator)) + string(filepath.Separator) + path
	}
	if isUNCPath(path) {
		return path, true
	}
	resolved, err := resolveSymlinksBeforeDotDot(path)
	if err != nil {
		if resolved != "" {
			return resolved, true
		}
		return filepath.Clean(path), true
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return resolved, true
	}
	base, baseErr := resolveSymlinksBeforeDotDot(runDirectory)
	if baseErr != nil {
		return resolved, true
	}
	baseInfo, err := os.Stat(base)
	if err != nil || !baseInfo.IsDir() {
		return resolved, true
	}
	rel, err := filepath.Rel(base, resolved)
	return resolved, err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func isUNCPath(path string) bool {
	if filepath.Separator != '\\' {
		return false
	}
	return len(path) >= 2 && isWindowsSeparator(path[0]) && isWindowsSeparator(path[1])
}

func isWindowsSeparator(char byte) bool {
	return char == '\\' || char == '/'
}

func isWindowsCurrentDriveRootedPath(path string) bool {
	return filepath.Separator == '\\' && filepath.VolumeName(path) == "" &&
		len(path) > 0 && isWindowsSeparator(path[0])
}

func setWorkingDirectory(call *byoav1.ToolCall, path string, outside bool) {
	call.WorkingDirectoryOutsideRun = outside
	if len(path) <= 4096 && utf8.ValidString(path) {
		call.WorkingDirectory = path
		return
	}
	call.WorkingDirectory = ""
	call.Truncated = true
}

// resolveSymlinksBeforeDotDot walks path components in order so a symlink is
// followed before a later `..` component is applied, matching filesystem path
// traversal rather than filepath.Clean's lexical simplification.
func resolveSymlinksBeforeDotDot(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", os.ErrInvalid
	}
	root := filepath.VolumeName(path) + string(filepath.Separator)
	remainder := strings.TrimPrefix(path, filepath.VolumeName(path))
	parts := pathComponents(remainder)
	current := root
	links := 0
	for index := 0; index < len(parts); index++ {
		part := parts[index]
		switch part {
		case "", ".":
			continue
		case "..":
			current = filepath.Dir(current)
		default:
			candidate := filepath.Join(current, part)
			info, err := os.Lstat(candidate)
			if err != nil {
				return filepath.Clean(filepath.Join(current, filepath.Join(parts[index:]...))), err
			}
			if isWindowsReparsePoint(info) {
				return filepath.Clean(filepath.Join(current, filepath.Join(parts[index:]...))), os.ErrInvalid
			}
			if info.Mode()&os.ModeSymlink == 0 {
				if index+1 < len(parts) && !info.IsDir() {
					return filepath.Clean(filepath.Join(current, filepath.Join(parts[index:]...))), os.ErrInvalid
				}
				current = candidate
				continue
			}
			links++
			if links > 40 {
				return filepath.Clean(filepath.Join(current, filepath.Join(parts[index:]...))), os.ErrInvalid
			}
			target, err := os.Readlink(candidate)
			if err != nil {
				return "", err
			}
			if filepath.IsAbs(target) {
				if isUNCPath(target) {
					return target, os.ErrInvalid
				}
				root = filepath.VolumeName(target) + string(filepath.Separator)
				current = root
			} else {
				current = filepath.Dir(candidate)
			}
			parts = append(pathComponents(strings.TrimPrefix(target, filepath.VolumeName(target))), parts[index+1:]...)
			index = -1
		}
	}
	return current, nil
}

func pathComponents(path string) []string {
	if filepath.Separator == '\\' {
		return strings.FieldsFunc(path, func(char rune) bool { return char == '/' || char == '\\' })
	}
	return strings.Split(path, string(filepath.Separator))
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
