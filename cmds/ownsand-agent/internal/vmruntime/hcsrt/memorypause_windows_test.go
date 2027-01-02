// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// memoryPauseFixture runs a create, a memory-state pause and a restore against
// a fake HCS. steps records the order of the native and guest calls.
type memoryPauseFixture struct {
	*closeFixture
	stateDir string
	pauseOps memoryPauseOps
	steps    []string
	// docs are the documents of the created compute systems.
	docs []computeSystemDoc
	// saveErr fails the save after it wrote a partial state file.
	saveErr error
}

func (f *memoryPauseFixture) step(name string) { f.steps = append(f.steps, name) }

// newMemoryPauseSystem returns a fake compute system that records its calls.
func (f *memoryPauseFixture) newMemoryPauseSystem() *system {
	sys := fakeSystem(func(s *system) error {
		f.step("terminate")
		s.markExited()
		return nil
	})
	sys.id = systemID(f.id)
	sys.pauseFn = func(time.Time) error { f.step("pause"); return nil }
	sys.resumeFn = func(time.Time) error { f.step("resume"); return nil }
	sys.saveFn = func(options string, timeout time.Duration) error {
		f.step("save")
		var opts map[string]string
		if err := json.Unmarshal([]byte(options), &opts); err != nil {
			f.t.Errorf("save options %q: %v", options, err)
		}
		if len(opts) != 2 || opts["SaveType"] != "ToFile" || filepath.Dir(opts["SaveStateFilePath"]) != f.stateDir {
			f.t.Errorf("save options = %v", opts)
		}
		if timeout <= hcsOperationTimeout {
			f.t.Errorf("save timeout = %v, want more than %v", timeout, hcsOperationTimeout)
		}
		writeTestFile(f.t, opts["SaveStateFilePath"], "memory")
		return f.saveErr
	}
	return sys
}

func newMemoryPauseFixture(t *testing.T) *memoryPauseFixture {
	t.Helper()
	f := &memoryPauseFixture{closeFixture: newCloseFixture(t, "sb"), stateDir: filepath.Join(t.TempDir(), "memory-state")}
	// A successful restore starts a console worker. Stop it and close its log
	// before TempDir removes the sandbox directory on Windows.
	t.Cleanup(func() {
		if err := f.r.Close(); err != nil {
			t.Errorf("close memory pause runtime: %v", err)
		}
	})
	f.spec.Resources = &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 511, DiskGib: 1}
	f.spec.NetworkMode = ownsandv1.NetworkMode_NETWORK_MODE_NONE
	f.r.diskControlFn = func(context.Context, *vm, diskCommand) error { return nil }
	f.r.flushGuestFn = func(context.Context, *vm) error { f.step("flush"); return nil }
	f.r.waitGuestFn = func(context.Context, *vm, time.Duration) error { f.step("guest"); return nil }
	f.r.setGuestClockFn = func(context.Context, *vm) { f.step("clock") }
	f.ops.grantVM = func(id, path string) error {
		if id != systemID(f.id) {
			t.Errorf("grant for %q", id)
		}
		f.step("grant " + strings.TrimLeft(filepath.Ext(path), "."))
		return nil
	}
	f.ops.createSystem = func(_ string, doc any) (*system, error) {
		f.step("create")
		f.docs = append(f.docs, doc.(computeSystemDoc))
		f.sys = f.newMemoryPauseSystem()
		return f.sys, nil
	}
	f.ops.startFn = func(*system, time.Duration) error { f.step("start"); return nil }
	f.pauseOps = memoryPauseOps{
		createStateFile: func(path string) error { f.step("create vmrs"); return os.WriteFile(path, nil, 0o600) },
		grantVM:         f.ops.grantVM,
	}
	return f
}

// create registers a running VM as a finished create leaves it. createVM itself
// needs a base disk image of a real size.
func (f *memoryPauseFixture) create() vmruntime.VM {
	f.t.Helper()
	v := newVM(f.spec)
	v.attachSystem(f.newMemoryPauseSystem())
	f.sys = v.sys
	f.r.mu.Lock()
	f.r.vms[f.id] = v
	f.r.mu.Unlock()
	writeTestFile(f.t, filepath.Join(f.dir, diskFile), "disk")
	return v
}

