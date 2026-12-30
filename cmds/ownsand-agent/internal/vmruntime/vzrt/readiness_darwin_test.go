// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Code-Hex/vz/v3"
)

// The shared boot wait is tested in guestclient. This test checks the errors
// that this runtime gives to it. The VM has no virtual machine, so no guest
// helper can answer.
func TestWaitGuestReportsVirtualizationErrors(t *testing.T) {
	t.Parallel()

	vmWithExit := func(exited chan struct{}) *vm {
		return &vm{id: "sandbox", watcher: &machineWatcher[vz.VirtualMachineState]{exited: exited}}
	}

	t.Run("exit during boot", func(t *testing.T) {
		t.Parallel()
		exited := make(chan struct{})
		close(exited)
		err := (&Runtime{}).waitGuest(context.Background(), vmWithExit(exited))
		if err == nil || err.Error() != "vzrt: the VM stopped during boot" {
			t.Errorf("waitGuest() = %v, want %q", err, "vzrt: the VM stopped during boot")
		}
	})

	t.Run("guest not ready", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := (&Runtime{}).waitGuest(ctx, vmWithExit(make(chan struct{})))
		if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "vzrt: guest helper not ready: ") {
			t.Errorf("waitGuest() = %v, want the not-ready error that wraps %v", err, context.Canceled)
		}
	})
}
