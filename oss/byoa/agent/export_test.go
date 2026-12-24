// SPDX-License-Identifier: Apache-2.0

package agent

import "time"

// SetWriteTimeout changes the limit of a blocked write until restore is
// called.
func SetWriteTimeout(limit time.Duration) (restore func()) {
	before := writeTimeout
	writeTimeout = limit
	return func() { writeTimeout = before }
}
