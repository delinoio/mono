// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package vzrt

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Code-Hex/vz/v3"
	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// These tests replace the native calls (see memoryStateOps), so they prove the
// control flow and the files of the memory-state pause and not that the
// framework restores a guest. TestVirtualizationMemoryStatePause covers that.

type stateCalls struct {
	saves, stops, loads, starts, clocks int
	saveErr, stopErr, loadErr, startErr error
	loaded                              *vm
	loadedID                            []byte
	// stateDuringStart is whether the state was complete when the guest
	// started.
	stateDuringStart bool
}

func newStateTestRuntime(t *testing.T, guestOS ownsandv1.GuestOs, network ownsandv1.NetworkMode) (*Runtime, *vm, vmruntime.Spec, string, *stateCalls) {
	t.Helper()
	if problem := memoryStatePauseProblem(); problem != "" {
		t.Skip(problem)
	}
	r, v, _ := newPauseTestRuntime(t, false, func(context.Context, *vm) error { return nil })
	r.opts.MemoryStatePause = true
	r.opts.VMsDir = t.TempDir()
	v.dir, v.guestOS, v.network, v.vcpu, v.memMiB = filepath.Join(r.opts.VMsDir, v.id), guestOS, network, 2, 1024
	v.machineID = []byte("machine")
	if network == ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
		v.guestMAC, v.gatewayMAC = net.HardwareAddr{2, 0, 0, 0, 0, 1}, net.HardwareAddr{2, 0, 0, 0, 0, 2}
	}
	if err := os.MkdirAll(v.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{diskFile: "disk"}
	if guestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
		v.hardwareModel = []byte("model")
		files[auxFile] = "aux"
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(v.dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(t.TempDir(), "memory-state")
	calls := &stateCalls{}
	r.stateOps = &memoryStateOps{
		save: func(v *vm, path string) error {
			calls.saves++
			if !pausedFlag(v) {
				t.Error("the state of a running VM was saved")
			}
			if calls.saveErr != nil {
				return calls.saveErr
			}
			return os.WriteFile(path, []byte("state"), 0o600)
		},
		stop: func(*vm) error { calls.stops++; return calls.stopErr },
		load: func(v *vm, _ vmruntime.Spec, id []byte, path string) error {
			calls.loads++
			calls.loaded, calls.loadedID = v, id
			if b, err := os.ReadFile(path); err != nil || string(b) != "state" {
				t.Errorf("state = %q, %v", b, err)
			}
			return calls.loadErr
		},
		start: func(context.Context, *vm) error {
			calls.starts++
			_, err := r.CheckSavedState(dir)
			calls.stateDuringStart = err == nil
			return calls.startErr
		},
		setClock: func(context.Context, *vm, time.Time) error { calls.clocks++; return nil },
	}
	spec := vmruntime.Spec{SandboxID: v.id, Dir: v.dir, GuestOS: guestOS, NetworkMode: network,
		Resources: &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 1024, DiskGib: 1}}
	return r, v, spec, dir, calls
}

func requireSavedState(t *testing.T, r *Runtime, dir string, want bool) {
	t.Helper()
	if _, err := r.CheckSavedState(dir); (err == nil) != want {
		t.Fatalf("complete saved check error = %v, want complete %v", err, want)
	}
}

