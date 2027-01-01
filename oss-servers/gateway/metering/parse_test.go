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
