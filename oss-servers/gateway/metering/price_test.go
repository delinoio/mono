// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"encoding/json"
	"math"
	"slices"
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
		`{"usage":{"input_tokens":1,"cache_read_input_tokens":2,"cache_creation_input_tokens":3,"output_tokens":4}}`:                                                           {Input: 6, Output: 4, Cached: 2, CacheWrite: 3, CacheWrite5m: 3},
		`{"usageMetadata":{"promptTokenCount":11,"cachedContentTokenCount":2,"candidatesTokenCount":13,"thoughtsTokenCount":5}}`:                                               {Input: 11, Output: 18, Cached: 2, Reasoning: 5},
		`{"meta":{"billed_units":{"input_tokens":1,"output_tokens":2}}}`:                                                                                                       {Input: 1, Output: 2},
		`{"usage":{"images":2,"audio_ms":90,"video_ms":10,"cost":"0"}}`:                                                                                                        {Images: 2, AudioMS: 90, VideoMS: 10, ChargeUSD: "0"},
	}
	for body, want := range cases {
		if u, ok := Parse([]byte(body)); !ok || u != want {
			t.Errorf("%s got %+v %t", body, u, ok)
		}
	}
	for _, bad := range []string{`{}`, `{"usage":{"input_tokens":null}}`, `{"usage":{"cost":"no"}}`, `{"usage":{"prompt_tokens":-1}}`, `{"usage":{"input_tokens":1,"input_tokens_details":{"cached_tokens":2}}}`, `data: {"type":"message_start","message":{"usage":{"input_tokens":25,"output_tokens":1}}}`, `{"type":"message_delta","usage":{"output_tokens":1}}`, `{"usage":{"input_tokens":1,"cache_creation_input_tokens":3,"cache_creation":{"ephemeral_1h_input_tokens":-1}}}`, `{"usage":{"input_tokens":9223372036854775807,"cache_read_input_tokens":2}}`} {
		if _, ok := Parse([]byte(bad)); ok {
			t.Errorf("accepted invalid or partial usage %s", bad)
		}
	}
}

func TestGeminiToolUsePromptTokens(t *testing.T) {
	const summary = `{"usageMetadata":{"promptTokenCount":27,"candidatesTokenCount":45,"thoughtsTokenCount":31,"toolUsePromptTokenCount":10309,"totalTokenCount":10412}}`
	want := Usage{Input: 10336, Output: 76, Reasoning: 31}
	for _, body := range []string{summary, "data: " + summary} {
		if got, ok := Parse([]byte(body)); !ok || got != want {
			t.Errorf("Parse(%s) = %+v, %t, want %+v, true", body, got, ok, want)
		}
	}
	for _, fields := range []string{
		`"promptTokenCount":27,"toolUsePromptTokenCount":null`,
		`"promptTokenCount":27,"toolUsePromptTokenCount":-1`,
		`"promptTokenCount":27,"toolUsePromptTokenCount":9223372036854775808`,
		`"promptTokenCount":9223372036854775807,"toolUsePromptTokenCount":1`,
		`"promptTokenCount":9223372036854775806,"toolUsePromptTokenCount":1,"candidatesTokenCount":1`,
		`"promptTokenCount":27,"toolUsePromptTokenCount":10309,"cachedContentTokenCount":28`,
	} {
		if _, ok := Parse([]byte(`{"usageMetadata":{` + fields + `}}`)); ok {
			t.Errorf("accepted invalid usage %s", fields)
		}
	}
}

// Anthropic bills a cache write by its lifetime: 1.25 times the input price for
// 5 minutes and 2 times for 1 hour.
func TestAnthropicCacheWriteCost(t *testing.T) {
	price := Price{InputUSD: "0.000001", CachedUSD: "0.0000001", OutputUSD: "0.000005"}
	const counts = `"input_tokens":1000,"cache_creation_input_tokens":3000,"cache_read_input_tokens":2000,"output_tokens":0`
	for name, tc := range map[string]struct {
		usage string
		cost  int64
	}{
		"5-minute writes":           {counts + `,"cache_creation":{"ephemeral_5m_input_tokens":3000,"ephemeral_1h_input_tokens":0}`, 4950},
		"1-hour writes":             {counts + `,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":3000}`, 7200},
		"both lifetimes":            {counts + `,"cache_creation":{"ephemeral_5m_input_tokens":1000,"ephemeral_1h_input_tokens":2000}`, 6450},
		"no reported lifetime":      {counts, 4950},
		"total above the lifetimes": {counts + `,"cache_creation":{"ephemeral_1h_input_tokens":1000}`, 5700},
		"lifetimes above the total": {counts + `,"cache_creation":{"ephemeral_1h_input_tokens":4000}`, 7200},
		"no cache writes":           {`"input_tokens":1000,"cache_creation_input_tokens":0,"cache_read_input_tokens":2000,"output_tokens":0`, 1200},
		"provider charge":           {counts + `,"cost":"0.0042"`, 4200},
		"OpenAI cached tokens":      {`"prompt_tokens":3000,"prompt_tokens_details":{"cached_tokens":2000}`, 1200},
		"OpenAI cache writes":       {`"prompt_tokens":3000,"prompt_tokens_details":{"cache_write_tokens":3000}`, 3000},
		// Without input_tokens, the summary is not an Anthropic one.
		"OpenAI summary with Anthropic counts": {`"prompt_tokens":0,"cache_creation_input_tokens":3000`, 3000},
	} {
		u, ok := Parse([]byte(`{"usage":{` + tc.usage + `}}`))
		if !ok {
			t.Errorf("%s: unparsed", name)
			continue
		}
		if n, known := Cost(u, price); !known || n != tc.cost {
			t.Errorf("%s: %+v cost %d %t, want %d", name, u, n, known, tc.cost)
		}
	}
}

