// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"fmt"
	"time"
)

// waitForCondition accepts a successful probe only before the 30-second deadline.
func waitForCondition(what string, cond func() bool) error {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		ready := cond()
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		if ready {
			return nil
		}
		time.Sleep(min(100*time.Millisecond, remaining))
	}
	return fmt.Errorf("timed out waiting for %s", what)
}
