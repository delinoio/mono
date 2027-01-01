// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/hcsrt"
)

// mockHCSSystem is one compute system in a mock HCS inventory.
type mockHCSSystem struct {
	Owner   string
	Running bool
}

// mockHCSInventory models the Hyper-V compute system inventory of a host. A
// runtime enumerated or deletes only the systems of its own owner.
type mockHCSInventory struct {
	mu      sync.Mutex
	systems map[string]mockHCSSystem // by sandbox ID
	runs    []string                 // owners whose inventory was enumerated
	deletes []string                 // sandbox IDs whose delete the runtime requested
	denied  []string                 // foreign sandbox IDs a delete refused
}

func newMockHCSInventory() *mockHCSInventory {
	return &mockHCSInventory{systems: map[string]mockHCSSystem{}}
}

func (m *mockHCSInventory) add(owner, sandboxID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.systems[sandboxID] = mockHCSSystem{Owner: owner, Running: true}
}

func (m *mockHCSInventory) running(owner string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runs = append(m.runs, owner)
	ids := make([]string, 0, len(m.systems))
	for id, sys := range m.systems {
		if sys.Owner == owner && sys.Running {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (m *mockHCSInventory) delete(owner, sandboxID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sys, ok := m.systems[sandboxID]
	if !ok {
		m.deletes = append(m.deletes, sandboxID)
		return nil
	}
	if sys.Owner != owner {
		m.denied = append(m.denied, sandboxID)
		return fmt.Errorf("mock HCS: compute system of sandbox %s belongs to owner %q, not %q", sandboxID, sys.Owner, owner)
	}
	delete(m.systems, sandboxID)
	m.deletes = append(m.deletes, sandboxID)
	return nil
}

func (m *mockHCSInventory) closeOwner(owner string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for id, sys := range m.systems {
		if sys.Owner == owner {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		delete(m.systems, id)
		m.deletes = append(m.deletes, id)
	}
}

// mockOwnerRuntime is a minimal runtime over a mock HCS inventory. Its owner
// is the owner that the fixture passed in the runtime options.
type mockOwnerRuntime struct {
	vmruntime.Runtime
	inv   *mockHCSInventory
	owner string
}

func (r *mockOwnerRuntime) Kind() config.RuntimeKind { return config.RuntimeKindHyperV }

func (r *mockOwnerRuntime) Capabilities(context.Context) vmruntime.Capabilities {
	return vmruntime.Capabilities{}
}

func (r *mockOwnerRuntime) Create(context.Context, vmruntime.Spec) (vmruntime.VM, error) {
	return nil, errors.New("mock runtime cannot create a VM")
}

func (r *mockOwnerRuntime) Running(context.Context) ([]string, error) {
	return r.inv.running(r.owner), nil
}

func (r *mockOwnerRuntime) Delete(_ context.Context, sandboxID string) error {
	return r.inv.delete(r.owner, sandboxID)
}

func (r *mockOwnerRuntime) Close() error {
	r.inv.closeOwner(r.owner)
	return nil
}

type fixtureEntry struct {
	name  string
	setup func(*testing.T, func(hcsrt.Options) (vmruntime.Runtime, error)) *fixtureSetup
}

func fixtureEntries() []fixtureEntry {
	return []fixtureEntry{
		{
			name: "linux",
			setup: func(t *testing.T, newRuntime func(hcsrt.Options) (vmruntime.Runtime, error)) *fixtureSetup {
				t.Setenv(envKernel, "kernel")
				t.Setenv(envLifecycleRootfs, "rootfs")
				return newLinuxFixture(t, envLifecycleRootfs, newRuntime)
			},
		},
		{
			name: "windows",
			setup: func(t *testing.T, newRuntime func(hcsrt.Options) (vmruntime.Runtime, error)) *fixtureSetup {
				return newWindowsFixture(t, "images/windows", newRuntime)
			},
		},
	}
}

func TestFixtureEntryPointsUseOwnerScopedInventory(t *testing.T) {
	requireTrustedStateDir(t)
	const (
		fixtureOrphan  = "fixture-orphan"
		agentVM        = "agent-vm"
		otherFixtureVM = "other-fixture-vm"
		leftoverVM     = "setup-leftover"
	)
	for _, entry := range fixtureEntries() {
		for _, stateMode := range []string{"temporary", "configured"} {
			t.Run(entry.name+"/"+stateMode, func(t *testing.T) {
				parent := t.TempDir()
				if stateMode == "configured" {
					t.Setenv(envStateDir, parent)
				} else {
					t.Setenv(envStateDir, "")
				}
				inv := newMockHCSInventory()
				runtimeOwner := ""
				factory := func(opts hcsrt.Options) (vmruntime.Runtime, error) {
					if opts.Owner == "" || opts.Owner == hcsrt.Owner {
						t.Errorf("fixture runtime owner = %q, want a distinct fixture owner", opts.Owner)
					}
					if !strings.HasPrefix(opts.Owner, fixtureOwnerPrefix) {
						t.Errorf("fixture runtime owner = %q, want prefix %q", opts.Owner, fixtureOwnerPrefix)
					}
					if opts.VMsDir == "" || opts.Logger == nil {
						t.Errorf("fixture runtime options = %+v, want VMsDir and Logger", opts)
					}
					runtimeOwner = opts.Owner
					inv.add(opts.Owner, fixtureOrphan)
					inv.add(hcsrt.Owner, agentVM)
					inv.add(fixtureOwnerPrefix+"other", otherFixtureVM)
					return &mockOwnerRuntime{inv: inv, owner: opts.Owner}, nil
				}
				setup := entry.setup(t, factory)
				if runtimeOwner != setup.Scope.Owner {
					t.Fatalf("runtime owner = %q, fixture scope owner = %q", runtimeOwner, setup.Scope.Owner)
				}
				switch stateMode {
				case "configured":
					rel, err := filepath.Rel(parent, setup.Scope.StateDir)
					if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
						t.Fatalf("fixture state directory %q is not below configured parent %q", setup.Scope.StateDir, parent)
					}
				default:
					if rel, err := filepath.Rel(parent, setup.Scope.StateDir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
						t.Fatalf("temporary state directory %q is inside %q", setup.Scope.StateDir, parent)
					}
				}
				if rel, err := filepath.Rel(setup.Scope.StateDir, setup.VMsDir); err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					t.Fatalf("VM directory %q is not below fixture state directory %q", setup.VMsDir, setup.Scope.StateDir)
				}
				inv.mu.Lock()
				deleted, runs := slices.Clone(inv.deletes), slices.Clone(inv.runs)
				agentPresent, otherPresent := inventoryHasLocked(inv, agentVM), inventoryHasLocked(inv, otherFixtureVM)
				inv.mu.Unlock()
				if !slices.Contains(runs, setup.Scope.Owner) {
					t.Fatalf("inventory enumerated owners %v, want the fixture owner %q", runs, setup.Scope.Owner)
				}
				if !slices.Equal(deleted, []string{fixtureOrphan}) {
					t.Fatalf("startup reconciliation deleted %v, want only the fixture VM %s", deleted, fixtureOrphan)
				}
				if !agentPresent || !otherPresent {
					t.Fatalf("startup reconciliation removed a foreign VM: regular=%t other fixture=%t", agentPresent, otherPresent)
				}
				// A scoped runtime refuses a foreign VM and leaves it in place.
				if err := setup.Runtime.Delete(t.Context(), agentVM); err == nil {
					t.Fatal("fixture runtime deleted a VM of the regular agent")
				}
				// Cleanup removes only fixture resources, including one left by
				// a failed setup.
				inv.add(setup.Scope.Owner, leftoverVM)
				setup.Manager.Close()
				if err := setup.Runtime.Close(); err != nil {
					t.Fatalf("close fixture runtime: %v", err)
				}
				inv.mu.Lock()
				deleted, denied := slices.Clone(inv.deletes), slices.Clone(inv.denied)
				agentPresent, otherPresent = inventoryHasLocked(inv, agentVM), inventoryHasLocked(inv, otherFixtureVM)
				leftoverPresent := inventoryHasLocked(inv, leftoverVM)
				inv.mu.Unlock()
				if !slices.Equal(deleted, []string{fixtureOrphan, leftoverVM}) {
					t.Fatalf("fixture cleanup deleted %v, want only its VMs %v", deleted, []string{fixtureOrphan, leftoverVM})
				}
				if !slices.Equal(denied, []string{agentVM}) {
					t.Fatalf("fixture runtime refused deletes %v, want only %s", denied, agentVM)
				}
				if !agentPresent || !otherPresent || leftoverPresent {
					t.Fatalf("fixture cleanup touched the wrong VMs: regular=%t other fixture=%t leftover=%t", agentPresent, otherPresent, leftoverPresent)
				}
			})
		}
	}
}

func inventoryHasLocked(inv *mockHCSInventory, sandboxID string) bool {
	_, ok := inv.systems[sandboxID]
	return ok
}

func TestFixtureInvocationsUseDistinctScopes(t *testing.T) {
	requireTrustedStateDir(t)
	for _, entry := range fixtureEntries() {
		t.Run(entry.name, func(t *testing.T) {
			parent := t.TempDir()
			t.Setenv(envStateDir, parent)
			setups := make([]*fixtureSetup, 2)
			owners := make([]string, 2)
			for i := range setups {
				inv := newMockHCSInventory()
				setups[i] = entry.setup(t, func(opts hcsrt.Options) (vmruntime.Runtime, error) {
					owners[i] = opts.Owner
					inv.add(opts.Owner, fmt.Sprintf("fixture-orphan-%d", i))
					inv.add(hcsrt.Owner, "agent-vm")
					return &mockOwnerRuntime{inv: inv, owner: opts.Owner}, nil
				})
			}
			if setups[0].Scope.Owner == setups[1].Scope.Owner || owners[0] == owners[1] {
				t.Fatalf("two fixture invocations share HCS owner %q", owners[0])
			}
			if setups[0].Scope.StateDir == setups[1].Scope.StateDir {
				t.Fatalf("two fixture invocations share state directory %q", setups[0].Scope.StateDir)
			}
			for i, setup := range setups {
				if setup.Scope.Owner != owners[i] {
					t.Errorf("invocation %d scope owner = %q, runtime owner = %q", i, setup.Scope.Owner, owners[i])
				}
				rel, err := filepath.Rel(parent, setup.Scope.StateDir)
				if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					t.Errorf("invocation %d state directory %q is not below configured parent %q", i, setup.Scope.StateDir, parent)
				}
				if _, err := os.Stat(setup.Scope.StateDir); err != nil {
					t.Errorf("invocation %d state directory: %v", i, err)
				}
			}
		})
	}
}
