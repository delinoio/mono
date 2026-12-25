// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestCombinedCost(t *testing.T) {
	p := Price{InputUSD: "0.00000025", OutputUSD: "2.5e-7", CachedUSD: "0.0000001", ReasoningUSD: "0.0000004"}
	for _, tc := range []struct {
		u     Usage
		price Price
		cost  int64
		known bool
	}{
		{Usage{Input: 1, Output: 1}, p, 1, true},
		{Usage{Input: 4, Cached: 4, Output: 2, Reasoning: 2}, p, 1, true},
		{Usage{Input: 1, ChargeUSD: "0"}, p, 0, true},
		{Usage{ChargeUSD: "0.1234565"}, Price{}, 123457, true},
		{Usage{Images: 2, AudioMS: 200, VideoMS: 800}, Price{ImageUSD: "0.01", AudioSecondUSD: "0.001", VideoSecondUSD: "0.002"}, 21800, true},
		{Usage{Input: 1}, Price{}, 0, false},
		{Usage{Input: 1}, Price{InputUSD: "0"}, 0, true},
		{Usage{Input: 1}, Price{Free: true}, 0, true},
		{Usage{Output: 1}, Price{InputUSD: "0"}, 0, false},
		{Usage{Input: math.MaxInt64}, Price{InputUSD: "1"}, 0, false},
		{Usage{Input: math.MaxInt64, Output: 1}, Price{Free: true}, 0, false},
		{Usage{ChargeUSD: "-1"}, Price{Free: true}, 0, false},
		{Usage{Cached: 1}, Price{Free: true}, 0, false},
		{Usage{Input: 1}, Price{Free: true, InputUSD: "1"}, 0, false},
		{Usage{Input: 1}, Price{InputUSD: "1e99999999"}, 0, false},
	} {
		if n, ok := Cost(tc.u, tc.price); n != tc.cost || ok != tc.known {
			t.Errorf("%+v: %d %t", tc, n, ok)
		}
	}
}

func TestNativeUsage(t *testing.T) {
	cases := map[string]Usage{
		`{"usage":{"prompt_tokens":10,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":3},"completion_tokens_details":{"reasoning_tokens":2},"cost":0.0000005}}`: {Input: 10, Output: 5, Cached: 3, Reasoning: 2, ChargeUSD: "0.0000005"},
		`data: {"response":{"usage":{"input_tokens":4,"output_tokens":5,"input_tokens_details":{"cached_tokens":3}}}}`:                                                         {Input: 4, Output: 5, Cached: 3},
		`{"usage":{"input_tokens":1,"cache_read_input_tokens":2,"cache_creation_input_tokens":3,"output_tokens":4}}`:                                                           {Input: 6, Output: 4, Cached: 2, CacheWrite: 3},
		`{"usageMetadata":{"promptTokenCount":11,"cachedContentTokenCount":2,"candidatesTokenCount":13,"thoughtsTokenCount":5}}`:                                               {Input: 11, Output: 18, Cached: 2, Reasoning: 5},
		`{"meta":{"billed_units":{"input_tokens":1,"output_tokens":2}}}`:                                                                                                       {Input: 1, Output: 2},
		`{"usage":{"images":2,"audio_ms":90,"video_ms":10,"cost":"0"}}`:                                                                                                        {Images: 2, AudioMS: 90, VideoMS: 10, ChargeUSD: "0"},
	}
	for body, want := range cases {
		if u, ok := Parse([]byte(body)); !ok || u != want {
			t.Errorf("%s got %+v %t", body, u, ok)
		}
	}
	for _, bad := range []string{`{}`, `{"usage":{"input_tokens":null}}`, `{"usage":{"cost":"no"}}`, `{"usage":{"prompt_tokens":-1}}`, `{"usage":{"input_tokens":1,"input_tokens_details":{"cached_tokens":2}}}`, `data: {"type":"message_start","message":{"usage":{"input_tokens":25,"output_tokens":1}}}`, `{"type":"message_delta","usage":{"output_tokens":1}}`, `{"usage":{"input_tokens":9223372036854775807,"cache_read_input_tokens":2}}`} {
		if _, ok := Parse([]byte(bad)); ok {
			t.Errorf("accepted invalid or partial usage %s", bad)
		}
	}
}

