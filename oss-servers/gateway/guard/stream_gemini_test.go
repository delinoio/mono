// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"slices"
	"testing"
)

func TestGeminiStreamArray(t *testing.T) {
	const (
		first    = `{"candidates":[{"content":{"parts":[{"text":"Mail test@exa"}]},"index":0}]}`
		last     = `{"candidates":[{"content":{"parts":[{"text":"mple.test."}]},"finishReason":"STOP","index":0e0}]}`
		masked   = `{"candidates":[{"content":{"parts":[{"text":"Mail [REDACTED]."}]},"index":0}]}`
		empty    = `{"candidates":[{"content":{"parts":[{"text":""}]},"finishReason":"STOP","index":0e0}]}`
		parallel = `{"candidates":[{"content":{"parts":[{"text":"mple.test."}]},"finishReason":"STOP","index":1}]}`
	)
	for _, format := range []struct {
		name   string
		encode func(first, last string) string
	}{
		{"array", func(first, last string) string { return " [\n" + first + ",\n" + last + "\n] " }},
		{"SSE", func(first, last string) string { return "data: " + first + "\n\ndata: " + last + "\n\n" }},
	} {
		t.Run(format.name, func(t *testing.T) {
			body := []byte(format.encode(first, last))
			denyEmail := Policy{Rules: []Rule{{ID: "email", Pattern: `test@example\.test`, Action: Block}}}
			got, events, err := Response(body, denyEmail)
			if got != nil || err != ErrBlocked || !slices.Equal(events, []Event{{Rule: "email", Outcome: "blocked"}}) {
				t.Errorf("block: output %s, events %v, error %v", got, events, err)
			}
			got, events, err = Response(body, email)
			want := format.encode(masked, empty)
			if format.name == "array" {
				want = "[" + masked + "," + empty + "]"
			}
			if string(got) != want || err != nil || !slices.Equal(events, []Event{{Rule: "email", Outcome: "masked"}}) {
				t.Errorf("mask: output %s, want %s, events %v, error %v", got, want, events, err)
			}
			for _, raw := range []string{format.encode(first, parallel), " \n" + first + "\n"} {
				got, events, err := Response([]byte(raw), email)
				if string(got) != raw || len(events) != 0 || err != nil {
					t.Errorf("no match: output %s, want %s, events %v, error %v", got, raw, events, err)
				}
			}
		})
	}
}

func TestGeminiStreamArrayToolAndAudio(t *testing.T) {
	const tool = `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"erase","args":{}}}]}}]}`
	const audio = `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"audio/wav","data":"YQ=="}}]}}]}`
	for _, tc := range []struct {
		chunk  string
		policy Policy
		want   Event
	}{
		{tool, denied, Event{Rule: "tool.deny_name", Tool: "erase", Outcome: "blocked"}},
		{audio, email, Event{Rule: "content.audio_output", Outcome: "blocked"}},
	} {
		got, events, err := Response([]byte("[{},"+tc.chunk+"]"), tc.policy)
		if got != nil || err != ErrBlocked || !slices.Equal(events, []Event{tc.want}) {
			t.Errorf("%s: output %s, events %v, error %v", tc.want.Rule, got, events, err)
		}
	}
	body := " [ {}, " + audio + " ] "
	got, events, err := Response([]byte(body), denied)
	if string(got) != body || len(events) != 0 || err != nil {
		t.Errorf("audio with tool-only policy: output %s, events %v, error %v", got, events, err)
	}
}
