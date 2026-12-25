// SPDX-License-Identifier: FSL-1.1-ALv2

package transcripts

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

const (
	FlushBytes  = 1 << 20
	FlushEvents = 1000
	// A single final event can take a chunk past the flush threshold.
	maxChunk = FlushBytes + (4 << 20)
)

func ObjectKey(org, session string, first, last uint64, upload string) string {
	return fmt.Sprintf("transcripts/%s/%s/%020d-%020d-%s.jsonl", org, session, first, last, upload)
}

var errEvent = errors.New("invalid transcript event")

func EncodeJSONL(events []*pb.TranscriptEvent) ([]byte, error) {
	var buf bytes.Buffer
	for i, e := range events {
		if e.GetSequence() == 0 || e.GetEvent() == nil || i > 0 && e.Sequence != events[i-1].Sequence+1 {
			return nil, errEvent
		}
		line, err := protojson.Marshal(e)
		if err != nil {
			return nil, errEvent
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}
func DecodeJSONL(data []byte) ([]*pb.TranscriptEvent, error) {
	var events []*pb.TranscriptEvent
	for len(data) > 0 {
		line, rest, ok := bytes.Cut(data, []byte{'\n'})
		e := new(pb.TranscriptEvent)
		if !ok || protojson.Unmarshal(line, e) != nil || e.Sequence == 0 || e.GetEvent() == nil || len(events) > 0 && e.Sequence != events[len(events)-1].Sequence+1 {
			return nil, errEvent
		}
		events = append(events, e)
		data = rest
	}
	return events, nil
}

func message(c *pb.ContentChunk) string {
	if link := c.GetContent().GetResourceLink(); link != nil {
		return link.Name + " (" + link.Uri + ")"
	}
	return c.GetContent().GetText()
}

// Markdown only renders the fields intended for the next session. Avoid
// serializing the entire event, including thoughts and raw tool payloads.
func Markdown(events []*pb.TranscriptEvent) string {
	var out strings.Builder
	out.WriteString("# Previous session\n")
	type tool struct {
		title  string
		status pb.ToolCallStatus
	}
	tools := map[string]tool{}
	lastRole := ""
	for _, e := range events {
		role := ""
		switch v := e.GetEvent().(type) {
		case *pb.TranscriptEvent_UserMessageChunk, *pb.TranscriptEvent_AgentMessageChunk:
			role = "User"
			chunk := e.GetUserMessageChunk()
			if chunk == nil {
				role = "Agent"
				chunk = e.GetAgentMessageChunk()
			}
			if role != lastRole {
				fmt.Fprintf(&out, "\n\n## %s\n\n", role)
			}
			out.WriteString(message(chunk))
		case *pb.TranscriptEvent_ToolCall, *pb.TranscriptEvent_ToolCallUpdate:
			call := e.GetToolCall()
			id, content := call.GetToolCallId(), call.GetContent()
			t := tool{call.GetTitle(), call.GetStatus()}
			if update := e.GetToolCallUpdate(); update != nil {
				id = update.ToolCallId
				t = tools[id]
				if update.Title != nil {
					t.title = update.GetTitle()
				}
				if update.Status != nil {
					t.status = update.GetStatus()
				}
				content = update.GetContent().GetItems()
			}
			tools[id] = t
			fmt.Fprintf(&out, "\n\n### Tool %s (%s)\n", t.title, strings.TrimPrefix(t.status.String(), "TOOL_CALL_STATUS_"))
			for _, item := range content {
				if d := item.GetDiff(); d != nil {
					unified(&out, d)
				}
			}
		case *pb.TranscriptEvent_Plan:
			out.WriteString("\n\n### Plan\n")
			for _, entry := range v.Plan.GetEntries() {
				fmt.Fprintf(&out, "\n- [%s] %s", strings.TrimPrefix(entry.GetStatus().String(), "PLAN_ENTRY_STATUS_"), entry.GetContent())
			}
		case *pb.TranscriptEvent_PermissionRequest:
			p := v.PermissionRequest
			fmt.Fprintf(&out, "\n\nPermission requested (%s) for %s %s\n", p.PermissionRequestId, p.ToolCallId, p.GetToolCall().GetTitle())
			for _, opt := range p.Options {
				fmt.Fprintf(&out, "- %s (%s)\n", opt.Name, opt.OptionId)
			}
		case *pb.TranscriptEvent_PermissionResponse:
			p := v.PermissionResponse
			fmt.Fprintf(&out, "\n\nPermission %s %s %s (auto-approved=%t)\n", p.PermissionRequestId, strings.TrimPrefix(p.Outcome.String(), "PERMISSION_OUTCOME_"), p.OptionId, p.AutoApproved)
		}
		lastRole = role
	}
	return out.String() + "\n"
}

// A single replacement hunk bounds work linearly even for large guest files.
func unified(out *strings.Builder, d *pb.Diff) {
	if d.OldText != nil && d.GetOldText() == d.NewText {
		return
	}
	before := "a/" + d.Path
	if d.OldText == nil {
		before = "/dev/null"
	}
	span := func(text string) string {
		if text == "" {
			return "0,0"
		}
		return fmt.Sprintf("1,%d", strings.Count(strings.TrimSuffix(text, "\n"), "\n")+1)
	}
	fmt.Fprintf(out, "\n~~~diff\n--- %s\n+++ b/%s\n@@ -%s +%s @@\n", before, d.Path, span(d.GetOldText()), span(d.NewText))
	lines := func(prefix, text string) {
		for line := range strings.SplitAfterSeq(text, "\n") {
			if line == "" {
				continue
			}
			out.WriteString(prefix)
			out.WriteString(line)
			if !strings.HasSuffix(line, "\n") {
				out.WriteString("\n\\ No newline at end of file\n")
			}
		}
	}
	lines("-", d.GetOldText())
	lines("+", d.NewText)
	out.WriteString("~~~\n")
}
