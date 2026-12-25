// SPDX-License-Identifier: FSL-1.1-ALv2

package auth_test

import (
	"fmt"
	"time"
)

// awaitHook waits until the server runs the hook of a probe call, which
// signals ready. A call that returns before that never reaches the hook, so
// awaitHook reports its client error instead of waiting for the package
// timeout. The result of a call that did reach the hook stays in result.
func awaitHook(ready <-chan struct{}, result chan error, timeout time.Duration) error {
	select {
	case <-ready:
		return nil
	case err := <-result:
		// A call can also end after its hook ran; both channels are then ready.
		select {
		case <-ready:
			result <- err
			return nil
		default:
			return fmt.Errorf("call returned before its hook: %w", err)
		}
	case <-time.After(timeout):
		return fmt.Errorf("call did not reach its hook in %v", timeout)
	}
}
