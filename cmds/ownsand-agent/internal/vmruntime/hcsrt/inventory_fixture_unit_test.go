// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
)

// recordingInventory is a host inventory that records the requests of the
// runtime under test. The embedded nil Runtime fails any other call.
type recordingInventory struct {
	vmruntime.Runtime
	running []string
	created []string
	deleted []string
}

func (r *recordingInventory) Create(_ context.Context, spec vmruntime.Spec) (vmruntime.VM, error) {
	r.created = append(r.created, spec.SandboxID)
	return nil, fs.ErrInvalid
}

func (r *recordingInventory) Running(context.Context) ([]string, error) {
	return r.running, nil
}

func (r *recordingInventory) Delete(_ context.Context, sandboxID string) error {
	r.deleted = append(r.deleted, sandboxID)
	return nil
}

func TestFixtureInventoryReconcilesOnlyOwnedVMs(t *testing.T) {
	t.Parallel()
	newID := func() string {
		t.Helper()
		id, err := uuidv7.NewString()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	owned, foreign := newID(), newID()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	vmsDir := st.Path(store.VMsDir)
	// A VM of an earlier run in a preserved state directory, which the store
	// does not record.
	if err := os.MkdirAll(filepath.Join(vmsDir, owned), 0o700); err != nil {
		t.Fatal(err)
	}
	host := &recordingInventory{running: []string{foreign, owned}}
	rt, err := newFixtureInventory(host, vmsDir)
	if err != nil {
		t.Fatal(err)
	}
	m, err := sandboxes.New(t.Context(), sandboxes.Options{Store: st, Runtime: rt, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	if !slices.Equal(host.deleted, []string{owned}) {
		t.Fatalf("startup deleted %v, want only the owned VM %s", host.deleted, owned)
	}
	if ids, err := rt.Running(t.Context()); err != nil || !slices.Equal(ids, []string{owned}) {
		t.Fatalf("running VMs %v, error %v, want only %s", ids, err, owned)
	}
	if err := rt.Delete(t.Context(), foreign); err != nil || slices.Contains(host.deleted, foreign) {
		t.Fatalf("delete of a foreign VM: error %v, host deletes %v", err, host.deleted)
	}

	// A VM that the fixture creates stays owned after its delete, so the
	// leftover check still reports it while it runs.
	created := newID()
	if _, err := rt.Create(t.Context(), vmruntime.Spec{SandboxID: created}); err == nil || !slices.Equal(host.created, []string{created}) {
		t.Fatalf("create: error %v, host creates %v", err, host.created)
	}
	host.running = []string{foreign, created}
	if err := rt.Delete(t.Context(), created); err != nil || !slices.Contains(host.deleted, created) {
		t.Fatalf("delete of a created VM: error %v, host deletes %v", err, host.deleted)
	}
	if ids, err := rt.Running(t.Context()); err != nil || !slices.Equal(ids, []string{created}) {
		t.Fatalf("running VMs %v, error %v, want only %s", ids, err, created)
	}
}
