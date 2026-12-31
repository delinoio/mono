// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func chatToolFrame(choice int, calls string) string {
	return fmt.Sprintf("data: {\"choices\":[{\"index\":%d,\"delta\":{\"tool_calls\":[%s]}}]}\r\n\r\n", choice, calls)
}

func TestStreamChatToolCallIdentity(t *testing.T) {
	t.Parallel()
	forecast := `{"id":"a","function":{"name":"forecast","arguments":"{}"}}`
	summary := `{"id":"b","function":{"name":"summary","arguments":"{}"}}`
	separate := chatToolFrame(0, forecast) + chatToolFrame(0, summary)
	allow := Policy{AllowNames: []string{"forecast", "summary"}}
	for _, tt := range []struct {
		name, frames string
		policies     []Policy
		want         error
		events       []Event
	}{
		{
			name: "distinct calls are each allowed", frames: separate, policies: []Policy{allow},
		},
		{
			name: "distinct calls are each checked", frames: separate,
			policies: []Policy{{DenyNames: []string{"summary"}}}, want: ErrBlocked,
			events: []Event{{Rule: "tool.deny_name", Tool: "summary", Outcome: "blocked"}},
		},
		{
			name: "merged spelling is checked for denials", frames: separate,
			policies: []Policy{allow, {DenyNames: []string{"forecastsummary"}}}, want: ErrBlocked,
			events: []Event{{Rule: "tool.deny_name", Tool: "forecastsummary", Outcome: "blocked"}},
		},
		{
			name: "same frame entries are distinct",
			frames: chatToolFrame(0, `{"function":{"name":"forecast"}},{"function":{"name":"summ"}}`) +
				chatToolFrame(0, `{"function":{"name":"ary"}}`),
			policies: []Policy{allow},
		},
		{
			name: "choice state and merged names are independent",
			frames: chatToolFrame(0, `{"id":"a","function":{"name":"fore"}}`) + chatToolFrame(1, summary) +
				chatToolFrame(0, `{"id":"a","function":{"name":"cast"}}`),
			policies: []Policy{allow, {DenyNames: []string{"forecastsummary"}}},
		},
		{
			name: "arguments follow the latest call",
			frames: chatToolFrame(0, forecast) +
				chatToolFrame(0, `{"id":"b","function":{"name":"summary","arguments":"{\"label\":\"sam"}}`) +
				chatToolFrame(0, `{"function":{"arguments":"ple\"}"}}`),
			policies: []Policy{allow, {Rules: []Rule{{ID: "label", Pattern: `^sample$`, Action: Block}}}},
			want:     ErrBlocked,
			events:   []Event{{Rule: "label", Outcome: "blocked"}},
		},
		{
			name: "an indexless fragment can continue the latest indexed call",
			frames: chatToolFrame(0, `{"index":5,"id":"a","function":{"name":"fore"}}`) +
				chatToolFrame(0, `{"function":{"name":"cast"}}`) + chatToolFrame(0, summary),
			policies: []Policy{allow, {DenyNames: []string{"forecastsummary"}}},
		},
		{
			name: "a later explicit index keeps the entries in the frame separate",
			frames: chatToolFrame(0, `{"index":5,"id":"a","function":{"name":"fore"}}`) +
				chatToolFrame(0, `{"function":{"name":"summary"}},{"index":5.0,"function":{"name":"cast"}}`),
			policies: []Policy{allow},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw := []byte(tt.frames + "data: [DONE]\r\n\r\n")
			out, events, err := Response(raw, tt.policies...)
			if err != tt.want || !slices.Equal(events, tt.events) {
				t.Fatalf("events %v, error %v; want %v, %v", events, err, tt.events, tt.want)
			}
			if tt.want == nil && !bytes.Equal(raw, out) {
				t.Fatal("allowed stream changed")
			}
			if tt.want != nil && out != nil {
				t.Fatal("refused stream returned bytes")
			}
		})
	}
}

func TestStreamChatToolNameDenials(t *testing.T) {
	t.Parallel()
	for _, format := range []struct {
		name  string
		frame func(string) string
	}{
		{
			name: "tool_calls",
			frame: func(name string) string {
				return chatToolFrame(0, fmt.Sprintf(`{"index":0,"function":{"name":%q}}`, name))
			},
		},
		{
			name: "function_call",
			frame: func(name string) string {
				return fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"function_call\":{\"name\":%q}}}]}\r\n\r\n", name)
			},
		},
	} {
		t.Run(format.name, func(t *testing.T) {
			for _, tt := range []struct {
				name, first, second string
				block               bool
			}{
				{name: "repeated name", first: "erase", second: "erase", block: true},
				{name: "replacement name", first: "read", second: "erase", block: true},
				{name: "earlier name", first: "erase", second: "read", block: true},
				{name: "split denied name", first: "er", second: "ase", block: true},
				{name: "split allowed name", first: "get_", second: "weather"},
			} {
				t.Run(tt.name, func(t *testing.T) {
					raw := []byte(format.frame(tt.first) + format.frame(tt.second) + "data: [DONE]\r\n\r\n")
					policy := Policy{DenyNames: []string{"erase"}}
					if !tt.block {
						policy.AllowNames = []string{"get_weather"}
					}
					out, events, err := Response(raw, policy)
					if tt.block {
						want := []Event{{Rule: "tool.deny_name", Tool: "erase", Outcome: "blocked"}}
						if out != nil || err != ErrBlocked || !slices.Equal(events, want) {
							t.Fatalf("output present %t, events %v, error %v; want no output, %v, %v", out != nil, events, err, want, ErrBlocked)
						}
					} else if err != nil || len(events) != 0 || !bytes.Equal(raw, out) {
						t.Fatalf("stream changed %t, events %v, error %v", !bytes.Equal(raw, out), events, err)
					}
				})
			}
		})
	}
}

func TestStreamChatIndexedToolCallIDs(t *testing.T) {
	t.Parallel()
	first := chatToolFrame(0, `{"index":0,"id":"a","function":{"name":"fore"}}`)
	second := chatToolFrame(0, `{"index":0,"id":"b","function":{"name":"cast"}}`)
	raw := []byte(first + second)
	out, _, err := Response(raw, Policy{AllowTypes: []string{"function"}})
	if out != nil || err != ErrPayload {
		t.Fatalf("conflicting indexed IDs: %q, %v", out, err)
	}
	out, _, err = Response(raw, Policy{Rules: []Rule{{ID: "none", Pattern: "absent", Action: Block}}})
	if err != nil || !bytes.Equal(raw, out) {
		t.Fatalf("content policy changed the indexed stream: %q, %v", out, err)
	}
	raw = []byte(first + strings.Replace(second, `"id":"b"`, `"id":"a"`, 1))
	out, _, err = Response(raw, Policy{AllowNames: []string{"forecast"}})
	if err != nil || !bytes.Equal(raw, out) {
		t.Fatalf("repeated indexed ID did not continue the call: %q, %v", out, err)
	}
}