func (f *memoryPauseFixture) pause(v vmruntime.VM) (vmruntime.SavedStateInfo, error) {
	return f.r.pauseToMemoryState(f.t.Context(), v, f.stateDir, f.pauseOps)
}

// paused creates and pauses the sandbox and forgets the steps.
func (f *memoryPauseFixture) paused() {
	f.t.Helper()
	if _, err := f.pause(f.create()); err != nil {
		f.t.Fatal(err)
	}
	f.steps = nil
}

func (f *memoryPauseFixture) requireSteps(want ...string) {
	f.t.Helper()
	if !slices.Equal(f.steps, want) {
		f.t.Fatalf("steps = %q\nwant    %q", f.steps, want)
	}
}

func (f *memoryPauseFixture) requireComplete(want bool) {
	f.t.Helper()
	size, err := f.r.CheckSavedState(f.stateDir)
	if want && (err != nil || size != int64(len("memory"))) || !want && !errors.Is(err, vmruntime.ErrIncompleteSavedState) {
		f.t.Fatalf("CheckSavedState = %d, %v, want complete %v", size, err, want)
	}
}

func (f *memoryPauseFixture) requireTracked(want bool) {
	f.t.Helper()
	if _, err := f.r.lookup(f.id); (err == nil) != want {
		f.t.Fatalf("lookup = %v, want tracked %v", err, want)
	}
}

func (f *memoryPauseFixture) requireDisk() {
	f.t.Helper()
	if b, err := os.ReadFile(filepath.Join(f.dir, diskFile)); err != nil || string(b) != "disk" {
		f.t.Fatalf("the sandbox disk = %q, %v", b, err)
	}
}

func TestPauseToMemoryState(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	f := newMemoryPauseFixture(t)
	v := f.create()
	info, err := f.pause(v)
	if err != nil {
		t.Fatal(err)
	}
	if info != (vmruntime.SavedStateInfo{Dir: f.stateDir, SizeBytes: 6}) {
		t.Fatalf("info = %+v", info)
	}
	f.requireSteps("create vmrs", "grant vmrs", "flush", "pause", "save", "terminate")
	f.requireComplete(true)
	f.requireTracked(false)
	f.requireDisk()
	waitForSignal(t, v.Exited(), "VM exited")
	s, _, err := readSavedState(f.stateDir)
	if err != nil || s.checkSpec(f.spec) != nil || s.MemoryMiB != 512 {
		t.Fatalf("record = %+v, %v", s, err)
	}
	// The agent that ends now stops its VMs. The paused sandbox has none, so
	// its disk and its state stay for the next agent.
	if err := f.r.Close(); err != nil {
		t.Fatal(err)
	}
	f.requireDisk()
	f.requireComplete(true)
}

func TestPauseToMemoryStateSaveFailureResumesTheVM(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	saveErr := &hcsError{op: "HcsSaveComputeSystem", hr: 0x80370105, waited: true}
	t.Run("resumed", func(t *testing.T) {
		f := newMemoryPauseFixture(t)
		f.saveErr = saveErr
		v := f.create()
		if _, err := f.pause(v); !errors.Is(err, saveErr) || errors.Is(err, vmruntime.ErrStateUncertain) {
			t.Fatalf("pause = %v, want the certain save error", err)
		}
		f.requireSteps("create vmrs", "grant vmrs", "flush", "pause", "save", "resume")
		f.requireComplete(false)
		if _, err := os.Stat(f.stateDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the partial state remains: %v", err)
		}
		f.requireTracked(true)
		requireOpenSignal(t, v.Exited(), "VM exited")
		if pausedFlag(v.(*vm)) {
			t.Fatal("the VM is recorded as paused")
		}
		// The VM is intact, so the next pause succeeds.
		f.saveErr = nil
		if _, err := f.pause(v); err != nil {
			t.Fatalf("second pause = %v", err)
		}
		f.requireComplete(true)
	})
	t.Run("resume fails", func(t *testing.T) {
		f := newMemoryPauseFixture(t)
		f.saveErr = saveErr
		v := f.create()
		resumeErr := errors.New("resume rejected")
		f.sys.resumeFn = func(time.Time) error { return resumeErr }
		_, err := f.pause(v)
		if !errors.Is(err, saveErr) || !errors.Is(err, resumeErr) || !errors.Is(err, vmruntime.ErrStateUncertain) {
			t.Fatalf("pause = %v, want the save error, the resume error and ErrStateUncertain", err)
		}
		f.requireComplete(false)
		f.requireTracked(true)
		// The next command reads the live state and goes on from it.
		f.saveErr = nil
		liveState(v.(*vm), hcsStatePaused, nil)
		f.steps = nil
		if _, err := f.pause(v); err != nil {
			t.Fatalf("second pause = %v", err)
		}
		f.requireSteps("create vmrs", "grant vmrs", "save", "terminate")
		f.requireComplete(true)
	})
}

