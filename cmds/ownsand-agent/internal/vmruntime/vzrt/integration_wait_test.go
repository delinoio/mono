// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"fmt"
	"testing"
	"testing/synctest"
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

func TestWaitForCondition(t *testing.T) {
	t.Parallel()
	const timeout = 30 * time.Second
	tests := []struct {
		name          string
		probeDuration time.Duration
		readyAt       time.Duration
		wantElapsed   time.Duration
		wantProbes    int
		wantTimeout   bool
	}{
		{name: "immediate success", wantProbes: 1},
		{name: "success on retry", readyAt: 100 * time.Millisecond, wantElapsed: 100 * time.Millisecond, wantProbes: 2},
		{name: "success just before deadline", probeDuration: timeout - time.Nanosecond, wantElapsed: timeout - time.Nanosecond, wantProbes: 1},
		{name: "success at deadline", probeDuration: timeout, wantElapsed: timeout, wantProbes: 1, wantTimeout: true},
		{name: "success after deadline", probeDuration: timeout + time.Nanosecond, wantElapsed: timeout + time.Nanosecond, wantProbes: 1, wantTimeout: true},
		{name: "condition stays false through deadline", readyAt: timeout + time.Nanosecond, wantElapsed: timeout, wantProbes: 300, wantTimeout: true},
		{name: "retry delay ends at deadline", probeDuration: timeout - 50*time.Millisecond, readyAt: timeout, wantElapsed: timeout, wantProbes: 1, wantTimeout: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const condition = "the marker in console.log"
				start := time.Now()
				probes := 0
				err := waitForCondition(condition, func() bool {
					if elapsed := time.Since(start); elapsed >= timeout {
						t.Errorf("probe started at %v, want before %v", elapsed, timeout)
					}
					probes++
					time.Sleep(tt.probeDuration)
					return time.Since(start) >= tt.readyAt
				})
				if tt.wantTimeout {
					if want := "timed out waiting for " + condition; err == nil || err.Error() != want {
						t.Errorf("waitForCondition error = %v, want %q", err, want)
					}
				} else if err != nil {
					t.Errorf("waitForCondition error = %v", err)
				}
				if elapsed := time.Since(start); elapsed != tt.wantElapsed {
					t.Errorf("elapsed = %v, want %v", elapsed, tt.wantElapsed)
				}
				if probes != tt.wantProbes {
					t.Errorf("probes = %d, want %d", probes, tt.wantProbes)
				}
			})
		})
	}
}
