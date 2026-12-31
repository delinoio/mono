// SPDX-License-Identifier: Apache-2.0

package metering

import "testing"

func TestFormatUSD(t *testing.T) {
	t.Parallel()
	for micros, want := range map[int64]string{0: "0", 1: "0.000001", 1_500_000: "1.5", 10_000_000: "10", 12_345_678: "12.345678"} {
		if got := FormatUSD(micros); got != want {
			t.Errorf("%d: %s, want %s", micros, got, want)
		}
	}
}
