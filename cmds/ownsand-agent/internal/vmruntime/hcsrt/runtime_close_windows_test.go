// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// closeFixture is a runtime whose create runs against fakes, so a test can
// hold the create at a native call and shut the runtime down meanwhile.
type closeFixture struct {
	t    *testing.T
	r    *Runtime
	id   string
	dir  string
	spec vmruntime.Spec
	ops  vmCreateOps
	sys  *system
	// consoleDials counts the dials of the COM1 pipe, which only a console
	// worker makes.
	consoleDials atomic.Int32
}

// newCloseFixture returns a runtime that Close can run on and a create whose
// native calls are fakes. The system of the create exits when it is
// terminated. The caller sets the native hooks that the test holds.
func newCloseFixture(t *testing.T, id string) *closeFixture {
	t.Helper()
	r, dir := newDeleteTestRuntime(t, id)
	r.opts.Kernel = filepath.Join(r.opts.VMsDir, "kernel")
	if err := os.WriteFile(r.opts.Kernel, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Close needs a started refresh; a closed done channel stands for a refresh
	// that ended.
	r.stop = func() {}
	r.done = make(chan struct{})
	close(r.done)
	failOpenSystem(t, &hcsError{op: "HcsOpenComputeSystem", hr: hrSystemNotFound})
	f := &closeFixture{t: t, r: r, id: id, dir: dir, sys: fakeSystem(exitsOnTerminate)}
	registerFakeCallback(t, f.sys)
	r.dialConsole = func() (net.Conn, error) {
		f.consoleDials.Add(1)
		return nil, errors.New("no console in this test")
	}
	f.spec = vmruntime.Spec{
		SandboxID: id,
		GuestOS:   ownsandv1.GuestOs_GUEST_OS_LINUX,
		Dir:       dir,
		Resources: &ownsandv1.Resources{DiskGib: 1},
	}
	f.ops = vmCreateOps{
		copyFile: func(_ context.Context, _, dst string) error {
			return os.WriteFile(dst, []byte("disk"), 0o600)
		},
		makeFixedVHD: func(_ string, size int64, _ bool) (int64, error) { return size, nil },
		grantVM:      func(string, string) error { return nil },
		createSystem: func(string, any) (*system, error) { return f.sys, nil },
		propertiesFn: func(*system) (systemProperties, error) {
			return systemProperties{RuntimeID: "00000000-0000-0000-0000-000000000001"}, nil
		},
		startFn: func(*system) error { return nil },
	}
	return f
}

type createResult struct {
	vm  vmruntime.VM
	err error
}

// create runs createVM in the background.
func (f *closeFixture) create(ctx context.Context) <-chan createResult {
	out := make(chan createResult, 1)
	go func() {
		v, err := f.r.createVM(ctx, f.spec, f.ops)
		out <- createResult{v, err}
	}()
	return out
}

// closeAsync runs Close in the background.
func (f *closeFixture) closeAsync() <-chan error {
	out := make(chan error, 1)
	go func() { out <- f.r.Close() }()
	return out
}

// waitClosing waits until Close fenced new creates, which is the point where
// it cancels and joins the admitted creates.
func (f *closeFixture) waitClosing() {
	f.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.r.mu.Lock()
		closed := f.r.closed
		f.r.mu.Unlock()
		if closed {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatal("Close did not fence new creates")
		}
		time.Sleep(time.Millisecond)
	}
}

// requireBlocked fails the test when ch is ready: the caller still waits for
// the held create.
func requireBlocked[T any](t *testing.T, ch <-chan T, name string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("%s returned while the create was still held", name)
	case <-time.After(100 * time.Millisecond):
	}
}

func receive[T any](t *testing.T, ch <-chan T, name string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not return", name)
		panic("unreachable")
	}
}

// requireNoVM checks that a stopped create left no tracking, no VM directory
// and no open handle.
func (f *closeFixture) requireNoVM() {
	f.t.Helper()
	f.r.mu.Lock()
	tracked := len(f.r.vms)
	f.r.mu.Unlock()
	if tracked != 0 {
		f.t.Fatalf("%d VMs remain tracked", tracked)
	}
	if _, err := os.Stat(f.dir); !errors.Is(err, os.ErrNotExist) {
		f.t.Fatalf("the VM directory remains: %v", err)
	}
	waitForSignal(f.t, f.sys.closed, "handle closed")
}