func TestPauseToMemoryStateFailureBeforeTheSave(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	fail := errors.New("failed")
	for _, tc := range []struct {
		name  string
		setup func(f *memoryPauseFixture, cancel func())
		want  error
		steps []string
	}{
		{"state file", func(f *memoryPauseFixture, _ func()) {
			f.pauseOps.createStateFile = func(string) error { return fail }
		}, fail, nil},
		{"grant", func(f *memoryPauseFixture, _ func()) {
			f.pauseOps.grantVM = func(string, string) error { return fail }
		}, fail, []string{"create vmrs"}},
		{"vCPU pause", func(f *memoryPauseFixture, _ func()) {
			f.sys.pauseFn = func(time.Time) error { return fail }
		}, fail, []string{"create vmrs", "grant vmrs", "flush"}},
		{"canceled during the vCPU pause", func(f *memoryPauseFixture, cancel func()) {
			f.sys.pauseFn = func(time.Time) error { cancel(); return nil }
		}, context.Canceled, []string{"create vmrs", "grant vmrs", "flush", "resume"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMemoryPauseFixture(t)
			v := f.create()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			tc.setup(f, cancel)
			if _, err := f.r.pauseToMemoryState(ctx, v, f.stateDir, f.pauseOps); !errors.Is(err, tc.want) {
				t.Fatalf("pause = %v, want %v", err, tc.want)
			}
			f.requireSteps(tc.steps...)
			f.requireComplete(false)
			f.requireTracked(true)
			requireOpenSignal(t, v.Exited(), "VM exited")
		})
	}
}

// A saved state is complete only after the VM stopped, and a later pause
// command finishes a pause whose stop was not confirmed.
func TestPauseToMemoryStateUnconfirmedStop(t *testing.T) { //nolint:paralleltest // Not parallel: replaces stopSystemTimeout.
	shortStopTimeout(t)
	f := newMemoryPauseFixture(t)
	v := f.create()
	f.sys.terminateFn = func() error { return nil }
	_, err := f.pause(v)
	if !errors.Is(err, errStopUnconfirmed) || !errors.Is(err, vmruntime.ErrStateUncertain) {
		t.Fatalf("pause = %v, want errStopUnconfirmed and ErrStateUncertain", err)
	}
	f.requireComplete(false)
	f.requireTracked(true)
	f.steps = nil
	// The system is gone when the retry opens it by its ID.
	info, err := f.pause(v)
	if err != nil || info.SizeBytes != 6 {
		t.Fatalf("second pause = %+v, %v", info, err)
	}
	f.requireSteps()
	f.requireComplete(true)
	f.requireTracked(false)
}

// A failed completion after the exit of the VM keeps the state, and a repeated
// pause only completes it.
func TestPauseToMemoryStateFailedCompletion(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	f := newMemoryPauseFixture(t)
	v := f.create()
	record := filepath.Join(f.stateDir, savedStateRecordFile)
	terminate := f.sys.terminateFn
	f.sys.terminateFn = func() error {
		// A directory in place of the record makes its write fail.
		return errors.Join(os.MkdirAll(filepath.Join(record, "block"), 0o700), terminate())
	}
	if _, err := f.pause(v); !errors.Is(err, vmruntime.ErrSaveUnfinished) {
		t.Fatalf("failed completion = %v, want ErrSaveUnfinished", err)
	}
	waitForSignal(t, v.Exited(), "VM exited")
	f.requireComplete(false)
	f.requireTracked(true)
	if err := os.RemoveAll(record); err != nil {
		t.Fatal(err)
	}
	f.steps = nil
	if info, err := f.pause(v); err != nil || info.SizeBytes != 6 {
		t.Fatalf("second pause = %+v, %v", info, err)
	}
	f.requireSteps()
	f.requireComplete(true)
	f.requireTracked(false)
}

