// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"slices"
	"strings"
	"testing"
)

func TestGeminiStreamArray(t *testing.T) {
	const (
		first    = `{"candidates":[{"content":{"parts":[{"text":"Mail test@exa"}]},"index":1.0}]}`
		last     = `{"candidates":[{"content":{"parts":[{"text":"mple.test."}]},"finishReason":"STOP","index":1e0}]}`
		masked   = `{"candidates":[{"content":{"parts":[{"text":"Mail [REDACTED]."}]},"index":1.0}]}`
		empty    = `{"candidates":[{"content":{"parts":[{"text":""}]},"finishReason":"STOP","index":1e0}]}`
		parallel = `{"candidates":[{"content":{"parts":[{"text":"mple.test."}]},"finishReason":"STOP","index":0}]}`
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

func TestGeminiStreamCandidateIndex(t *testing.T) {
	for _, tc := range []struct {
		index string
		err   error
	}{
		{"1.0", nil},
		{"1e0", nil},
		{"0.01E+2", nil},
		{"214748364700e-2", nil},
		{"1e+0000000000000000000000000000000001", nil},
		{"-0e9999999999999999999999999999999999", nil},
		{"0e-9999999999999999999999999999999999", nil},
		{`"1"`, ErrPayload},
		{"-1", ErrPayload},
		{"1.5", ErrPayload},
		{"2147483648", ErrPayload},
		{"1.00000000000000001", ErrPayload},
		{"2147483647.00000001", ErrPayload},
		{"-1e-400", ErrPayload},
		{"1e-400", ErrPayload},
		{"100e9223372036854775807", ErrPayload},
		{"1e9999999999999999999999999999999999", ErrPayload},
		{"1e-9999999999999999999999999999999999", ErrPayload},
	} {
		chunk := `{"candidates":[{"index":` + tc.index + `,"content":{"parts":[{"text":"hello"}]}}]}`
		for _, body := range []string{"[" + chunk + "]", "data: " + chunk + "\n\n"} {
			want := body
			if tc.err != nil {
				want = ""
			}
			for _, policy := range []Policy{denied, block} {
				out, events, err := Response([]byte(body), policy)
				if string(out) != want || len(events) != 0 || err != tc.err {
					t.Errorf("%+v for %q: output %s, events %v, error %v, want %v", policy, body, out, events, err, tc.err)
				}
			}
		}
	}
}

func TestGeminiStreamContentRules(t *testing.T) {
	const (
		first  = `{"candidates":[{"content":{"parts":[{"text":"Consider ","thought":true},{"text":"Answer test@exa"}]}}]}`
		last   = `{"candidates":[{"content":{"parts":[{"text":"carefully.","thought":true},{"text":"mple.test.","thought":false}]}}]}`
		masked = `{"candidates":[{"content":{"parts":[{"text":"Consider ","thought":true},{"text":"Answer [REDACTED]."}]}}]}`
		empty  = `{"candidates":[{"content":{"parts":[{"text":"carefully.","thought":true},{"text":"","thought":false}]}}]}`
	)
	for _, format := range []struct {
		name   string
		encode func(...string) string
	}{
		{"array", func(chunks ...string) string { return "[" + strings.Join(chunks, ",") + "]" }},
		{"SSE", func(chunks ...string) string { return "data: " + strings.Join(chunks, "\n\ndata: ") + "\n\n" }},
	} {
		t.Run(format.name, func(t *testing.T) {
			body := []byte(format.encode(first, last))
			marker := Policy{Rules: []Rule{{ID: "marker", Pattern: `REDACTED`, Action: Block}}}
			for _, policies := range [][]Policy{{email}, {email, marker}} {
				got, events, err := Response(body, policies...)
				if want := format.encode(masked, empty); string(got) != want || err != nil || !slices.Equal(events, []Event{{Rule: "email", Outcome: "masked"}}) {
					t.Errorf("mask with %d policies: output %s, want %s, events %v, error %v", len(policies), got, want, events, err)
				}
			}
			for _, pattern := range []string{`test@example\.test`, `^Answer test@exa$`, `Consider carefully\.`} {
				deny := Policy{Rules: []Rule{{ID: "deny", Pattern: pattern, Action: Block}}}
				got, events, err := Response(body, email, deny)
				if got != nil || err != ErrBlocked || !slices.Contains(events, Event{Rule: "deny", Outcome: "blocked"}) {
					t.Errorf("block %q: output %s, events %v, error %v", pattern, got, events, err)
				}
			}
			maskFragment := Policy{Rules: []Rule{{ID: "suffix", Pattern: `^mple\.test\.$`, Action: Mask}}}
			got, events, err := Response(body, email, maskFragment)
			want := format.encode(strings.Replace(masked, "[REDACTED].", "[REDACTED]", 1), empty)
			wantEvents := []Event{{Rule: "email", Outcome: "masked"}, {Rule: "suffix", Outcome: "masked"}}
			if string(got) != want || err != nil || !slices.Equal(events, wantEvents) {
				t.Errorf("mask assembled and fragment matches: output %s, want %s, events %v, error %v", got, want, events, err)
			}
			malformed := []byte(format.encode(strings.Replace(first, `"thought":true`, `"thought":"true"`, 1), last))
			if got, _, err := Response(malformed, email); got != nil || err != ErrPayload {
				t.Errorf("malformed thought flag: output %s, error %v", got, err)
			}
			if got, events, err := Response(malformed, denied); string(got) != string(malformed) || len(events) != 0 || err != nil {
				t.Errorf("tool-only policy: output %s, events %v, error %v", got, events, err)
			}
		})
	}
}