func TestCloseWaitsForCreateHeldAtCreateSystem(t *testing.T) {
	f := newCloseFixture(t, "close-held-create")
	entered, release := make(chan struct{}), make(chan struct{})
	f.ops.createSystem = func(string, any) (*system, error) {
		close(entered)
		<-release
		return f.sys, nil
	}
	created := f.create(t.Context())
	waitForSignal(t, entered, "createSystem")
	closed := f.closeAsync()
	f.waitClosing()
	requireBlocked(t, closed, "Close")
	close(release)
	if res := receive(t, created, "createVM"); res.vm != nil || !errors.Is(res.err, context.Canceled) {
		t.Fatalf("createVM = %v, %v, want nil, context.Canceled", res.vm, res.err)
	}
	if err := receive(t, closed, "Close"); err != nil {
		t.Fatalf("Close = %v", err)
	}
	f.requireNoVM()
	if n := f.consoleDials.Load(); n != 0 {
		t.Fatalf("%d console dials for a create that never started", n)
	}
}

func TestCloseWaitsForCreateHeldAtNativeStart(t *testing.T) {
	f := newCloseFixture(t, "close-held-start")
	entered, release := make(chan struct{}), make(chan struct{})
	f.ops.startFn = func(*system) error {
		close(entered)
		<-release
		return nil
	}
	created := f.create(t.Context())
	waitForSignal(t, entered, "native start")
	closed := f.closeAsync()
	f.waitClosing()
	requireBlocked(t, closed, "Close")
	// The native start succeeds after Close canceled the create.
	close(release)
	if res := receive(t, created, "createVM"); res.vm != nil || !errors.Is(res.err, context.Canceled) {
		t.Fatalf("createVM = %v, %v, want nil, context.Canceled", res.vm, res.err)
	}
	if err := receive(t, closed, "Close"); err != nil {
		t.Fatalf("Close = %v", err)
	}
	f.requireNoVM()
	if n := f.consoleDials.Load(); n != 0 {
		t.Fatalf("a late console worker dialed the console %d times", n)
	}
}

func TestCreateAfterCloseIsRejected(t *testing.T) {
	f := newCloseFixture(t, "create-after-close")
	var systems atomic.Int32
	f.ops.createSystem = func(string, any) (*system, error) {
		systems.Add(1)
		return f.sys, nil
	}
	if err := f.r.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	if v, err := f.r.createVM(t.Context(), f.spec, f.ops); v != nil || !errors.Is(err, errRuntimeClosed) {
		t.Fatalf("createVM after Close = %v, %v, want nil, errRuntimeClosed", v, err)
	}
	if n := systems.Load(); n != 0 {
		t.Fatalf("a create after Close made %d compute systems", n)
	}
	if err := f.r.Close(); err != nil {
		t.Fatalf("second Close = %v", err)
	}
}

func TestDeleteWaitsForCreateHeldAtCreateSystem(t *testing.T) {
	f := newCloseFixture(t, "delete-held-create")
	entered, release := make(chan struct{}), make(chan struct{})
	f.ops.createSystem = func(string, any) (*system, error) {
		close(entered)
		<-release
		return f.sys, nil
	}
	created := f.create(t.Context())
	waitForSignal(t, entered, "createSystem")
	deleted := make(chan error, 1)
	go func() { deleted <- f.r.Delete(t.Context(), f.id) }()
	requireBlocked(t, deleted, "Delete")
	close(release)
	if res := receive(t, created, "createVM"); res.vm != nil || !errors.Is(res.err, context.Canceled) {
		t.Fatalf("createVM = %v, %v, want nil, context.Canceled", res.vm, res.err)
	}
	if err := receive(t, deleted, "Delete"); err != nil {
		t.Fatalf("Delete = %v", err)
	}
	f.requireNoVM()
	// Delete does not fence the runtime: the next create is admitted.
	f.r.mu.Lock()
	closed := f.r.closed
	f.r.mu.Unlock()
	if closed {
		t.Fatal("Delete fenced new creates")
	}
}