func TestEstimate(t *testing.T) {
	req := []byte(`{"input":[{"type":"input_text","text":"private!"},{"type":"input_image","image_url":"private!"}],"tools":[{"name":"x"}]}`)
	p := Price{InputUSD: "0.000001", OutputUSD: "0.000002", ImageUSD: "0.001", ExpectedOutput: 5}
	q := Estimate(req, 20, p)
	if !q.Known || q.Images != 1 || q.Input != 6 || q.Expected != 1016 || q.Maximum != 1046 {
		t.Fatalf("%+v", q)
	}
	b, _ := json.Marshal(q)
	if strings.Contains(string(b), "private") {
		t.Fatal("preflight leaked content")
	}
	p.BytesPerToken = 2
	if q2 := Estimate(req, 2, p); q2.Output != 2 || q2.Input <= q.Input {
		t.Fatal(q2)
	}
	for _, body := range []string{`{"input":{"type":"input_audio","data":"..."}}`, `{"previous_response_id":"abc"}`, `{"cachedContent":"cachedContents/123","contents":[{"parts":[{"text":"Summarize"}]}]}`, `{"cached_content":"cachedContents/123","contents":["Summarize"]}`, `not-json`} {
		if Estimate([]byte(body), 1, p).Known {
			t.Fatal("missing quantities counted as free")
		}
	}
	if got := Estimate([]byte(`{"input":[[1,2],[3,4]]}`), 0, p); got.Input != 4 || got.Components[0].Accuracy != Exact {
		t.Fatal(got)
	}
	// A native Gemini batchEmbedContents body counts the content and title of
	// each item, but not the model or task selectors.
	batch := `{"requests":[{"model":"models/code","content":{"parts":[{"text":"abcd"}]},"taskType":"RETRIEVAL_DOCUMENT","title":"ab"},{"content":{"parts":[{"text":"abcdefgh"}]},"task_type":"RETRIEVAL_QUERY"}]}`
	if got := Estimate([]byte(batch), 0, Price{InputUSD: "0.000001", BytesPerToken: 2}); !got.Known || got.Input != 7 || got.ContextInput != 4 || got.Expected != 7 || got.Maximum != 7 {
		t.Fatalf("%+v", got)
	}
	// A context window holds one batch item, not the billed batch total.
	if got := Estimate([]byte(`{"requests":[{"content":{"parts":[{"text":"abc"}]}},{"content":{"parts":[{"text":"abcdef"}]}},{"content":{"parts":[{"text":"ab"}]}}]}`), 0, Price{InputUSD: "0.000001", BytesPerToken: 2}); got.Input != 6 || got.ContextInput != 3 {
		t.Fatalf("%+v", got)
	}
	// A native Gemini countTokens request counts the same wrapped in
	// generateContentRequest as flat.
	for _, fields := range []string{
		`"contents":[{"role":"user","parts":[{"text":"abcdefgh"}]}]`,
		`"contents":[{"role":"user","parts":[{"text":"abcdefgh"}]}],"systemInstruction":{"parts":[{"text":"be brief"}]},"tools":[{"functionDeclarations":[{"name":"read"}]}]`,
	} {
		price := Price{InputUSD: "0.000001", BytesPerToken: 2}
		flat := Estimate([]byte(`{`+fields+`}`), 0, price)
		wrapped := Estimate([]byte(`{"generateContentRequest":{"model":"models/code",`+fields+`}}`), 0, price)
		if !wrapped.Known || flat.Input == 0 || wrapped.Input != flat.Input || wrapped.ContextInput != flat.ContextInput || wrapped.Expected != flat.Expected {
			t.Fatalf("%+v %+v", flat, wrapped)
		}
	}
	if Estimate([]byte(`{"generateContentRequest":{"contents":[{"parts":[{"inlineData":{"mimeType":"audio/wav","data":"..."}}]}]}}`), 0, p).Known {
		t.Fatal("wrapped attachment counted as free")
	}
	if got := Estimate([]byte(`{"prompt":"abcdefgh"}`), 0, Price{InputUSD: "0.000001", BytesPerToken: 2}); got.ContextInput != got.Input || got.Input != 4 {
		t.Fatalf("%+v", got)
	}
	if Estimate([]byte(`{"requests":[{"content":{"parts":[{"inlineData":{"mimeType":"audio/wav","data":"..."}}]}}]}`), 0, p).Known {
		t.Fatal("batch attachment counted as free")
	}
}
