// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"errors"
	"testing"
)

func TestCheckGuestExit(t *testing.T) {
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

// The exit channel is open while the select chooses the readiness result and
// is closed only afterwards, so only the recheck in waitGuestResult can
// report the exit. Removing that recheck makes this test fail every time.
func TestWaitGuestResultRechecksExitAfterReadiness(t *testing.T) {
	t.Parallel()

	t.Run("exit after readiness", func(t *testing.T) {
		t.Parallel()
		ready := make(chan error, 1)
		ready <- nil
		exited := make(chan struct{})
		err := waitGuestResultWith(ready, exited, func() { close(exited) })
		if !errors.Is(err, errFirecrackerExitedDuringBoot) {
			t.Errorf("waitGuestResultWith() = %v, want %v", err, errFirecrackerExitedDuringBoot)
		}
	})

	t.Run("exit still open", func(t *testing.T) {
		t.Parallel()
		ready := make(chan error, 1)
		ready <- nil
		called := false
		err := waitGuestResultWith(ready, make(chan struct{}), func() { called = true })
		if err != nil {
			t.Errorf("waitGuestResultWith() = %v, want nil", err)
		}
		if !called {
			t.Error("afterReady was not called after a successful readiness result")
		}
	})

	t.Run("probe error skips the seam", func(t *testing.T) {
		t.Parallel()
		ready := make(chan error, 1)
		ready <- errors.New("probe failed")
		err := waitGuestResultWith(ready, make(chan struct{}), func() { t.Error("afterReady called after a probe error") })
		if err == nil {
			t.Error("waitGuestResultWith() = nil, want a probe error")
		}
	})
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