func TestMemoryStatePauseAndRestore(t *testing.T) {
	const none, outbound = ownsandv1.NetworkMode_NETWORK_MODE_NONE, ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	for _, tc := range []struct {
		name    string
		guestOS ownsandv1.GuestOs
		network ownsandv1.NetworkMode
	}{
		{"linux", ownsandv1.GuestOs_GUEST_OS_LINUX, none},
		{"linux outbound", ownsandv1.GuestOs_GUEST_OS_LINUX, outbound},
		{"macos", ownsandv1.GuestOs_GUEST_OS_MACOS, none},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, v, spec, dir, calls := newStateTestRuntime(t, tc.guestOS, tc.network)
			info, err := r.PauseToMemoryState(t.Context(), v, dir)
			if err != nil {
				t.Fatal(err)
			}
			if size, err := r.CheckSavedState(dir); err != nil || size != info.SizeBytes || calls.saves != 1 || calls.stops != 1 {
				t.Fatalf("saved state = %d, %v (%+v), calls = %+v", size, err, info, calls)
			}
			if ids, err := r.Running(t.Context()); err != nil || len(ids) != 0 {
				t.Fatalf("running = %v, %v", ids, err)
			}
			if _, err := os.Stat(filepath.Join(spec.Dir, diskFile)); err != nil {
				t.Fatalf("disk of the paused sandbox: %v", err)
			}
			snap := filepath.Join(t.TempDir(), "snapshot")
			got, err := r.SnapshotFromSavedState(t.Context(), spec, dir, snap)
			if err != nil || got.HasMemoryState != (tc.network == none) || (string(got.MacOSHardwareModel) == "model") != (tc.guestOS == ownsandv1.GuestOs_GUEST_OS_MACOS) {
				t.Fatalf("snapshot = %+v, %v", got, err)
			}

			vm, err := r.RestoreFromMemoryState(t.Context(), spec, dir)
			if err != nil {
				t.Fatal(err)
			}
			l := calls.loaded
			if string(calls.loadedID) != "machine" || l.guestMAC.String() != v.guestMAC.String() || l.gatewayMAC.String() != v.gatewayMAC.String() ||
				string(l.hardwareModel) != string(v.hardwareModel) || l.vcpu != v.vcpu || l.memMiB != v.memMiB {
				t.Fatalf("restored VM = %+v, want the configuration of the paused one", l)
			}
			if calls.stateDuringStart || calls.clocks != 1 {
				t.Fatalf("complete state during the start = %v, clock updates = %d", calls.stateDuringStart, calls.clocks)
			}
			if vm.RestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE {
				t.Fatalf("restore path = %v", vm.RestorePath())
			}
			if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("state after the restore: %v", err)
			}
		})
	}
}

