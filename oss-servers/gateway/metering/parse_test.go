// SPDX-License-Identifier: Apache-2.0

package metering

import "testing"

func TestGeminiStreamArrayUsage(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		body string
		want Usage
		ok   bool
	}{
		{
			name: "final cumulative summary",
			body: `[{"candidates":[{"content":{"parts":[{"text":"Hel"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2}},{"candidates":[{"content":{"parts":[{"text":"lo"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"thoughtsTokenCount":4,"cachedContentTokenCount":3}}]`,
			want: Usage{Input: 10, Output: 24, Cached: 3, Reasoning: 4},
			ok:   true,
		},
		{
			name: "block reason",
			body: `[{"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":7}}]`,
			want: Usage{Input: 7},
			ok:   true,
		},
		{
			name: "numeric finish reason",
			body: `[{"candidates":[{"content":{"parts":[{"text":"lo"}]},"finishReason":1}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"totalTokenCount":30}}]`,
			want: Usage{Input: 10, Output: 20},
			ok:   true,
		},
		{
			name: "numeric block reason",
			body: `[{"promptFeedback":{"blockReason":1},"usageMetadata":{"promptTokenCount":7,"totalTokenCount":7}}]`,
			want: Usage{Input: 7},
			ok:   true,
		},
		{
			name: "numeric unspecified reason",
			body: `[{"candidates":[{"finishReason":0}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":5,"totalTokenCount":9}}]`,
		},
		{
			name: "string unspecified finish reason",
			body: `[{"candidates":[{"finishReason":"FINISH_REASON_UNSPECIFIED"}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":5,"totalTokenCount":9}}]`,
		},
		{
			name: "string unspecified block reason",
			body: `[{"promptFeedback":{"blockReason":"BLOCK_REASON_UNSPECIFIED"},"usageMetadata":{"promptTokenCount":4}}]`,
		},
		{
			name: "tool use prompt tokens",
			body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"toolUsePromptTokenCount":100,"totalTokenCount":130}}]`,
			want: Usage{Input: 110, Output: 20},
			ok:   true,
		},
		{
			name: "tool use prompt cached tokens outside prompt",
			body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"cachedContentTokenCount":15,"toolUsePromptTokenCount":100,"totalTokenCount":130}}]`,
		},
		{
			name: "tool use prompt and thoughts",
			body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"toolUsePromptTokenCount":100,"thoughtsTokenCount":5,"totalTokenCount":135}}]`,
			want: Usage{Input: 110, Output: 25, Reasoning: 5},
			ok:   true,
		},
		{
			name: "total mismatch",
			body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"toolUsePromptTokenCount":100,"totalTokenCount":125}}]`,
		},
		{
			name: "total with missing component",
			body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"totalTokenCount":30}}]`,
		},
		{
			name: "null total",
			body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"totalTokenCount":null}}]`,
		},
		{
			name: "negative tool use prompt tokens",
			body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"toolUsePromptTokenCount":-1}}]`,
		},
		{
			name: "last reported summary",
			body: `[{"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":5}},{"candidates":[{"finishReason":"STOP"}]}]`,
			want: Usage{Input: 4, Output: 5},
			ok:   true,
		},
		{
			name: "missing usage",
			body: `[{"candidates":[{"finishReason":"STOP"}]}]`,
		},
		{
			name: "missing finish reason",
			body: `[{"candidates":[{"content":{"parts":[{"text":"x"}]}}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":5}}]`,
		},
		{
			name: "error element",
			body: `[{"error":{"code":500,"message":"fail"}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":5}}]`,
		},
		{
			name: "unfinished candidate",
			body: `[{"candidates":[{"finishReason":"STOP"},{"content":{"parts":[{"text":"x"}]}}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":5}}]`,
		},
		{
			name: "invalid summary",
			body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":-1}}]`,
		},
		{
			name: "empty array",
			body: `[]`,
		},
		{
			name: "empty candidates",
			body: `[{"candidates":[],"usageMetadata":{"promptTokenCount":4}}]`,
		},
		{
			name: "malformed element",
			body: `[1,2]`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			usage, ok := Parse([]byte(test.body))
			if ok != test.ok || ok && usage != test.want {
				t.Errorf("usage = %+v, parsed = %t, want %+v, %t", usage, ok, test.want, test.ok)
			}
		})
	}
}

func TestGeminiStreamTerminalEnums(t *testing.T) {
	t.Parallel()
	for event, want := range map[string]bool{
		`{"candidates":[{"finishReason":"STOP"}]}`:                      true,
		`{"candidates":[{"finishReason":1}]}`:                           true,
		`{"candidates":[{"finishReason":0}]}`:                           false,
		`{"candidates":[{"finishReason":"FINISH_REASON_UNSPECIFIED"}]}`: false,
		`{"candidates":[{"finishReason":""}]}`:                          false,
		`{"candidates":[]}`:                                             false,
		`{"promptFeedback":{"blockReason":"SAFETY"}}`:                   true,
		`{"promptFeedback":{"blockReason":1}}`:                          true,
		`{"promptFeedback":{"blockReason":0}}`:                          false,
		`{"promptFeedback":{"blockReason":"BLOCK_REASON_UNSPECIFIED"}}`: false,
		`{"candidates":[{"finishReason":1},{"finishReason":"STOP"}]}`:   true,
		`{"candidates":[{"finishReason":1},{"content":{}}]}`:            false,
		`{}`: false,
	} {
		if got := GeminiStreamComplete([]byte(event)); got != want {
			t.Errorf("%s: complete = %t, want %t", event, got, want)
		}
	}
}

func TestGeminiStreamArrayComplete(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]bool{
		`[{"candidates":[{"finishReason":1}],"usageMetadata":{"promptTokenCount":1}}]`: true,
		`[{"candidates":[{"finishReason":"STOP"}]}]`:                                   true,
		`[{"candidates":[{"finishReason":"FINISH_REASON_UNSPECIFIED"}]}]`:              false,
		`[{"promptFeedback":{"blockReason":"BLOCK_REASON_UNSPECIFIED"}}]`:              false,
		`[{"candidates":[{"content":{}}]}]`:                                            false,
		`[{"error":{"code":500}},{"candidates":[{"finishReason":"STOP"}]}]`:            false,
		`[]`: false,
		`{}`: false,
	} {
		if got := GeminiStreamArrayComplete([]byte(body)); got != want {
			t.Errorf("%s: complete = %t, want %t", body, got, want)
		}
	}
}
