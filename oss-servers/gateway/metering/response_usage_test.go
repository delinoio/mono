// SPDX-License-Identifier: Apache-2.0

package metering

import "testing"

func TestBackgroundResponseUsageCoverage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, fields string
		price        Price
		covered      bool
	}{
		{"matching aliases and explicit zero", `"input_tokens":7,"prompt_tokens":7,"output_tokens":0,"total_tokens":7`, Price{InputUSD: "1", OutputUSD: "2"}, true},
		{"conflicting aliases", `"input_tokens":7,"prompt_tokens":6,"output_tokens":0`, Price{InputUSD: "1", OutputUSD: "2"}, false},
		{"invalid total", `"input_tokens":7,"output_tokens":0,"total_tokens":null`, Price{InputUSD: "1", OutputUSD: "2"}, false},
		{"unpriced output", `"input_tokens":7`, Price{InputUSD: "1"}, false},
		{"known zero output rate", `"input_tokens":7`, Price{InputUSD: "1", OutputUSD: "0.00"}, true},
		{"tier needs input", `"output_tokens":5`, Price{InputUSD: "0", OutputUSD: "2", Tiers: []PriceTier{{AboveInput: 10, OutputUSD: "3"}}}, false},
		{"omitted cache reads", `"input_tokens":7,"output_tokens":0`, Price{InputUSD: "1", CachedUSD: "0", OutputUSD: "2"}, false},
		{"explicit zero cache reads", `"input_tokens":7,"input_tokens_details":{"cached_tokens":0},"output_tokens":0`, Price{InputUSD: "1", CachedUSD: "0", OutputUSD: "2"}, true},
		{"equivalent rates", `"input_tokens":7,"output_tokens":0`, Price{InputUSD: "1", CachedUSD: "1.00", OutputUSD: "2"}, true},
		{"omitted cache writes", `"input_tokens":7,"output_tokens":0`, Price{InputUSD: "1", CacheWriteUSD: "2", OutputUSD: "2"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"usage":{` + tc.fields + `}}`)
			usage, ok := ParseResponseReport(body)
			if !ok {
				t.Fatal("usage parser rejected the fixture")
			}
			if got := CoversResponseUsage(body, usage, Usage{}, tc.price, false, false); got != tc.covered {
				t.Errorf("coverage = %t, want %t", got, tc.covered)
			}
		})
	}
}

func TestBackgroundResponseVerifiedUsageObject(t *testing.T) {
	t.Parallel()
	body := []byte(`{"usage":{"input_tokens":7,"output_tokens":11,"cost":"0.000029"},"message":{"role":"assistant"},"response":{"status":"completed"}}`)
	usage, ok := ParseResponseReport(body)
	if !ok || usage.Input != 7 || usage.Output != 11 || usage.ChargeUSD != "0.000029" {
		t.Errorf("verified object usage=%+v, parsed=%t", usage, ok)
	}
}

func TestBackgroundResponseUsageAliases(t *testing.T) {
	t.Parallel()
	const tokens = `"input_tokens":7,"output_tokens":11,`
	price := Price{InputUSD: "1", OutputUSD: "2", CacheWriteUSD: "4", ImageUSD: "1"}
	for _, tc := range []struct {
		name, fields string
		covered      bool
	}{
		{"standard cache write count", tokens + `"input_tokens_details":{"cache_write_tokens":6}`, true},
		{"compatible cache write count", tokens + `"prompt_tokens_details":{"cache_creation_input_tokens":6}`, true},
		{"provider cache write count outside input", `"input_tokens":1,"output_tokens":11,"cache_creation_input_tokens":6,"total_tokens":18`, true},
		{"equal write aliases", tokens + `"input_tokens_details":{"cache_write_tokens":6,"cache_creation_input_tokens":6},"prompt_tokens_details":{"cache_write_tokens":6}`, true},
		{"equal explicit zero write aliases", tokens + `"input_tokens_details":{"cache_write_tokens":0,"cache_creation_input_tokens":0}`, true},
		{"omitted alternative to explicit zero", tokens + `"input_tokens_details":{"cache_write_tokens":0}`, true},
		{"null alternative to explicit zero", tokens + `"input_tokens_details":{"cache_write_tokens":0,"cache_creation_input_tokens":null}`, false},
		{"conflicting write aliases", tokens + `"input_tokens_details":{"cache_write_tokens":0,"cache_creation_input_tokens":6}`, false},
		{"conflicting write detail objects", tokens + `"input_tokens_details":{"cache_write_tokens":0},"prompt_tokens_details":{"cache_creation_input_tokens":6}`, false},
		{"write count exceeds input", tokens + `"input_tokens_details":{"cache_write_tokens":8}`, false},
		{"contradictory cached counts", tokens + `"input_tokens_details":{"cache_write_tokens":0,"cached_tokens":0},"cachedContentTokenCount":3`, false},
		{"equal cached counts", tokens + `"input_tokens_details":{"cache_write_tokens":0,"cached_tokens":3},"cachedContentTokenCount":3`, true},
		{"contradictory reasoning counts", tokens + `"input_tokens_details":{"cache_write_tokens":0},"output_tokens_details":{"reasoning_tokens":0},"completion_tokens_details":{"reasoning_tokens":4}`, false},
		{"equal reasoning counts", tokens + `"input_tokens_details":{"cache_write_tokens":0},"output_tokens_details":{"reasoning_tokens":4},"completion_tokens_details":{"reasoning_tokens":4}`, true},
		{"contradictory image aliases", tokens + `"input_tokens_details":{"cache_write_tokens":0},"images":0,"image_count":1`, false},
		{"equal image aliases", tokens + `"input_tokens_details":{"cache_write_tokens":0},"images":1,"image_count":1`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"usage":{` + tc.fields + `}}`)
			usage, ok := ParseResponseReport(body)
			if got := ok && CoversResponseUsage(body, usage, Usage{}, price, false, false); got != tc.covered {
				t.Errorf("coverage = %t, want %t (parsed=%t)", got, tc.covered, ok)
			}
		})
	}
}

