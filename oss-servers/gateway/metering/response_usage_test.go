// SPDX-License-Identifier: Apache-2.0

package metering

import "testing"

func TestBackgroundResponseUsageCoverage(t *testing.T) {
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
			body := []byte(`{"response":{"usage":{` + tc.fields + `}}}`)
			usage, ok := ParseResponseReport(body)
			if !ok {
				t.Fatal("usage parser rejected the fixture")
			}
			if got := CoversResponseUsage(body, usage, Usage{}, tc.price); got != tc.covered {
				t.Errorf("coverage = %t, want %t", got, tc.covered)
			}
		})
	}
}

func TestBackgroundResponseChargeWithIncompleteCounts(t *testing.T) {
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
