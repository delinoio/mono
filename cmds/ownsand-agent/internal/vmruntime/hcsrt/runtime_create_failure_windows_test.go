// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// createFailureFixture runs createVM with a create stub that returns the
// given system and error, and counts how often the system was terminated.
type createFailureFixture struct {
	*closeFixture
	sys        *system
	terminates atomic.Int32
}

func newCreateFailureFixture(t *testing.T, id string, terminate func(*system) error, err error) *createFailureFixture {
	t.Helper()
	f := &createFailureFixture{closeFixture: newCloseFixture(t, id)}
	f.sys = fakeSystem(func(s *system) error {
		f.terminates.Add(1)
		return terminate(s)
	})
	// The stop of a created system with no handle opens it by this ID.
	f.sys.id = systemID(id)
	f.ops.createSystem = func(string, any) (*system, error) { return f.sys, err }
	return f
}

func (f *createFailureFixture) requireVMFilesKept(t *testing.T) {
	t.Helper()
	f.r.mu.Lock()
	tracked := f.r.vms[f.id]
	f.r.mu.Unlock()
	if tracked == nil {
		t.Fatal("the failed create dropped the VM registration before the stop was confirmed")
	}
	if _, err := os.Stat(filepath.Join(f.dir, diskFile)); err != nil {
		t.Fatalf("the failed create removed the VM disk before the stop was confirmed: %v", err)
	}
}

func (f *createFailureFixture) requireVMGone(t *testing.T) {
	t.Helper()
	f.r.mu.Lock()
	tracked := len(f.r.vms)
	f.r.mu.Unlock()
	if tracked != 0 {
		t.Fatalf("%d VMs remain tracked after a confirmed stop", tracked)
	}
	if _, err := os.Stat(f.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the VM directory remains after a confirmed stop: %v", err)
	}
}

func TestCreateCallbackFailureStopsCreatedSystemAndConfirmedStopCleansUp(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	cbErr := errors.New("register callback failed")
	f := newCreateFailureFixture(t, "cb-confirmed", exitsOnTerminate, cbErr)
	v, err := f.r.createVM(t.Context(), f.spec, f.ops)
	if v != nil || !errors.Is(err, cbErr) {
		t.Fatalf("createVM = %v, %v, want nil and the callback error", v, err)
	}
	if errors.Is(err, errStopUnconfirmed) {
		t.Fatalf("createVM = %v, want no unconfirmed stop for a confirmed stop", err)
	}
	if n := f.terminates.Load(); n != 1 {
		t.Fatalf("the created system was terminated %d times, want 1", n)
	}
	waitForSignal(t, f.sys.closed, "handle closed")
	f.requireVMGone(t)
}

func TestCreateCallbackFailureKeepsRegistrationWhileStopUnconfirmed(t *testing.T) { //nolint:paralleltest // Not parallel: replaces stopSystemTimeout.
	shortStopTimeout(t)
	cbErr := errors.New("register callback failed")
	f := newCreateFailureFixture(t, "cb-unconfirmed", neverExits, cbErr)
	v, err := f.r.createVM(t.Context(), f.spec, f.ops)
	if v != nil {
		t.Fatalf("createVM returned a VM: %v", v)
	}
	// The result keeps the original error and adds the cleanup error.
	if !errors.Is(err, cbErr) || !errors.Is(err, errStopUnconfirmed) {
		t.Fatalf("createVM = %v, want the callback error and errStopUnconfirmed", err)
	}
	if n := f.terminates.Load(); n != 1 {
		t.Fatalf("the created system was terminated %d times, want 1", n)
	}
	f.requireVMFilesKept(t)

	// The retry reopens the system by its ID. An open that fails for another
	// reason keeps the VM, and a system that is gone confirms the stop.
	openErr := &hcsError{op: "HcsOpenComputeSystem", hr: 0x80070005}
	failOpenSystem(t, openErr)
	if err := f.r.Delete(t.Context(), f.id); !errors.Is(err, openErr) {
		t.Fatalf("Delete = %v, want the open error", err)
	}
	f.requireVMFilesKept(t)
	failOpenSystem(t, &hcsError{op: "HcsOpenComputeSystem", hr: hrSystemNotFound})
	if err := f.r.Delete(t.Context(), f.id); err != nil {
		t.Fatalf("retry Delete = %v", err)
	}
	f.requireVMGone(t)
}

