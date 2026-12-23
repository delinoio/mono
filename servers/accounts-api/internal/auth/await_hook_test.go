// SPDX-License-Identifier: FSL-1.1-ALv2

package auth_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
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

func TestAwaitHookReportsEarlyClientError(t *testing.T) {
	t.Parallel()
	result := make(chan error, 1)
	result <- context.Canceled

	err := awaitHook(make(chan struct{}), result, 10*time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want the client error %v", err, context.Canceled)
	}
}

func TestAwaitHookKeepsResultOfCallThatReachedHook(t *testing.T) {
	t.Parallel()
	// select picks either ready channel at random, so repeat to cover both.
	for range 100 {
		ready := make(chan struct{}, 1)
		ready <- struct{}{}
		result := make(chan error, 1)
		result <- context.DeadlineExceeded

		if err := awaitHook(ready, result, 10*time.Second); err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		if len(result) != 1 {
			t.Fatal("the call result was consumed")
		}
	}
}
