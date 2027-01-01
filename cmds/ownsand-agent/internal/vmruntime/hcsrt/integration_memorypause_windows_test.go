// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestsync"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/hcsrt"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestHyperVMemoryStatePause saves a real Linux VM to disk, ends its runtime
// and restores the VM with a new one, as after an agent restart. It needs an
// elevated process, OWNSAND_HV_TEST_KERNEL and OWNSAND_HV_TEST_ROOTFS. With
// OWNSAND_HV_TEST_OUTBOUND=1 the sandbox has a network, and a guest request to
// http://example.com must succeed before and after the restore. The test does
// not cover a host reboot. OWNSAND_HV_TEST_STATE_DIR is the parent directory of
// the fixture state and the console logs, as for the Linux lifecycle test.
func TestHyperVMemoryStatePause(t *testing.T) {
	t.Parallel()
	kernel, rootfs := os.Getenv(envKernel), os.Getenv(envLifecycleRootfs)
	if kernel == "" || rootfs == "" {
		t.Skipf("set %s and %s to run the Hyper-V memory-state pause test", envKernel, envLifecycleRootfs)
	}
	scope := newFixtureScope(t)
	st, err := store.Open(scope.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	vmsDir := st.Path(store.VMsDir)
	if parent := os.Getenv(envStateDir); parent != "" {
		keepConsoleLogs(t, vmsDir, filepath.Join(parent, consoleLogsDir))
	}
	defer logFailedVMConsoles(t, vmsDir)
	newRuntime := func() (vmruntime.Runtime, vmruntime.MemoryStatePauser) {
		rt, err := hcsrt.New(hcsrt.Options{Kernel: kernel, Rootfs: rootfs, VMsDir: vmsDir, Owner: scope.Owner, MemoryStatePause: true, Logger: slog.Default()})
		if err != nil {
			t.Fatal(err)
		}
		return rt, rt.(vmruntime.MemoryStatePauser)
	}
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	network := ownsandv1.NetworkMode_NETWORK_MODE_NONE
	if outboundEnabled() {
		network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	}
	spec := vmruntime.Spec{SandboxID: id, Dir: filepath.Join(vmsDir, id), GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX,
		BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX, NetworkMode: network,
		Resources: &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 512, DiskGib: 2}}
	stateDir := filepath.Join(t.TempDir(), "memory-state")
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

	first, pauser := newRuntime()
	closeRuntimeAtCleanup(t, first)
	vm, err := first.Create(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	// Only the guest memory holds these files, so a cold boot loses them.
	run(vm, "mkdir -p /run/memory-state && mount -t tmpfs tmpfs /run/memory-state && "+
		"cat /proc/sys/kernel/random/boot_id > /run/memory-state/boot && echo disk > /root/marker")
	checkNetwork(vm)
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

	second, pauser := newRuntime()
	closeRuntimeAtCleanup(t, second)
	if size, err := pauser.CheckSavedState(stateDir); err != nil || size != info.SizeBytes {
		t.Fatalf("CheckSavedState = %d, %v, want %d", size, err, info.SizeBytes)
	}
	if snap, err := pauser.SnapshotFromSavedState(t.Context(), spec, stateDir, filepath.Join(t.TempDir(), "snapshot")); err != nil || snap.HasMemoryState {
		t.Fatalf("SnapshotFromSavedState = %+v, %v", snap, err)
	}
	start = time.Now()
	vm, err = pauser.RestoreFromMemoryState(t.Context(), spec, stateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("restored in %v", time.Since(start))
	run(vm, `[ "$(cat /proc/sys/kernel/random/boot_id)" = "$(cat /run/memory-state/boot)" ] && [ "$(cat /root/marker)" = disk ]`)
	run(vm, fmt.Sprintf(`[ "$(date +%%s)" -ge %d ]`, time.Now().Add(-5*time.Second).Unix()))
	checkNetwork(vm)
	if _, err := os.Stat(stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the saved state remains after the restore: %v", err)
	}
	if err := second.Delete(t.Context(), id); err != nil {
		t.Fatal(err)
	}
}