func TestPauseToMemoryStateNeedsTheOption(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	f := newMemoryPauseFixture(t)
	v := f.create()
	if _, err := f.r.PauseToMemoryState(t.Context(), v, f.stateDir); !errors.Is(err, vmruntime.ErrUnsupported) {
		t.Fatalf("pause = %v, want ErrUnsupported", err)
	}
	f.requireSteps()
}

func TestRestoreFromMemoryState(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	for _, tc := range []struct {
		name  string
		state string
		extra []string
	}{
		{"starts running", hcsStateRunning, nil},
		{"starts paused", hcsStatePaused, []string{"resume"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMemoryPauseFixture(t)
			f.paused()
			s, _, err := readSavedState(f.stateDir)
			if err != nil {
				t.Fatal(err)
			}
			f.ops.propertiesFn = func(*system) (systemProperties, error) {
				return systemProperties{RuntimeID: "00000000-0000-0000-0000-000000000002", State: tc.state}, nil
			}
			f.ops.startFn = func(_ *system, timeout time.Duration) error {
				f.step("start")
				if timeout <= hcsOperationTimeout {
					t.Errorf("start timeout = %v, want more than %v", timeout, hcsOperationTimeout)
				}
				// A crash from here on must not leave a complete state: the
				// guest changes the disk.
				f.requireComplete(false)
				return nil
			}
			f.r.diskControlFn = func(_ context.Context, v *vm, op diskCommand) error {
				if op != thawDisk || v.freeze.Generation != 1 {
					t.Fatalf("restore disk control=%v generation=%d", op, v.freeze.Generation)
				}
				f.step("thaw")
				return nil
			}
			v, err := f.r.restoreFromMemoryState(t.Context(), f.spec, f.stateDir, f.ops)
			if err != nil {
				t.Fatal(err)
			}
			want := append([]string{"grant vhd", "grant vmrs", "create", "start"}, tc.extra...)
			f.requireSteps(append(want, "thaw", "guest", "clock")...)
			rs := f.docs[0].VirtualMachine.RestoreState
			if len(f.docs) != 1 || rs == nil || rs.SaveStateFilePath != filepath.Join(f.stateDir, s.StateFile) {
				t.Fatalf("documents = %+v", f.docs)
			}
			if _, err := os.Stat(f.stateDir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the saved state remains: %v", err)
			}
			if got := v.RestorePath(); got != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_MEMORY_STATE {
				t.Fatalf("RestorePath = %v", got)
			}
			f.requireTracked(true)
			f.requireDisk()
			// The restored VM can pause again with a new generation.
			f.r.diskControlFn = func(_ context.Context, v *vm, op diskCommand) error {
				if op != freezeDisk || v.freeze.Generation != 2 {
					t.Fatalf("next pause disk control=%v generation=%d", op, v.freeze.Generation)
				}
				return nil
			}
			if _, err := f.pause(v); err != nil {
				t.Fatalf("pause of the restored VM = %v", err)
			}
			f.requireComplete(true)
		})
	}
}

func TestRestoreFromMemoryStateFailure(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	fail := errors.New("failed")
	for _, tc := range []struct {
		name  string
		setup func(f *memoryPauseFixture)
		want  error
		steps []string
		// complete reports that the guest never ran, so the state still fits
		// the disk.
		complete bool
	}{
		{"grant", func(f *memoryPauseFixture) {
			f.ops.grantVM = func(string, string) error { return fail }
		}, fail, nil, true},
		{"create", func(f *memoryPauseFixture) {
			f.ops.createSystem = func(string, any) (*system, error) { return nil, fail }
		}, fail, []string{"grant vhd", "grant vmrs"}, true},
		{"start", func(f *memoryPauseFixture) {
			f.ops.startFn = func(*system, time.Duration) error { return fail }
		}, fail, []string{"grant vhd", "grant vmrs", "create", "terminate"}, false},
		{"guest helper", func(f *memoryPauseFixture) {
			f.r.waitGuestFn = func(context.Context, *vm, time.Duration) error { return fail }
		}, fail, []string{"grant vhd", "grant vmrs", "create", "start", "terminate"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMemoryPauseFixture(t)
			f.paused()
			tc.setup(f)
			v, err := f.r.restoreFromMemoryState(t.Context(), f.spec, f.stateDir, f.ops)
			if v != nil || !errors.Is(err, tc.want) {
				t.Fatalf("restore = %v, %v, want %v", v, err, tc.want)
			}
			f.requireSteps(tc.steps...)
			// Every created system restores the state: none boots the disk.
			for _, doc := range f.docs {
				if doc.VirtualMachine.RestoreState == nil {
					t.Error("the failed restore booted the disk")
				}
			}
			f.requireComplete(tc.complete)
			f.requireTracked(false)
			f.requireDisk()
		})
	}
}

