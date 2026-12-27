// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"encoding/json"
	"strings"
	"testing"
)

// A batch quote applies the estimation settings of a route, as an estimate of
// each line would.
func TestBatchQuoteEstimationSettings(t *testing.T) {
	t.Parallel()
	line := func(text int) []byte {
		return []byte(`{"model":"m","messages":[{"content":"` + strings.Repeat("a", text) + `"}],"tools":[{"name":"f"}]}`)
	}
	for _, test := range []struct {
		name  string
		texts []int
		price Price
	}{
		{"default", []int{400, 400}, Price{}},
		{"byte tokens", []int{400, 400}, Price{BytesPerToken: 1}},
		{"expected output above the default", []int{400, 400}, Price{ExpectedOutput: 1024}},
		{"expected output below the default", []int{400, 400}, Price{ExpectedOutput: 16}},
		{"uneven lines", []int{1, 7, 402}, Price{BytesPerToken: 3, ExpectedOutput: 1024}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			price := test.price
			price.InputUSD, price.OutputUSD = "0.000001", "0.000002"
			var batch Batch
			var input, output, context int64
			for _, size := range test.texts {
				if err := batch.Add(line(size), 2048); err != nil {
					t.Fatal(err)
				}
				one := Estimate(line(size), 2048, price)
				input, output, context = input+one.Input, output+one.Output, max(context, one.ContextInput+2048)
			}
			q := batch.Quote(price)
			// The batch keeps total sizes, so it can round up at most once more
			// for the text and once for the tools of each line.
			slack := 2 * int64(len(test.texts))
			if !q.Known || q.Output != output || q.Input < input || q.Input > input+slack || q.ContextInput < context || q.ContextInput > context+1 {
				t.Fatalf("input %d want %d, output %d want %d, context %d want %d", q.Input, input, q.Output, output, q.ContextInput, context)
			}
		})
	}
}

// A batch reservation is not below the sum of an estimate of each line, also
// for the cache writes that the lines ask for.
func TestBatchQuoteCoversLineEstimates(t *testing.T) {
	t.Parallel()
	line := func(text int, control string) []byte {
		return []byte(`{"model":"m","max_tokens":1,"messages":[{"role":"user","content":[{"type":"text","text":"` +
			strings.Repeat("a", text) + `"` + control + `}]}]}`)
	}
	const (
		none        = ""
		oneHourTTL  = `,"cache_control":{"type":"ephemeral","ttl":"1h"}`
		fiveMinTTL  = `,"cache_control":{"type":"ephemeral","ttl":"5m"}`
		defaultTTL  = `,"cache_control":{"type":"ephemeral"}`
		inputUSD    = "0.000003"
		repetitions = 1000
	)
	input := Price{InputUSD: inputUSD, OutputUSD: "0"}
	withWrite := func(rate string) Price {
		p := input
		p.CacheWriteUSD = rate
		return p
	}
	for _, test := range []struct {
		name     string
		text     int
		controls []string
		price    Price
		limit    int64
		// minimum is a lower bound of the reservation in micro-USD that does not
		// depend on the implementation of Estimate.
		minimum int64
	}{
		{"one hour", 4000, []string{oneHourTTL}, input, 0, 6_012_000},
		{"five minutes", 4000, []string{fiveMinTTL}, input, 0, 3_758_000},
		{"default lifetime", 4000, []string{defaultTTL}, input, 0, 3_750_000},
		{"no cache control", 4000, []string{none}, input, 0, 3_003_000},
		{"one hour, low write rate", 4000, []string{oneHourTTL}, withWrite("0.000004"), 0, 6_012_000},
		{"one hour, high write rate", 4000, []string{oneHourTTL}, withWrite("0.000009"), 0, 9_018_000},
		{"one hour, free writes", 4000, []string{oneHourTTL}, withWrite("0"), 0, 3_006_000},
		{"mixed lifetimes", 4000, []string{none, fiveMinTTL, oneHourTTL}, input, 0, 0},
		{"mixed lifetimes, write rate between", 4000, []string{none, fiveMinTTL, oneHourTTL}, withWrite("0.000005"), 0, 0},
		// The last token of each line holds one byte, so the total size leaves
		// no spare tokens, and each estimate rounds half a micro-USD up.
		{"rounding of five minute writes", 3999, []string{fiveMinTTL}, input, 0, 0},
		{"rounding of small costs", 9, []string{none, oneHourTTL}, Price{InputUSD: "0.00000015", OutputUSD: "0.0000006"}, 100, 0},
		{"byte tokens and tiers", 4000, []string{none, oneHourTTL}, Price{BytesPerToken: 1, InputUSD: inputUSD, OutputUSD: "0.000015", Tiers: []PriceTier{{AboveInput: 200_000, InputUSD: "0.000006"}}}, 100, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var batch Batch
			var sum, writes5m, writes1h int64
			for i := range repetitions {
				body := line(test.text, test.controls[i%len(test.controls)])
				if err := batch.Add(body, test.limit); err != nil {
					t.Fatal(err)
				}
				one := Estimate(body, test.limit, test.price)
				if !one.Known {
					t.Fatalf("estimate %+v", one)
				}
				sum, writes5m, writes1h = sum+one.Expected, writes5m+one.CacheWrite5m, writes1h+one.CacheWrite1h
			}
			q := batch.Quote(test.price)
			if !q.Known || q.Expected < sum || q.Expected < test.minimum || q.Maximum < q.Expected || q.CacheWrite5m < writes5m || q.CacheWrite1h < writes1h {
				t.Fatalf("quote %+v, want expected %d and at least %d, writes %d and %d", q, sum, test.minimum, writes5m, writes1h)
			}
		})
	}
}

// A file that was uploaded before the gateway kept the cache lifetimes has only
// total sizes. Its input counts as 1-hour writes, which no line costs more than.
func TestBatchQuoteWithoutLifetimes(t *testing.T) {
	t.Parallel()
	var batch Batch
	const stored = `{"Model":"m","Requests":2,"TextBytes":8000,"TextLines":2,"ToolBytes":0,"ToolLines":0,"TokenIDs":0,"Images":0,"AudioMS":0,"Incomplete":false,"MaxOutput":0,"ContextText":4000,"ContextTools":0,"ContextFixed":0}`
	if err := json.Unmarshal([]byte(stored), &batch); err != nil {
		t.Fatal(err)
	}
	q := batch.Quote(Price{InputUSD: "0.000003", OutputUSD: "0"})
	if !q.Known || q.Input != 2001 || q.CacheWrite != q.Input || q.CacheWrite1h != q.Input || q.CacheWrite5m != 0 || q.Expected != 12_007 {
		t.Fatalf("quote %+v", q)
	}
}
