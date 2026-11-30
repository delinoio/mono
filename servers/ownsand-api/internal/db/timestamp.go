// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import "time"

// SplitTimestamp returns a PostgreSQL timestamp and its remaining nanoseconds.
// Compare both parts in order to compare the original instants.
func SplitTimestamp(t time.Time) (time.Time, int16) {
	return t.Truncate(time.Microsecond), int16(t.Nanosecond() % int(time.Microsecond))
}
