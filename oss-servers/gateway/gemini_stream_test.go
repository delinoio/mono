// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

type geminiDisconnectedWriter struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w geminiDisconnectedWriter) Write([]byte) (int, error) {
	w.cancel()
	return 0, io.ErrClosedPipe
}

type geminiFlushErrorWriter struct {
	*httptest.ResponseRecorder
	failAt  int
	flushes int
}

func (w *geminiFlushErrorWriter) FlushError() error {
	w.flushes++
	if w.flushes == w.failAt {
		return io.ErrClosedPipe
	}
	w.ResponseRecorder.Flush()
	return nil
}

func TestGeminiStreamMetering(t *testing.T) {
	t.Parallel()
	g, owner, token := operationTestDB(t)
	const path = "/v1beta/models/code:streamGenerateContent"
	const firstEvent = "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"part\"}]}}]}\n\n"
	const finalEvent = "data: {\"candidates\":[{\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":3,\"candidatesTokenCount\":8}}\n\n"
	const provisionalEvent = "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"part\"}]}}],\"usageMetadata\":{\"promptTokenCount\":3,\"candidatesTokenCount\":2}}\n\n"
	const twoCandidatesEvent = "data: {\"candidates\":[{\"index\":0,\"content\":{\"parts\":[{\"text\":\"first\"}]}},{\"index\":1,\"content\":{\"parts\":[{\"text\":\"second\"}]}}]}\n\n"
	const twoCandidatesFinished = "data: {\"candidates\":[{\"index\":0,\"finishReason\":\"STOP\"},{\"index\":1,\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":3,\"candidatesTokenCount\":8}}\n\n"
	const cumulative = `[
  {"candidates":[{"content":{"parts":[{"text":"part"}]}}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}},
  {"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":50000}}
]`
	type fixture struct {
		name, query, contentType, body string
		input, output                  int64
		candidates                     int
		candidateCountJSON             string
		requestSettingsJSON            string
		reportedCharge                 *int64
		deliveryFailure                string
		deliveredPrefix                string
		idempotencyKey                 string
		unary                          bool
		flushAt                        int
	}
	tests := []fixture{
		{name: "default JSON", body: cumulative, output: 50000},
		{name: "explicit JSON", query: "?alt=json", body: cumulative, output: 50000},
		{name: "downstream disconnect", body: cumulative, output: 50000, deliveryFailure: "cancelled"},
		{name: "downstream flush error", body: cumulative, output: 50000, deliveryFailure: "uncertain"},
		{name: "unary final flush error", unary: true, body: `{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`, output: 8, deliveryFailure: "uncertain"},
		{name: "SSE final flush error", query: "?alt=sse", contentType: "text/event-stream", body: firstEvent + finalEvent, output: 8, deliveryFailure: "uncertain", flushAt: 2},
		{name: "SSE first flush error", query: "?alt=sse", contentType: "text/event-stream", body: firstEvent + finalEvent, deliveredPrefix: firstEvent, output: 8, deliveryFailure: "uncertain", idempotencyKey: "verified-sse-flush"},
		{name: "SSE flush with only provisional usage", query: "?alt=sse", contentType: "text/event-stream", body: provisionalEvent + "data: {\"candidates\":[{\"finishReason\":\"STOP\",\"content\":{\"parts\":[{\"text\":\"more\"}]}}]}\n\n", deliveredPrefix: provisionalEvent, output: -1, deliveryFailure: "uncertain"},
		{name: "SSE flush with unfinished candidate", query: "?alt=sse", contentType: "text/event-stream", body: twoCandidatesEvent + finalEvent, deliveredPrefix: twoCandidatesEvent, candidates: 2, output: -1, deliveryFailure: "uncertain"},
		{name: "SSE flush with unspecified finish", query: "?alt=sse", contentType: "text/event-stream", body: firstEvent + "data: {\"candidates\":[{\"finishReason\":\"FINISH_REASON_UNSPECIFIED\"}],\"usageMetadata\":{\"promptTokenCount\":3,\"candidatesTokenCount\":8}}\n\n", deliveredPrefix: firstEvent, output: -1, deliveryFailure: "uncertain"},
		{name: "SSE flush with numeric finish", query: "?alt=sse", contentType: "text/event-stream", body: firstEvent + "data: {\"candidates\":[{\"finishReason\":1}],\"usageMetadata\":{\"promptTokenCount\":3,\"candidatesTokenCount\":8}}\n\n", deliveredPrefix: firstEvent, output: 8, deliveryFailure: "uncertain"},
		{name: "SSE flush with exponent finish", query: "?alt=sse", contentType: "text/event-stream", body: firstEvent + "data: {\"candidates\":[{\"finishReason\":1e0}],\"usageMetadata\":{\"promptTokenCount\":3,\"candidatesTokenCount\":8}}\n\n", deliveredPrefix: firstEvent, output: 8, deliveryFailure: "uncertain"},
		{name: "SSE flush with exponent candidate count", query: "?alt=sse", contentType: "text/event-stream", body: twoCandidatesEvent + twoCandidatesFinished, deliveredPrefix: twoCandidatesEvent, candidateCountJSON: "2e0", output: 8, deliveryFailure: "uncertain"},
		{name: "SSE flush with quoted candidate count", query: "?alt=sse", contentType: "text/event-stream", body: twoCandidatesEvent + twoCandidatesFinished, deliveredPrefix: twoCandidatesEvent, candidateCountJSON: `"2"`, output: 8, deliveryFailure: "uncertain", idempotencyKey: "protojson-sse-flush"},
		{name: "SSE flush with fractional candidate count", query: "?alt=sse", contentType: "text/event-stream", body: twoCandidatesEvent + twoCandidatesFinished, deliveredPrefix: twoCandidatesEvent, candidateCountJSON: "2.0000000000000000001", output: -1, deliveryFailure: "uncertain"},
		{name: "SSE flush with overflowing candidate count", query: "?alt=sse", contentType: "text/event-stream", body: twoCandidatesEvent + twoCandidatesFinished, deliveredPrefix: twoCandidatesEvent, candidateCountJSON: "2147483648", output: -1, deliveryFailure: "uncertain"},
		{name: "SSE flush with nonnumeric candidate count", query: "?alt=sse", contentType: "text/event-stream", body: twoCandidatesEvent + twoCandidatesFinished, deliveredPrefix: twoCandidatesEvent, candidateCountJSON: `"two"`, output: -1, deliveryFailure: "uncertain"},
		{name: "SSE flush with quoted count and unfinished candidate", query: "?alt=sse", contentType: "text/event-stream", body: twoCandidatesEvent + finalEvent, deliveredPrefix: twoCandidatesEvent, candidateCountJSON: `"2e0"`, output: -1, deliveryFailure: "uncertain"},
		{name: "numeric enum", query: "?$alt=json%3Benum-encoding%3Dint", body: `[{"candidates":[{"finishReason":1}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}]`, output: 8},
		{name: "decimal enum", query: "?$alt=json%3Benum-encoding%3Dint", body: `[{"candidates":[{"finishReason":1.0}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}]`, output: 8},
		{name: "decimal numeric block", body: `[{"promptFeedback":{"blockReason":1.0},"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":0}}]`, output: 0},
		{name: "exponent candidate index", body: `[{"candidates":[{"index":0,"finishReason":"STOP"},{"index":"1e0","finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}]`, candidates: 2, output: 8},
		{name: "unknown numeric enum", body: `[{"candidates":[{"finishReason":99}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}]`, output: -1},
		{name: "unknown named enum", body: `[{"candidates":[{"finishReason":"FUTURE_REASON"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}]`, output: -1},
		{name: "malformed enum string", body: `[{"candidates":[{"finishReason":"1.5"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}]`, output: -1},
		{name: "fractional enum", body: `[{"candidates":[{"finishReason":1.0000000000000000001}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}]`, output: -1},
		{name: "overflowing enum", body: `[{"candidates":[{"finishReason":2147483648}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}]`, output: -1},
		{name: "decimal unspecified enum", body: `[{"candidates":[{"finishReason":0.0}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}]`, output: -1},
		{name: "usage after block", body: `[{"promptFeedback":{"blockReason":"SAFETY"}},{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":0}}]`, output: 0},
		{name: "SSE", query: "?alt=sse", contentType: "text/event-stream", body: "data: {\"candidates\":[{\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":3,\"candidatesTokenCount\":5}}\n\n", output: 5},
		{name: "ordinary SSE reported cost", query: "?alt=sse", contentType: "text/event-stream", body: "data: {\"candidates\":[{\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":3,\"candidatesTokenCount\":5,\"cost\":0.000017}}\n\n", input: 3, output: 5, reportedCharge: new(int64(17))},
		{name: "ordinary SSE explicit zero without counts", query: "?alt=sse", contentType: "text/event-stream", body: "data: {\"candidates\":[{\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"cost\":\"0\"}}\n\n", reportedCharge: new(int64(0))},
		{name: "no usage", body: `[{"candidates":[{"finishReason":"STOP"}]}]`, output: -1},
		{name: "usage before final output", body: `[{"candidates":[{"content":{"parts":[{"text":"part"}]}}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}},{"candidates":[{"content":{"parts":[{"text":"more"}]},"finishReason":"STOP"}]}]`, output: -1},
		{name: "usage after final output", body: `[{"candidates":[{"finishReason":"STOP"}]},{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}]`, output: 8},
		{name: "missing final output count", body: `[{"candidates":[{"content":{"parts":[{"text":"part"}]}}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}},{"candidates":[{"content":{"parts":[{"text":"more"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3}}]`, output: -1},
		{name: "output with zero reported tokens", body: `[{"candidates":[{"content":{"parts":[{"text":"answer"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":0,"totalTokenCount":3}}]`, output: -1},
		{name: "final candidate count decreases", body: `[{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4}}]`, output: -1},
		{name: "one candidate unfinished", body: `[{"candidates":[{"index":0,"content":{"parts":[{"text":"first"}]}},{"index":1,"content":{"parts":[{"text":"second"}]}}]},{"candidates":[{"index":0,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4}}]`, output: -1},
		{name: "candidates finish in separate frames", body: `[{"candidates":[{"index":0,"content":{"parts":[{"text":"first"}]}},{"index":1,"content":{"parts":[{"text":"second"}]}}]},{"candidates":[{"index":0,"finishReason":"STOP"}]},{"candidates":[{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4}}]`, candidates: 2, output: 4},
		{name: "requested candidate missing", body: `[{"candidates":[{"index":0,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4}}]`, candidates: 2, output: -1},
		{name: "candidate tokens exceed aggregate", body: `[{"candidates":[{"tokenCount":50,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5,"totalTokenCount":8}}]`, output: -1},
		{name: "combined candidate tokens exceed aggregate", body: `[{"candidates":[{"index":0,"tokenCount":3,"finishReason":"STOP"}]},{"candidates":[{"index":1,"tokenCount":3,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5,"totalTokenCount":8}}]`, candidates: 2, output: -1},
		{name: "consistent candidate tokens and modality breakdown", body: `[{"candidates":[{"index":0,"tokenCount":3,"finishReason":"STOP"}]},{"candidates":[{"index":1,"tokenCount":3,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":6,"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":4},{"modality":"IMAGE","tokenCount":2}],"totalTokenCount":9}}]`, candidates: 2, output: 6},
		{name: "tool modality details without scalar", body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5,"toolUsePromptTokensDetails":[{"modality":"TEXT","tokenCount":1000}]}}]`, output: -1},
		{name: "earlier prompt details exceed final count", body: `[{"usageMetadata":{"promptTokensDetails":[{"modality":"TEXT","tokenCount":2},{"modality":"IMAGE","tokenCount":2}]}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5}}]`, output: -1},
		{name: "final modality replaces earlier evidence", body: `[{"usageMetadata":{"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":4}]}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4,"candidatesTokensDetails":[{"modality":"IMAGE","tokenCount":4}],"totalTokenCount":7}}]`, output: -1},
		{name: "final modality count decreases", body: `[{"usageMetadata":{"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":4}]}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8,"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":2},{"modality":"IMAGE","tokenCount":4}],"totalTokenCount":11}}]`, output: -1},
		{name: "final aggregate covers omitted details", body: `[{"usageMetadata":{"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":4}]}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4,"totalTokenCount":7}}]`, output: 4},
		{name: "final aggregate covers both modalities", body: `[{"usageMetadata":{"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":4}]}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8,"candidatesTokensDetails":[{"modality":"IMAGE","tokenCount":4}],"totalTokenCount":11}}]`, output: 8},
		{name: "named and numeric modalities agree", body: `[{"usageMetadata":{"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":4}]}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4,"candidatesTokensDetails":[{"modality":1,"tokenCount":4}],"totalTokenCount":7}}]`, output: 4},
		{name: "default modality becomes explicit", body: `[{"usageMetadata":{"candidatesTokensDetails":[{"tokenCount":4}]}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4,"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":4}],"totalTokenCount":7}}]`, output: 4},
		{name: "thought signature without answer text", body: `[{"candidates":[{"content":{"parts":[{"text":"","thoughtSignature":"dGhvdWdodA=="}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"thoughtsTokenCount":10,"totalTokenCount":13}}]`, output: 10},
		{name: "answer and thought signature", body: `[{"candidates":[{"content":{"parts":[{"text":"answer","thoughtSignature":"dGhvdWdodA=="}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5,"thoughtsTokenCount":10,"totalTokenCount":18}}]`, output: 15},
		{name: "tool usage", body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"toolUsePromptTokenCount":1000,"candidatesTokenCount":5,"totalTokenCount":1008}}]`, input: 1003, output: 5},
		{name: "cached input and thoughts", body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"cachedContentTokenCount":2,"candidatesTokenCount":5,"thoughtsTokenCount":4,"totalTokenCount":12}}]`, output: 9},
		{name: "inconsistent usage total", body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":50003}}]`, output: -1},
		{name: "overflowing tool usage", body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"toolUsePromptTokenCount":9223372036854775807,"candidatesTokenCount":2}}]`, output: -1},
		{name: "no finish reason", body: `[{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5}}]`, output: -1},
		{name: "unspecified finish", body: `[{"candidates":[{"finishReason":0}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5}}]`, output: -1},
		{name: "error element", body: `[{"error":{"code":500}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5}}]`, output: -1},
		{name: "invalid final usage", body: `[{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":-1}}]`, output: -1},
		{name: "truncated JSON", body: strings.TrimSuffix(cumulative, "]"), output: -1},
		{name: "unexpected object", body: `{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5}}`, output: -1},
	}
	// Both transports need the same evidence even when a delivery failure
	// prevents the client from seeing the terminal frame.
	const finishedPair = `"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}]`
	const finishedUsage = `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`
	const finalCharge = `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8,"cost":0.000017}}`
	for _, tc := range []struct {
		name, first, middle, last string
		requestSettings           string
		input, output             int64
		reportedCharge            *int64
	}{
		{
			name:   "equivalent ProtoJSON counts",
			first:  `{"candidates":[{"index":"0","tokenCount":"3e0","content":{"parts":[{"text":"first"}]}},{"index":1.0,"tokenCount":3.0,"content":{"parts":[{"text":"second"}]}}],"usageMetadata":{"candidatesTokenCount":"6","candidatesTokensDetails":[{"modality":"TEXT","tokenCount":"6e0"}],"toolUsePromptTokensDetails":[{"modality":"TEXT","tokenCount":2.0}]}}`,
			last:   `{"candidates":[{"index":0,"finishReason":1.0},{"index":"1e0","finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":"30e-1","cachedContentTokenCount":1.0,"toolUsePromptTokenCount":"2","candidatesTokenCount":60e-1,"candidatesTokensDetails":[{"modality":1e0,"tokenCount":6.0}],"thoughtsTokenCount":"4.0","totalTokenCount":"15e0"}}`,
			input:  5,
			output: 10,
		},
		{
			name:   "earlier aggregate exceeds final count",
			first:  `{"usageMetadata":{"candidatesTokenCount":"7.0"}}`,
			last:   `{"candidates":[{"index":0,"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":6}}`,
			output: -1,
		},
		{
			name:   "earlier candidate tokens exceed final aggregate",
			first:  `{"candidates":[{"index":0,"tokenCount":"7e0"}]}`,
			last:   `{"candidates":[{"index":0,"tokenCount":1,"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":6}}`,
			output: -1,
		},
		{
			name:   "earlier tool details exceed final aggregate",
			first:  `{"usageMetadata":{"toolUsePromptTokensDetails":[{"modality":"TEXT","tokenCount":"7e0"}]}}`,
			last:   `{"candidates":[{"index":0,"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":6,"toolUsePromptTokenCount":6}}`,
			output: -1,
		},
		{
			name:   "two text candidates with one output token",
			first:  `{"candidates":[{"index":0,"content":{"parts":[{"text":"first"}]}},{"index":1,"content":{"parts":[{"text":"second"}]}}]}`,
			last:   `{"candidates":[{"index":0,"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1,"thoughtsTokenCount":4,"totalTokenCount":8}}`,
			output: -1,
		},
		{
			name:   "candidate count and text floor share allowance",
			first:  `{"candidates":[{"index":0,"tokenCount":3,"content":{"parts":[{"text":"first"}]}},{"index":1,"content":{"parts":[{"text":"second"}]}}]}`,
			last:   `{"candidates":[{"index":0,"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":3}}`,
			output: -1,
		},
		{
			name:   "repeated fragments and thought text",
			first:  `{"candidates":[{"index":0,"content":{"parts":[{"text":"f"},{"text":"irst"}]}},{"index":1,"content":{"parts":[{"text":"thought","thought":true},{"text":""}]}}]}`,
			last:   `{"candidates":[{"index":0,"finishReason":"STOP","content":{"parts":[{"text":"!"}]}},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1,"thoughtsTokenCount":1,"totalTokenCount":5}}`,
			output: 2,
		},
		{
			name:   "fractional earlier aggregate",
			first:  `{"usageMetadata":{"candidatesTokenCount":"6.0000000000000000001"}}`,
			last:   `{"candidates":[{"index":0,"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":6}}`,
			output: -1,
		},
		{
			name:   "overflowing earlier aggregate",
			first:  `{"usageMetadata":{"candidatesTokenCount":2147483648.0}}`,
			last:   `{"candidates":[{"index":0,"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":6}}`,
			output: -1,
		},
		{
			name:   "overflowing final aggregate",
			first:  `{"usageMetadata":{"candidatesTokenCount":6}}`,
			last:   `{"candidates":[{"index":0,"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2147483648}}`,
			output: -1,
		},
		{
			name:   "fractional candidate count",
			first:  `{"candidates":[{"index":0,"tokenCount":"2.01"}]}`,
			last:   `{"candidates":[{"index":0,"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":6}}`,
			output: -1,
		},
		{
			name:   "aliases original protobuf names",
			first:  `{"candidates":[{"token_count":"3","content":{"parts":[{"text":"first"}]}},{"index":1,"token_count":3}],"usage_metadata":{"candidates_token_count":6,"candidates_tokens_details":[{"modality":"TEXT","token_count":6}],"tool_use_prompt_tokens_details":[{"modality":"TEXT","token_count":2}]}}`,
			last:   `{"candidates":[{"finish_reason":"STOP"},{"index":1,"finish_reason":1}],"usage_metadata":{"prompt_token_count":3,"cached_content_token_count":1,"tool_use_prompt_token_count":2,"candidates_token_count":6,"thoughts_token_count":4,"total_token_count":15}}`,
			input:  5,
			output: 10,
		},
		{
			name:   "aliases mixed spellings in and across frames",
			first:  `{"candidates":[{"token_count":3}],"usage_metadata":{"candidatesTokenCount":6,"candidates_tokens_details":[{"modality":"TEXT","tokenCount":4}]}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finish_reason":"STOP","tokenCount":3}],"usageMetadata":{"prompt_token_count":3,"candidates_token_count":6,"candidatesTokensDetails":[{"modality":"IMAGE","token_count":2}],"totalTokenCount":9}}`,
			output: 6,
		},
		{
			name:   "aliases earlier aggregate exceeds final count",
			first:  `{"usage_metadata":{"candidates_token_count":7}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":6}}`,
			output: -1,
		},
		{
			name:   "aliases earlier candidate tokens exceed final aggregate",
			first:  `{"candidates":[{"token_count":7}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":6}}`,
			output: -1,
		},
		{
			name:   "aliases earlier modality and final modality exceed final aggregate",
			first:  `{"usage_metadata":{"candidates_tokens_details":[{"modality":"TEXT","token_count":4}]}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4,"candidatesTokensDetails":[{"modality":"IMAGE","tokenCount":4}]}}`,
			output: -1,
		},
		{
			name:   "aliases earlier usage objects conflict",
			first:  `{"usageMetadata":{"candidatesTokenCount":3},"usage_metadata":{"candidates_token_count":7}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":6}}`,
			output: -1,
		},
		{
			name:   "aliases earlier scalar counts conflict",
			first:  `{"usageMetadata":{"candidatesTokenCount":3,"candidates_token_count":7}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":6}}`,
			output: -1,
		},
		{
			name:   "aliases earlier detail counts conflict",
			first:  `{"usageMetadata":{"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":3,"token_count":7}]}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":6}}`,
			output: -1,
		},
		{
			name:   "aliases final finish reasons conflict",
			first:  `{"candidates":[{"content":{"parts":[{"text":"first"}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP","finish_reason":"FINISH_REASON_UNSPECIFIED"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":6}}`,
			output: -1,
		},
		{
			name:   "aliases prompt block",
			first:  `{"prompt_feedback":{"block_reason":"SAFETY"}}`,
			last:   `{"usageMetadata":{"prompt_token_count":3,"total_token_count":3}}`,
			output: 0,
		},
		{
			name:   "modalities answer text and reported image count exceed aggregate",
			first:  `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}],"usageMetadata":{"candidatesTokensDetails":[{"modality":"IMAGE","tokenCount":4}]}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4}}`,
			output: -1,
		},
		{
			name:   "modalities answer text and reported image count fit aggregate",
			first:  `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}],"usageMetadata":{"candidatesTokensDetails":[{"modality":"IMAGE","tokenCount":4}]}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5}}`,
			output: 5,
		},
		{
			name:   "modalities image and reported text count exceed aggregate",
			first:  `{"candidates":[{"content":{"parts":[{"inline_data":{"mime_type":"image/png","data":"AA=="}}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4,"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":4}]}}`,
			output: -1,
		},
		{
			name:   "modalities text and image in one candidate need two tokens",
			first:  `{"candidates":[{"tokenCount":1,"content":{"parts":[{"text":"answer"},{"file_data":{"mime_type":"image/png","file_uri":"https://example.invalid/image"}}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1}}`,
			output: -1,
		},
		{
			name:   "modalities overlapping counts are included once",
			first:  `{"candidates":[{"tokenCount":2,"content":{"parts":[{"text":"answer"},{"inlineData":{"mimeType":"image/png","data":"AA=="}}]}}],"usageMetadata":{"candidatesTokensDetails":[{"modality":"IMAGE","tokenCount":1}]}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":1},{"modality":"IMAGE","tokenCount":1}]}}`,
			output: 2,
		},
		{
			name:   "completion null camel usage keeps the summary",
			first:  `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			last:   `{"usageMetadata":null}`,
			output: 8,
		},
		{
			name:   "completion null snake usage keeps the summary",
			first:  `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			last:   `{"usage_metadata":null}`,
			output: 8,
		},
		{
			name:   "completion null camel block reason keeps the summary",
			first:  `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			last:   `{"promptFeedback":{"blockReason":null}}`,
			output: 8,
		},
		{
			name:   "completion null snake block reason keeps the summary",
			first:  `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			last:   `{"prompt_feedback":{"block_reason":null}}`,
			output: 8,
		},
		{
			name:   "completion optional null counts are unset",
			first:  `{"candidates":[{"content":{"parts":[{"text":"first"}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8,"cached_content_token_count":null,"totalTokenCount":null}}`,
			output: 8,
		},
		{
			name:   "completion required null prompt count stays unknown",
			first:  `{"candidates":[{"content":{"parts":[{"text":"first"}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"prompt_token_count":null,"candidatesTokenCount":8}}`,
			output: -1,
		},
		{
			name:   "completion null usage alias still conflicts",
			first:  `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			last:   `{"usageMetadata":null,"usage_metadata":{"promptTokenCount":3,"candidatesTokenCount":1}}`,
			output: -1,
		},
		{
			name:            "completion null candidate count alias still conflicts",
			requestSettings: `"generationConfig":{"candidateCount":null,"candidate_count":1}`,
			first:           `{"candidates":[{"content":{"parts":[{"text":"first"}]}}]}`,
			last:            `{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			output:          -1,
		},
		{
			name:            "completion two null candidate count aliases conflict",
			requestSettings: `"generation_config":{"candidateCount":null,"candidate_count":null}`,
			first:           `{"candidates":[{"content":{"parts":[{"text":"first"}]}}]}`,
			last:            `{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			output:          -1,
		},
		{
			name:            "completion null generation config alias still conflicts",
			requestSettings: `"generationConfig":{"candidateCount":1},"generation_config":null`,
			first:           `{"candidates":[{"content":{"parts":[{"text":"first"}]}}]}`,
			last:            `{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			output:          -1,
		},
		{
			name:            "completion single null candidate count keeps default",
			requestSettings: `"generation_config":{"candidate_count":null}`,
			first:           `{"candidates":[{"content":{"parts":[{"text":"first"}]}}]}`,
			last:            `{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			output:          8,
		},
		{
			name:            "completion single null generation config keeps default",
			requestSettings: `"generation_config":null`,
			first:           `{"candidates":[{"content":{"parts":[{"text":"first"}]}}]}`,
			last:            `{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			output:          8,
		},
		{
			name:   "completion prompt block conflicts with candidate output",
			first:  `{"prompt_feedback":{"block_reason":"SAFETY"}}`,
			last:   `{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8,"totalTokenCount":11}}`,
			output: -1,
		},
		{
			name:   "completion prompt block can report prompt and thought tokens",
			first:  `{"promptFeedback":{"blockReason":"SAFETY"}}`,
			last:   `{"usage_metadata":{"prompt_token_count":3,"candidates_token_count":0,"thoughts_token_count":4,"total_token_count":7}}`,
			output: 4,
		},
		{
			name:   "completion disjoint prompt and cache modalities exceed aggregate",
			first:  `{"usage_metadata":{"cache_tokens_details":[{"modality":"IMAGE","token_count":4}]}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":6,"cachedContentTokenCount":4,"promptTokensDetails":[{"modality":"TEXT","tokenCount":6}],"candidatesTokenCount":8}}`,
			output: -1,
		},
		{
			name:   "completion disjoint prompt and cache modalities fit aggregate",
			first:  `{"usage_metadata":{"cache_tokens_details":[{"modality":"IMAGE","token_count":4}]}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"cachedContentTokenCount":4,"promptTokensDetails":[{"modality":"TEXT","tokenCount":6}],"candidatesTokenCount":8}}`,
			input:  10,
			output: 8,
		},
		{
			name:   "completion prompt modality cannot be smaller than its cached subset",
			first:  `{"usage_metadata":{"cache_tokens_details":[{"modality":"IMAGE","token_count":4}]}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"cachedContentTokenCount":4,"promptTokensDetails":[{"modality":"TEXT","tokenCount":6},{"modality":"IMAGE","tokenCount":2}],"candidatesTokenCount":8}}`,
			output: -1,
		},
		{
			name:   "completion overlapping prompt and cache modalities are included once",
			first:  `{"usageMetadata":{"cacheTokensDetails":[{"modality":"IMAGE","tokenCount":4}]}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usage_metadata":{"prompt_token_count":10,"cached_content_token_count":4,"prompt_tokens_details":[{"modality":"TEXT","token_count":6},{"modality":"IMAGE","token_count":4}],"candidates_token_count":8}}`,
			input:  10,
			output: 8,
		},
		{
			name:   "accounting two tool candidates need two output tokens",
			first:  `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"lookup","args":{"items":[null]}}}]}},{"index":1,"content":{"parts":[{"tool_call":{"tool_type":"URL_CONTEXT","args":{}}}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1}}`,
			output: -1,
		},
		{
			name:   "accounting tool evidence adds to another candidate's count",
			first:  `{"candidates":[{"tokenCount":4},{"index":1,"content":{"parts":[{"function_call":{"name":"lookup"}}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4}}`,
			output: -1,
		},
		{
			name:   "accounting text and repeated calls overlap for one candidate",
			first:  `{"candidates":[{"content":{"parts":[{"text":"answer"},{"functionCall":{"name":"lookup"}},{"functionCall":{"name":"lookup","args":{"value":null}}}]}},{"index":1,"content":{"parts":[{"toolCall":{"toolType":"URL_CONTEXT"}}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}}`,
			output: 2,
		},
		{
			name:   "accounting thought call and empty call add no candidate minimum",
			first:  `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"lookup"},"thought":true},{"function_call":{}}]}},{"index":1,"content":{"parts":[{"text":"answer"}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1,"thoughtsTokenCount":1}}`,
			output: 2,
		},
		{
			name:   "accounting null candidate entry cannot be completed later",
			first:  `{"candidates":[null,{"index":1,"content":{"parts":[{"text":"answer"}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			output: -1,
		},
		{
			name:   "accounting null content part leaves usage unknown",
			first:  `{"candidates":[{"content":{"parts":[null,{"text":"answer"}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			output: -1,
		},
		{
			name:   "accounting null prompt modality entry leaves usage unknown",
			first:  `{"usage_metadata":{"prompt_tokens_details":[null,{"modality":"TEXT","token_count":3}]}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			output: -1,
		},
		{
			name:   "accounting null cache modality entry leaves usage unknown",
			first:  `{"usageMetadata":{"cacheTokensDetails":[null]}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			output: -1,
		},
		{
			name:   "accounting null tool modality entry leaves usage unknown",
			first:  `{"usageMetadata":{"toolUsePromptTokensDetails":[null]}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			output: -1,
		},
		{
			name:   "accounting null candidate modality entry leaves usage unknown",
			first:  `{"usageMetadata":{"candidatesTokensDetails":[null]}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			output: -1,
		},
		{
			name:   "accounting optional repeated fields can be null",
			first:  `{"candidates":null,"usage_metadata":{"prompt_tokens_details":null,"cache_tokens_details":null,"tool_use_prompt_tokens_details":null,"candidates_tokens_details":null}}`,
			last:   `{"candidates":[{"finishReason":"STOP","content":{"parts":null}},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			output: 8,
		},
		{
			name:           "accounting final numeric cost overrides rates",
			first:          `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}]}`,
			last:           `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8,"cost":0.000029}}`,
			input:          3,
			output:         8,
			reportedCharge: new(int64(29)),
		},
		{
			name:           "accounting final quoted cost alone establishes spend",
			first:          `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}]}`,
			last:           `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usage_metadata":{"cost":"1.7e-5"}}`,
			reportedCharge: new(int64(17)),
		},
		{
			name:           "accounting final cost preserves supplied partial quantities",
			first:          `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}]}`,
			last:           `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usage_metadata":{"cost":0.000017,"candidates_token_count":8}}`,
			output:         8,
			reportedCharge: new(int64(17)),
		},
		{
			name:           "accounting explicit zero cost overrides rates",
			first:          `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}]}`,
			last:           `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8,"cost":"0"}}`,
			input:          3,
			output:         8,
			reportedCharge: new(int64(0)),
		},
		{
			name:   "accounting malformed cost cannot fall back to rates",
			first:  `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8,"cost":false}}`,
			output: -1,
		},
		{
			name:   "accounting negative cost cannot fall back to rates",
			first:  `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8,"cost":-0.1}}`,
			output: -1,
		},
		{
			name:   "accounting overflowing cost cannot fall back to rates",
			first:  `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8,"cost":"1e30"}}`,
			output: -1,
		},
		{
			name:   "accounting null cost cannot establish zero spend",
			first:  `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"cost":null}}`,
			output: -1,
		},
		{
			name:   "accounting early cost cannot settle later output",
			first:  `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}],"usageMetadata":{"cost":0.000017}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}]}`,
			output: -1,
		},
		{
			name:   "accounting final cost cannot prove candidate completion",
			first:  `{"candidates":[{"content":{"parts":[{"text":"answer"}]}},{"index":1,"content":{"parts":[{"text":"unfinished"}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"cost":0.000017}}`,
			output: -1,
		},
		{
			name:   "accounting final cost cannot override contradictory counts",
			first:  `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"lookup"}}]}},{"index":1,"content":{"parts":[{"toolCall":{"toolType":"URL_CONTEXT"}}]}}]}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1,"cost":0.000017}}`,
			output: -1,
		},
		{
			name:   "accounting final cost cannot override earlier malformed quantities",
			first:  `{"usageMetadata":{"candidatesTokenCount":-1}}`,
			last:   `{"candidates":[{"finishReason":"STOP"},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"cost":0.000017}}`,
			output: -1,
		},
		{
			name:           "accounting prompt block can settle a final explicit charge",
			first:          `{"prompt_feedback":{"block_reason":"SAFETY"}}`,
			last:           `{"usage_metadata":{"cost":"0.000017"}}`,
			reportedCharge: new(int64(17)),
		},
		{
			name:   "accounting block and cost cannot erase prior candidate usage",
			first:  `{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}}`,
			last:   `{"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"cost":0.000017}}`,
			output: -1,
		},
		{
			name:  "transition terminal charge survives omission",
			first: finalCharge, last: `{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`,
			input: 3, output: 8, reportedCharge: new(int64(17)),
		},
		{
			name:  "transition terminal zero survives omission",
			first: `{` + finishedPair + `,"usageMetadata":{"cost":"0"}}`,
			last:  `{"usage_metadata":{"prompt_token_count":3,"candidates_token_count":8}}`,
			input: 3, output: 8, reportedCharge: new(int64(0)),
		},
		{
			name:  "transition terminal costs compare by decimal value",
			first: finalCharge, last: `{"usage_metadata":{"prompt_token_count":3,"candidates_token_count":8,"cost":"17e-6"}}`,
			input: 3, output: 8, reportedCharge: new(int64(17)),
		},
		{
			name:  "transition conflicting terminal cost survives a later match",
			first: finalCharge, middle: `{"usageMetadata":{"cost":0}}`,
			last: `{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8,"cost":0.000017}}`, output: -1,
		},
		{
			name:  "transition different exact costs can round to the same micros",
			first: `{` + finishedPair + `,"usageMetadata":{"cost":"0.0000171"}}`,
			last:  `{"usageMetadata":{"cost":"0.0000174"}}`, output: -1,
		},
		{
			name:  "transition provisional cost does not become terminal evidence",
			first: `{"candidates":[{"content":{"parts":[{"text":"part"}]}}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"cost":0.000007}}`,
			last:  finishedUsage, output: 8,
		},
		{
			name:  "transition repeated terminal metadata retains the charge",
			first: finalCharge, last: `{"candidates":[{"finish_reason":1.0},{"index":1}]}`,
			input: 3, output: 8, reportedCharge: new(int64(17)),
		},
		{
			name:  "transition terminal reason cannot change and then recover",
			first: finishedUsage, middle: `{"candidates":[{"finishReason":"MAX_TOKENS"}]}`,
			last: finishedUsage, output: -1,
		},
		{
			name:  "transition generation cannot resume after a terminal reason",
			first: finishedUsage, middle: `{"candidates":[{"content":{"parts":[{"text":"later"}]},"finishReason":"STOP"}]}`,
			last: finishedUsage, output: -1,
		},
		{
			name:   "transition a later good report cannot erase a cached count contradiction",
			first:  `{"usageMetadata":{"promptTokenCount":3,"cachedContentTokenCount":4}}`,
			last:   `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":5,"cachedContentTokenCount":4,"candidatesTokenCount":8}}`,
			output: -1,
		},
		{
			name:  "transition a later good report cannot erase a total below present counts",
			first: `{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":4}}`,
			last:  finishedUsage, output: -1,
		},
		{
			name:  "transition a later good report cannot erase a contradictory complete total",
			first: `{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"toolUsePromptTokenCount":0,"thoughtsTokenCount":0,"totalTokenCount":7}}`,
			last:  finishedUsage, output: -1,
		},
		{
			name:   "transition omitted progressive counts can reconcile with a later report",
			first:  `{"usageMetadata":{"cachedContentTokenCount":2,"candidatesTokenCount":2,"totalTokenCount":7}}`,
			last:   `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":3,"cachedContentTokenCount":2,"candidatesTokenCount":8}}`,
			output: 8,
		},
		{
			name:  "transition a cumulative regression cannot recover",
			first: `{"usageMetadata":{"candidatesTokenCount":5}}`, middle: `{"usageMetadata":{"candidatesTokenCount":4}}`,
			last: finishedUsage, output: -1,
		},
		{
			name:  "transition a terminal output contradiction cannot recover",
			first: `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"answer"}]}},{"index":1,"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":0}}`,
			last:  `{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}`, output: -1,
		},
		{
			name:  "transition distinct data alternatives invalidate a part",
			first: `{"candidates":[{"content":{"parts":[{"text":"","function_call":{"name":"lookup"}}]}}]}`,
			last:  finishedUsage, output: -1,
		},
		{
			name:  "transition built-in and file data alternatives conflict",
			first: `{"candidates":[{"content":{"parts":[{"tool_response":{},"fileData":{"mimeType":"image/png"}}]}}]}`,
			last:  finishedUsage, output: -1,
		},
		{
			name:  "transition null alternative and metadata can accompany data",
			first: `{"candidates":[{"content":{"parts":[{"text":null,"inline_data":{"mime_type":"image/png"},"thought_signature":"dGhvdWdodA=="}]}}]}`,
			last:  finishedUsage, output: 8,
		},
		{
			name:  "transition terminal cost works with cached but unknown prompt count",
			first: `{` + finishedPair + `,"usage_metadata":{"cached_content_token_count":2,"cost":0.000017}}`,
			last:  `{}`, reportedCharge: new(int64(17)),
		},
		{
			name:  "transition terminal cost works with total and unknown output count",
			first: `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}]}`,
			last:  `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":3,"totalTokenCount":11,"cost":0.000017}}`,
			input: 3, reportedCharge: new(int64(17)),
		},
		{
			name:   "transition terminal cost still checks a total below known counts",
			first:  `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}]}`,
			last:   `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":5,"totalTokenCount":4,"cost":0.000017}}`,
			output: -1,
		},
		{
			name:   "transition complete counts must cover an earlier reported total",
			first:  `{"usageMetadata":{"totalTokenCount":18}}`,
			last:   `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8,"toolUsePromptTokenCount":0,"thoughtsTokenCount":0,"cost":0.000017}}`,
			output: -1,
		},
		{
			name:  "transition terminal cost works with unknown thought count",
			first: `{"candidates":[{"content":{"parts":[{"text":"thought","thought":true}]}}]}`,
			last:  `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8,"cost":0.000017}}`,
			input: 3, output: 8, reportedCharge: new(int64(17)),
		},
		{
			name:   "ledger total covers earlier candidate token count",
			first:  `{"candidates":[{"tokenCount":8}]}`,
			last:   `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":3,"totalTokenCount":10,"cost":0.000017}}`,
			output: -1,
		},
		{
			name:  "ledger total can exactly cover a candidate lower bound",
			first: `{"candidates":[{"tokenCount":8}]}`,
			last:  `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":3,"totalTokenCount":11,"cost":0.000017}}`,
			input: 3, reportedCharge: new(int64(17)),
		},
		{
			name:   "ledger total covers candidate tokens plus thought and tool counts",
			first:  `{"candidates":[{"tokenCount":8}]}`,
			last:   `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":3,"toolUsePromptTokenCount":4,"thoughtsTokenCount":2,"totalTokenCount":16,"cost":0.000017}}`,
			output: -1,
		},
		{
			name:  "ledger independent count bounds fit without inferring candidate count",
			first: `{"candidates":[{"tokenCount":8}]}`,
			last:  `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":3,"toolUsePromptTokenCount":4,"thoughtsTokenCount":2,"totalTokenCount":17,"cost":0.000017}}`,
			input: 7, output: 2, reportedCharge: new(int64(17)),
		},
		{
			name:   "ledger total covers disjoint observed output modalities",
			first:  `{"candidates":[{"content":{"parts":[{"text":"answer"}]}}],"usage_metadata":{"candidates_tokens_details":[{"modality":"IMAGE","token_count":4}]}}`,
			last:   `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":3,"totalTokenCount":7,"cost":0.000017}}`,
			output: -1,
		},
		{
			name:  "ledger total counts overlapping evidence once",
			first: `{"candidates":[{"tokenCount":5,"content":{"parts":[{"text":"answer"}]}}],"usageMetadata":{"candidatesTokensDetails":[{"modality":"TEXT","tokenCount":5}]}}`,
			last:  `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":3,"totalTokenCount":8,"cost":0.000017}}`,
			input: 3, reportedCharge: new(int64(17)),
		},
		{
			name:  "ledger cost-only repeat retains terminal token counts",
			first: finalCharge, last: `{"usage_metadata":{"cost":"17e-6"}}`,
			input: 3, output: 8, reportedCharge: new(int64(17)),
		},
		{
			name:  "ledger zero-cost repeat retains terminal quantities",
			first: `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":3,"toolUsePromptTokenCount":4,"candidatesTokenCount":8,"thoughtsTokenCount":2,"cost":0}}`,
			last:  `{"usageMetadata":{"cost":"0","candidatesTokenCount":null}}`,
			input: 7, output: 10, reportedCharge: new(int64(0)),
		},
		{
			name:  "ledger later summary retains terminal quantities and charge",
			first: finalCharge, last: `{"usageMetadata":{"toolUsePromptTokenCount":4}}`,
			input: 7, output: 8, reportedCharge: new(int64(17)),
		},
		{
			name:  "ledger late candidate count cannot contradict terminal total",
			first: `{` + finishedPair + `,"usageMetadata":{"promptTokenCount":3,"totalTokenCount":10,"cost":0.000017}}`,
			last:  `{"candidates":[{"index":0,"tokenCount":8}]}`, output: -1,
		},
		{
			name:            "ledger later generation invalidates earlier final quantities",
			requestSettings: `"generationConfig":{"candidateCount":1}`,
			first:           `{"candidates":[{"finishReason":"STOP","tokenCount":4}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":4,"totalTokenCount":7}}`,
			last:            `{"candidates":[{"index":1,"finishReason":"STOP"}],"usageMetadata":{"cost":0.000017}}`,
			reportedCharge:  new(int64(17)),
		},
	} {
		firstEvent := "data: " + tc.first + "\n\n"
		lastEvent := "data: " + tc.last + "\n\n"
		arrayBody, eventBody := "["+tc.first, firstEvent
		if tc.middle != "" {
			arrayBody += "," + tc.middle
			eventBody += "data: " + tc.middle + "\n\n"
		}
		arrayBody += "," + tc.last + "]"
		eventBody += lastEvent
		candidateCount := `"2.0"`
		if tc.requestSettings != "" {
			candidateCount = ""
		}
		tests = append(tests, fixture{
			name: "strict usage JSON " + tc.name, body: arrayBody,
			candidateCountJSON: candidateCount, requestSettingsJSON: tc.requestSettings,
			input: tc.input, output: tc.output, reportedCharge: tc.reportedCharge,
		}, fixture{
			name: "strict usage SSE " + tc.name, query: "?alt=sse", contentType: "text/event-stream",
			body: eventBody, deliveredPrefix: firstEvent, deliveryFailure: "uncertain",
			candidateCountJSON: candidateCount, requestSettingsJSON: tc.requestSettings,
			input: tc.input, output: tc.output, reportedCharge: tc.reportedCharge, idempotencyKey: "strict-usage-" + tc.name,
		})
	}
	var upstreamCalls atomic.Int64
	var response atomic.Pointer[fixture]
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		tc := response.Load()
		if tc == nil {
			t.Errorf("unexpected upstream call %s", r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wantQuery := httptest.NewRequest(http.MethodPost, path+tc.query, nil).URL.Query().Encode()
		wantPath := "/v1beta/models/fixture:streamGenerateContent"
		if tc.unary {
			wantPath = "/v1beta/models/fixture:generateContent"
		}
		if r.URL.Path != wantPath || r.URL.Query().Encode() != wantQuery {
			t.Errorf("upstream URL = %s, want resolved model and query %q", r.URL, wantQuery)
		}
		if tc.candidateCountJSON != "" || tc.requestSettingsJSON != "" {
			body, err := io.ReadAll(r.Body)
			want := tc.requestSettingsJSON
			if want == "" {
				want = `"candidateCount":` + tc.candidateCountJSON
			}
			if err != nil || !strings.Contains(string(body), want) {
				t.Errorf("upstream candidate count = %s, %v, want %s", body, err, want)
			}
		}
		ct := tc.contentType
		if ct == "" {
			ct = "application/json"
		}
		w.Header().Set("Content-Type", ct)
		io.WriteString(w, tc.body)
	}))
	t.Cleanup(upstream.Close)
	if err := g.db.Update(t.Context(), func(s *state) error {
		for _, in := range []struct{ action, body string }{
			{"provider.set", fmt.Sprintf(`{"Name":"loop","BaseURL":%q,"Operations":["/v1beta/models/{model}:streamGenerateContent","/v1beta/models/{model}:generateContent"]}`, upstream.URL)},
			{"alias.set", `{"Name":"code","Routes":[{"Provider":"loop","Model":"fixture","Context":100000,"Features":["streaming"],"InputUSD":"0.000001","OutputUSD":"0.000002"}]}`},
		} {
			if _, err := g.configure(s, owner.Actor, owner.Workspace, in.action, []byte(in.body), time.Now()); err != nil {
				return fmt.Errorf("%s: %w", in.action, err)
			}
		}
		// Keep consecutive uncertain attempts from blocking later metering cases.
		s.space(owner.Workspace).Config.Health.Failures = len(tests) + 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h := g.handler(http.NotFoundHandler())
	send := func(target string, tc fixture) *httptest.ResponseRecorder {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		config := `"maxOutputTokens":10`
		if tc.candidates > 0 {
			config += fmt.Sprintf(`,"candidateCount":%d`, tc.candidates)
		} else if tc.candidateCountJSON != "" {
			config += `,"candidateCount":` + tc.candidateCountJSON
		}
		settings := tc.requestSettingsJSON
		if settings == "" {
			settings = `"generationConfig":{` + config + "}"
		}
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(`{"contents":[{"parts":[{"text":"hello"}]}],`+settings+"}"))
		r.Header.Set("X-Goog-Api-Key", token)
		if tc.idempotencyKey != "" {
			r.Header.Set("Idempotency-Key", tc.idempotencyKey)
		}
		w := httptest.NewRecorder()
		var writer http.ResponseWriter = w
		switch tc.deliveryFailure {
		case "cancelled":
			writer = geminiDisconnectedWriter{w, cancel}
		case "uncertain":
			writer = &geminiFlushErrorWriter{ResponseRecorder: w, failAt: max(1, tc.flushAt)}
		}
		h.ServeHTTP(writer, r)
		return w
	}
	var total, tokens, reserved, pendingTokens int64
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			response.Store(&tc)
			t.Cleanup(func() { response.Store(nil) })
			before := upstreamCalls.Load()
			target := path
			if tc.unary {
				target = "/v1beta/models/code:generateContent"
			}
			w := send(target+tc.query, tc)
			wantBody := tc.body
			if tc.deliveredPrefix != "" {
				wantBody = tc.deliveredPrefix
			}
			if tc.deliveryFailure == "cancelled" {
				wantBody = ""
			}
			if w.Code != http.StatusOK || w.Body.String() != wantBody {
				t.Fatalf("response = %d %q, want 200 %q", w.Code, w.Body.String(), wantBody)
			}
			if got := upstreamCalls.Load() - before; got != 1 {
				t.Fatalf("upstream calls = %d, want 1", got)
			}
			id := w.Header().Get("X-Request-ID")
			if tc.idempotencyKey != "" {
				retry := tc
				retry.deliveryFailure = ""
				replayed := send(target+tc.query, retry)
				if replayed.Code != http.StatusConflict || replayed.Header().Get("X-Request-ID") != id || upstreamCalls.Load() != before+1 {
					t.Fatalf("retry returned %d, request %q and upstream call count %d", replayed.Code, replayed.Header().Get("X-Request-ID"), upstreamCalls.Load()-before)
				}
			}
			unknown := tc.output < 0
			if err := g.db.View(t.Context(), func(s *state) error {
				tr := s.Requests[id]
				usage, recorded := s.Usage.Records[owner.Workspace][id]
				hold, active := s.Ledger.Active[id]
				total += usage.MicroUSD
				if tr == nil || !recorded || tr.Unsettled != unknown || active != unknown {
					t.Fatalf("trace = %+v, usage = %+v, hold = %+v, want unsettled %v", tr, usage, hold, unknown)
				}
				status := "completed"
				if unknown {
					status = "uncertain"
				}
				if tc.deliveryFailure != "" && (tr.Status != status || len(tr.Attempts) != 1 || tr.Attempts[0].Code != tc.deliveryFailure) {
					t.Fatalf("request = %+v, want %s provider work and delivery failure %q", tr, status, tc.deliveryFailure)
				}
				if unknown {
					if !hold.Uncertain || hold.Candidate.Cost <= 0 || hold.Candidate.Tokens <= 0 || usage.Basis != metering.Unknown || usage.MicroUSD != 0 {
						t.Fatalf("hold = %+v, usage = %+v", hold, usage)
					}
					reserved += hold.Candidate.Cost
					pendingTokens += hold.Candidate.Tokens
				} else {
					input := tc.input
					if input == 0 && tc.reportedCharge == nil {
						input = 3
					}
					basis, charge := metering.RateCard, input+2*tc.output
					if tc.reportedCharge != nil {
						basis, charge = metering.Reported, *tc.reportedCharge
					}
					if usage.Basis != basis || usage.Usage.Input != input || usage.Usage.Output != tc.output || usage.MicroUSD != charge {
						t.Fatalf("usage = %+v, want %d input and %d output tokens, basis %q and charge %d", usage, input, tc.output, basis, charge)
					}
					tokens += usage.Usage.Tokens()
				}
				account := s.Ledger.Accounts[owner.Workspace+"/workspace/"+owner.Workspace]
				if account == nil || account.Running != 0 || account.Used != total || account.Tokens != tokens || account.Reserved != reserved || account.PendingTokens != pendingTokens {
					t.Fatalf("workspace account = %+v, want charge %d, tokens %d, reserved %d, pending tokens %d and no running requests",
						account, total, tokens, reserved, pendingTokens)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("reject unsupported formats", func(t *testing.T) {
		before := upstreamCalls.Load()
		for _, target := range []string{path + "?alt=proto", path + "?$alt=proto", path + "?alt=media", "/v1beta/models/code:generateContent?alt=proto"} {
			w := send(target, fixture{})
			if w.Code != http.StatusBadRequest || w.Header().Get("X-Delino-Gateway-Code") != "invalid_request" {
				t.Errorf("%s: got %d %s, want invalid_request", target, w.Code, w.Body.String())
			}
		}
		if got := upstreamCalls.Load() - before; got != 0 {
			t.Errorf("upstream calls = %d, want 0", got)
		}
	})
}
