// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"slices"
	"testing"
)

// hideFirstListing makes the first process listing of v omit hidden, like a
// worker that reaches its group only after that listing.
func hideFirstListing(v *vm, hidden ...int) {
	first := true
	v.listProcesses = func(ctx context.Context) ([]process, error) {
		procs, err := listProcesses(ctx)
		if first {
			first = false
			procs = slices.DeleteFunc(procs, func(p process) bool { return slices.Contains(hidden, p.pid) })
		}
		return procs, err
	}
}

// TestPauseStopsWorkerMissingFromFirstListing checks that Pause stops a worker
// whose group the first enumeration did not return.
func TestPauseStopsWorkerMissingFromFirstListing(t *testing.T) {
	t.Parallel()
	rt := newRuntime(t)
	v := createSandbox(t, rt).(*vm)
	shell, sleeper := startWorker(t, v)
	hideFirstListing(v, shell, sleeper)

	if err := rt.Pause(t.Context(), v); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "worker after Pause", pid, "T")
	}
	if err := rt.Resume(t.Context(), v); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	for _, pid := range []int{shell, sleeper} {
		waitState(t, "worker after Resume", pid, "S", "R")
	}
}
