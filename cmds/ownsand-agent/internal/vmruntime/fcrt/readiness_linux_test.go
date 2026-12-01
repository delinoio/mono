// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"errors"
	"testing"
)

func TestWaitGuestResultRechecksExitAfterReadiness(t *testing.T) {
	t.Parallel()

	exited := make(chan struct{})
	if err := checkGuestExit(exited); err != nil {
		t.Errorf("checkGuestExit() with exit open = %v, want nil", err)
	}

	close(exited)
	if err := checkGuestExit(exited); !errors.Is(err, errFirecrackerExitedDuringBoot) {
		t.Errorf("checkGuestExit() with exit closed = %v, want %v", err, errFirecrackerExitedDuringBoot)
	}
}

func TestWaitGuestResultProbeAndExit(t *testing.T) {
	t.Parallel()

	t.Run("successful probe", func(t *testing.T) {
		t.Parallel()
		ready := make(chan error, 1)
		ready <- nil
		if err := waitGuestResult(ready, make(chan struct{})); err != nil {
			t.Errorf("waitGuestResult() = %v, want nil", err)
		}
	})

	t.Run("probe error", func(t *testing.T) {
		t.Parallel()
		probeErr := errors.New("probe failed")
		ready := make(chan error, 1)
		ready <- probeErr
		err := waitGuestResult(ready, make(chan struct{}))
		if !errors.Is(err, probeErr) || err.Error() != "fcrt: guest helper not ready: probe failed" {
			t.Errorf("waitGuestResult() = %v, want a wrapped probe error", err)
		}
	})

	t.Run("direct exit", func(t *testing.T) {
		t.Parallel()
		exited := make(chan struct{})
		close(exited)
		if err := waitGuestResult(nil, exited); !errors.Is(err, errFirecrackerExitedDuringBoot) {
			t.Errorf("waitGuestResult() = %v, want %v", err, errFirecrackerExitedDuringBoot)
		}
	})
}
