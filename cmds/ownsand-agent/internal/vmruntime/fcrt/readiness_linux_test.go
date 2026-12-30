// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"errors"
	"strings"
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

// The shared boot wait is tested in guestclient. This test checks the errors
// that this runtime gives to it. The VM has no vsock socket, so no guest helper
// can answer.
func TestWaitGuestReportsFirecrackerErrors(t *testing.T) {
	t.Parallel()

	t.Run("exit during boot", func(t *testing.T) {
		t.Parallel()
		exited := make(chan struct{})
		close(exited)
		v := &vm{dir: "/nonexistent", exited: exited}
		if err := (&Runtime{}).waitGuest(context.Background(), v); !errors.Is(err, errFirecrackerExitedDuringBoot) {
			t.Errorf("waitGuest() = %v, want %v", err, errFirecrackerExitedDuringBoot)
		}
	})

	t.Run("guest not ready", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		v := &vm{dir: "/nonexistent", exited: make(chan struct{})}
		err := (&Runtime{}).waitGuest(ctx, v)
		if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "fcrt: guest helper not ready: ") {
			t.Errorf("waitGuest() = %v, want the not-ready error that wraps %v", err, context.Canceled)
		}
	})
}