func TestBackgroundResponseOutputAliases(t *testing.T) {
	t.Parallel()
	const detail = `"output_tokens_details":{"reasoning_tokens":4}`
	price := Price{InputUSD: "1", OutputUSD: "2", ReasoningUSD: "3"}
	for _, tc := range []struct {
		name, fields      string
		output, reasoning int64
		valid             bool
	}{
		{"inclusive output with reasoning detail", `"output_tokens":11,` + detail, 11, 4, true},
		{"inclusive output with thoughts alias", `"output_tokens":11,"thoughtsTokenCount":4`, 11, 4, true},
		{"equal reasoning aliases", `"output_tokens":11,"thoughtsTokenCount":4,` + detail, 11, 4, true},
		{"equal inclusive totals with both detail objects", `"output_tokens":11,"completion_tokens":11,"completion_tokens_details":{"reasoning_tokens":4},"thoughtsTokenCount":4,` + detail, 11, 4, true},
		{"equal candidate alias repeats the total", `"output_tokens":11,"candidatesTokenCount":11,"thoughtsTokenCount":4,` + detail, 11, 4, true},
		{"distinct candidate count fits the total", `"output_tokens":11,"candidatesTokenCount":7,"thoughtsTokenCount":4`, 11, 4, true},
		{"native candidate and thought counts add", `"candidatesTokenCount":7,"thoughtsTokenCount":4`, 11, 4, true},
		{"native split with duplicate reasoning", `"candidatesTokenCount":7,"thoughtsTokenCount":4,` + detail, 11, 4, true},
		{"native split with no candidate tokens", `"candidatesTokenCount":0,"thoughtsTokenCount":4`, 4, 4, true},
		{"explicit zero thoughts", `"completion_tokens":11,"thoughtsTokenCount":0`, 11, 0, true},
		{"conflicting output totals", `"output_tokens":11,"completion_tokens":7,` + detail, 0, 0, false},
		{"conflicting reasoning counts", `"output_tokens":11,"thoughtsTokenCount":5,` + detail, 0, 0, false},
		{"candidate count contradicts the total", `"output_tokens":11,"candidatesTokenCount":8,"thoughtsTokenCount":4`, 0, 0, false},
		{"candidate count has no reported remainder", `"output_tokens":11,"candidatesTokenCount":7`, 0, 0, false},
		{"candidate count with only an inclusive reasoning detail", `"candidatesTokenCount":7,` + detail, 0, 0, false},
		{"reasoning exceeds the inclusive output", `"completion_tokens":3,"thoughtsTokenCount":4`, 0, 0, false},
		{"null thoughts is ambiguous", `"output_tokens":11,"thoughtsTokenCount":null,` + detail, 0, 0, false},
		{"split output overflows", `"candidatesTokenCount":9223372036854775807,"thoughtsTokenCount":1`, 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"usage":{"input_tokens":7,` + tc.fields + `}}`)
			usage, ok := ParseResponseReport(body)
			if ok != tc.valid || ok && (usage.Output != tc.output || usage.Reasoning != tc.reasoning ||
				!CoversResponseUsage(body, usage, Usage{}, price, false, false)) {
				t.Errorf("usage=%+v, parsed=%t; want output=%d, reasoning=%d, valid=%t", usage, ok, tc.output, tc.reasoning, tc.valid)
			}
		})
	}
	t.Run("Gemini usage metadata", func(t *testing.T) {
		body := []byte(`{"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":7,"thoughtsTokenCount":4,"totalTokenCount":18}}`)
		usage, ok := ParseResponseReport(body)
		if !ok || usage.Output != 11 || usage.Reasoning != 4 || !CoversResponseUsage(body, usage, Usage{}, price, false, false) {
			t.Errorf("Gemini usage=%+v, parsed=%t", usage, ok)
		}
	})
}

func TestBackgroundResponseChargeWithIncompleteCounts(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		cost string
		ok   bool
	}{{`"0"`, true}, {`0.000029`, true}, {`null`, false}, {`-1`, false}, {`"unknown"`, false}} {
		body := []byte(`{"usage":{"output_tokens":null,"cost":` + test.cost + `}}`)
		u, ok := ParseResponseReport(body)
		if ok != test.ok || ok && (u.ChargeUSD == "" || !u.Incomplete) {
			t.Errorf("cost %s: usage=%+v, parsed=%t", test.cost, u, ok)
		}
	}
}

func TestBackgroundResponseCacheNormalization(t *testing.T) {
	t.Parallel()
	const split = `"input_tokens":1,"output_tokens":11,"cache_creation_input_tokens":6`
	const included = `"input_tokens":7,"prompt_tokens":7,"output_tokens":11,"cache_creation_input_tokens":6,"input_tokens_details":{"cache_write_tokens":6}`
	for _, tc := range []struct {
		name, fields    string
		writes, five, h int64
		ok              bool
	}{
		{"absent lifetimes keep the default", split, 6, 6, 0, true},
		{"explicit zero long leaves short remainder", split + `,"cache_creation":{"ephemeral_1h_input_tokens":0}`, 6, 6, 0, true},
		{"explicit zero short leaves long remainder", split + `,"cache_creation":{"ephemeral_5m_input_tokens":0}`, 6, 0, 6, true},
		{"complete split", split + `,"cache_creation":{"ephemeral_5m_input_tokens":2,"ephemeral_1h_input_tokens":4}`, 6, 2, 4, true},
		{"two explicit zeroes disagree with aggregate", split + `,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0}`, 0, 0, 0, false},
		{"one lifetime exceeds aggregate", split + `,"cache_creation":{"ephemeral_1h_input_tokens":7}`, 0, 0, 0, false},
		{"sum exceeds aggregate", split + `,"cache_creation":{"ephemeral_5m_input_tokens":3,"ephemeral_1h_input_tokens":4}`, 0, 0, 0, false},
		{"malformed lifetime breakdown", split + `,"cache_creation":[]`, 0, 0, 0, false},
		{"zero aggregate is distinct from absence", `"input_tokens":7,"output_tokens":11,"cache_creation_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0}`, 0, 0, 0, true},
		{"cache lifetime counts without aggregate", `"input_tokens":7,"output_tokens":11,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0}`, 0, 0, 0, false},
		{"equivalent inclusive aliases", included, 6, 0, 0, true},
		{"equivalent inclusive aliases with a lifetime", included + `,"cache_creation":{"ephemeral_1h_input_tokens":6}`, 6, 0, 6, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage, ok := ParseResponseReport([]byte(`{"usage":{` + tc.fields + `}}`))
			if ok != tc.ok || ok && (usage.Input != 7 || usage.CacheWrite != tc.writes || usage.CacheWrite5m != tc.five || usage.CacheWrite1h != tc.h) {
				t.Errorf("usage=%+v, parsed=%t", usage, ok)
			}
		})
	}

	const charged = split + `,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0},"cost":"0.000035"`
	usage, ok := ParseResponseReport([]byte(`{"usage":{` + charged + `}}`))
	if !ok || !usage.Incomplete || usage.ChargeUSD != "0.000035" {
		t.Errorf("authoritative usage=%+v, parsed=%t", usage, ok)
	}
}

