// SPDX-License-Identifier: FSL-1.1-ALv2

package transcripts

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/delinoio/mono/go/byoa/agent"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

const (
	FlushBytes  = 1 << 20
	FlushEvents = 1000
	// A single final event can take a chunk past the flush threshold.
	maxChunk = FlushBytes + (4 << 20)
)

// UnsupportedEvent is the session update for an event case the server does not know.
const UnsupportedEvent = "sandcrew_unsupported_event"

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
		if !ok {
			return nil, errEvent
		}
		e, err := decodeLine(line)
		if err != nil || len(events) > 0 && e.Sequence != events[len(events)-1].Sequence+1 {
			return nil, errEvent
		}
		events = append(events, e)
		data = rest
	}
	return events, nil
}

func decodeLine(line []byte) (*pb.TranscriptEvent, error) {
	e := new(pb.TranscriptEvent)
	decoder := protojson.UnmarshalOptions{DiscardUnknown: true}
	if decoder.Unmarshal(line, e) != nil || e.Sequence == 0 {
		return nil, errEvent
	}
	if e.GetEvent() == nil {
		e.Event = &pb.TranscriptEvent_UnknownUpdate{UnknownUpdate: &pb.UnknownUpdate{SessionUpdate: UnsupportedEvent}}
	}
	return e, nil
}

type tool struct {
	title  string
	status pb.ToolCallStatus
}

// merge applies the fields that an update sets and keeps the others.
func (t tool) merge(update *pb.ToolCallUpdate) tool {
	if update.Title != nil {
		t.title = update.GetTitle()
	}
	if update.Status != nil {
		t.status = update.GetStatus()
	}
	return t
}

// Markdown only renders the fields intended for the next session. Avoid
// serializing the entire event, including thoughts and raw tool payloads.
func Markdown(events []*pb.TranscriptEvent) string {
	var out strings.Builder
	out.WriteString("# Previous session\n")
	tools := map[string]tool{}
	lastRole := ""
	lastLink, hasBlock := false, false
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
			// Content blocks without a rendered message, such as unsupported
			// blocks, must not create an empty turn or heading.
			block := chunk.GetContent()
			link, text := block.GetResourceLink(), block.GetText()
			if link == nil && text == "" {
				continue
			}
			if role != lastRole {
				fmt.Fprintf(&out, "\n\n## %s\n\n", role)
				lastLink, hasBlock = false, false
			}
			// Text chunks are stream deltas of one text block and join
			// directly. A resource link is a separate block, so a line
			// boundary keeps it from joining adjacent text or links.
			if link != nil {
				if hasBlock {
					out.WriteByte('\n')
				}
				fmt.Fprintf(&out, "%s (%s)", link.Name, link.Uri)
				lastLink, hasBlock = true, true
			} else {
				if lastLink {
					out.WriteByte('\n')
				}
				out.WriteString(text)
				lastLink, hasBlock = false, true
			}
		case *pb.TranscriptEvent_ToolCall, *pb.TranscriptEvent_ToolCallUpdate:
			call := e.GetToolCall()
			id, content := call.GetToolCallId(), call.GetContent()
			t := tool{call.GetTitle(), call.GetStatus()}
			if update := e.GetToolCallUpdate(); update != nil {
				id = update.ToolCallId
				t = tools[id].merge(update)
				content = update.GetContent().GetItems()
			}
			tools[id] = t
			fmt.Fprintf(&out, "\n\n### Tool %s (%s)\n", t.title, strings.TrimPrefix(t.status.String(), "TOOL_CALL_STATUS_"))
			unifiedItems(&out, content)
		case *pb.TranscriptEvent_Plan:
			out.WriteString("\n\n### Plan\n")
			for _, entry := range v.Plan.GetEntries() {
				fmt.Fprintf(&out, "\n- [%s] %s", strings.TrimPrefix(entry.GetStatus().String(), "PLAN_ENTRY_STATUS_"), entry.GetContent())
			}
		case *pb.TranscriptEvent_PermissionRequest:
			p := v.PermissionRequest
			fmt.Fprintf(&out, "\n\nPermission requested (%s) for %s %s\n", p.PermissionRequestId, p.ToolCallId, p.GetToolCall().GetTitle())
			// The request carries the details of the tool call, such as the
			// proposed edit. A later update that only has a status needs the
			// title, and the diff may be the only record of the edit.
			if update := p.GetToolCall(); update != nil {
				id := p.ToolCallId
				if id == "" {
					id = update.ToolCallId
				}
				tools[id] = tools[id].merge(update)
				unifiedItems(&out, update.GetContent().GetItems())
			}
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

func unifiedItems(out *strings.Builder, items []*pb.ToolCallContent) {
	for _, item := range items {
		if d := item.GetDiff(); d != nil {
			unified(out, d)
		}
	}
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
	fmt.Fprintf(out, "\n~~~diff\n--- %s\n+++ b/%s\n", before, d.Path)
	if d.OldText == nil && d.NewText == "" {
		// An empty new file still needs an entry in the restart transcript.
		out.WriteString("@@ -0,0 +0,0 @@\n")
	} else {
		out.WriteString(agent.ReplacedTextDiff(d.GetOldText(), d.NewText))
	}
	out.WriteString("~~~\n")
}
