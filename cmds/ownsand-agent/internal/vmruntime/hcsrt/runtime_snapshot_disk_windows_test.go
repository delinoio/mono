// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// snapshotDiskFixture returns a Linux create fixture whose snapshot holds a
// fixed VHD with a virtual capacity of 1 MiB (which needs 1 GiB) and counts
// the disk copies. A 1 MiB image keeps the test from allocating GiB-scale
// files on a volume without sparse files. The fixture models a first create of
// the sandbox, so it removes the VM directory that newCloseFixture prepares
// for the tests of a VM that already exists.
func snapshotDiskFixture(t *testing.T, id string, requestedGiB int64) (*closeFixture, *int) {
	t.Helper()
	f := newCloseFixture(t, id)
	if err := os.RemoveAll(f.dir); err != nil {
		t.Fatal(err)
	}
	snapshotDir := t.TempDir()
	writeTestFixedVHD(t, filepath.Join(snapshotDir, snapDisk), 1<<20)
	f.spec.Snapshot = &vmruntime.SnapshotSource{SnapshotID: "snap", Dir: snapshotDir,
		Resources: &ownsandv1.Resources{DiskGib: 0}}
	f.spec.Resources = &ownsandv1.Resources{DiskGib: requestedGiB}
	copies := new(int)
	copyFile := f.ops.copyFile
	f.ops.copyFile = func(ctx context.Context, src, dst string) error {
		*copies++
		return copyFile(ctx, src, dst)
	}
	return f, copies
}

// A request below the virtual capacity of the snapshot VHD fails as an
// unsupported resource before the runtime creates the VM directory, copies
// the disk or registers the VM, and it keeps the snapshot disk.
func TestCreateVMRejectsRequestBelowSnapshotVHDCapacity(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	f, copies := snapshotDiskFixture(t, "snapshot-below", 0)
	createdSystems := 0
	f.ops.createSystem = func(string, any) (*system, error) {
		createdSystems++
		return f.sys, nil
	}
	v, err := f.r.createVM(t.Context(), f.spec, f.ops)
	sizeErr, ok := errors.AsType[*vmruntime.DiskSizeError](err)
	if v != nil || !ok || !errors.Is(err, vmruntime.ErrUnsupported) || sizeErr.RequiredGiB != 1 || sizeErr.RequestedGiB != 0 {
		t.Fatalf("createVM = %v, %v, want an ErrUnsupported DiskSizeError for 1 GiB required and 0 requested", v, err)
	}
	if *copies != 0 || createdSystems != 0 {
		t.Fatalf("copies = %d, systems created = %d, want none", *copies, createdSystems)
	}
	f.r.mu.Lock()
	tracked := len(f.r.vms)
	f.r.mu.Unlock()
	if tracked != 0 {
		t.Fatalf("%d VMs tracked after the rejection", tracked)
	}
	if _, err := os.Stat(f.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the rejection left the VM directory: %v", err)
	}
	if _, err := fixedVHDCapacity(filepath.Join(f.spec.Snapshot.Dir, snapDisk)); err != nil {
		t.Fatalf("the snapshot disk was not preserved: %v", err)
	}
}

// A request that covers the capacity passes the check and reaches the disk
// copy and the compute system create.
func TestCreateVMAcceptsRequestCoveringSnapshotVHDCapacity(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	for _, requestedGiB := range []int64{1, 2} {
		t.Run(fmt.Sprintf("request_%dgib", requestedGiB), func(t *testing.T) {
			f, copies := snapshotDiskFixture(t, "snapshot-covered", requestedGiB)
			errStop := errors.New("the test stops the create here")
			f.ops.createSystem = func(string, any) (*system, error) { return nil, errStop }
			if _, err := f.r.createVM(t.Context(), f.spec, f.ops); !errors.Is(err, errStop) {
				t.Fatalf("createVM = %v, want the stop of the test", err)
			}
			if *copies != 1 {
				t.Fatalf("%d disk copies, want 1", *copies)
			}
		})
	}
}
