// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/hcsrt"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// mockHCSHost is the compute system inventory that the mock fixture runtimes
// share. Each system has the HCS owner that its create recorded, as the HCS
// compute system properties report it.
type mockHCSHost struct {
	mu         sync.Mutex
	systems    map[string]string
	deleted    []string
	closed     []string
	deleteErrs map[string]error
	lookupErrs map[string]error
	createErr  error
}

func newMockHCSHost() *mockHCSHost {
	return &mockHCSHost{systems: map[string]string{}, deleteErrs: map[string]error{}, lookupErrs: map[string]error{}}
}

func (h *mockHCSHost) add(id, owner string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.systems[id] = owner
}

func (h *mockHCSHost) has(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.systems[id]
	return ok
}

func (h *mockHCSHost) deletedIDs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.deleted)
}

func (h *mockHCSHost) deleteError(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.deleteErrs[id]
}

func (h *mockHCSHost) setLookupError(id string, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lookupErrs[id] = err
}

func (h *mockHCSHost) setCreateError(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.createErr = err
}

// mockHCSRuntime is one fixture invocation's owner-scoped view of the mock
// host. It mirrors the owner scope of the Hyper-V runtime: it creates systems
// under its owner, lists only systems of its owner, and deletes only systems
// whose owner it can establish as its own.
type mockHCSRuntime struct {
	host    *mockHCSHost
	owner   string
	vmsDir  string
	windows bool
}

func (r *mockHCSRuntime) Kind() config.RuntimeKind { return config.RuntimeKindHyperV }

func (r *mockHCSRuntime) Capabilities(context.Context) vmruntime.Capabilities {
	checks := []*ownsandv1.HypervisorCheck{{CheckId: "hyper-v", Passed: true}}
	guestOSes := []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.GuestOs_GUEST_OS_WINDOWS}
	if r.windows {
		checks = append(checks, &ownsandv1.HypervisorCheck{CheckId: "windows-base-image", Passed: true})
		return vmruntime.Capabilities{GuestOSes: guestOSes, BaseImages: []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_WINDOWS}, Checks: checks}
	}
	return vmruntime.Capabilities{GuestOSes: guestOSes, BaseImages: []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX}, Checks: checks}
}

func (r *mockHCSRuntime) Create(_ context.Context, spec vmruntime.Spec) (vmruntime.VM, error) {
	h := r.host
	h.mu.Lock()
	h.systems[spec.SandboxID] = r.owner
	createErr := h.createErr
	h.mu.Unlock()
	if err := os.MkdirAll(spec.Dir, 0o700); err != nil {
		return nil, err
	}
	if createErr != nil {
		// A failed setup may leave its compute system and VM directory for
		// the manager to clean up through Delete.
		return nil, createErr
	}
	return &mockHCSVM{id: spec.SandboxID, exited: make(chan struct{})}, nil
}

func (r *mockHCSRuntime) Pause(context.Context, vmruntime.VM) error { return vmruntime.ErrUnsupported }

func (r *mockHCSRuntime) Resume(context.Context, vmruntime.VM) error { return vmruntime.ErrUnsupported }

func (r *mockHCSRuntime) Snapshot(context.Context, vmruntime.VM, string) (vmruntime.SnapshotInfo, error) {
	return vmruntime.SnapshotInfo{}, vmruntime.ErrUnsupported
}

func (r *mockHCSRuntime) Delete(_ context.Context, sandboxID string) error {
	h := r.host
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.lookupErrs[sandboxID]; err != nil {
		h.deleteErrs[sandboxID] = err
		return fmt.Errorf("look up owner of %s: %w", sandboxID, err)
	}
	owner, ok := h.systems[sandboxID]
	if !ok {
		return nil
	}
	if owner != r.owner {
		err := fmt.Errorf("compute system %s belongs to owner %q, not %q", sandboxID, owner, r.owner)
		h.deleteErrs[sandboxID] = err
		return err
	}
	delete(h.systems, sandboxID)
	delete(h.deleteErrs, sandboxID)
	h.deleted = append(h.deleted, sandboxID)
	return os.RemoveAll(filepath.Join(r.vmsDir, sandboxID))
}