func TestCloseKeepsVMWhenStopUnconfirmedAndRetrySucceeds(t *testing.T) {
	shortStopTimeout(t)
	f := newCloseFixture(t, "close-unconfirmed")
	f.sys = fakeSystem(neverExits)
	registerFakeCallback(t, f.sys)
	// The sweep of Close reopens the system by ID, and the reopened system
	// does not confirm its exit either.
	openFakeSystem(t, func() (*system, error) { return fakeSystem(neverExits), nil })
	entered, release := make(chan struct{}), make(chan struct{})
	f.ops.createSystem = func(string, any) (*system, error) {
		close(entered)
		<-release
		return f.sys, nil
	}
	created := f.create(t.Context())
	waitForSignal(t, entered, "createSystem")
	closed := f.closeAsync()
	f.waitClosing()
	close(release)
	if res := receive(t, created, "createVM"); res.vm != nil || !errors.Is(res.err, context.Canceled) {
		t.Fatalf("createVM = %v, %v, want nil, context.Canceled", res.vm, res.err)
	}
	if err := receive(t, closed, "Close"); !errors.Is(err, errStopUnconfirmed) {
		t.Fatalf("Close = %v, want errStopUnconfirmed", err)
	}
	// The failed stop closed the handle but keeps the tracking and the files
	// that a retry needs.
	waitForSignal(t, f.sys.closed, "handle closed")
	f.r.mu.Lock()
	v := f.r.vms[f.id]
	f.r.mu.Unlock()
	if v == nil {
		t.Fatal("Close dropped the registration of a VM with an unconfirmed stop")
	}
	if _, err := os.Stat(filepath.Join(f.dir, diskFile)); err != nil {
		t.Fatalf("Close removed the VM disk although the stop is unconfirmed: %v", err)
	}
	requireOpenSignal(t, v.Exited(), "VM exit")
	// The retry reopens the system by ID and confirms its exit.
	reopened := fakeSystem(exitsOnTerminate)
	registerFakeCallback(t, reopened)
	openFakeSystem(t, func() (*system, error) { return reopened, nil })
	if err := f.r.Close(); err != nil {
		t.Fatalf("retry Close = %v", err)
	}
	waitForSignal(t, v.Exited(), "VM exit")
	if _, err := os.Stat(f.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the VM directory remains after the retry: %v", err)
	}
	f.r.mu.Lock()
	tracked := len(f.r.vms)
	f.r.mu.Unlock()
	if tracked != 0 {
		t.Fatalf("%d VMs remain tracked after the retry", tracked)
	}
}

func TestStartConsoleSkipsStoppingVM(t *testing.T) {
	f := newCloseFixture(t, "console-stopping")
	v := &vm{id: f.id, dir: f.dir, exited: make(chan struct{}), stopping: make(chan struct{})}
	close(v.stopping)
	if f.r.startConsole(v) {
		t.Fatal("startConsole launched a worker for a stopping VM")
	}
	if v.consoleDone != nil {
		t.Fatal("startConsole published a consoleDone channel without a worker")
	}
	if n := f.consoleDials.Load(); n != 0 {
		t.Fatalf("%d console dials without a worker", n)
	}
}

func TestStartConsolePublishedWorkerEndsWithStop(t *testing.T) {
	f := newCloseFixture(t, "console-running")
	v := &vm{id: f.id, dir: f.dir, exited: make(chan struct{}), stopping: make(chan struct{})}
	if !f.r.startConsole(v) {
		t.Fatal("startConsole did not launch a worker for a running VM")
	}
	v.mu.Lock()
	done := v.consoleDone
	v.mu.Unlock()
	if done == nil {
		t.Fatal("startConsole did not publish consoleDone")
	}
	// stopVM reads consoleDone under v.mu and waits for it after the stop.
	if err := f.r.stopVM(v); err != nil {
		t.Fatalf("stopVM = %v", err)
	}
	waitForSignal(t, done, "console worker")
}
