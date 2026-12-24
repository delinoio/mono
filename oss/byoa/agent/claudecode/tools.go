// SPDX-License-Identifier: Apache-2.0

package claudecode

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/delinoio/mono/oss/byoa/internal/diff"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

func blockID(message string, index int) string { return fmt.Sprintf("%s-%d", message, index) }

// toolInput has the fields of the built-in tools that the driver shows.
type toolInput struct {
	Command      string `json:"command"`
	Description  string `json:"description"`
	FilePath     string `json:"file_path"`
	NotebookPath string `json:"notebook_path"`
	Path         string `json:"path"`
	Pattern      string `json:"pattern"`
	URL          string `json:"url"`
	Query        string `json:"query"`
	Content      string `json:"content"`
	OldString    string `json:"old_string"`
	NewString    string `json:"new_string"`
}

// toolCall converts a tool use without its status.
func toolCall(id, name string, raw json.RawMessage) *byoav1.ToolCall {
	var input toolInput
	_ = json.Unmarshal(raw, &input)
	call := &byoav1.ToolCall{ToolCallId: id, Title: name, Kind: byoav1.ToolKind_TOOL_KIND_OTHER}
	for _, path := range []string{input.FilePath, input.NotebookPath, input.Path} {
		if path != "" {
			call.Paths = append(call.Paths, path)
		}
	}
	named := func(kind byoav1.ToolKind, detail string) {
		call.Kind = kind
		if detail != "" {
			call.Title = name + " " + detail
		}
	}
	switch name {
	case "Bash", "PowerShell":
		call.Kind, call.Command = byoav1.ToolKind_TOOL_KIND_EXECUTE, input.Command
		call.Title = input.Command
	case "Read":
		named(byoav1.ToolKind_TOOL_KIND_READ, input.FilePath)
	case "Edit":
		named(byoav1.ToolKind_TOOL_KIND_EDIT, input.FilePath)
		// The tool gives only the changed text, so the line numbers of the diff
		// are not the numbers in the file.
		call.Diffs = []*byoav1.FileDiff{diff.Changed(input.FilePath, input.OldString, input.NewString)}
	case "Write":
		named(byoav1.ToolKind_TOOL_KIND_EDIT, input.FilePath)
		call.Diffs = []*byoav1.FileDiff{diff.Added(input.FilePath, input.Content)}
	case "NotebookEdit":
		named(byoav1.ToolKind_TOOL_KIND_EDIT, input.NotebookPath)
	case "Glob", "Grep":
		named(byoav1.ToolKind_TOOL_KIND_SEARCH, input.Pattern)
	case "WebFetch":
		named(byoav1.ToolKind_TOOL_KIND_FETCH, input.URL)
	case "WebSearch":
		named(byoav1.ToolKind_TOOL_KIND_FETCH, input.Query)
	default:
		if input.Description != "" {
			call.Title = name + ": " + input.Description
		}
		// The user must see what an unknown tool, for example of an MCP server,
		// gets as its input.
		if len(raw) > 0 && string(raw) != "{}" {
			call.Output = string(raw)
		}
	}
	return call
}

// resultText reads a tool result, which is a text or a list of blocks.
func resultText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []contentBlock
	_ = json.Unmarshal(raw, &blocks)
	var parts []string
	for _, block := range blocks {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}
