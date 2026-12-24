// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// runView prints the events of a run. The engine calls it in order.
type runView struct {
	out     io.Writer
	color   bool
	session string

	// open is the text that the last output belongs to.
	open string
	// midLine is true when the last output did not end a line.
	midLine bool
	tools   map[string]byoav1.ToolCallStatus
}

const (
	dim   = "\x1b[2m"
	bold  = "\x1b[1m"
	reset = "\x1b[0m"
)

func (v *runView) style(code, text string) string {
	if !v.color || text == "" {
		return text
	}
	return code + text + reset
}

func (v *runView) text(id, code, text string) {
	if id != v.open {
		v.end()
		v.open = id
	}
	text = printable(text)
	if text == "" {
		return
	}
	fmt.Fprint(v.out, v.style(code, text))
	v.midLine = !strings.HasSuffix(text, "\n")
}

func (v *runView) end() {
	if v.midLine {
		fmt.Fprintln(v.out)
		v.midLine = false
	}
	v.open = ""
}

func (v *runView) show(event *byoav1.RunEvent) {
	switch e := event.GetEvent().(type) {
	case *byoav1.RunEvent_Started:
		v.session = printable(e.Started.GetSessionId())
	case *byoav1.RunEvent_MessageChunk:
		v.text("message "+e.MessageChunk.GetTextId(), "", e.MessageChunk.GetText())
	case *byoav1.RunEvent_ReasoningChunk:
		v.text("reasoning "+e.ReasoningChunk.GetTextId(), dim, e.ReasoningChunk.GetText())
	case *byoav1.RunEvent_ToolCall:
		v.toolCall(e.ToolCall)
	case *byoav1.RunEvent_PermissionRequest:
		v.permission(e.PermissionRequest)
	}
}

// toolCall prints one line for each state of a tool call.
func (v *runView) toolCall(call *byoav1.ToolCall) {
	if v.tools == nil {
		v.tools = map[string]byoav1.ToolCallStatus{}
	}
	if v.tools[call.GetToolCallId()] == call.GetStatus() {
		return
	}
	v.tools[call.GetToolCallId()] = call.GetStatus()
	v.end()
	fmt.Fprintf(v.out, "%s\n", v.style(dim, fmt.Sprintf("[%s] %s", word(call.GetStatus().String(), "TOOL_CALL_STATUS_"), oneLine(describeCall(call)))))
}

func (v *runView) permission(request *byoav1.PermissionRequest) {
	v.end()
	fmt.Fprintf(v.out, "%s %s\n", v.style(bold, "Permission needed:"), printable(describeCall(request.GetToolCall())))
	for _, diff := range request.GetToolCall().GetDiffs() {
		fmt.Fprintf(v.out, "%s\n%s\n", printable(diff.GetPath()), printable(diff.GetUnifiedDiff()))
	}
	if reason := request.GetReason(); reason != "" {
		fmt.Fprintf(v.out, "Reason: %s\n", printable(reason))
	}
	for i, option := range request.GetOptions() {
		fmt.Fprintf(v.out, "  %d. %s\n", i+1, oneLine(option.GetLabel()))
	}
	fmt.Fprintln(v.out, "Type the number of your answer.")
}

func describeCall(call *byoav1.ToolCall) string {
	switch {
	case call.GetCommand() != "":
		return call.GetCommand()
	case call.GetTitle() != "":
		return call.GetTitle()
	default:
		return strings.Join(call.GetPaths(), ", ")
	}
}

func oneLine(text string) string {
	return strings.Join(strings.Fields(printable(text)), " ")
}

func absolute(path string) (string, error) { return filepath.Abs(path) }