func TestRestoreFromMemoryStateRejectsWithoutAVM(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f *memoryPauseFixture)
		want  string
	}{
		{"partial state", func(t *testing.T, f *memoryPauseFixture) {
			if err := invalidateSavedState(f.stateDir); err != nil {
				t.Fatal(err)
			}
		}, vmruntime.ErrIncompleteSavedState.Error()},
		{"other resources", func(_ *testing.T, f *memoryPauseFixture) { f.spec.Resources.VcpuCount++ }, "vCPUs"},
		{"missing disk", func(t *testing.T, f *memoryPauseFixture) {
			if err := os.Remove(filepath.Join(f.dir, diskFile)); err != nil {
				t.Fatal(err)
			}
		}, "disk of the paused sandbox"},
		{"leftover system of unknown state", func(t *testing.T, _ *memoryPauseFixture) {
			failOpenSystem(t, &hcsError{op: "HcsOpenComputeSystem", hr: 0x80070005})
		}, "HcsOpenComputeSystem"},
		{"live VM", func(_ *testing.T, f *memoryPauseFixture) { f.create() }, "still has a VM"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMemoryPauseFixture(t)
			f.paused()
			tc.setup(t, f)
			if v, err := f.r.restoreFromMemoryState(t.Context(), f.spec, f.stateDir, f.ops); v != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("restore = %v, %v, want %q", v, err, tc.want)
			}
			f.requireSteps()
		})
	}
}

