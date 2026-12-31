// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"testing"
	"time"
)

func TestListValue(t *testing.T) {
	t.Parallel()
	rates := Price{InputUSD: "0.001", OutputUSD: "0.002"}
	used := Usage{Input: 1000, Output: 500}
	with := func(f func(*Usage)) Usage { u := used; f(&u); return u }
	for _, tc := range []struct {
		name  string
		usage Usage
		price Price
		want  int64
		known bool
	}{
		{"rate card", used, rates, 2_000_000, true},
		{"a charge of zero", with(func(u *Usage) { u.ChargeUSD = "0" }), rates, 2_000_000, true},
		{"another charge", with(func(u *Usage) { u.ChargeUSD = "7" }), rates, 2_000_000, true},
		{"a charge without rates", with(func(u *Usage) { u.ChargeUSD = "7" }), Price{}, 0, false},
		{"a charge without quantities", Usage{ChargeUSD: "7"}, rates, 0, false},
		{"a charge for an incomplete response", with(func(u *Usage) { u.ChargeUSD, u.Incomplete = "7", true }), rates, 0, false},
		{"a free route", used, Price{Free: true}, 0, false},
		{"rates of zero", used, Price{InputUSD: "0", OutputUSD: "0.0"}, 0, false},
		{"input rate of scientific zero", used, Price{InputUSD: "0e0", OutputUSD: "0.0"}, 0, false},
		{"rates of zero with a charge", with(func(u *Usage) { u.ChargeUSD = "7" }), Price{InputUSD: "0", OutputUSD: "0"}, 0, false},
		{"output rate of scientific zero with a charge", with(func(u *Usage) { u.ChargeUSD = "7" }), Price{InputUSD: "0", OutputUSD: "0.000E+9"}, 0, false},
		{"positive input rate rounded to zero", used, Price{InputUSD: "1e-10", OutputUSD: "0e0"}, 0, true},
		{"positive output rate rounded to zero", used, Price{InputUSD: "0e0", OutputUSD: "1e-10"}, 0, true},
		{"no price", used, Price{}, 0, false},
	} {
		var s State
		r := Record{ID: "r", Workspace: "w", At: time.Unix(1, 0), Usage: tc.usage, Price: tc.price}
		if err := s.Record(r); err != nil {
			t.Fatal(tc.name, err)
		}
		if got, known := s.Records["w"]["r"].ListValue(); known != tc.known || known && got != tc.want {
			t.Errorf("%s: %d %v", tc.name, got, known)
		}
	}
}
