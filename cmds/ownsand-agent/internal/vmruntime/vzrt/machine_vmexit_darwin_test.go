// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"testing"

	"github.com/Code-Hex/vz/v3"
)

func TestVMExitReleaseEndsWatcherWithoutTerminalState(t *testing.T) {
	t.Parallel()
	states := make(chan vz.VirtualMachineState)
	exit := WatchVMExit(states)
	t.Cleanup(exit.watcher.cancel)
	releaseVMExitWithinDeadline(t, exit, "Release")
	releaseVMExitWithinDeadline(t, exit, "repeated Release")
	select {
	case <-exit.Done():
		t.Fatal("Release was reported as a VM exit")
	default:
	}
}

func TestVMExitReleaseAfterNotificationDrivenExit(t *testing.T) {
	t.Parallel()
	states := make(chan vz.VirtualMachineState, 2)
	exit := WatchVMExit(states)
	t.Cleanup(exit.watcher.cancel)
	states <- vz.VirtualMachineStateRunning
	states <- vz.VirtualMachineStateStopped

	var got vz.VirtualMachineState
	_ = returnsWithinDeadline(t, "State after a terminal notification", func() error {
		got = exit.State()
		return nil
	})
	if got != vz.VirtualMachineStateStopped {
		t.Fatalf("state = %v, want stopped", got)
	}
	releaseVMExitWithinDeadline(t, exit, "Release after VM exit")
}

func releaseVMExitWithinDeadline(t *testing.T, exit *VMExit, step string) {
	t.Helper()
	_ = returnsWithinDeadline(t, step, func() error {
		exit.Release()
		return nil
	})
	select {
	case <-exit.watcher.done:
	default:
		t.Fatalf("%s returned while the watcher goroutine was still active", step)
	}
}

// TestVMExitStateReportsAStateThatCleanupPublished covers a cleanup that
// confirmed a failed VM by reading its state: no notification carries the
// state, and State must report the published Error, not the zero value.
func TestVMExitStateReportsAStateThatCleanupPublished(t *testing.T) {
	t.Parallel()
	for _, want := range []vz.VirtualMachineState{vz.VirtualMachineStateError, vz.VirtualMachineStateStopped} {
		exit := WatchVMExit(make(chan vz.VirtualMachineState))
		t.Cleanup(exit.Release)
		exit.watcher.publishExit(want)
		// A later competing observation does not replace the published state.
		exit.watcher.publishExit(vz.VirtualMachineStateRunning)
		if got := exit.State(); got != want {
			t.Fatalf("state = %v, want %v", got, want)
		}
	}
}