func TestRestoreWithSharingViolation(t *testing.T) { //nolint:paralleltest // Replaces openSystemFunc.
	for _, tc := range []struct {
		name string
		// Use the memory file unless the test selects a marker or receipt.
		file  string
		share uint32
		steps []string
	}{
		{name: "record read blocked", file: savedStateRecordFile},
		{name: "freeze receipt read blocked", file: ".freeze"},
		{name: "memory read blocked"},
		{
			name: "record delete blocked", file: savedStateRecordFile,
			share: windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE,
			steps: []string{"grant vhd", "grant vmrs", "create", "terminate"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMemoryPauseFixture(t)
			f.paused()
			saved, _, err := readSavedState(f.stateDir)
			if err != nil {
				t.Fatal(err)
			}
			name := tc.file
			if name == "" || name == ".freeze" {
				name = saved.StateFile + name
			}
			path, err := windows.UTF16PtrFromString(store.Win32StatePath(filepath.Join(f.stateDir, name)))
			if err != nil {
				t.Fatal(err)
			}
			lock, err := windows.CreateFile(path, windows.GENERIC_READ, tc.share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
			if err != nil {
				t.Fatal(err)
			}
			// Exercise the ordinary Win32 access check even when the Go
			// reader would have rejected the lock before reaching it.
			accessErr := saved.checkRestoreFiles(f.stateDir)
			v, restoreErr := f.r.restoreFromMemoryState(t.Context(), f.spec, f.stateDir, f.ops)
			if err := windows.CloseHandle(lock); err != nil {
				t.Fatal(err)
			}
			if tc.share == 0 && (!errors.Is(accessErr, vmruntime.ErrUnreadableSavedState) || !errors.Is(accessErr, windows.ERROR_SHARING_VIOLATION)) {
				t.Errorf("Win32 read check with %s locked = %v", name, accessErr)
			}
			if v != nil || !errors.Is(restoreErr, vmruntime.ErrUnreadableSavedState) || !errors.Is(restoreErr, windows.ERROR_SHARING_VIOLATION) {
				t.Fatalf("restore with %s locked = %v, %v", name, v, restoreErr)
			}
			f.requireSteps(tc.steps...)
			f.requireTracked(false)
			f.requireComplete(true)
			if _, err := f.r.restoreFromMemoryState(t.Context(), f.spec, f.stateDir, f.ops); err != nil {
				t.Fatalf("restore after closing the lock on %s: %v", name, err)
			}
		})
	}
}

func TestRestoreWithSharingViolationReportedByHCS(t *testing.T) { //nolint:paralleltest // Replaces openSystemFunc.
	for _, start := range []bool{false, true} {
		name := "create"
		if start {
			name = "start"
		}
		t.Run(name, func(t *testing.T) {
			f := newMemoryPauseFixture(t)
			f.paused()
			ops := f.ops
			hcsErr := &hcsError{hr: hrSharingViolation}
			if start {
				ops.startFn = func(*system, time.Duration) error { return hcsErr }
			} else {
				ops.createSystem = func(string, any) (*system, error) { return nil, hcsErr }
			}
			v, err := f.r.restoreFromMemoryState(t.Context(), f.spec, f.stateDir, ops)
			wantRetry := !start
			if v != nil || !errors.Is(err, hcsErr) || errors.Is(err, vmruntime.ErrUnreadableSavedState) != wantRetry {
				t.Fatalf("restore with a sharing violation in %s = %v, %v", name, v, err)
			}
			f.requireTracked(false)
			f.requireComplete(!start)
		})
	}
}

func TestSnapshotFromSavedState(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	for _, tc := range []struct {
		name  string
		guest ownsandv1.GuestOs
		files map[string]string
	}{
		{"Linux", ownsandv1.GuestOs_GUEST_OS_LINUX, map[string]string{"disk.vhd": "disk"}},
		{"Windows", ownsandv1.GuestOs_GUEST_OS_WINDOWS, map[string]string{"disk.vhdx": "disk", "image.json": "{}"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMemoryPauseFixture(t)
			f.spec.GuestOS = tc.guest
			for name, content := range tc.files {
				writeTestFile(t, filepath.Join(f.dir, name), content)
			}
			f.paused()
			dst := filepath.Join(t.TempDir(), "snapshot")
			info, err := f.r.SnapshotFromSavedState(t.Context(), f.spec, f.stateDir, dst)
			if err != nil || info.HasMemoryState || info.SizeBytes != int64(len("disk")) {
				t.Fatalf("snapshot = %+v, %v", info, err)
			}
			for name, content := range tc.files {
				if b, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(b) != content {
					t.Errorf("%s = %q, %v, want %q", name, b, err, content)
				}
			}
			// No VM ran, and the sandbox can still resume.
			f.requireSteps()
			f.requireTracked(false)
			f.requireComplete(true)
		})
	}
	t.Run("lost freeze receipt", func(t *testing.T) {
		f := newMemoryPauseFixture(t)
		f.paused()
		state, _, err := readSavedState(f.stateDir)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(f.stateDir, state.StateFile+".freeze")); err != nil {
			t.Fatal(err)
		}
		if v, err := f.r.restoreFromMemoryState(t.Context(), f.spec, f.stateDir, f.ops); v != nil || !errors.Is(err, vmruntime.ErrIncompleteSavedState) {
			t.Fatalf("restore without receipt = %v, %v", v, err)
		}
		f.requireSteps()
		f.requireTracked(false)
		f.requireComplete(false)
	})
	t.Run("legacy state without receipt", func(t *testing.T) {
		f := newMemoryPauseFixture(t)
		f.paused()
		state, _, err := readSavedState(f.stateDir)
		if err != nil {
			t.Fatal(err)
		}
		state.Version = 1
		if _, err := commitSavedState(f.stateDir, state); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(f.stateDir, state.StateFile+".freeze")); err != nil {
			t.Fatal(err)
		}
		if _, err := f.r.SnapshotFromSavedState(t.Context(), f.spec, f.stateDir, t.TempDir()); !errors.Is(err, vmruntime.ErrSnapshotBoundary) {
			t.Fatalf("legacy capture=%v", err)
		}
		f.requireComplete(true)
		if _, err := f.r.restoreFromMemoryState(t.Context(), f.spec, f.stateDir, f.ops); err != nil {
			t.Fatalf("legacy restore=%v", err)
		}
	})
	t.Run("partial state", func(t *testing.T) {
		f := newMemoryPauseFixture(t)
		dst := filepath.Join(t.TempDir(), "snapshot")
		if _, err := f.r.SnapshotFromSavedState(t.Context(), f.spec, f.stateDir, dst); !errors.Is(err, vmruntime.ErrIncompleteSavedState) {
			t.Fatalf("snapshot = %v, want vmruntime.ErrIncompleteSavedState", err)
		}
		if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the snapshot directory exists: %v", err)
		}
	})
}

