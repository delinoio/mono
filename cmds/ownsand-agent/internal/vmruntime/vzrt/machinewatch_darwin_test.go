// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package vzrt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/Code-Hex/vz/v3"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// restorePrerequisiteError reports whether err comes from the binding's host
// or build-target check for a restore API (macOS 14 and later). The binding
// returns it before it calls the framework, so it is not a native restore
// attempt.
func restorePrerequisiteError(err error) bool {
	return errors.Is(err, vz.ErrUnsupportedOSVersion) || errors.Is(err, vz.ErrBuildTargetOSVersion)
}

// requireRestoreSupport skips the test when the host or the build target lacks
// the macOS 14 restore API. The probe calls an API with the same macOS 14 check
// as RestoreMachineStateFromURL, because the binding does not export the check.
func requireRestoreSupport(t *testing.T) {
	t.Helper()
	if _, err := vz.NewMacKeyboardConfiguration(); err != nil {
		if restorePrerequisiteError(err) {
			t.Skipf("the restore API needs macOS 14 on the host and in the build target: %v", err)
		}
		t.Fatalf("probe the restore API: %v", err)
	}
}

// saveRestoreSetupError turns the result of ValidateSaveRestoreSupport into a
// fixture setup failure. The fixture needs a savable configuration, or the
// framework rejects the restore for the configuration instead of the invalid
// state file.
func saveRestoreSetupError(supported bool, err error) error {
	switch {
	case err != nil:
		return fmt.Errorf("the VM configuration cannot be saved or restored: %w", err)
	case !supported:
		return errors.New("the VM configuration reports no save and restore support")
	}
	return nil
}

func TestRestoreFixtureChecks(t *testing.T) {
	if restorePrerequisiteError(errors.New("invalid machine state")) || restorePrerequisiteError(nil) {
		t.Error("an ordinary restore error counted as a prerequisite error")
	}
	for _, err := range []error{vz.ErrUnsupportedOSVersion, vz.ErrBuildTargetOSVersion, fmt.Errorf("restore: %w", vz.ErrUnsupportedOSVersion)} {
		if !restorePrerequisiteError(err) {
			t.Errorf("restorePrerequisiteError(%v) = false, want true", err)
		}
	}
	validation := errors.New("unsupported device")
	if err := saveRestoreSetupError(true, nil); err != nil {
		t.Errorf("savable configuration = %v, want no error", err)
	}
	if err := saveRestoreSetupError(false, validation); !errors.Is(err, validation) {
		t.Errorf("validation error = %v, want %v", err, validation)
	}
	if err := saveRestoreSetupError(false, nil); err == nil || errors.Is(err, validation) {
		t.Errorf("unsupported configuration = %v, want a distinct error", err)
	}
}

func TestVirtualizationFailedRestoreWatcher(t *testing.T) {
	kernel, rootfs := os.Getenv("OWNSAND_VZ_TEST_KERNEL"), os.Getenv("OWNSAND_VZ_TEST_ROOTFS")
	if kernel == "" || rootfs == "" {
		t.Skip("set OWNSAND_VZ_TEST_KERNEL and OWNSAND_VZ_TEST_ROOTFS and sign the test binary")
	}
	// Without the restore API, RestoreMachineStateFromURL returns before it
	// reaches the framework and the VM stays stopped, so the test could pass
	// without any native restore attempt.
	requireRestoreSupport(t)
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
		// A configuration that cannot be saved makes RestoreMachineStateFromURL
		// return before the framework reads the state file, so a rejection
		// would not show that the framework reached the restore.
		if err := saveRestoreSetupError(cfg.ValidateSaveRestoreSupport()); err != nil {
			t.Fatalf("attempt %d: fixture setup: %v", attempt+1, err)
		}
		if err := r.newMachine(v, cfg); err != nil {
			t.Fatal(err)
		}
		w := v.watcher
		t.Cleanup(w.cancel)
		restoreErr := restoreMemory(v.machine, state)
		if restoreErr == nil {
			t.Fatal("the framework accepted invalid machine state")
		}
		if restorePrerequisiteError(restoreErr) {
			t.Fatalf("attempt %d: the restore stopped at the binding's prerequisite check, not in the framework: %v", attempt+1, restoreErr)
		}
		if state := v.machine.State(); state != vz.VirtualMachineStateStopped {
			t.Fatalf("state after rejected restore = %v, want stopped", state)
		}
		if err := r.stopVM(v); err != nil {
			t.Fatal(err)
		}
		if v.machine != nil {
			t.Fatal("cleanup retained the stopped machine")
		}
		select {
		case <-w.done:
		default:
			t.Fatal("cleanup left the discarded machine's watcher active")
		}
		t.Logf("attempt %d: the framework rejected the invalid state (%v), and cleanup released the stopped VM and watcher", attempt+1, restoreErr)
	}
}
