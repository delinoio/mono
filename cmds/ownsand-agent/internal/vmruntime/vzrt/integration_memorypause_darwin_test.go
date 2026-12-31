// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt_test

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestsync"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/vzrt"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const (
	// envStateDir and envStatePhase split TestVirtualizationMemoryStatePause into
	// two processes: phase "save" leaves the paused sandbox in the directory, and
	// phase "restore" of a later process, also after a host reboot, restores it.
	envStateDir   = "OWNSAND_VZ_TEST_STATE_DIR"
	envStatePhase = "OWNSAND_VZ_TEST_STATE_PHASE"
)

// TestVirtualizationMemoryStatePause saves a real Linux VM to disk, ends its
// runtime and restores the VM with a new one, as after an agent restart. It
// needs OWNSAND_VZ_TEST_KERNEL and OWNSAND_VZ_TEST_ROOTFS and a signed test
// binary (see TestVirtualizationIntegration). With OWNSAND_VZ_TEST_OUTBOUND=1 it
// also covers an OUTBOUND sandbox, whose request to http://example.com must
// succeed before and after the restore.
func TestVirtualizationMemoryStatePause(t *testing.T) {
	t.Parallel()
	kernel, rootfs := os.Getenv(envKernel), os.Getenv(envRootfs)
	if kernel == "" || rootfs == "" {
		t.Skipf("set %s and %s to run the memory-state pause test", envKernel, envRootfs)
	}
	networks := []ownsandv1.NetworkMode{ownsandv1.NetworkMode_NETWORK_MODE_NONE}
	if outboundEnabled() {
		networks = append(networks, ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND)
	}
	for _, network := range networks {
		t.Run(network.String(), func(t *testing.T) { testMemoryStatePause(t, kernel, rootfs, network) })
	}
}

func testMemoryStatePause(t *testing.T, kernel, rootfs string, network ownsandv1.NetworkMode) {
	phase, root := os.Getenv(envStatePhase), os.Getenv(envStateDir)
	id := "memory-state"
	if phase == "" {
		root = t.TempDir()
		var err error
		if id, err = uuidv7.NewString(); err != nil {
			t.Fatal(err)
		}
	}
	root = filepath.Join(root, network.String())
	vmsDir, stateDir := filepath.Join(root, "vms"), filepath.Join(root, "memory-state")
	newRuntime := func() (vmruntime.Runtime, vmruntime.MemoryStatePauser) {
		t.Helper()
		rt, err := vzrt.New(vzrt.Options{Kernel: kernel, Rootfs: rootfs, VMsDir: vmsDir, MemoryStatePause: true, Logger: slog.Default()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := rt.Close(); err != nil {
				t.Errorf("close the runtime: %v", err)
			}
		})
		return rt, rt.(vmruntime.MemoryStatePauser)
	}
	spec := vmruntime.Spec{SandboxID: id, Dir: filepath.Join(vmsDir, id), GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX,
		BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX, NetworkMode: network,
		Resources: &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 512, DiskGib: 2}}
	run := func(vm vmruntime.VM, script string) {
		t.Helper()
		if code, err := guestsync.Run(t.Context(), id, vm.Dial, []string{"/bin/sh", "-c", script}); err != nil || code != 0 {
			t.Fatalf("guest command %q = %d, %v", script, code, err)
		}
	}
	checkNetwork := func(vm vmruntime.VM) {
		t.Helper()
		if network == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
			run(vm, "wget -q -T 10 -O /dev/null http://example.com/")
		}
	}
	// Only the guest memory holds the boot ID file and the counter process, so
	// a cold boot loses both.
	checkMemory := func(vm vmruntime.VM) {
		t.Helper()
		run(vm, `[ "$(cat /proc/sys/kernel/random/boot_id)" = "$(cat /run/memory-state/boot)" ] && [ "$(cat /root/marker)" = disk ]`)
		run(vm, `kill -0 "$(cat /run/memory-state/pid)" && before="$(cat /run/memory-state/count)" && sleep 2 && [ "$(cat /run/memory-state/count)" -gt "$before" ]`)
		run(vm, fmt.Sprintf(`[ "$(date +%%s)" -ge %d ]`, time.Now().Add(-5*time.Second).Unix()))
	}

	if phase != "restore" {
		first, pauser := newRuntime()
		vm, err := first.Create(t.Context(), spec)
		if err != nil {
			t.Fatal(err)
		}
		run(vm, "mkdir -p /run/memory-state && mount -t tmpfs tmpfs /run/memory-state && "+
			"cat /proc/sys/kernel/random/boot_id > /run/memory-state/boot && echo disk > /root/marker && "+
			"{ (n=0; while :; do n=$((n+1)); echo $n > /run/memory-state/count.new; mv /run/memory-state/count.new /run/memory-state/count; sleep 0.2; done) </dev/null >/dev/null 2>&1 & echo $! > /run/memory-state/pid; } && sleep 1")
		checkNetwork(vm)
		checkMemory(vm)
		start := time.Now()
		info, err := pauser.PauseToMemoryState(t.Context(), vm, stateDir)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("saved %d bytes in %v", info.SizeBytes, time.Since(start))
		select {
		case <-vm.Exited():
		default:
			t.Fatal("the paused VM did not end")
		}
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
		if phase == "save" {
			return
		}
	}

	second, pauser := newRuntime()
	if size, ok := pauser.HasCompleteSavedState(stateDir); !ok || size == 0 {
		t.Fatalf("HasCompleteSavedState = %d, %v", size, ok)
	}
	snap, err := pauser.SnapshotFromSavedState(t.Context(), spec, stateDir, filepath.Join(t.TempDir(), "snapshot"))
	if err != nil || snap.HasMemoryState != (network == ownsandv1.NetworkMode_NETWORK_MODE_NONE) {
		t.Fatalf("SnapshotFromSavedState = %+v, %v", snap, err)
	}
	start := time.Now()
	vm, err := pauser.RestoreFromMemoryState(t.Context(), spec, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("restored in %v", time.Since(start))
	checkMemory(vm)
	checkNetwork(vm)
	if _, err := os.Stat(stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the saved state remains after the restore: %v", err)
	}
	// A restored VM can be paused and restored again.
	if _, err := pauser.PauseToMemoryState(t.Context(), vm, stateDir); err != nil {
		t.Fatal(err)
	}
	if vm, err = pauser.RestoreFromMemoryState(t.Context(), spec, stateDir); err != nil {
		t.Fatal(err)
	}
	checkMemory(vm)
	checkNetwork(vm)
	if err := second.Delete(t.Context(), id); err != nil {
		t.Fatal(err)
	}
}
