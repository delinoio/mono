// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"sync"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// fixtureInventory limits the runtime of an opt-in fixture to the VMs of that
// fixture. The Hyper-V runtime lists every compute system of the agent's HCS
// owner, so the startup reconciliation of a manager with a test store would
// stop the VMs of an installed agent on the same host as orphans.
//
// The fixture owns a sandbox when its VM directory is in the fixture's VM
// directory at construction (left by an earlier run that kept the state
// directory) or when this runtime created it. Ownership never ends, so a
// leftover check after a delete still reports a VM that runs.
type fixtureInventory struct {
	vmruntime.Runtime
	mu    sync.Mutex
	owned map[string]bool
}

func newFixtureInventory(rt vmruntime.Runtime, vmsDir string) (*fixtureInventory, error) {
	entries, err := os.ReadDir(vmsDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	f := &fixtureInventory{Runtime: rt, owned: map[string]bool{}}
	for _, entry := range entries {
		f.owned[entry.Name()] = true
	}
	return f, nil
}

func (f *fixtureInventory) owns(sandboxID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.owned[sandboxID]
}

func (f *fixtureInventory) Create(ctx context.Context, spec vmruntime.Spec) (vmruntime.VM, error) {
	f.mu.Lock()
	f.owned[spec.SandboxID] = true
	f.mu.Unlock()
	return f.Runtime.Create(ctx, spec)
}

// Running keeps the error of an incomplete inventory with the filtered list.
func (f *fixtureInventory) Running(ctx context.Context) ([]string, error) {
	ids, err := f.Runtime.Running(ctx)
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !f.owns(id) }), err
}

// Delete never reaches the runtime for a VM of another owner, so that VM is
// not opened, stopped or removed.
func (f *fixtureInventory) Delete(ctx context.Context, sandboxID string) error {
	if !f.owns(sandboxID) {
		return nil
	}
	return f.Runtime.Delete(ctx, sandboxID)
}