// forbidOpenAfterCreate makes opening a compute system by ID fail the test
// once the create stub ran. Before that, createVM sweeps a leftover compute
// system of the sandbox (resetVMDir calls stopOrphan), so the open stub reports
// the system as absent for that sweep, as on a host without a leftover system.
func forbidOpenAfterCreate(t *testing.T, ops *vmCreateOps, msg string) {
	t.Helper()
	var created atomic.Bool
	inner := ops.createSystem
	ops.createSystem = func(id string, doc any) (*system, error) {
		created.Store(true)
		return inner(id, doc)
	}
	openFakeSystem(t, func() (*system, error) {
		if created.Load() {
			t.Error(msg)
		}
		return nil, &hcsError{op: "HcsOpenComputeSystem", hr: hrSystemNotFound}
	})
}

func TestCreateRejectedSynchronouslyUnregistersWithoutStop(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	rejected := &hcsError{op: "HcsCreateComputeSystem", hr: 0x80070005}
	f := newCloseFixture(t, "rejected")
	f.ops.createSystem = func(string, any) (*system, error) { return nil, rejected }
	forbidOpenAfterCreate(t, &f.ops, "a rejected create must not open a compute system")
	v, err := f.r.createVM(t.Context(), f.spec, f.ops)
	if v != nil || !errors.Is(err, rejected) {
		t.Fatalf("createVM = %v, %v, want nil and the rejection", v, err)
	}
	(&createFailureFixture{closeFixture: f}).requireVMGone(t)
}

// newPendingCreateFixture returns a create fixture whose system holds a submitted
// create. result is the outcome that the next wait for the create returns.
func newPendingCreateFixture(t *testing.T, id string, result *atomic.Pointer[error], released *atomic.Int32) (*createFailureFixture, error) {
	t.Helper()
	timeout := &hcsError{op: "HcsCreateComputeSystem", hr: hrOperationTimeout, waited: true}
	f := newCreateFailureFixture(t, id, exitsOnTerminate, timeout)
	f.sys.pending = &pendingCreate{
		waitFn: func(time.Duration) error {
			if p := result.Load(); p != nil {
				return *p
			}
			return timeout
		},
		releaseFn: func() { released.Add(1) },
	}
	return f, timeout
}

func TestCreateTimeoutKeepsTrackingUntilTheCreateFails(t *testing.T) { //nolint:paralleltest // Not parallel: replaces stopSystemTimeout.
	shortStopTimeout(t)
	var (
		result   atomic.Pointer[error]
		released atomic.Int32
	)
	f, timeout := newPendingCreateFixture(t, "pending-failed", &result, &released)
	forbidOpenAfterCreate(t, &f.ops, "a pending create has no handle to reopen")
	v, err := f.r.createVM(t.Context(), f.spec, f.ops)
	if v != nil || !errors.Is(err, timeout) || !errors.Is(err, errStopUnconfirmed) {
		t.Fatalf("createVM = %v, %v, want the timeout and errStopUnconfirmed", v, err)
	}
	f.requireVMFilesKept(t)
	requireOpenSignal(t, f.sys.closed, "handle closed")
	if n := f.terminates.Load(); n != 0 {
		t.Fatalf("a system with a pending create was terminated %d times", n)
	}
	if n := released.Load(); n != 0 {
		t.Fatalf("the operation of a pending create was released %d times", n)
	}
	// A retry while the create has no result keeps everything.
	if err := f.r.Delete(t.Context(), f.id); !errors.Is(err, errStopUnconfirmed) {
		t.Fatalf("Delete = %v, want errStopUnconfirmed", err)
	}
	f.requireVMFilesKept(t)

	// The HCS reports that the create failed: no system exists, so the retry
	// cleans up without a terminate.
	var failure error = &hcsError{op: "HcsCreateComputeSystem", hr: 0x80070005, waited: true}
	result.Store(&failure)
	if err := f.r.Delete(t.Context(), f.id); err != nil {
		t.Fatalf("retry Delete = %v", err)
	}
	f.requireVMGone(t)
	waitForSignal(t, f.sys.closed, "handle closed")
	if n, r := f.terminates.Load(), released.Load(); n != 0 || r != 1 {
		t.Fatalf("terminates = %d, releases = %d, want 0 and 1", n, r)
	}
}