func TestCacheWriteLifetimeRates(t *testing.T) {
	short := Usage{Input: 3000, CacheWrite: 3000, CacheWrite5m: 3000}
	long := Usage{Input: 3000, CacheWrite: 3000, CacheWrite1h: 3000}
	price := func(write string) Price { return Price{InputUSD: "0.000001", CacheWriteUSD: write} }
	tiered := Price{InputUSD: "0.000001", CacheWriteUSD: "0.000001", Tiers: []PriceTier{{AboveInput: 2999, InputUSD: "0.000002"}}}
	for name, tc := range map[string]struct {
		u     Usage
		p     Price
		cost  int64
		known bool
	}{
		"own rate of a 5-minute write":   {short, price("0.0000015"), 4500, true},
		"5-minute rate below the 1-hour": {long, price("0.00000125"), 6000, true},
		"own rate above the 1-hour":      {long, price("0.000003"), 9000, true},
		"free 5-minute writes":           {short, price("0"), 0, true},
		"free 1-hour writes":             {long, price("0"), 0, true},
		"5-minute tier rate":             {short, tiered, 7500, true},
		"1-hour tier rate":               {long, tiered, 12000, true},
		"no input rate for 1 hour":       {long, Price{CacheWriteUSD: "0.000001"}, 0, false},
		"no rate":                        {short, Price{OutputUSD: "1"}, 0, false},
		"lifetimes exceed writes":        {Usage{Input: 10, CacheWrite: 5, CacheWrite5m: 3, CacheWrite1h: 3}, price(""), 0, false},
		"negative lifetime":              {Usage{Input: 10, CacheWrite: 5, CacheWrite1h: -1}, price(""), 0, false},
	} {
		if n, ok := Cost(tc.u, tc.p); n != tc.cost || ok != tc.known {
			t.Errorf("%s: %d %t", name, n, ok)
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
	// A context window holds one input of an embeddings array, while the whole
	// array is billed. A flat token ID array or a list of messages is one sequence.
	for _, test := range []struct {
		name, body          string
		input, contextInput int64
	}{
		{"token ID arrays", `{"input":[[1,2,3,4],[5,6,7,8]]}`, 8, 4},
		{"strings", `{"input":["abcdefgh","abcd","abcdef"]}`, 9, 4},
		{"one string", `{"input":"abcdefgh"}`, 4, 4},
		{"one string in an array", `{"input":["abcdefgh"]}`, 4, 4},
		{"flat token IDs", `{"input":[1,2,3,4]}`, 4, 4},
		{"messages", `{"input":[{"role":"user","content":"abcdefgh"},{"role":"user","content":"abcd"}]}`, 10, 10},
		{"mixed array", `{"input":["abcd",[1,2]]}`, 4, 4},
	} {
		got := Estimate([]byte(test.body), 0, Price{InputUSD: "0.000001", BytesPerToken: 2})
		if !got.Known || got.Input != test.input || got.ContextInput != test.contextInput {
			t.Fatalf("%s: %+v", test.name, got)
		}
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

// A single native Gemini embedContent body carries content and title at the top
// level. It counts the same input as the same fields in one batch item.
func TestEstimateGeminiEmbedContent(t *testing.T) {
	p := Price{InputUSD: "0.000001", OutputUSD: "0.000002", BytesPerToken: 4}
	for name, tc := range map[string]struct {
		body  string
		input int64
	}{
		"text":       {`"model":"models/code","content":{"parts":[{"text":"abcdefgh"}]},"title":"abcd"`, 3},
		"title only": {`"content":{"parts":[{"text":""}]},"title":"abcdefghijkl"`, 3},
	} {
		for form, body := range map[string]string{"single": `{` + tc.body + `}`, "batch": `{"requests":[{` + tc.body + `}]}`} {
			q := Estimate([]byte(body), 0, p)
			if !q.Known || q.Incomplete || q.Input != tc.input || q.ContextInput != tc.input || q.Expected != tc.input || q.Maximum != tc.input {
				t.Errorf("%s %s: %+v", name, form, q)
			}
		}
	}
	const audio = `"content":{"parts":[{"inlineData":{"mimeType":"audio/mpeg","data":"AAAA"}}]}`
	for _, body := range []string{`{` + audio + `}`, `{"requests":[{` + audio + `}]}`} {
		q := Estimate([]byte(body), 0, p)
		unavailable := slices.ContainsFunc(q.Components, func(c Component) bool { return c.Name == "attachment" && c.Accuracy == Unavailable })
		if q.Known || !q.Incomplete || !unavailable {
			t.Errorf("%s: %+v", body, q)
		}
	}
	// generateContent input stays unchanged.
	if q := Estimate([]byte(`{"contents":[{"parts":[{"text":"abcdefgh"}]}]}`), 0, p); !q.Known || q.Input != 2 {
		t.Errorf("generateContent: %+v", q)
	}
	for _, missing := range []Price{{OutputUSD: "0.000002"}, {InputUSD: "invalid"}} {
		if q := Estimate([]byte(`{"content":{"parts":[{"text":"abcdefgh"}]}}`), 0, missing); q.Known {
			t.Errorf("missing input rate counted as free: %+v", q)
		}
	}
}
