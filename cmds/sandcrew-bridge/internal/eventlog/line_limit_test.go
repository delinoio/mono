// SPDX-License-Identifier: Apache-2.0

package eventlog

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// fixedNow is the event time of the line-size tests. The default clock gives
// the time a JSON form with 0, 3, 6 or 9 fractional digits, so the line length
// of a message chunk would vary between runs by up to nine bytes.
func fixedNow() time.Time {
	return time.Date(2026, time.December, 23, 12, 34, 56, 123456789, time.UTC)
}

func messageChunk(text string) *sandcrewv1.BridgeEvent {
	return &sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_AgentMessageChunk{AgentMessageChunk: &sandcrewv1.ContentChunk{
		Content: &sandcrewv1.ContentBlock{Block: &sandcrewv1.ContentBlock_Text{Text: text}},
	}}}
}

// textLenForLine returns the text length of an ASCII message chunk that makes
// the first line of a new log exactly size bytes. The line length is the text
// length plus a constant, because the offset of a first line has the same
// number of digits for every size near the limit.
func textLenForLine(t *testing.T, size int) int {
	t.Helper()
	// Measure the constant with a text of the limit's magnitude, so the
	// offset has the same number of digits as in the real line.
	probe := size - 2000
	path := filepath.Join(t.TempDir(), "events.jsonl")
	log, err := Open(path, Options{Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	closeLog := closeOnCleanup(t, log)
	if err := log.Append(messageChunk(strings.Repeat("a", probe))); err != nil {
		t.Fatal(err)
	}
	closeLog()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return probe + size - len(data)
}

func TestLineAtTheLimitIsAcceptedAndOneByteAboveIsNot(t *testing.T) {
	t.Parallel()
	n := textLenForLine(t, MaxLineBytes)
	path := filepath.Join(t.TempDir(), "events.jsonl")
	var stdout bytes.Buffer
	log, err := Open(path, Options{Stdout: &stdout, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	closeLog := closeOnCleanup(t, log)

	// One byte above the limit: nothing is written, and the event gets no
	// durable sequence.
	err = log.Append(messageChunk(strings.Repeat("a", n+1)))
	var tooLong *LineTooLongError
	if !errors.Is(err, ErrLineTooLong) || !errors.As(err, &tooLong) || tooLong.Bytes != MaxLineBytes+1 {
		t.Fatalf("append above the limit returned %v", err)
	}
	if strings.Contains(err.Error(), "aaaa") {
		t.Fatal("the error carries event content")
	}
	if log.LastSequence() != 0 || stdout.Len() != 0 {
		t.Fatalf("an oversize event changed the log: sequence %d, stdout %d bytes", log.LastSequence(), stdout.Len())
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatalf("log file after an oversize event: %v, %v", info, err)
	}

	// Exactly the limit, including the newline: accepted unchanged, with the
	// first sequence.
	if err := log.Append(messageChunk(strings.Repeat("a", n))); err != nil {
		t.Fatal(err)
	}
	if log.LastSequence() != 1 || stdout.Len() != MaxLineBytes {
		t.Fatalf("sequence %d, stdout %d bytes, want 1 and %d", log.LastSequence(), stdout.Len(), MaxLineBytes)
	}
	// The next sequence follows without a gap, and its offset adds up.
	if err := log.Append(accepted("next")); err != nil {
		t.Fatal(err)
	}
	closeLog()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, stdout.Bytes()) {
		t.Fatal("stdout and the log differ")
	}
	first, rest, _ := strings.Cut(string(data), "\n")
	if len(first)+1 != MaxLineBytes {
		t.Fatalf("first line has %d bytes with its newline", len(first)+1)
	}
	second, err := Decode([]byte(rest))
	if err != nil {
		t.Fatal(err)
	}
	if second.GetSequence() != 2 || second.GetLogEndOffset() != uint64(len(data)) {
		t.Fatalf("second event has sequence %d and offset %d, want 2 and %d", second.GetSequence(), second.GetLogEndOffset(), len(data))
	}
}

func TestBoundedCloneKeepsTheOriginalAndBoundsFreeFormFields(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("\u00e9", 5000) // 10,000 bytes
	original := &sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_ToolCallUpdate{ToolCallUpdate: &sandcrewv1.ToolCallUpdate{
		ToolCallId: strings.Repeat("i", 5000),
		Title:      proto.String("short title"),
		RawInput:   proto.String(`{"in":"` + strings.Repeat("x", 6000) + `"}`),
		RawOutput:  proto.String(`{"ok":true}`),
		Content: &sandcrewv1.ToolCallContentList{Items: []*sandcrewv1.ToolCallContent{
			{Content: &sandcrewv1.ToolCallContent_Block{Block: &sandcrewv1.ContentBlock{Block: &sandcrewv1.ContentBlock_Text{Text: big}}}},
			{Content: &sandcrewv1.ToolCallContent_Diff{Diff: &sandcrewv1.Diff{Path: "/w/a.go", OldText: proto.String("old"), NewText: big}}},
		}},
	}}}
	before := proto.Clone(original)

	bounded, changed := BoundedClone(original, 4096)
	if !changed {
		t.Fatal("nothing was bounded")
	}
	if !proto.Equal(original, before) {
		t.Fatal("BoundedClone changed the original event")
	}
	update := bounded.(*sandcrewv1.BridgeEvent).GetToolCallUpdate()
	// An identifier is never cut.
	if len(update.GetToolCallId()) != 5000 {
		t.Fatalf("tool call ID has %d bytes", len(update.GetToolCallId()))
	}
	if update.GetTitle() != "short title" || update.GetRawOutput() != `{"ok":true}` {
		t.Fatalf("a field below the cap changed: %q, %q", update.GetTitle(), update.GetRawOutput())
	}
	// A JSON text field stays valid JSON and keeps no content.
	if got := update.GetRawInput(); got != `{"sandcrew_truncated":{"original_bytes":6009}}` || !json.Valid([]byte(got)) {
		t.Fatalf("raw input %q", got)
	}
	text := update.GetContent().GetItems()[0].GetBlock().GetText()
	if want := strings.Repeat("\u00e9", 2048) + "[sandcrew-bridge: 5904 bytes omitted]"; text != want {
		t.Fatalf("bounded text %q", text)
	}
	diff := update.GetContent().GetItems()[1].GetDiff()
	if diff.GetPath() != "/w/a.go" || diff.GetOldText() != "old" || !strings.HasSuffix(diff.GetNewText(), "bytes omitted]") {
		t.Fatalf("diff %v", diff)
	}
	if _, changed := BoundedClone(original, 1<<20); changed {
		t.Fatal("a cap above every field changed the event")
	}
}

func TestBoundedCloneCutsAtACharacterBoundary(t *testing.T) {
	t.Parallel()
	// Each character has three bytes, so a cap of 4 bytes falls inside one.
	bounded, _ := BoundedClone(messageChunk(strings.Repeat("\u20ac", 10)), 4)
	text := bounded.(*sandcrewv1.BridgeEvent).GetAgentMessageChunk().GetContent().GetText()
	if want := "\u20ac[sandcrew-bridge: 27 bytes omitted]"; text != want {
		t.Fatalf("bounded text %q, want %q", text, want)
	}
}
