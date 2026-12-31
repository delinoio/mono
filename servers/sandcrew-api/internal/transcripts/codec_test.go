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
