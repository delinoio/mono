// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestHyperVCheckUsesGivenOwner(t *testing.T) { //nolint:paralleltest // Replaces the HCS hooks.
	origLoad, origEnum := hcsLoadFunc, enumerateSystemsFunc
	t.Cleanup(func() { hcsLoadFunc, enumerateSystemsFunc = origLoad, origEnum })
	hcsLoadFunc = func() error { return nil }
	const owner = "ownsand-agent-fixture-test"
	var gotOwner string
	enumerateSystemsFunc = func(_ context.Context, got string) ([]systemProperties, error) {
		gotOwner = got
		return nil, nil
	}
	passed, detail := hyperVCheck(t.Context(), func() bool { return true }, owner)
	if !passed || gotOwner != owner || !strings.Contains(detail, owner) {
		t.Fatalf("hyperVCheck = %t, %q, enumerated owner %q; want success for %q", passed, detail, gotOwner, owner)
	}
}

func TestLaunchVMUsesRuntimeOwner(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		owner string
		want  string
	}{
		{name: "default", want: Owner},
		{name: "scoped", owner: "ownsand-agent-fixture-test", want: "ownsand-agent-fixture-test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := &Runtime{
				opts:   Options{Owner: tc.owner},
				logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
				vms:    map[string]*vm{},
			}
			var doc computeSystemDoc
			stopErr := errors.New("stop after the create")
			ops := vmCreateOps{createSystem: func(_ string, d any) (*system, error) {
				doc = d.(computeSystemDoc)
				return nil, stopErr
			}}
			v := newVM(vmruntime.Spec{SandboxID: "sb", GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX})
			if _, _, err := r.launchVM(t.Context(), v, vmSpec{}, ops, vmLaunch{}, func() error { return nil }); !errors.Is(err, stopErr) {
				t.Fatalf("launchVM = %v, want %v", err, stopErr)
			}
			if doc.Owner != tc.want {
				t.Fatalf("compute system owner = %q, want %q", doc.Owner, tc.want)
			}
		})
	}
}

// ownerTestInventory is a mock HCS inventory keyed by compute system ID.
type ownerTestInventory struct {
	mu         sync.Mutex
	systems    map[string]systemProperties
	enumerated []string
	queried    []string
	opened     []string
	terminated []string
}

func newOwnerTestInventory(systems ...systemProperties) *ownerTestInventory {
	inv := &ownerTestInventory{systems: map[string]systemProperties{}}
	for _, s := range systems {
		inv.systems[s.ID] = s
	}
	return inv
}

func (i *ownerTestInventory) enumerate(owner string) []systemProperties {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.enumerated = append(i.enumerated, owner)
	var list []systemProperties
	for _, s := range i.systems {
		if s.Owner == owner {
			list = append(list, s)
		}
	}
	return list
}

func (i *ownerTestInventory) query(query map[string][]string) ([]systemProperties, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	ids := query["Ids"]
	i.queried = append(i.queried, ids...)
	var list []systemProperties
	for _, id := range ids {
		if s, ok := i.systems[id]; ok {
			list = append(list, s)
		}
	}
	return list, nil
}

func (i *ownerTestInventory) open(computeID string) (*system, error) {
	i.mu.Lock()
	i.opened = append(i.opened, computeID)
	i.mu.Unlock()
	if _, ok := i.systems[computeID]; !ok {
		return nil, &hcsError{op: "HcsOpenComputeSystem", hr: hrSystemNotFound}
	}
	sys := fakeSystem(func(s *system) error {
		i.mu.Lock()
		i.terminated = append(i.terminated, s.id)
		i.mu.Unlock()
		s.markExited()
		return nil
	})
	sys.id = computeID
	return sys, nil
}

