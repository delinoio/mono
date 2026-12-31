// SPDX-License-Identifier: FSL-1.1-ALv2

package transcripts

import (
	"strings"
	"testing"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"google.golang.org/protobuf/proto"
)

func TestDecodeJSONLRejectsInvalidLines(t *testing.T) {
	t.Parallel()
	const first = `{"sequence":"1","inputAccepted":{"inputId":"prompt"}}` + "\n"
	for _, tc := range []struct{ name, data string }{
		{"malformed JSON", first + `{"sequence":"2","futureEvent":{"value":}}` + "\n"},
		{"sequence gap", first + `{"sequence":"3","inputAccepted":{}}` + "\n"},
		{"missing sequence", `{"futureEvent":{}}` + "\n"},
		{"zero sequence", `{"sequence":"0","futureEvent":{}}` + "\n"},
		{"missing newline", strings.TrimSuffix(first, "\n")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeJSONL([]byte(tc.data)); err != errEvent {
				t.Fatalf("DecodeJSONL error = %v, want %v", err, errEvent)
			}
		})
	}
}

func TestRestartDiff(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		old        *string
		next, want string
	}{
		{"context", proto.String("1\n2\n3\n4\nold\n"), "1\n2\n3\n4\nnew\n", "--- a/file\n+++ b/file\n@@ -2,4 +2,4 @@\n 2\n 3\n 4\n-old\n+new\n"},
		{"new", nil, "new", "--- /dev/null\n+++ b/file\n@@ -0,0 +1,1 @@\n+new\n\\ No newline at end of file\n"},
		{"empty", nil, "", "--- /dev/null\n+++ b/file\n@@ -0,0 +0,0 @@\n"},
		{"unchanged", proto.String("same"), "same", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			unified(&out, &pb.Diff{Path: "file", OldText: tc.old, NewText: tc.next})
			want := tc.want
			if want != "" {
				want = "\n~~~diff\n" + want + "~~~\n"
			}
			if out.String() != want {
				t.Fatalf("got %q, want %q", out.String(), want)
			}
		})
	}
}

func TestMarkdownPermissionRequestDiff(t *testing.T) {
	t.Parallel()
	events := []*pb.TranscriptEvent{
		{Sequence: 1, Event: &pb.TranscriptEvent_PermissionRequest{PermissionRequest: &pb.PermissionRequest{
			PermissionRequestId: "req-1",
			ToolCallId:          "call-1",
			Options:             []*pb.PermissionOption{{OptionId: "allow", Name: "Allow"}},
			ToolCall: &pb.ToolCallUpdate{
				ToolCallId: "call-1",
				Title:      proto.String("Edit Notes"),
				Content: &pb.ToolCallContentList{Items: []*pb.ToolCallContent{{
					Content: &pb.ToolCallContent_Diff{Diff: &pb.Diff{Path: "notes.md", OldText: proto.String("old\n"), NewText: "new\n"}},
				}}},
				RawInput: proto.String("secret raw input"),
			},
		}}},
		{Sequence: 2, Event: &pb.TranscriptEvent_ToolCallUpdate{ToolCallUpdate: &pb.ToolCallUpdate{
			ToolCallId: "call-1",
			Status:     pb.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED.Enum(),
		}}},
	}
	got := Markdown(events)
	for _, want := range []string{
		"Permission requested (req-1) for call-1 Edit Notes\n",
		"~~~diff\n--- a/notes.md\n+++ b/notes.md\n@@ -1,1 +1,1 @@\n-old\n+new\n~~~\n",
		"### Tool Edit Notes (COMPLETED)\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "secret raw input") {
		t.Fatalf("raw input rendered in %q", got)
	}
	if strings.Index(got, "~~~diff") > strings.Index(got, "- Allow (allow)") {
		t.Fatalf("diff must come before the options in %q", got)
	}
}

func TestMarkdownContentBlockBoundaries(t *testing.T) {
	t.Parallel()
	text := func(s string) *pb.TranscriptEvent {
		return &pb.TranscriptEvent{Event: &pb.TranscriptEvent_AgentMessageChunk{
			AgentMessageChunk: &pb.ContentChunk{Content: &pb.ContentBlock{Block: &pb.ContentBlock_Text{Text: s}}},
		}}
	}
	link := func(name, uri string) *pb.TranscriptEvent {
		return &pb.TranscriptEvent{Event: &pb.TranscriptEvent_AgentMessageChunk{
			AgentMessageChunk: &pb.ContentChunk{Content: &pb.ContentBlock{Block: &pb.ContentBlock_ResourceLink{
				ResourceLink: &pb.ResourceLink{Name: name, Uri: uri},
			}}},
		}}
	}
	for _, tc := range []struct {
		name   string
		events []*pb.TranscriptEvent
		want   string
	}{
		{
			"resource link between text chunks",
			[]*pb.TranscriptEvent{text("Read"), link("note.txt", "file:///note.txt"), text("today")},
			"# Previous session\n\n\n## Agent\n\nRead\nnote.txt (file:///note.txt)\ntoday\n",
		},
		{
			"streamed text chunks",
			[]*pb.TranscriptEvent{text("Hel"), text("lo")},
			"# Previous session\n\n\n## Agent\n\nHello\n",
		},
		{
			"adjacent resource links",
			[]*pb.TranscriptEvent{link("a.txt", "file:///a.txt"), link("b.txt", "file:///b.txt"), text("after")},
			"# Previous session\n\n\n## Agent\n\na.txt (file:///a.txt)\nb.txt (file:///b.txt)\nafter\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Markdown(tc.events); got != tc.want {
				t.Fatalf("Markdown = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMarkdownOmitsUnsupportedOnlyMessages(t *testing.T) {
	t.Parallel()
	const raw = `{"type":"image","data":"raw payload"}`
	unsupported := func() *pb.ContentChunk {
		return &pb.ContentChunk{Content: &pb.ContentBlock{Block: &pb.ContentBlock_Unsupported{Unsupported: raw}}}
	}
	events := []*pb.TranscriptEvent{
		{Sequence: 1, Event: &pb.TranscriptEvent_AgentMessageChunk{AgentMessageChunk: unsupported()}},
		{Sequence: 2, Event: &pb.TranscriptEvent_UserMessageChunk{UserMessageChunk: unsupported()}},
		{Sequence: 3, Event: &pb.TranscriptEvent_AgentMessageChunk{AgentMessageChunk: &pb.ContentChunk{
			Content: &pb.ContentBlock{Block: &pb.ContentBlock_Text{Text: "reply"}},
		}}},
		{Sequence: 4, Event: &pb.TranscriptEvent_AgentMessageChunk{AgentMessageChunk: unsupported()}},
		{Sequence: 5, Event: &pb.TranscriptEvent_AgentMessageChunk{AgentMessageChunk: &pb.ContentChunk{
			Content: &pb.ContentBlock{Block: &pb.ContentBlock_Text{Text: " later"}},
		}}},
	}
	got := Markdown(events)
	const want = "# Previous session\n\n\n## Agent\n\nreply later\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if strings.Contains(got, raw) {
		t.Fatalf("raw unsupported payload rendered in %q", got)
	}
}

func TestMarkdownOmitsOnlyUnsupportedMessage(t *testing.T) {
	t.Parallel()
	got := Markdown([]*pb.TranscriptEvent{{Sequence: 1, Event: &pb.TranscriptEvent_AgentMessageChunk{
		AgentMessageChunk: &pb.ContentChunk{Content: &pb.ContentBlock{Block: &pb.ContentBlock_Unsupported{Unsupported: `{"type":"image"}`}}},
	}}})
	const want = "# Previous session\n\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
