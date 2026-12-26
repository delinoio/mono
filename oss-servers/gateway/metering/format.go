// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"strconv"
	"strings"
)

// FormatUSD writes a nonnegative micro-USD amount as a decimal string.
func FormatUSD(micros int64) string {
	whole, fraction := strconv.FormatInt(micros/1_000_000, 10), strconv.FormatInt(1_000_000+micros%1_000_000, 10)[1:]
	if fraction = strings.TrimRight(fraction, "0"); fraction == "" {
		return whole
	}
	return whole + "." + fraction
}
