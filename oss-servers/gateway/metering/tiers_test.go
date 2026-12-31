// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"encoding/json"
	"testing"
)

func TestCacheAndTierCost(t *testing.T) {
	t.Parallel()
	flat := Price{InputUSD: "0.000004", OutputUSD: "0.00002"}
	cached := flat
	cached.CachedUSD, cached.CacheWriteUSD = "0.0000002", "0.000005"
	// The published prices of a model whose prompts above 100,000 tokens cost more.
	tiered := Price{
		InputUSD: "0.0000001", OutputUSD: "0.0000005", CachedUSD: "0.00000001", CacheWriteUSD: "0.000000125",
		Tiers: []PriceTier{
			{AboveInput: 100_000, InputUSD: "0.0000005", OutputUSD: "0.0000025", CachedUSD: "0.00000005", CacheWriteUSD: "0.000000625"},
			{AboveInput: 200_000, InputUSD: "0.000001"},
			{AboveInput: 300_000, OutputUSD: "0.00001"},
		},
	}
	reasoning := tiered
	reasoning.ReasoningUSD = "0"
	for name, tc := range map[string]struct {
		u     Usage
		p     Price
		cost  int64
		known bool
	}{
		"unknown cache rates use the input rate": {Usage{Input: 1000, Cached: 300, CacheWrite: 200}, flat, 4000, true},
		"separate cache rates":                   {Usage{Input: 1000, Cached: 300, CacheWrite: 200, Output: 10}, cached, 2000 + 60 + 1000 + 200, true},
		"explicit zero cache rate":               {Usage{Input: 1000, CacheWrite: 1000}, Price{InputUSD: "1", CacheWriteUSD: "0"}, 0, true},
		"threshold is exclusive":                 {Usage{Input: 100_000, Output: 1000}, tiered, 10_000 + 500, true},
		"tier applies to the whole request":      {Usage{Input: 100_001, Output: 1000}, tiered, 50_001 + 2500, true},
		"cache counts toward the threshold":      {Usage{Input: 120_000, Cached: 100_000, CacheWrite: 10_000}, tiered, 5000 + 5000 + 6250, true},
		"tier without cache rates":               {Usage{Input: 200_001, Cached: 200_001}, tiered, 200_001, true},
		"tier without an input rate":             {Usage{Input: 400_000, Cached: 400_000, Output: 100}, tiered, 4000 + 1000, true},
		"reasoning uses the tier output rate":    {Usage{Input: 100_001, Output: 1000, Reasoning: 1000}, reasoning, 50_001 + 2500, true},
		"reasoning override below the tier":      {Usage{Input: 1, Output: 1000, Reasoning: 1000}, reasoning, 0, true},
		"cache subsets exceed input":             {Usage{Input: 10, Cached: 6, CacheWrite: 5}, flat, 0, false},
		"negative cache write":                   {Usage{Input: 10, CacheWrite: -1}, flat, 0, false},
		"reported charge wins":                   {Usage{Input: 400_000, ChargeUSD: "0.000001"}, tiered, 1, true},
	} {
		if n, ok := Cost(tc.u, tc.p); n != tc.cost || ok != tc.known {
			t.Errorf("%s: %d %t", name, n, ok)
		}
	}
}

func TestPriceTierValidation(t *testing.T) {
	t.Parallel()
	for name, p := range map[string]Price{
		"zero threshold": {Tiers: []PriceTier{{InputUSD: "1"}}},
		"negative":       {Tiers: []PriceTier{{AboveInput: -1, InputUSD: "1"}}},
		"duplicate":      {Tiers: []PriceTier{{AboveInput: 1, InputUSD: "1"}, {AboveInput: 1, InputUSD: "2"}}},
		"descending":     {Tiers: []PriceTier{{AboveInput: 2, InputUSD: "1"}, {AboveInput: 1, InputUSD: "2"}}},
		"no rate":        {Tiers: []PriceTier{{AboveInput: 1}}},
		"invalid rate":   {Tiers: []PriceTier{{AboveInput: 1, CachedUSD: "-1"}}},
		"free":           {Free: true, Tiers: []PriceTier{{AboveInput: 1, InputUSD: "1"}}},
		"free write":     {Free: true, CacheWriteUSD: "1"},
		"cache write":    {CacheWriteUSD: "x"},
		"too many":       {Tiers: make([]PriceTier, maxTiers+1)},
	} {
		if p.Validate() == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if err := (Price{Free: true, CacheWriteUSD: "0", Tiers: []PriceTier{{AboveInput: 1, InputUSD: "0"}}}).Validate(); err != nil {
		t.Error(err)
	}
}

func TestNativeCacheWrites(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]Usage{
		`{"usage":{"input_tokens":12000,"output_tokens":5,"input_tokens_details":{"cached_tokens":4000,"cache_write_tokens":7000,"cache_write_tokens_details":{"ttl_30m_tokens":7000}}}}`:           {Input: 12000, Output: 5, Cached: 4000, CacheWrite: 7000},
		`{"usage":{"prompt_tokens":20,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":3,"cache_write_tokens":4},"cost":0.1}}`:                                                        {Input: 20, Output: 5, Cached: 3, CacheWrite: 4, ChargeUSD: "0.1"},
		`{"usage":{"prompt_tokens":20,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":0,"cache_creation_input_tokens":4}}}`:                                                          {Input: 20, Output: 5, CacheWrite: 4},
		`{"usage":{"prompt_tokens":20,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":15,"cache_write_tokens":40},"cost":0.1}}`:                                                      {Input: 20, Output: 5, Cached: 15, CacheWrite: 5, ChargeUSD: "0.1"},
		`{"usage":{"input_tokens":1,"cache_read_input_tokens":2,"cache_creation_input_tokens":3,"cache_creation":{"ephemeral_5m_input_tokens":1,"ephemeral_1h_input_tokens":2},"output_tokens":4}}`: {Input: 6, Output: 4, Cached: 2, CacheWrite: 3, CacheWrite5m: 1, CacheWrite1h: 2},
		`{"usageMetadata":{"promptTokenCount":11,"cachedContentTokenCount":2,"candidatesTokenCount":13}}`:                                                                                           {Input: 11, Output: 13, Cached: 2},
	} {
		if u, ok := Parse([]byte(body)); !ok || u != want {
			t.Errorf("%s got %+v %t", body, u, ok)
		}
	}
	if _, ok := Parse([]byte(`{"usage":{"input_tokens":5,"input_tokens_details":{"cache_write_tokens":-1}}}`)); ok {
		t.Error("accepted a negative cache write")
	}
}

