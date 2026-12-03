// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"os/exec"
	"sync"
	"testing"
)

// TestRunningExcludesVMBeforeLaunchPublication covers the window in which
// Create has registered a VM but startProcess has not published its process:
// the VM has no confirmed live process, so Running must not report it, and
// must report it once the launch is published.
func TestRunningExcludesVMBeforeLaunchPublication(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	v := &vm{id: "pending"}
	f.r.mu.Lock()
	f.r.vms[v.id] = v
	f.r.mu.Unlock()

	ids, err := f.r.Running(t.Context())
	if err != nil || len(ids) != 0 {
		t.Fatalf("Running before launch publication = %v, %v; want no sandboxes", ids, err)
	}
	if got := v.Exited(); got != nil {
		t.Fatalf("Exited before launch publication = %v, want nil", got)
	}

	exited := make(chan struct{})
	v.mu.Lock()
	v.cmd, v.launch, v.exited = &exec.Cmd{}, &launch{exited: exited}, exited
	v.mu.Unlock()
	ids, err = f.r.Running(t.Context())
	if err != nil || len(ids) != 1 || ids[0] != "pending" {
		t.Fatalf("Running after launch publication = %v, %v; want [pending]", ids, err)
	}

	close(exited)
	ids, err = f.r.Running(t.Context())
	if err != nil || len(ids) != 0 {
		t.Fatalf("Running after exit = %v, %v; want no sandboxes", ids, err)
	}
}

// TestRunningRacesLaunchPublication overlaps readers of the exit channel
// with the publication under the race detector.
func TestRunningRacesLaunchPublication(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	v := &vm{id: "racing"}
	f.r.mu.Lock()
	f.r.vms[v.id] = v
	f.r.mu.Unlock()

	exited := make(chan struct{})
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			<-start
			for range 200 {
				if _, err := f.r.Running(t.Context()); err != nil {
					t.Errorf("Running: %v", err)
				}
				_ = v.hasExited()
				_ = checkGuestExit(v.Exited())
			}
		})
	}
	wg.Go(func() {
		<-start
		v.mu.Lock()
		v.cmd, v.launch, v.exited = &exec.Cmd{}, &launch{exited: exited}, exited
		v.mu.Unlock()
	})
	close(start)
	wg.Wait()

	if ids, err := f.r.Running(t.Context()); err != nil || len(ids) != 1 {
		t.Fatalf("Running after publication = %v, %v; want one sandbox", ids, err)
	}
}