func TestCreateTimeoutStopsTheSystemTheCreateFinallyCreated(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openSystemFunc.
	shortStopTimeout(t)
	var (
		result   atomic.Pointer[error]
		released atomic.Int32
	)
	f, timeout := newPendingCreateFixture(t, "pending-created", &result, &released)
	if _, err := f.r.createVM(t.Context(), f.spec, f.ops); !errors.Is(err, timeout) {
		t.Fatalf("createVM = %v, want the timeout", err)
	}
	f.requireVMFilesKept(t)

	// The create finished without a handle in the system, so the stop opens
	// the system by its ID, terminates it and confirms its exit.
	var created error
	result.Store(&created)
	reopened := fakeSystem(exitsOnTerminate)
	var openedID atomic.Value
	orig := openSystemFunc
	openSystemFunc = func(id string) (*system, error) {
		openedID.Store(id)
		return reopened, nil
	}
	t.Cleanup(func() { openSystemFunc = orig })
	if err := f.r.Delete(t.Context(), f.id); err != nil {
		t.Fatalf("retry Delete = %v", err)
	}
	if got := openedID.Load(); got != systemID(f.id) {
		t.Fatalf("the stop opened %v, want %q", got, systemID(f.id))
	}
	if !reopened.exitConfirmed() {
		t.Fatal("the reopened system was not stopped")
	}
	f.requireVMGone(t)
	if n := released.Load(); n != 1 {
		t.Fatalf("the operation of the create was released %d times, want 1", n)
	}
}

func TestPendingCreateSettleOutcomes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		waitErr     error
		wantCreated bool
		wantErr     bool
		wantRelease int32
	}{
		{"created", nil, true, false, 1},
		{"failed", &hcsError{op: "HcsCreateComputeSystem", hr: 0x80070005, waited: true}, false, false, 1},
		{"wait timeout", &hcsError{op: "HcsCreateComputeSystem", hr: hrOperationTimeout, waited: true}, false, true, 0},
		{"deadline after start", &deadlineAfterStartError{op: "HcsCreateComputeSystem"}, false, true, 0},
		{"call rejected", &hcsError{op: "HcsCreateComputeSystem", hr: 0x80070005}, false, true, 0},
		{"other error", errors.New("wait failed"), false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var released atomic.Int32
			p := &pendingCreate{
				waitFn:    func(time.Duration) error { return tc.waitErr },
				releaseFn: func() { released.Add(1) },
			}
			created, err := p.settle(time.Second)
			if created != tc.wantCreated || (err != nil) != tc.wantErr {
				t.Fatalf("settle = %v, %v, want created %v and error %v", created, err, tc.wantCreated, tc.wantErr)
			}
			if tc.wantErr && !errors.Is(err, tc.waitErr) {
				t.Fatalf("settle error = %v, want %v", err, tc.waitErr)
			}
			if n := released.Load(); n != tc.wantRelease {
				t.Fatalf("releases = %d, want %d", n, tc.wantRelease)
			}
		})
	}
}
