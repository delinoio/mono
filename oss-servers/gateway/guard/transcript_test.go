// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// A frame boundary must not change the decision for an audio transcript.
func TestStreamedAudioTranscriptFrames(t *testing.T) {
	t.Parallel()
	frame := func(index, transcript string) string {
		return `data: {"choices":[{"index":` + index + `,"delta":{"audio":{"transcript":"` + transcript + `"}}}]}` + "\n\n"
	}
	for _, whole := range []struct {
		policy Policy
		text   string
		parts  []string
	}{
		{block, "restricted", []string{"restr", "icted"}},
		{email, "mail x@example.com today", []string{"mail x@exa", "mple.com today"}},
		{email, "no match", []string{"no ", "match"}},
		// A rule must not match a fragment that it does not match in whole.
		{Policy{Rules: []Rule{{ID: "anchor", Pattern: "^restr$", Action: Block}}}, "restricted", []string{"restr", "icted"}},
	} {
		single, singleEvents, singleErr := Response([]byte(frame("0", whole.text)), whole.policy)
		var raw strings.Builder
		for _, part := range whole.parts {
			raw.WriteString(frame("0", part))
		}
		split, splitEvents, splitErr := Response([]byte(raw.String()), whole.policy)
		if splitErr != singleErr || !slices.Equal(splitEvents, singleEvents) || transcripts(t, split) != transcripts(t, single) {
			t.Fatalf("%q: single %s %v %v, split %s %v %v", whole.text, single, singleEvents, singleErr, split, splitEvents, splitErr)
		}
	}
	// Responses transcript events hold the fragment in the delta itself.
	for _, kind := range []string{"response.audio.transcript.delta", "response.audio_transcript.delta", "response.output_audio_transcript.delta"} {
		event := func(delta string) string {
			return `data: {"type":"` + kind + `","output_index":0,"delta":"` + delta + `"}` + "\n\n"
		}
		if out, _, err := Response([]byte(event("restr")+event("icted")), block); out != nil || err != ErrBlocked {
			t.Fatal(kind, out, err)
		}
		raw := event("restr") + event("icted")
		anchor := Policy{Rules: []Rule{{ID: "anchor", Pattern: "^restr$", Action: Block}}}
		if out, events, err := Response([]byte(raw), anchor); err != nil || len(events) != 0 || string(out) != raw {
			t.Fatalf("%s: %s %v %v", kind, out, events, err)
		}
	}
	// Each choice is its own response item.
	raw := frame("0", "restr") + frame("1", "icted")
	if out, events, err := Response([]byte(raw), block); err != nil || len(events) != 0 || string(out) != raw {
		t.Fatalf("joined separate choices: %s %v %v", out, events, err)
	}
}

func transcripts(t *testing.T, stream []byte) string {
	t.Helper()
	var all strings.Builder
	for line := range strings.SplitSeq(string(stream), "\n") {
		payload, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct{ Audio struct{ Transcript string } }
			}
		}
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			t.Fatal(err)
		}
		for _, choice := range chunk.Choices {
			all.WriteString(choice.Delta.Audio.Transcript)
		}
	}
	return all.String()
}
