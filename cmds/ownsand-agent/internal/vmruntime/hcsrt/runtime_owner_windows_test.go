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
	"sync/atomic"
	"testing"
)

func TestScopedRuntimeUsesFixtureOwner(t *testing.T) { //nolint:paralleltest // Not parallel: replaces hcsLoadFunc and enumerateSystemsFunc.
	origLoad, origEnum := hcsLoadFunc, enumerateSystemsFunc
	t.Cleanup(func() { hcsLoadFunc, enumerateSystemsFunc = origLoad, origEnum })
	hcsLoadFunc = func() error { return nil }
	const scope = "ownsand-agent-fixture-scope"
	var enumerated []string
	enumerateSystemsFunc = func(_ context.Context, owner string) ([]systemProperties, error) {
		enumerated = append(enumerated, owner)
		return []systemProperties{
			{ID: systemIDPrefix + "fixture-vm", Owner: scope},
			{ID: systemIDPrefix + "agent-vm", Owner: Owner},
		}, nil
	}
	r := &Runtime{opts: Options{Owner: scope}, logger: slog.New(slog.NewTextHandler(io.Discard, nil)), vms: map[string]*vm{}}
	ids, err := r.Running(t.Context())
	if err != nil || !slices.Equal(ids, []string{"fixture-vm"}) {
		t.Fatalf("Running = %v, %v, want only the fixture-owned VM", ids, err)
	}
	passed, detail := hyperVCheck(t.Context(), func() bool { return true }, scope)
	if !passed || !strings.Contains(detail, scope) {
		t.Fatalf("hyperVCheck = %t, %q, want a passing check for %q", passed, detail, scope)
	}
	if len(enumerated) != 2 || enumerated[0] != scope || enumerated[1] != scope {
		t.Fatalf("enumerated owners = %v, want [%s %s]", enumerated, scope, scope)
	}
}

func TestScopedOrphanOwnerCheck(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lookupSystemOwnerFunc and openSystemFunc.
	const scope = "ownsand-agent-fixture-a"
	lookupErr := errors.New("owner lookup failed")
	for _, tc := range []struct {
		name      string
		owner     string
		found     bool
		lookupErr error
		wantErr   error
		wantOpen  bool
	}{
		{"foreign owner", Owner, true, nil, errComputeSystemNotOwned, false},
		{"owner lookup failure", "", false, lookupErr, lookupErr, false},
		{"absent system", "", false, nil, nil, false},
		{"own owner", scope, true, nil, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origLookup, origOpen := lookupSystemOwnerFunc, openSystemFunc
			t.Cleanup(func() { lookupSystemOwnerFunc, openSystemFunc = origLookup, origOpen })
			var lookedUp string
			lookupSystemOwnerFunc = func(computeID string) (string, bool, error) {
				lookedUp = computeID
				return tc.owner, tc.found, tc.lookupErr
			}
			var opens atomic.Int32
			openSystemFunc = func(string) (*system, error) {
				opens.Add(1)
				return fakeSystem(exitsOnTerminate), nil
			}
			r := &Runtime{opts: Options{Owner: scope}, logger: slog.New(slog.NewTextHandler(io.Discard, nil)), vms: map[string]*vm{}}
			err := r.stopOrphan("sb")
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("stopOrphan = %v, want %v", err, tc.wantErr)
			}
			if lookedUp != systemID("sb") {
				t.Fatalf("looked up %q, want %q", lookedUp, systemID("sb"))
			}
			if got := opens.Load() != 0; got != tc.wantOpen {
				t.Fatalf("opened compute system = %t, want %t", got, tc.wantOpen)
			}
		})
	}
}

func newScopedDeleteRuntime(t *testing.T, owner string) (*Runtime, string) {
	t.Helper()
	r := &Runtime{
		opts:   Options{VMsDir: t.TempDir(), Owner: owner},
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		vms:    map[string]*vm{},
	}
	dir := r.vmDir("sb")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, diskFile), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	return r, dir
}

func TestScopedDeleteKeepsVMDirWhenOwnerIsNotEstablished(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lookupSystemOwnerFunc and openSystemFunc.
	skipWithoutHCS(t)
	lookupErr := errors.New("owner lookup failed")
	for _, tc := range []struct {
		name      string
		owner     string
		found     bool
		lookupErr error
		wantErr   error
	}{
		{"foreign owner", Owner, true, nil, errComputeSystemNotOwned},
		{"owner lookup failure", "", false, lookupErr, lookupErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origLookup, origOpen := lookupSystemOwnerFunc, openSystemFunc
			t.Cleanup(func() { lookupSystemOwnerFunc, openSystemFunc = origLookup, origOpen })
			lookupSystemOwnerFunc = func(string) (string, bool, error) {
				return tc.owner, tc.found, tc.lookupErr
			}
			var opens atomic.Int32
			openSystemFunc = func(string) (*system, error) {
				opens.Add(1)
				return nil, errors.New("must not open")
			}
			r, dir := newScopedDeleteRuntime(t, "ownsand-agent-fixture-a")
			err := r.Delete(t.Context(), "sb")
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Delete = %v, want %v", err, tc.wantErr)
			}
			if opens.Load() != 0 {
				t.Fatal("Delete opened a compute system whose owner it did not establish")
			}
			if _, statErr := os.Stat(filepath.Join(dir, diskFile)); statErr != nil {
				t.Fatalf("Delete removed the VM directory of an unowned system: %v", statErr)
			}
		})
	}
}

func TestScopedDeleteRemovesAbsentSystemFiles(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lookupSystemOwnerFunc and openSystemFunc.
	skipWithoutHCS(t)
	origLookup, origOpen := lookupSystemOwnerFunc, openSystemFunc
	t.Cleanup(func() { lookupSystemOwnerFunc, openSystemFunc = origLookup, origOpen })
	lookupSystemOwnerFunc = func(string) (string, bool, error) { return "", false, nil }
	var opens atomic.Int32
	openSystemFunc = func(string) (*system, error) {
		opens.Add(1)
		return nil, errors.New("must not open")
	}
	r, dir := newScopedDeleteRuntime(t, "ownsand-agent-fixture-a")
	if err := r.Delete(t.Context(), "sb"); err != nil {
		t.Fatalf("Delete = %v", err)
	}
	if opens.Load() != 0 {
		t.Fatal("Delete opened an absent compute system")
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Delete left the VM directory of an absent system: %v", err)
	}
}

func TestRestoreUsesScopedOwner(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lookupSystemOwnerFunc and openSystemFunc.
	origLookup := lookupSystemOwnerFunc
	t.Cleanup(func() { lookupSystemOwnerFunc = origLookup })
	lookupSystemOwnerFunc = func(string) (string, bool, error) { return "", false, nil }
	f := newMemoryPauseFixture(t)
	f.paused()
	f.r.opts.Owner = "ownsand-agent-fixture-restore"
	f.ops.propertiesFn = func(*system) (systemProperties, error) {
		return systemProperties{RuntimeID: "00000000-0000-0000-0000-000000000002", State: hcsStateRunning}, nil
	}
	v, err := f.r.restoreFromMemoryState(t.Context(), f.spec, f.stateDir, f.ops)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.docs) != 1 || f.docs[0].Owner != f.r.opts.Owner {
		t.Fatalf("restored compute system owner = %+v, want %q", f.docs, f.r.opts.Owner)
	}
	if _, err := f.pause(v); err != nil {
		t.Fatalf("pause of the restored VM = %v", err)
	}
}