func (r *mockHCSRuntime) Running(context.Context) ([]string, error) {
	h := r.host
	h.mu.Lock()
	defer h.mu.Unlock()
	var ids []string
	for id, owner := range h.systems {
		if owner == r.owner {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

func (r *mockHCSRuntime) Close() error {
	h := r.host
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, owner := range h.systems {
		if owner != r.owner {
			continue
		}
		delete(h.systems, id)
		h.closed = append(h.closed, id)
		_ = os.RemoveAll(filepath.Join(r.vmsDir, id))
	}
	return nil
}

type mockHCSVM struct {
	id     string
	exited chan struct{}
}

func (v *mockHCSVM) SandboxID() string { return v.id }

func (v *mockHCSVM) Dial(context.Context) (net.Conn, error) { return nil, errors.New("no guest") }

func (v *mockHCSVM) RestorePath() ownsandv1.SandboxRestorePath {
	return ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE
}

func (v *mockHCSVM) Exited() <-chan struct{} { return v.exited }

func newFixtureTestID(t *testing.T) string {
	t.Helper()
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// openMockFixtureStore opens a store for the mock fixture tests without the
// host trust requirement of store.Open. On a non-elevated Windows account the
// temporary state root belongs to a principal that store.Open does not trust.
// The mock tests exercise the fixture owner scope, not the store trust checks.
func openMockFixtureStore(t *testing.T, dir string) (*store.Store, error) {
	t.Helper()
	st, err := store.Open(dir)
	if !errors.Is(err, store.ErrUntrustedStateDir) {
		return st, err
	}
	for _, sub := range []string{store.SandboxesDir, store.SnapshotsDir, store.VMsDir, store.ImagesDir, store.UpdateDir} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, err
		}
	}
	return store.OpenForRead(dir)
}

// seedLiveRecord stores a persisted RUNNING sandbox record, as a stale fixture
// store can hold after an interrupted setup.
func seedLiveRecord(t *testing.T, st *store.Store, id string) {
	t.Helper()
	now := time.Now()
	rec := &sandboxes.Record{
		SandboxID: id,
		State:     ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
		Revision:  1,
		VCPUCount: 1, MemoryMiB: 512, DiskGiB: 2,
		NetworkMode:  ownsandv1.NetworkMode_NETWORK_MODE_NONE,
		GuestOS:      ownsandv1.GuestOs_GUEST_OS_LINUX,
		BaseImage:    ownsandv1.BaseImage_BASE_IMAGE_LINUX,
		CreateTime:   now,
		MaxDeadline:  now.Add(time.Hour),
		IdleTTL:      time.Hour,
		IdleDeadline: now.Add(time.Hour),
	}
	if err := st.SaveSandbox(id, rec); err != nil {
		t.Fatal(err)
	}
}

// startMockFixture starts one fixture invocation through the entry point
// start. newRuntime registers ownVM in the host as a VM that belongs to this
// invocation, modeling a surviving VM or one that an earlier step created.
// prepareStore seeds the stale records of the invocation.
func startMockFixture(
	t *testing.T,
	start func(*testing.T, fixtureSetup) *fixtureEnv,
	host *mockHCSHost,
	ownVM string,
	staleIDs []string,
) (*fixtureEnv, string) {
	t.Helper()
	var owner string
	fx := start(t, fixtureSetup{
		openStore: func(dir string) (*store.Store, error) { return openMockFixtureStore(t, dir) },
		newRuntime: func(opts hcsrt.Options) (vmruntime.Runtime, error) {
			if opts.Owner == "" || opts.Owner == hcsrt.Owner {
				t.Fatalf("fixture runtime owner = %q, want a fixture-specific owner", opts.Owner)
			}
			owner = opts.Owner
			host.add(ownVM, opts.Owner)
			if err := os.MkdirAll(filepath.Join(opts.VMsDir, ownVM), 0o700); err != nil {
				t.Fatal(err)
			}
			return &mockHCSRuntime{host: host, owner: opts.Owner, vmsDir: opts.VMsDir, windows: opts.WindowsImage != ""}, nil
		},
		prepareStore: func(t *testing.T, st *store.Store) {
			for _, id := range staleIDs {
				seedLiveRecord(t, st, id)
			}
		},
	})
	if owner == "" {
		t.Fatal("fixture did not start a runtime")
	}
	return fx, owner
}

func TestFixtureEntryPointsScopeInventory(t *testing.T) {
	entries := []struct {
		name  string
		start func(*testing.T, fixtureSetup) *fixtureEnv
	}{
		{"linux", func(t *testing.T, setup fixtureSetup) *fixtureEnv {
			return startLinuxHyperVFixture(t, "kernel", "rootfs", setup)
		}},
		{"windows", func(t *testing.T, setup fixtureSetup) *fixtureEnv {
			return startWindowsHyperVFixture(t, "image", setup)
		}},
	}
	for _, entry := range entries {
		for _, state := range []struct {
			name       string
			configured bool
		}{
			{"temporary state directory", false},
			{"configured diagnostic parent", true},
		} {
			t.Run(entry.name+"/"+state.name, func(t *testing.T) {
				if state.configured {
					t.Setenv(envStateDir, t.TempDir())
				} else {
					t.Setenv(envStateDir, "")
				}
				host := newMockHCSHost()
				agentVM := newFixtureTestID(t)
				otherFixtureVM := newFixtureTestID(t)
				host.add(agentVM, hcsrt.Owner)
				host.add(otherFixtureVM, hcsrt.Owner+"-fixture-other")

				// The first fixture invocation reconciles its own VM and
				// leaves the regular agent VM and the other fixture VM alone.
				aStartupVM := newFixtureTestID(t)
				a, ownerA := startMockFixture(t, entry.start, host, aStartupVM, nil)
				if got := host.deletedIDs(); !slices.Equal(got, []string{aStartupVM}) {
					t.Fatalf("first fixture startup deleted %v, want only its own VM %s", got, aStartupVM)
				}
				if _, err := os.Stat(filepath.Join(a.vmsDir, aStartupVM)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("first fixture startup left its VM directory: %v", err)
				}
				if !host.has(agentVM) || !host.has(otherFixtureVM) {
					t.Fatal("first fixture startup stopped a VM outside its owner")
				}
				// A VM that the first fixture runs when the second fixture
				// starts must survive the second fixture's reconciliation.
				aRunningVM := newFixtureTestID(t)
				host.add(aRunningVM, ownerA)
				if err := os.MkdirAll(filepath.Join(a.vmsDir, aRunningVM), 0o700); err != nil {
					t.Fatal(err)
				}

				// The second fixture invocation shares the configured
				// diagnostic parent when one is set, has its own owner and
				// store, and its persisted records name foreign VMs including
				// one whose owner lookup fails.
				lookupFailureVM := newFixtureTestID(t)
				lookupErr := errors.New("owner lookup failed")
				host.add(lookupFailureVM, hcsrt.Owner+"-fixture-unknown")
				host.setLookupError(lookupFailureVM, lookupErr)
				bStartupVM := newFixtureTestID(t)
				b, ownerB := startMockFixture(t, entry.start, host, bStartupVM, []string{aRunningVM, agentVM, otherFixtureVM, lookupFailureVM})
				if ownerA == ownerB {
					t.Fatalf("two fixture invocations share owner %q", ownerA)
				}
				if a.stateDir == b.stateDir || a.st.Dir() == b.st.Dir() {
					t.Fatalf("two fixture invocations share state directory %q", a.stateDir)
				}
				if state.configured {
					parent := filepath.Clean(os.Getenv(envStateDir))
					for _, dir := range []string{a.stateDir, b.stateDir} {
						if filepath.Dir(filepath.Clean(dir)) != parent {
							t.Fatalf("fixture state directory %q is not under the configured parent %q", dir, parent)
						}
					}
				}
				if got := host.deletedIDs(); !slices.Equal(got, []string{aStartupVM, bStartupVM}) {
					t.Fatalf("fixture startups deleted %v, want only their own VMs", got)
				}
				for _, id := range []string{aRunningVM, agentVM, otherFixtureVM, lookupFailureVM} {
					if !host.has(id) {
						t.Fatalf("a stale record stopped VM %s of another owner", id)
					}
					if err := host.deleteError(id); err == nil {
						t.Fatalf("delete of foreign VM %s did not report an error", id)
					}
				}
				if err := host.deleteError(lookupFailureVM); !errors.Is(err, lookupErr) {
					t.Fatalf("lookup failure error = %v, want it to wrap %v", err, lookupErr)
				}

				// A failed setup of the second fixture leaves its own VM; the
				// manager retries Delete in that fixture's scope and removes
				// only its own resources.
				createErr := errors.New("fixture create failed")
				host.setCreateError(createErr)
				cmd := createCommand("", 512, 2, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
				if _, err := b.m.Create(t.Context(), cmd); err == nil {
					t.Fatal("failed fixture create succeeded")
				}
				deadline := time.Now().Add(5 * time.Second)
				for host.has(cmd.GetSandboxId()) && time.Now().Before(deadline) {
					b.m.Tick(t.Context(), false)
					time.Sleep(10 * time.Millisecond)
				}
				if host.has(cmd.GetSandboxId()) {
					t.Fatalf("failed setup left its VM %s", cmd.GetSandboxId())
				}
				if !slices.Contains(host.deletedIDs(), cmd.GetSandboxId()) {
					t.Fatalf("failed setup did not remove its own VM; deleted %v", host.deletedIDs())
				}
				if _, err := os.Stat(filepath.Join(b.vmsDir, cmd.GetSandboxId())); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("failed setup left the VM directory: %v", err)
				}
				for _, id := range []string{aRunningVM, agentVM, otherFixtureVM, lookupFailureVM} {
					if !host.has(id) {
						t.Fatalf("failed setup cleanup stopped VM %s of another owner", id)
					}
				}

				// Cleaning up the second fixture stops the VMs in its scope
				// and leaves the other owners' VMs untouched.
				bLiveVM := newFixtureTestID(t)
				host.add(bLiveVM, ownerB)
				if err := os.MkdirAll(filepath.Join(b.vmsDir, bLiveVM), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := b.rt.Close(); err != nil {
					t.Fatalf("close second fixture: %v", err)
				}
				if host.has(bLiveVM) {
					t.Fatalf("fixture cleanup left its own VM %s", bLiveVM)
				}
				for _, id := range []string{aRunningVM, agentVM, otherFixtureVM, lookupFailureVM} {
					if !host.has(id) {
						t.Fatalf("fixture cleanup stopped VM %s of another owner", id)
					}
				}
			})
		}
	}
}