func TestEstimateCacheWriteAndTier(t *testing.T) {
	t.Parallel()
	body := []byte(`{"prompt":"abcdefgh"}`)
	p := Price{InputUSD: "0.000004", OutputUSD: "0.00002", CacheWriteUSD: "0.000005", BytesPerToken: 1}
	q := Estimate(body, 10, p)
	if !q.Known || q.Input != 8 || q.CacheWrite != 8 || q.Expected != 240 {
		t.Fatalf("%+v", q)
	}
	p.CacheWriteUSD = "0.000001"
	if q := Estimate(body, 10, p); q.CacheWrite != 0 || q.Expected != 232 {
		t.Fatalf("a cheaper cache write reduced the reservation: %+v", q)
	}
	p.CacheWriteUSD = ""
	p.Tiers = []PriceTier{{AboveInput: 7, InputUSD: "0.00001", OutputUSD: "0.00003", CacheWriteUSD: "0.00002"}}
	if q := Estimate(body, 10, p); q.CacheWrite != 8 || q.Expected != 460 || q.Maximum != 460 {
		t.Fatalf("the estimate ignored the tier: %+v", q)
	}
	p.Tiers[0].AboveInput = 8
	if q := Estimate(body, 10, p); q.Expected != 232 {
		t.Fatalf("%+v", q)
	}
}

// A request that asks for a cache write reserves the price of its lifetime.
func TestEstimateRequestedCacheLifetime(t *testing.T) {
	t.Parallel()
	price := Price{InputUSD: "0.000004", OutputUSD: "0.00002", BytesPerToken: 1}
	for name, tc := range map[string]struct {
		body        string
		write       string
		short, long int64
		expected    int64
	}{
		"automatic":           {`{"cache_control":{"type":"ephemeral"},"prompt":"abcdefgh"}`, "", 8, 0, 40},
		"block":               {`{"system":[{"type":"text","text":"abcd","cache_control":{"type":"ephemeral","ttl":"5m"}}]}`, "", 6, 0, 30},
		"longest wins":        {`{"system":[{"text":"abcd","cache_control":{"type":"ephemeral","ttl":"1h"}}],"cache_control":{"type":"ephemeral"}}`, "", 0, 6, 48},
		"catalog 5-minute":    {`{"cache_control":{"type":"ephemeral","ttl":"1h"},"prompt":"abcdefgh"}`, "0.000005", 0, 8, 64},
		"free writes":         {`{"cache_control":{"type":"ephemeral","ttl":"1h"},"prompt":"abcdefgh"}`, "0", 0, 0, 32},
		"other cache_control": {`{"cache_control":"none","prompt":"abcdefgh"}`, "", 0, 0, 32},
	} {
		p := price
		p.CacheWriteUSD = tc.write
		q := Estimate([]byte(tc.body), 0, p)
		if !q.Known || q.CacheWrite != tc.short+tc.long || q.CacheWrite5m != tc.short || q.CacheWrite1h != tc.long || q.Expected != tc.expected {
			t.Errorf("%s: %+v", name, q)
		}
	}
}

// Records written before these fields existed keep their meaning and form.
func TestPriceStoredForm(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(Record{Price: Price{InputUSD: "1"}, Usage: Usage{Input: 1}})
	if err != nil {
		t.Fatal(err)
	}
	var stored struct{ Price, Usage map[string]any }
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CacheWriteUSD", "Tiers"} {
		if _, ok := stored.Price[name]; ok {
			t.Error("empty rate stored:", name)
		}
	}
	for _, name := range []string{"CacheWrite", "CacheWrite5m", "CacheWrite1h"} {
		if _, ok := stored.Usage[name]; ok {
			t.Error("empty quantity stored:", name)
		}
	}
}
