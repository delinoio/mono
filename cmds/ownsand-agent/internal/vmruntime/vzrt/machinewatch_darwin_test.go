// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package vzrt

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/Code-Hex/vz/v3"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestVirtualizationFailedRestoreWatcher(t *testing.T) {
	t.Parallel()
	kernel, rootfs := os.Getenv("OWNSAND_VZ_TEST_KERNEL"), os.Getenv("OWNSAND_VZ_TEST_ROOTFS")
	if kernel == "" || rootfs == "" {
		t.Skip("set OWNSAND_VZ_TEST_KERNEL and OWNSAND_VZ_TEST_ROOTFS and sign the test binary")
	}
	// In VZ v3.8.0, this constructor runs the same host and SDK availability
	// check as restore. Use it before configuration validation, which calls
	// the macOS 14 API directly. Replace it if VZ exposes the restore gate.
	if _, err := vz.NewMacKeyboardConfiguration(); err != nil {
		if errors.Is(err, vz.ErrUnsupportedOSVersion) || errors.Is(err, vz.ErrBuildTargetOSVersion) {
			t.Skipf("macOS 14 restore API unavailable: %v", err)
		}
		t.Fatalf("check macOS 14 restore API availability: %v", err)
	}
	r := &Runtime{opts: Options{Kernel: kernel}, logger: slog.Default()}
	state := filepath.Join(t.TempDir(), snapState)
	if err := os.WriteFile(state, []byte("invalid machine state"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := vmruntime.Spec{Resources: &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 512}}
	for attempt := range 3 {
		dir := t.TempDir()
		if err := copyFile(context.Background(), rootfs, filepath.Join(dir, diskFile)); err != nil {
			t.Fatal(err)
		}
		console, err := vmruntime.OpenCappedLog(filepath.Join(dir, consoleFile), vmruntime.ConsoleLogLimit,
			r.logger, "failed-restore", vmruntime.ConsoleLogKindConsole)
		if err != nil {
			t.Fatal(err)
		}
		v := &vm{id: "failed-restore", dir: dir, console: console}
		t.Cleanup(func() { r.closeConsole(v) })
		cfg, err := r.configure(v, spec, nil)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := cfg.ValidateSaveRestoreSupport(); !ok || err != nil {
			// Release the console pipes attached by configure before VM creation.
			if err := r.stopVM(v); err != nil {
				t.Errorf("clean up unsavable fixture configuration: %v", err)
			}
			t.Fatalf("fixture configuration does not support save and restore: supported=%t, error=%v", ok, err)
		}
		if err := r.newMachine(v, cfg); err != nil {
			t.Fatal(err)
		}
		w := v.watcher
		t.Cleanup(w.cancel)
		restoreErr := restoreMemory(v.machine, state)
		stateAfterRestore := v.machine.State()
		if err := r.stopVM(v); err != nil {
			t.Fatal(err)
		}
		if restoreErr == nil {
			t.Fatal("the framework accepted invalid machine state")
		}
		// The binding repeats its prerequisite checks during restore. Require
		// the framework's restore-specific error to distinguish the rejection.
		if nativeErr, ok := errors.AsType[*vz.NSError](restoreErr); !ok || nativeErr.Domain != "VZErrorDomain" || vz.ErrorCode(nativeErr.Code) != vz.ErrorRestore {
			t.Fatalf("restore returned %v, want VZErrorDomain/%v for invalid machine state", restoreErr, vz.ErrorRestore)
		}
		if stateAfterRestore != vz.VirtualMachineStateStopped {
			t.Fatalf("state after rejected restore = %v, want stopped", stateAfterRestore)
		}
		if v.machine != nil {
			t.Fatal("cleanup retained the stopped machine")
		}
		select {
		case <-w.done:
		default:
			t.Fatal("cleanup left the discarded machine's watcher active")
		}
		t.Logf("attempt %d: the framework rejected the restore, and cleanup released the stopped VM and watcher", attempt+1)
	}
}
