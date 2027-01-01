// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt_test

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestsync"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/netpolicy"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/fcrt"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestFirecrackerMemoryStatePause saves a real microVM with network NONE to
// disk, ends its runtime and restores it with a new one, as after an agent
// restart. It needs OWNSAND_FC_TEST_BINARY, OWNSAND_FC_TEST_KERNEL and
// OWNSAND_FC_TEST_ROOTFS. It covers neither a host reboot nor an OUTBOUND
// sandbox.
func TestFirecrackerMemoryStatePause(t *testing.T) {
	t.Parallel()
	testFirecrackerMemoryStatePause(t, false)
}

func TestFirecrackerOutboundMemoryStatePause(t *testing.T) { //nolint:paralleltest // The OUTBOUND runtime owns the test network namespace's tap devices and nftables table.
	if os.Getenv("OWNSAND_FC_TEST_OUTBOUND") != "1" {
		t.Skip("set OWNSAND_FC_TEST_OUTBOUND=1 to test the OUTBOUND saved-state pause")
	}
	testFirecrackerMemoryStatePause(t, true)
}

func testFirecrackerMemoryStatePause(t *testing.T, outbound bool) {
	binary, kernel, rootfs := os.Getenv(envBinary), os.Getenv(envKernel), os.Getenv(envLifecycleRootfs)
	if binary == "" || kernel == "" || rootfs == "" {
		t.Skipf("set %s, %s and %s to run the Firecracker memory-state pause test", envBinary, envKernel, envLifecycleRootfs)
	}
	vmsDir := t.TempDir()
	newRuntime := func() *fcrt.Runtime {
		t.Helper()
		opts := fcrt.Options{Binary: binary, Kernel: kernel, Rootfs: rootfs, VMsDir: vmsDir, MemoryStatePause: true, Logger: slog.Default()}
		if outbound {
			opts.Network = netpolicy.NewManager(opts.Logger)
		}
		rt, err := fcrt.New(opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := rt.Close(); err != nil {
				t.Errorf("close the runtime: %v", err)
			}
		})
		return rt
	}
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	spec := vmruntime.Spec{SandboxID: id, Dir: filepath.Join(vmsDir, id), GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX,
		BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX, NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE,
		Resources: &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 512, DiskGib: 1}}
	if outbound {
		spec.NetworkMode = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	}
	stateDir := filepath.Join(t.TempDir(), "memory-state")
	run := func(vm vmruntime.VM, script string) {
		t.Helper()
		if code, err := guestsync.Run(t.Context(), vm.SandboxID(), vm.Dial, []string{"/bin/sh", "-c", script}); err != nil || code != 0 {
			t.Fatalf("guest command %q = %d, %v", script, code, err)
		}
	}

	first := newRuntime()
	vm, err := first.Create(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	// Only the guest memory holds the boot ID file, so a cold boot loses it.
	run(vm, "mkdir -p /run/memory-state && mount -t tmpfs tmpfs /run/memory-state && "+
		"cat /proc/sys/kernel/random/boot_id > /run/memory-state/boot && echo disk > /root/marker")
	start := time.Now()
	info, err := first.PauseToMemoryState(t.Context(), vm, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("saved %d bytes in %v", info.SizeBytes, time.Since(start))
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second := newRuntime()
	if outbound {
		dst := filepath.Join(t.TempDir(), "snapshot")
		info, err := second.SnapshotFromSavedState(t.Context(), spec, stateDir, dst)
		if err != nil || info.HasMemoryState {
			t.Fatalf("snapshot from saved state = %+v, %v", info, err)
		}
		cold := spec
		cold.SandboxID, _ = uuidv7.NewString()
		cold.Dir = filepath.Join(vmsDir, cold.SandboxID)
		cold.Snapshot = &vmruntime.SnapshotSource{SnapshotID: "saved-disk", Dir: dst, Resources: spec.Resources}
		guest, err := second.Create(t.Context(), cold)
		if err != nil {
			t.Fatal(err)
		}
		run(guest, `[ "$(cat /root/marker)" = disk ] && [ ! -e /run/memory-state/boot ]`)
		if err := second.Delete(t.Context(), cold.SandboxID); err != nil {
			t.Fatal(err)
		}
	}
	start = time.Now()
	vm, err = second.RestoreFromMemoryState(t.Context(), spec, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("restored in %v", time.Since(start))
	run(vm, `[ "$(cat /proc/sys/kernel/random/boot_id)" = "$(cat /run/memory-state/boot)" ] && [ "$(cat /root/marker)" = disk ]`)
	if outbound {
		run(vm, "echo writable > /root/marker")
	}
	run(vm, fmt.Sprintf(`[ "$(date +%%s)" -ge %d ]`, time.Now().Add(-5*time.Second).Unix()))
	if _, err := os.Stat(stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the saved state remains after the restore: %v", err)
	}
	// A restored microVM maps the deleted memory file, and a second pause must
	// still save all of its memory.
	if _, err := second.PauseToMemoryState(t.Context(), vm, stateDir); err != nil {
		t.Fatal(err)
	}
	if vm, err = second.RestoreFromMemoryState(t.Context(), spec, stateDir); err != nil {
		t.Fatal(err)
	}
	run(vm, `[ "$(cat /proc/sys/kernel/random/boot_id)" = "$(cat /run/memory-state/boot)" ]`)
}
