// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"errors"
	"testing"
)

func TestWaitReadyResultRechecksExitAfterReadiness(t *testing.T) {
	t.Parallel()

	exited := make(chan struct{})
	if err := checkHelperExit(exited); err != nil {
		t.Errorf("checkHelperExit() with exit open = %v, want nil", err)
	}

	close(exited)
	if err := checkHelperExit(exited); !errors.Is(err, errHelperExitedDuringStart) {
		t.Errorf("checkHelperExit() with exit closed = %v, want %v", err, errHelperExitedDuringStart)
	}
}

// TestWaitReadyResultReadyAndExitedSimultaneously covers the case where the
// readiness probe already succeeded and the helper has already exited. The
// select in waitReadyResult picks a ready branch at random, so only the exit
// recheck after a successful probe makes the result deterministic. The loop
// makes a missing recheck fail with probability 1 - 2^-iterations.
func TestWaitReadyResultReadyAndExitedSimultaneously(t *testing.T) {
	t.Parallel()

	const iterations = 1000
	for i := 0; i < iterations; i++ {
		ready := make(chan error, 1)
		ready <- nil
		exited := make(chan struct{})
		close(exited)
		if err := waitReadyResult(ready, exited); !errors.Is(err, errHelperExitedDuringStart) {
			t.Fatalf("iteration %d: waitReadyResult() with ready delivered and exit closed = %v, want %v", i, err, errHelperExitedDuringStart)
		}
	}
}

func TestWaitReadyResultProbeAndExit(t *testing.T) {
	t.Parallel()

	t.Run("successful probe", func(t *testing.T) {
		t.Parallel()
		ready := make(chan error, 1)
		ready <- nil
		if err := waitReadyResult(ready, make(chan struct{})); err != nil {
			t.Errorf("waitReadyResult() = %v, want nil", err)
		}
	})

	t.Run("probe error", func(t *testing.T) {
		t.Parallel()
		probeErr := errors.New("probe failed")
		ready := make(chan error, 1)
		ready <- probeErr
		err := waitReadyResult(ready, make(chan struct{}))
		if !errors.Is(err, probeErr) || err.Error() != "processrt: guest helper not ready: probe failed" {
			t.Errorf("waitReadyResult() = %v, want a wrapped probe error", err)
		}
	})

	t.Run("direct exit", func(t *testing.T) {
		t.Parallel()
		exited := make(chan struct{})
		close(exited)
		if err := waitReadyResult(nil, exited); !errors.Is(err, errHelperExitedDuringStart) {
			t.Errorf("waitReadyResult() = %v, want %v", err, errHelperExitedDuringStart)
		}
	})
}