func (i *ownerTestInventory) installHooks(t *testing.T) {
	t.Helper()
	origLoad, origEnum, origQuery, origOpen := hcsLoadFunc, enumerateSystemsFunc, querySystemsFunc, openSystemFunc
	hcsLoadFunc = func() error { return nil }
	enumerateSystemsFunc = func(_ context.Context, owner string) ([]systemProperties, error) {
		return i.enumerate(owner), nil
	}
	querySystemsFunc = func(query map[string][]string, _ time.Time) ([]systemProperties, error) {
		return i.query(query)
	}
	openSystemFunc = func(computeID string) (*system, error) {
		return i.open(computeID)
	}
	t.Cleanup(func() {
		hcsLoadFunc, enumerateSystemsFunc, querySystemsFunc, openSystemFunc = origLoad, origEnum, origQuery, origOpen
	})
}

func TestScopedRuntimeInventoryAndCleanupUseOnlyItsOwner(t *testing.T) { //nolint:paralleltest // Replaces the HCS hooks.
	const (
		fixtureOwner = "ownsand-agent-fixture-test"
		fixtureID    = "fixture-vm"
		agentID      = "agent-vm"
		trackedID    = "tracked-fixture"
	)
	inv := newOwnerTestInventory(
		systemProperties{ID: systemID(fixtureID), Owner: fixtureOwner, State: "Running"},
		systemProperties{ID: systemID(agentID), Owner: Owner, State: "Running"},
	)
	inv.installHooks(t)
	vmsDir := t.TempDir()
	fixtureDir := filepath.Join(vmsDir, fixtureID)
	if err := os.MkdirAll(fixtureDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixtureDir, diskFile), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	foreignDir := filepath.Join(t.TempDir(), "vms", agentID)
	if err := os.MkdirAll(foreignDir, 0o700); err != nil {
		t.Fatal(err)
	}
	foreignDisk := filepath.Join(foreignDir, diskFile)
	if err := os.WriteFile(foreignDisk, []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	r := &Runtime{
		opts:   Options{VMsDir: vmsDir, Owner: fixtureOwner},
		logger: logger,
		vms:    map[string]*vm{},
		stop:   func() {},
		done:   make(chan struct{}),
	}
	close(r.done)
	ids, err := r.Running(t.Context())
	if err != nil || !slices.Equal(ids, []string{fixtureID}) {
		t.Fatalf("Running = %v, %v, want only %s", ids, err, fixtureID)
	}
	// A scoped runtime checks the owner of an untracked compute system before
	// it opens it and leaves a foreign system and its files untouched.
	if err := r.Delete(t.Context(), agentID); err == nil {
		t.Fatal("Delete of a regular agent VM succeeded")
	}
	if _, err := os.Stat(foreignDisk); err != nil {
		t.Fatalf("Delete of a regular agent VM touched its files: %v", err)
	}
	if err := r.Delete(t.Context(), fixtureID); err != nil {
		t.Fatalf("Delete of the fixture VM = %v", err)
	}
	if _, err := os.Stat(fixtureDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the fixture VM directory remains after Delete: %v", err)
	}
	if _, err := os.Stat(foreignDisk); err != nil {
		t.Fatalf("Delete of the fixture VM touched the regular agent VM: %v", err)
	}
	// Runtime.Close removes a tracked fixture VM and leaves foreign compute
	// systems and their files untouched.
	trackedDir := filepath.Join(vmsDir, trackedID)
	if err := os.MkdirAll(trackedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	trackedSys := fakeSystem(func(s *system) error {
		inv.mu.Lock()
		inv.terminated = append(inv.terminated, s.id)
		inv.mu.Unlock()
		s.markExited()
		return nil
	})
	trackedSys.id = systemID(trackedID)
	tracked := &vm{id: trackedID, dir: trackedDir, exited: make(chan struct{}), stopping: make(chan struct{})}
	tracked.mu.Lock()
	tracked.sys = trackedSys
	tracked.mu.Unlock()
	r.mu.Lock()
	r.vms[trackedID] = tracked
	r.mu.Unlock()
	if err := r.Close(); err != nil {
		t.Fatalf("Runtime.Close = %v", err)
	}
	if _, err := os.Stat(trackedDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Runtime.Close left the tracked fixture VM directory: %v", err)
	}
	if _, err := os.Stat(foreignDisk); err != nil {
		t.Fatalf("Runtime.Close touched the regular agent VM: %v", err)
	}
	inv.mu.Lock()
	enumerated := slices.Clone(inv.enumerated)
	queried, opened, terminated := slices.Clone(inv.queried), slices.Clone(inv.opened), slices.Clone(inv.terminated)
	inv.mu.Unlock()
	if !slices.Equal(enumerated, []string{fixtureOwner}) {
		t.Fatalf("enumerated owners = %v, want [%s]", enumerated, fixtureOwner)
	}
	wantQueried := []string{systemID(agentID), systemID(fixtureID)}
	wantOpened := []string{systemID(fixtureID)}
	wantTerminated := []string{systemID(fixtureID), systemID(trackedID)}
	if !slices.Equal(queried, wantQueried) || !slices.Equal(opened, wantOpened) || !slices.Equal(terminated, wantTerminated) {
		t.Fatalf("actions: queried %v, opened %v, terminated %v; want %v, %v, %v", queried, opened, terminated, wantQueried, wantOpened, wantTerminated)
	}
}

func requireTrustedStateStore(t *testing.T) {
	t.Helper()
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	member, err := windows.Token(0).IsMember(admins)
	if err != nil {
		t.Fatalf("check the Administrators membership: %v", err)
	}
	if !member {
		t.Skip("the Windows state store needs an elevated test account")
	}
}

func TestScopedRuntimeStartupReconciliationUsesOnlyItsOwner(t *testing.T) { //nolint:paralleltest // Replaces the HCS hooks.
	requireTrustedStateStore(t)
	const (
		fixtureOwner = "ownsand-agent-fixture-test"
		fixtureID    = "fixture-orphan"
		agentID      = "agent-vm"
		otherID      = "other-fixture-vm"
	)
	inv := newOwnerTestInventory(
		systemProperties{ID: systemID(fixtureID), Owner: fixtureOwner, State: "Running"},
		systemProperties{ID: systemID(agentID), Owner: Owner, State: "Running"},
		systemProperties{ID: systemID(otherID), Owner: "ownsand-agent-fixture-other", State: "Running"},
	)
	inv.installHooks(t)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	vmsDir := st.Path(store.VMsDir)
	if err := os.MkdirAll(filepath.Join(vmsDir, fixtureID), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vmsDir, fixtureID, diskFile), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	foreignDir := filepath.Join(t.TempDir(), "vms", agentID)
	if err := os.MkdirAll(foreignDir, 0o700); err != nil {
		t.Fatal(err)
	}
	foreignDisk := filepath.Join(foreignDir, diskFile)
	if err := os.WriteFile(foreignDisk, []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	r := &Runtime{
		opts:   Options{VMsDir: vmsDir, Owner: fixtureOwner},
		logger: logger,
		vms:    map[string]*vm{},
		stop:   func() {},
		done:   make(chan struct{}),
	}
	close(r.done)
	m, err := sandboxes.New(t.Context(), sandboxes.Options{Store: st, Runtime: r, Logger: logger})
	if err != nil {
		t.Fatalf("sandboxes.New = %v", err)
	}
	defer m.Close()
	if _, err := os.Stat(filepath.Join(vmsDir, fixtureID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the fixture VM directory remains after startup reconciliation: %v", err)
	}
	if _, err := os.Stat(foreignDisk); err != nil {
		t.Fatalf("startup reconciliation touched the regular agent VM: %v", err)
	}
	inv.mu.Lock()
	enumerated := slices.Clone(inv.enumerated)
	queried, opened, terminated := slices.Clone(inv.queried), slices.Clone(inv.opened), slices.Clone(inv.terminated)
	inv.mu.Unlock()
	wantComputes := []string{systemID(fixtureID)}
	if len(enumerated) == 0 {
		t.Fatal("the inventory was not enumerated")
	}
	for _, owner := range enumerated {
		if owner != fixtureOwner {
			t.Fatalf("enumerated owners = %v, want only %q", enumerated, fixtureOwner)
		}
	}
	if !slices.Equal(queried, wantComputes) || !slices.Equal(opened, wantComputes) || !slices.Equal(terminated, wantComputes) {
		t.Fatalf("startup actions: queried %v, opened %v, terminated %v; want only %v", queried, opened, terminated, wantComputes)
	}
}

func TestScopedRuntimeChecksOrphanOwnerBeforeOpen(t *testing.T) { //nolint:paralleltest // Replaces the HCS hooks.
	const (
		owner = "ownsand-agent-fixture-test"
		id    = "sb"
	)
	computeID := systemID(id)
	queryErr := errors.New("query failed")
	for _, tc := range []struct {
		name     string
		owner    string
		list     []systemProperties
		queryErr error
		wantErr  bool
		wantOpen bool
		wantQry  bool
	}{
		{name: "foreign owner", owner: owner, list: []systemProperties{{ID: computeID, Owner: Owner}}, wantErr: true, wantOpen: false, wantQry: true},
		{name: "own owner", owner: owner, list: []systemProperties{{ID: computeID, Owner: owner}}, wantOpen: true, wantQry: true},
		{name: "absent", owner: owner, wantOpen: false, wantQry: true},
		{name: "query failure", owner: owner, queryErr: queryErr, wantErr: true, wantOpen: false, wantQry: true},
		{name: "mismatched id", owner: owner, list: []systemProperties{{ID: "other", Owner: owner}}, wantErr: true, wantOpen: false, wantQry: true},
		{name: "ambiguous", owner: owner, list: []systemProperties{{ID: computeID, Owner: owner}, {ID: computeID, Owner: owner}}, wantErr: true, wantOpen: false, wantQry: true},
		{name: "not found error", owner: owner, queryErr: &hcsError{op: "HcsEnumerateComputeSystems", hr: hrSystemNotFound}, wantOpen: false, wantQry: true},
		{name: "default owner", list: []systemProperties{{ID: computeID, Owner: Owner}}, wantOpen: true, wantQry: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origQuery, origOpen := querySystemsFunc, openSystemFunc
			t.Cleanup(func() { querySystemsFunc, openSystemFunc = origQuery, origOpen })
			queried, opened := 0, 0
			querySystemsFunc = func(query map[string][]string, _ time.Time) ([]systemProperties, error) {
				queried++
				if !slices.Equal(query["Ids"], []string{computeID}) {
					t.Errorf("query IDs = %v, want [%s]", query["Ids"], computeID)
				}
				return tc.list, tc.queryErr
			}
			openSystemFunc = func(string) (*system, error) {
				opened++
				return nil, &hcsError{op: "HcsOpenComputeSystem", hr: hrSystemNotFound}
			}
			r := &Runtime{
				opts:   Options{Owner: tc.owner},
				logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			}
			err := r.stopOrphan(id)
			if tc.wantErr {
				if err == nil {
					t.Fatal("stopOrphan succeeded, want an owner check error")
				}
				if tc.queryErr != nil && !errors.Is(err, tc.queryErr) {
					t.Errorf("stopOrphan = %v, want it to wrap %v", err, tc.queryErr)
				}
			} else if err != nil {
				t.Fatalf("stopOrphan = %v, want no error", err)
			}
			if (queried > 0) != tc.wantQry {
				t.Errorf("queried %d times, want query=%t", queried, tc.wantQry)
			}
			if (opened > 0) != tc.wantOpen {
				t.Errorf("opened %d times, want open=%t", opened, tc.wantOpen)
			}
		})
	}
}