func TestCapabilitiesReportMemoryStatePause(t *testing.T) { //nolint:paralleltest // Not parallel: replaces processElevated.
	loadErr := errors.New("no HcsSaveComputeSystem")
	for _, tc := range []struct {
		name     string
		enabled  bool
		elevated bool
		loadErr  error
		present  bool
		passed   bool
	}{
		{name: "not enabled", elevated: true},
		{name: "enabled", enabled: true, elevated: true, present: true, passed: true},
		{name: "HCS not usable", enabled: true, present: true},
		{name: "no save function", enabled: true, elevated: true, loadErr: loadErr, present: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubInventory(t, nil, nil, nil)
			origElevated, origLoad := processElevated, hcsLoadMemoryStateFunc
			processElevated = func() bool { return tc.elevated }
			hcsLoadMemoryStateFunc = func() error { return tc.loadErr }
			t.Cleanup(func() { processElevated, hcsLoadMemoryStateFunc = origElevated, origLoad })
			r := &Runtime{opts: Options{MemoryStatePause: tc.enabled}}
			c := capabilityCheck(r.Capabilities(t.Context()), "memory-state-pause")
			if (c != nil) != tc.present || c.GetPassed() != tc.passed {
				t.Fatalf("check = %v, want present %v and passed %v", c, tc.present, tc.passed)
			}
		})
	}
}

// TestHCSRunTimeout checks the wait limit and the classification of the result
// of a save and a start.
func TestHCSRunTimeout(t *testing.T) { //nolint:paralleltest // Not parallel: replaces nativeOperations.
	const limit = 7 * time.Minute
	for _, tc := range []struct {
		name          string
		callHR        uintptr
		waitHR        uint32
		wantWaits     int
		wantErr       bool
		wantUncertain bool
	}{
		{"finished", 0, 0, 1, false, false},
		{"rejected", 0x80370105, 0, 0, true, false},
		{"failed", 0, 0x80370105, 1, true, false},
		{"timed out", 0, hrOperationTimeout, 1, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var waits, closes int
			orig := nativeOperations
			nativeOperations = hcsNative{
				create: func() (uintptr, error) { return 1, nil },
				close:  func(uintptr) { closes++ },
				wait: func(_ uintptr, timeout time.Duration) opWaitResult {
					waits++
					if timeout != limit {
						t.Errorf("wait limit = %v, want %v", timeout, limit)
					}
					return opWaitResult{hr: tc.waitHR}
				},
			}
			t.Cleanup(func() { nativeOperations = orig })
			err := hcsRunTimeout("op", limit, func(uintptr) uintptr { return tc.callHR })
			if (err != nil) != tc.wantErr || isOperationTimeout(err) != tc.wantUncertain {
				t.Fatalf("hcsRunTimeout = %v", err)
			}
			if waits != tc.wantWaits || closes != 1 {
				t.Fatalf("waits = %d, closes = %d", waits, closes)
			}
		})
	}
}

// TestCreateRuntimeStateFile calls the real HCS function, which needs no
// elevated process. The created file is not a complete state on its own.
func TestCreateRuntimeStateFile(t *testing.T) {
	t.Parallel()
	if err := hcsLoadMemoryState(); err != nil {
		t.Skipf("no HCS memory state functions: %v", err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "memory-1.vmrs")
	if err := createRuntimeStateFile(path); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Size() == 0 {
		t.Fatalf("state file = %v, %v", st, err)
	}
	if _, _, err := readSavedState(dir); !errors.Is(err, vmruntime.ErrIncompleteSavedState) {
		t.Fatalf("readSavedState = %v, want vmruntime.ErrIncompleteSavedState", err)
	}
}
