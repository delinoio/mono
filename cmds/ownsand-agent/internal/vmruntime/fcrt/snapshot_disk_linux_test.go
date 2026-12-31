// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// legacySnapshotFixture returns a create fixture whose snapshot disk has a
// logical size of actualGiB (a sparse file) while its record says recordedGiB,
// as a snapshot of an older agent does. The create requests requestGiB.
func legacySnapshotFixture(t *testing.T, mode string, actualGiB, recordedGiB, requestGiB int64) *createFixture {
	t.Helper()
	f := newCreateFixture(t, mode)
	if err := os.Truncate(filepath.Join(f.spec.Snapshot.Dir, snapDisk), actualGiB<<30); err != nil {
		t.Skipf("the file system cannot hold a sparse %d GiB file: %v", actualGiB, err)
	}
	base := f.spec.Resources
	f.spec.Snapshot.Resources = &ownsandv1.Resources{VcpuCount: base.GetVcpuCount(), MemoryMib: base.GetMemoryMib(), DiskGib: recordedGiB}
	f.spec.Resources = &ownsandv1.Resources{VcpuCount: base.GetVcpuCount(), MemoryMib: base.GetMemoryMib(), DiskGib: requestGiB}
	return f
}

// A request that matches the recorded size but not the actual capacity of a
// legacy snapshot disk fails as an unsupported resource, before the runtime
// starts a process, copies the disk or attempts a memory restore.
func TestCreateRejectsRequestBelowSnapshotDiskCapacity(t *testing.T) { //nolint:paralleltest // Not parallel: legacySnapshotFixture changes the process environment.
	f := legacySnapshotFixture(t, loadResumeAndDrop, 2, 1, 1)
	_, err := f.r.Create(context.Background(), f.spec)
	sizeErr, ok := errors.AsType[*vmruntime.DiskSizeError](err)
	if !ok || !errors.Is(err, vmruntime.ErrUnsupported) || sizeErr.RequiredGiB != 2 || sizeErr.RequestedGiB != 1 {
		t.Fatalf("create error = %v, want an ErrUnsupported DiskSizeError for 2 GiB required and 1 GiB requested", err)
	}
	if events := f.events(t); len(events) != 0 {
		t.Fatalf("the fake firecracker started or restored: %q", events)
	}
	for _, want := range []string{"required_disk_gib\":2", "requested_disk_gib\":1"} {
		if !strings.Contains(f.logs.String(), want) {
			t.Fatalf("log lacks %q: %s", want, f.logs.String())
		}
	}
	info, err := os.Stat(filepath.Join(f.spec.Snapshot.Dir, snapDisk))
	if err != nil || info.Size() != 2<<30 {
		t.Fatalf("snapshot disk = %v, %v; want it kept at 2 GiB", info, err)
	}
	requireReleased(t, f)
}

// A request at the actual capacity cold-boots the legacy snapshot with its
// data, and a request above it grows the disk to the requested size.
func TestCreateColdBootsSnapshotAtAndAboveDiskCapacity(t *testing.T) { //nolint:paralleltest // Not parallel: legacySnapshotFixture changes the process environment.
	for _, requestGiB := range []int64{2, 3} {
		t.Run(fmt.Sprintf("request_%dgib", requestGiB), func(t *testing.T) {
			f := legacySnapshotFixture(t, loadFail, 2, 1, requestGiB)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := f.create(ctx)
			// The cold boot attaches the root drive of its own disk copy.
			f.waitEvent(t, "1 PUT /drives/rootfs")
			disk := filepath.Join(f.spec.Dir, diskFile)
			info, err := os.Stat(disk)
			if err != nil || info.Size() != requestGiB<<30 {
				t.Fatalf("working disk = %v, %v; want %d GiB", info, err, requestGiB)
			}
			head, err := readDiskHead(disk)
			if err != nil || !strings.HasPrefix(string(head), capturedDisk) {
				t.Fatalf("the working disk lost the snapshot data: %v", err)
			}
			if slices.Contains(f.events(t), "1 PUT /snapshot/load") {
				t.Fatal("a request above the recorded size attempted a memory restore")
			}
			cancel()
			f.stopCreateProcess(t)
			if err := receiveCreate(t, done); errors.Is(err, vmruntime.ErrUnsupported) {
				t.Fatalf("create error = %v, want no size rejection", err)
			}
		})
	}
}

// A correctly recorded snapshot keeps the memory-restore attempt: the check
// does not reject a request equal to the actual capacity.
func TestCreateKeepsMemoryRestoreWhenRecordMatchesDiskCapacity(t *testing.T) { //nolint:paralleltest // Not parallel: legacySnapshotFixture changes the process environment.
	f := legacySnapshotFixture(t, loadFail, 2, 2, 2)
	_, err := f.r.Create(context.Background(), f.spec)
	if err == nil || errors.Is(err, vmruntime.ErrUnsupported) {
		t.Fatalf("create error = %v, want the later failure of the fake cold boot", err)
	}
	if !slices.Contains(f.events(t), "1 PUT /snapshot/load") {
		t.Fatalf("no memory restore attempt: %q", f.events(t))
	}
	requireReleased(t, f)
}
