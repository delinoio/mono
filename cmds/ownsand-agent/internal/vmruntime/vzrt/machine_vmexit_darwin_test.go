// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"testing"

	"github.com/Code-Hex/vz/v3"
)

func TestVMExitReleaseEndsWatcherWithoutTerminalState(t *testing.T) {
	states := make(chan vz.VirtualMachineState)
	exit := WatchVMExit(states)
	exit.Release()
	exit.Release() // Safe to repeat.
	select {
	case <-exit.watcher.done:
	default:
		t.Fatal("Release returned while the watcher goroutine was still active")
	}
	select {
	case <-exit.Done():
		t.Fatal("Release was reported as a VM exit")
	default:
	}
}

func TestVMExitReleaseAfterNotificationDrivenExit(t *testing.T) {
	states := make(chan vz.VirtualMachineState, 2)
	exit := WatchVMExit(states)
	states <- vz.VirtualMachineStateRunning
	states <- vz.VirtualMachineStateStopped
	if got := exit.State(); got != vz.VirtualMachineStateStopped {
		t.Fatalf("state = %v, want stopped", got)
	}
	exit.Release()
	select {
	case <-exit.watcher.done:
	default:
		t.Fatal("Release returned while the watcher goroutine was still active")
	}
}