func TestBackgroundResponseCacheLifetimeCoverage(t *testing.T) {
	t.Parallel()
	const tokens = `"input_tokens":1,"output_tokens":11,`
	const writes = tokens + `"cache_creation_input_tokens":6,"cache_read_input_tokens":0`
	standard := Price{InputUSD: "1", OutputUSD: "2", CacheWriteUSD: "1"}
	equal := Price{InputUSD: "1", OutputUSD: "2", CacheWriteUSD: "2"}
	tiered := Price{InputUSD: "1", OutputUSD: "2", CacheWriteUSD: "0", Tiers: []PriceTier{{AboveInput: 3, InputUSD: "2"}}}
	for _, tc := range []struct {
		name, counts  string
		price         Price
		long, covered bool
	}{
		{"default lifetime", writes, standard, false, true},
		{"long request and missing lifetime", writes, standard, true, false},
		{"long request and null breakdown", writes + `,"cache_creation":null`, standard, true, false},
		{"long request and equal rates", writes, equal, true, true},
		{"equal alias counts still need a lifetime", `"input_tokens":7,"output_tokens":11,"cache_creation_input_tokens":6,"input_tokens_details":{"cache_write_tokens":6}`, standard, true, false},
		{"explicit zero writes", tokens + `"cache_creation_input_tokens":0,"cache_read_input_tokens":0`, standard, true, true},
		{"explicit long count", writes + `,"cache_creation":{"ephemeral_1h_input_tokens":6}`, standard, true, true},
		{"explicit zero long count", writes + `,"cache_creation":{"ephemeral_1h_input_tokens":0}`, standard, true, true},
		{"reported input selects differing tier rates", writes, Price{InputUSD: "1", OutputUSD: "2", CacheWriteUSD: "2", Tiers: []PriceTier{{AboveInput: 6, InputUSD: "2", CacheWriteUSD: "2"}}}, true, false},
		{"actual tier needs the missing write count", `"input_tokens":7,"output_tokens":14`, tiered, true, false},
		{"actual tier accepts explicit zero writes", `"input_tokens":7,"output_tokens":14,"input_tokens_details":{"cache_write_tokens":0}`, tiered, true, true},
		{"actual tier has the default write rate", `"input_tokens":7,"output_tokens":14`, tiered, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"usage":{` + tc.counts + `}}`)
			u, ok := ParseResponseReport(body)
			if got := ok && CoversResponseUsage(body, u, Usage{}, tc.price, false, tc.long); got != tc.covered {
				t.Errorf("coverage = %t, want %t (parsed=%t)", got, tc.covered, ok)
			}
		})
	}
}

func TestBackgroundResponseSeparateCacheCoverage(t *testing.T) {
	t.Parallel()
	const reads = `"input_tokens":0,"output_tokens":14,"cache_read_input_tokens":7`
	freeWrites := Price{InputUSD: "0", OutputUSD: "2", CacheWriteUSD: "0"}
	sameTier := freeWrites
	sameTier.Tiers = []PriceTier{{AboveInput: 8, CacheWriteUSD: "0"}}
	paidTier := freeWrites
	paidTier.Tiers = []PriceTier{{AboveInput: 8, CacheWriteUSD: "1"}}
	expensiveOutput := freeWrites
	expensiveOutput.Tiers = []PriceTier{{AboveInput: 8, OutputUSD: "3"}}
	for _, tc := range []struct {
		name, counts string
		price        Price
		covered      bool
	}{
		{"all reachable tiers give a zero cost for extra writes", reads, sameTier, true},
		{"an upper tier prices extra writes", reads, paidTier, false},
		{"an upper tier reprices known usage", reads, expensiveOutput, false},
		{"matching total rules out separate writes", reads + `,"total_tokens":21`, expensiveOutput, true},
		{"explicit zero rules out separate writes", reads + `,"cache_creation_input_tokens":0`, expensiveOutput, true},
		{"omitted separate reads can also change the tier", `"input_tokens":7,"output_tokens":14,"cache_creation_input_tokens":0`, expensiveOutput, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"usage":{` + tc.counts + `}}`)
			u, ok := ParseResponseReport(body)
			if got := ok && CoversResponseUsage(body, u, Usage{}, tc.price, false, false); got != tc.covered {
				t.Errorf("coverage = %t, want %t (parsed=%t)", got, tc.covered, ok)
			}
		})
	}
}

func TestBackgroundResponseMissingOutputCoverage(t *testing.T) {
	t.Parallel()
	free := Price{InputUSD: "0", OutputUSD: "0", CacheWriteUSD: "0"}
	tiered := free
	tiered.Tiers = []PriceTier{{AboveInput: 8, OutputUSD: "3"}}
	const split = `"input_tokens":0,"cache_read_input_tokens":7`
	for _, tc := range []struct {
		name, counts string
		price        Price
		covered      bool
	}{
		{"output is free in all reachable tiers", split, free, true},
		{"output becomes billable when input tier changes", split, tiered, false},
		{"explicit zero output stays zero across tiers", split + `,"output_tokens":0`, tiered, true},
		{"explicit zero input prevents a tier change", `"input_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0`, tiered, true},
		{"omitted input can change the output tier", `"images":0`, tiered, false},
		{"known input above threshold requires output", `"input_tokens":9`, tiered, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"usage":{` + tc.counts + `}}`)
			u, ok := ParseResponseReport(body)
			if got := ok && CoversResponseUsage(body, u, Usage{}, tc.price, false, false); got != tc.covered {
				t.Errorf("coverage = %t, want %t (parsed=%t)", got, tc.covered, ok)
			}
		})
	}
}
