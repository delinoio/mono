// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// legacyLinuxSnapshot returns a runtime and a spec for a Linux snapshot whose
// disk has a logical size of 2 GiB while its record says 1 GiB, as a snapshot
// of an older agent does. The spec requests requestGiB and is eligible for a
// memory-state restore when requestGiB equals the recorded size.
func legacyLinuxSnapshot(t *testing.T, requestGiB int64) (*Runtime, vmruntime.Spec, string) {
	t.Helper()
	dir := t.TempDir()
	kernel := filepath.Join(dir, "vmlinux")
	if err := os.WriteFile(kernel, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(dir, "snapshot")
	if err := os.MkdirAll(snapshot, 0o700); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(snapshot, snapDisk)
	if err := os.WriteFile(disk, []byte("snapshot data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(disk, 2<<30); err != nil {
		t.Skipf("the file system cannot hold a sparse 2 GiB file: %v", err)
	}
	r := &Runtime{
		opts:   Options{Kernel: kernel, VMsDir: dir},
		logger: slog.Default(),
		vms:    make(map[string]*vm),
	}
	res := func(diskGiB int64) *ownsandv1.Resources {
		return &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 256, DiskGib: diskGiB}
	}
	return r, vmruntime.Spec{
		SandboxID: "sandbox", Dir: r.vmDir("sandbox"), GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX,
		NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE, Resources: res(requestGiB), MemoryRestoreAllowed: true,
		Snapshot: &vmruntime.SnapshotSource{SnapshotID: "snap", Dir: snapshot, HasMemoryState: true, Resources: res(1)},
	}, disk
}

// A request that matches the recorded size but not the actual capacity fails
// before the runtime copies the disk, registers a VM or attempts a memory
// restore.
func TestVirtualizationRejectsRequestBelowSnapshotDiskCapacity(t *testing.T) {
	t.Parallel()
	r, spec, disk := legacyLinuxSnapshot(t, 1)
	ops := vmCreateOps{
		cloneFile: func(string, string, int) error {
			t.Fatal("create copied a snapshot disk that the request cannot hold")
			return nil
		},
		growFile: func(string, int64) error {
			t.Fatal("create grew a disk for a rejected request")
			return nil
		},
	}
	got, err := r.createVM(t.Context(), spec, ops)
	sizeErr, ok := errors.AsType[*vmruntime.DiskSizeError](err)
	if got != nil || !ok || !errors.Is(err, vmruntime.ErrUnsupported) || sizeErr.RequiredGiB != 2 || sizeErr.RequestedGiB != 1 {
		t.Fatalf("create = %v, %v, want an ErrUnsupported DiskSizeError for 2 GiB required and 1 GiB requested", got, err)
	}
	if _, err := os.Stat(spec.Dir); !errors.Is(err, os.ErrNotExist) || len(r.vms) != 0 {
		t.Fatalf("rejected create left a directory or VM: stat error %v, %d VMs", err, len(r.vms))
	}
	if info, err := os.Stat(disk); err != nil || info.Size() != 2<<30 {
		t.Fatalf("snapshot disk = %v, %v; want it kept at 2 GiB", info, err)
	}
}

// A request at or above the actual capacity passes the check and cold-boots
// from the snapshot disk: the runtime copies it and grows it to the request.
func TestVirtualizationColdBootsSnapshotAtAndAboveDiskCapacity(t *testing.T) {
	t.Parallel()
	for _, requestGiB := range []int64{2, 3} {
		r, spec, _ := legacyLinuxSnapshot(t, requestGiB)
		var copies int
		var grownTo int64
		ops := vmCreateOps{
			cloneFile: func(src, dst string, _ int) error {
				copies++
				return os.WriteFile(dst, []byte("snapshot data"), 0o600)
			},
			growFile: func(_ string, size int64) error {
				grownTo = size
				return errors.New("the test stops the create after the growth")
			},
		}
		_, err := r.createVM(t.Context(), spec, ops)
		if _, ok := errors.AsType[*vmruntime.DiskSizeError](err); ok || err == nil {
			t.Fatalf("%d GiB request: create = %v, want the later stop of the test", requestGiB, err)
		}
		if copies != 1 || grownTo != requestGiB<<30 {
			t.Fatalf("%d GiB request: copies = %d, grown to %d bytes, want 1 copy and growth to %d bytes",
				requestGiB, copies, grownTo, requestGiB<<30)
		}
	}
}