func TestMemoryStatePauseFailures(t *testing.T) {
	r, v, _, dir, calls := newStateTestRuntime(t, ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	calls.saveErr = errors.New("disk full")
	if _, err := r.PauseToMemoryState(t.Context(), v, dir); !errors.Is(err, calls.saveErr) || errors.Is(err, vmruntime.ErrStateUncertain) {
		t.Fatalf("failed save = %v", err)
	}
	if pausedFlag(v) || calls.stops != 0 {
		t.Fatal("the VM does not run after the failed save")
	}
	requireSavedState(t, r, dir, false)

	resume := v.ops.resume
	v.ops.resume = func() error { return errors.New("resume rejected") }
	if _, err := r.PauseToMemoryState(t.Context(), v, dir); !errors.Is(err, vmruntime.ErrStateUncertain) {
		t.Fatalf("failed save and resume = %v", err)
	}
	v.ops.resume, calls.saveErr = resume, nil

	// The state is saved, but the VM does not stop. A repeated pause only stops
	// it.
	calls.saves, calls.stopErr = 0, errors.New("the VM did not stop")
	if _, err := r.PauseToMemoryState(t.Context(), v, dir); !errors.Is(err, vmruntime.ErrStateUncertain) {
		t.Fatalf("unconfirmed stop = %v", err)
	}
	requireSavedState(t, r, dir, false)
	calls.stopErr = nil
	if _, err := r.PauseToMemoryState(t.Context(), v, t.TempDir()); err == nil {
		t.Fatal("the saved state moved to another directory")
	}
	if _, err := r.PauseToMemoryState(t.Context(), v, dir); err != nil || calls.saves != 1 {
		t.Fatalf("repeated pause = %v after %d saves", err, calls.saves)
	}
	requireSavedState(t, r, dir, true)
}

// A failed completion after the stop keeps the state and the registration, and a
// repeated pause only completes the state.
func TestMemoryStatePauseRepeatsAFailedCompletion(t *testing.T) {
	r, v, _, dir, calls := newStateTestRuntime(t, ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	record := filepath.Join(dir, "state.json")
	stop := r.stateOps.stop
	r.stateOps.stop = func(v *vm) error {
		// A directory in place of the record makes the rename fail.
		if calls.stops == 0 {
			if err := os.MkdirAll(filepath.Join(record, "block"), 0o700); err != nil {
				t.Error(err)
			}
		}
		return stop(v)
	}
	if _, err := r.PauseToMemoryState(t.Context(), v, dir); !errors.Is(err, vmruntime.ErrSaveUnfinished) {
		t.Fatalf("failed completion = %v, want ErrSaveUnfinished", err)
	}
	requireSavedState(t, r, dir, false)
	if err := os.RemoveAll(record); err != nil {
		t.Fatal(err)
	}
	if _, err := r.PauseToMemoryState(t.Context(), v, dir); err != nil || calls.saves != 1 {
		t.Fatalf("repeated pause = %v after %d saves", err, calls.saves)
	}
	requireSavedState(t, r, dir, true)
}

func TestMemoryStateRestoreFailures(t *testing.T) {
	r, v, spec, dir, calls := newStateTestRuntime(t, ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	if _, err := r.PauseToMemoryState(t.Context(), v, dir); err != nil {
		t.Fatal(err)
	}
	other := spec
	other.Resources = &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 2048, DiskGib: 1}
	if _, err := r.RestoreFromMemoryState(t.Context(), other, dir); err == nil || calls.loads != 0 {
		t.Fatalf("restore into another size = %v, loads = %d", err, calls.loads)
	}
	// A load that fails before the guest runs keeps the state.
	calls.loadErr = errors.New("incompatible state")
	if _, err := r.RestoreFromMemoryState(t.Context(), spec, dir); !errors.Is(err, calls.loadErr) || errors.Is(err, vmruntime.ErrUnreadableSavedState) || calls.starts != 0 {
		t.Fatalf("failed load = %v, starts = %d", err, calls.starts)
	}
	requireSavedState(t, r, dir, true)
	calls.loadErr, calls.startErr = nil, unix.EACCES
	if _, err := r.RestoreFromMemoryState(t.Context(), spec, dir); !errors.Is(err, calls.startErr) || errors.Is(err, vmruntime.ErrUnreadableSavedState) {
		t.Fatalf("failed start = %v", err)
	}
	requireSavedState(t, r, dir, false)
	if _, err := os.Stat(filepath.Join(spec.Dir, diskFile)); err != nil {
		t.Fatalf("disk after the failed restore: %v", err)
	}
	if len(r.vms) != 0 {
		t.Fatal("a failed restore left a tracked VM")
	}
}

func TestMemoryStateRestoreKeepsStateAfterLoadAccessError(t *testing.T) {
	r, v, spec, dir, calls := newStateTestRuntime(t, ownsandv1.GuestOs_GUEST_OS_MACOS, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	if _, err := r.PauseToMemoryState(t.Context(), v, dir); err != nil {
		t.Fatal(err)
	}
	for _, loadErr := range []error{
		unix.EACCES,
		&vz.NSError{Domain: "NSCocoaErrorDomain", Code: 257},
		&vz.NSError{Domain: "NSPOSIXErrorDomain", Code: int(unix.EIO)},
	} {
		calls.loadErr = loadErr
		_, err := r.RestoreFromMemoryState(t.Context(), spec, dir)
		if !errors.Is(err, vmruntime.ErrUnreadableSavedState) || !errors.Is(err, loadErr) {
			t.Fatalf("restore = %v, want an unreadable state wrapping %v", err, loadErr)
		}
		if calls.starts != 0 || len(r.vms) != 0 {
			t.Fatalf("failed load started %d guests and left %d VMs", calls.starts, len(r.vms))
		}
		requireSavedState(t, r, dir, true)
	}
	calls.loadErr = nil
	if _, err := r.RestoreFromMemoryState(t.Context(), spec, dir); err != nil {
		t.Fatalf("retry after the load errors = %v", err)
	}
}

func TestMemoryStateRestoreChecksAccessAfterAmbiguousLoadError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the test needs file permissions to restrict the runtime")
	}
	r, v, spec, dir, calls := newStateTestRuntime(t, ownsandv1.GuestOs_GUEST_OS_MACOS, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	if _, err := r.PauseToMemoryState(t.Context(), v, dir); err != nil {
		t.Fatal(err)
	}
	load := r.stateOps.load
	statePath := filepath.Join(dir, snapState)
	if err := os.WriteFile(statePath, []byte("xxxxx"), 0o600); err != nil {
		t.Fatal(err)
	}
	corrupt := &vz.NSError{Domain: "VZErrorDomain", Code: 12, LocalizedDescription: "invalid argument"}
	r.stateOps.load = func(*vm, vmruntime.Spec, []byte, string) error { return corrupt }
	if _, err := r.RestoreFromMemoryState(t.Context(), spec, dir); !errors.Is(err, corrupt) || errors.Is(err, vmruntime.ErrUnreadableSavedState) {
		t.Fatalf("corrupt but readable state = %v, want a terminal restore error", err)
	}
	requireSavedState(t, r, dir, true)
	if err := os.WriteFile(statePath, []byte("state"), 0o600); err != nil {
		t.Fatal(err)
	}

	denied := &vz.NSError{Domain: "VZErrorDomain", Code: 12, LocalizedDescription: "cannot be opened"}
	r.stateOps.load = func(_ *vm, _ vmruntime.Spec, _ []byte, path string) error {
		// Revoke access in the native load call, after preflight succeeded.
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		return denied
	}
	if _, err := r.RestoreFromMemoryState(t.Context(), spec, dir); !errors.Is(err, denied) || !errors.Is(err, vmruntime.ErrUnreadableSavedState) || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("lost file access = %v, want a retryable restore error", err)
	}
	if calls.starts != 0 || len(r.vms) != 0 {
		t.Fatalf("failed loads started %d guests and left %d VMs", calls.starts, len(r.vms))
	}
	if err := os.Chmod(statePath, 0o600); err != nil {
		t.Fatal(err)
	}
	requireSavedState(t, r, dir, true)
	r.stateOps.load = load
	if _, err := r.RestoreFromMemoryState(t.Context(), spec, dir); err != nil {
		t.Fatalf("retry after restoring access = %v", err)
	}
}

func TestMemoryStateRestoreCannotRetryWhenStopIsUnconfirmed(t *testing.T) {
	r, v, spec, dir, calls := newStateTestRuntime(t, ownsandv1.GuestOs_GUEST_OS_MACOS, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	if _, err := r.PauseToMemoryState(t.Context(), v, dir); err != nil {
		t.Fatal(err)
	}
	calls.loadErr = unix.EACCES
	calls.stopErr = errors.New("stop unconfirmed")
	_, err := r.RestoreFromMemoryState(t.Context(), spec, dir)
	if !errors.Is(err, ErrVMMayRun) || !errors.Is(err, calls.stopErr) || errors.Is(err, vmruntime.ErrUnreadableSavedState) {
		t.Fatalf("restore = %v, want the unconfirmed stop error", err)
	}
	if calls.starts != 0 || len(r.vms) != 1 {
		t.Fatalf("failed load started %d guests and left %d VMs", calls.starts, len(r.vms))
	}
	requireSavedState(t, r, dir, true)
}

func TestMemoryStateRestoreAccessRecoversDuringStop(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the test needs file permissions to restrict the runtime")
	}
	for _, tc := range []struct {
		name         string
		changeMarker func(string) error
	}{
		{name: "marker intact"},
		{name: "marker removed", changeMarker: os.Remove},
		{name: "marker damaged", changeMarker: func(path string) error {
			return os.WriteFile(path, []byte("{"), 0o600)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, v, spec, dir, calls := newStateTestRuntime(t, ownsandv1.GuestOs_GUEST_OS_MACOS, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
			if _, err := r.PauseToMemoryState(t.Context(), v, dir); err != nil {
				t.Fatal(err)
			}
			load, stop := r.stateOps.load, r.stateOps.stop
			statePath := filepath.Join(dir, snapState)
			denied := &vz.NSError{Domain: "VZErrorDomain", Code: 12, LocalizedDescription: "cannot be opened"}
			r.stateOps.load = func(_ *vm, _ vmruntime.Spec, _ []byte, path string) error {
				if err := os.Chmod(path, 0); err != nil {
					t.Fatal(err)
				}
				if _, err := os.ReadFile(path); !errors.Is(err, fs.ErrPermission) {
					t.Fatalf("read during load = %v, want permission denied", err)
				}
				return denied
			}
			r.stateOps.stop = func(vm *vm) error {
				if err := os.Chmod(statePath, 0o600); err != nil {
					t.Fatal(err)
				}
				if tc.changeMarker != nil {
					if err := tc.changeMarker(filepath.Join(dir, "state.json")); err != nil {
						t.Fatal(err)
					}
				}
				return stop(vm)
			}
			_, err := r.RestoreFromMemoryState(t.Context(), spec, dir)
			wantRetry := tc.changeMarker == nil
			if !errors.Is(err, denied) || errors.Is(err, vmruntime.ErrUnreadableSavedState) != wantRetry || errors.Is(err, fs.ErrPermission) != wantRetry {
				t.Fatalf("restore after access recovered = %v, want retryable = %v", err, wantRetry)
			}
			if calls.starts != 0 || len(r.vms) != 0 {
				t.Fatalf("failed load started %d guests and left %d VMs", calls.starts, len(r.vms))
			}
			requireSavedState(t, r, dir, wantRetry)
			if wantRetry {
				r.stateOps.load, r.stateOps.stop = load, stop
				if _, err := r.RestoreFromMemoryState(t.Context(), spec, dir); err != nil {
					t.Fatalf("retry after the stop restored access = %v", err)
				}
			}
		})
	}
}

func TestMemoryStateRestoreKeepsUnreadableCompletionRecord(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the test needs file permissions to restrict the runtime")
	}
	r, v, spec, dir, calls := newStateTestRuntime(t, ownsandv1.GuestOs_GUEST_OS_MACOS, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	if _, err := r.PauseToMemoryState(t.Context(), v, dir); err != nil {
		t.Fatal(err)
	}
	load := r.stateOps.load
	marker := filepath.Join(dir, "state.json")
	denied := &vz.NSError{Domain: "VZErrorDomain", Code: 12, LocalizedDescription: "cannot be opened"}
	r.stateOps.load = func(_ *vm, _ vmruntime.Spec, _ []byte, path string) error {
		for _, file := range []string{path, marker} {
			if err := os.Chmod(file, 0); err != nil {
				t.Fatal(err)
			}
			if _, err := os.ReadFile(file); !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("read %s during load = %v, want permission denied", filepath.Base(file), err)
			}
		}
		return denied
	}
	if _, err := r.RestoreFromMemoryState(t.Context(), spec, dir); !errors.Is(err, denied) || !errors.Is(err, fs.ErrPermission) || !errors.Is(err, vmruntime.ErrUnreadableSavedState) {
		t.Fatalf("restore with unreadable marker = %v, want a retryable restore error", err)
	}
	if calls.starts != 0 || calls.stops != 2 || len(r.vms) != 0 {
		t.Fatalf("failed load started %d guests, calls to stop including pause = %d, tracked VMs = %d", calls.starts, calls.stops, len(r.vms))
	}
	if _, err := r.RestoreFromMemoryState(t.Context(), spec, dir); !errors.Is(err, vmruntime.ErrUnreadableSavedState) || errors.Is(err, denied) {
		t.Fatalf("retry with unreadable marker = %v, want preflight to reject it", err)
	}
	for _, file := range []string{filepath.Join(dir, snapState), marker} {
		if err := os.Chmod(file, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.stateOps.load = load
	if _, err := r.RestoreFromMemoryState(t.Context(), spec, dir); err != nil {
		t.Fatalf("retry after restoring access = %v", err)
	}
}

func TestMemoryStatePauseIsOptional(t *testing.T) {
	r, v, _, dir, calls := newStateTestRuntime(t, ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	r.opts.MemoryStatePause = false
	if _, err := r.PauseToMemoryState(t.Context(), v, dir); !errors.Is(err, vmruntime.ErrUnsupported) || calls.saves != 0 || pausedFlag(v) {
		t.Fatalf("pause = %v, calls = %+v", err, calls)
	}
	has := func() (passed, found bool) {
		for _, c := range r.Capabilities(t.Context()).Checks {
			if c.GetCheckId() == vmruntime.CheckMemoryStatePause {
				return c.GetPassed(), true
			}
		}
		return false, false
	}
	if _, found := has(); found {
		t.Fatal("the disabled pause is reported")
	}
	// The test binary has no virtualization entitlement, so the check fails.
	r.opts.MemoryStatePause = true
	if passed, found := has(); !found || passed {
		t.Fatalf("check = %v, %v, want a failed check", passed, found)
	}
}

func TestMemoryStateNeedsAMachineIdentifier(t *testing.T) {
	r, v, spec, dir, calls := newStateTestRuntime(t, ownsandv1.GuestOs_GUEST_OS_MACOS, ownsandv1.NetworkMode_NETWORK_MODE_NONE)
	v.machineID = nil
	if _, err := r.PauseToMemoryState(t.Context(), v, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := r.RestoreFromMemoryState(t.Context(), spec, dir); err == nil || calls.loads != 0 {
		t.Fatalf("restore with an empty %s = %v", images.MacOSMachineID, err)
	}
}
