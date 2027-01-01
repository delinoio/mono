// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// publicationFixture drives the production startProcess for one registered
// VM. The injected launchProcess starts a local stand-in child (the test
// binary linked as firecracker, see helperBinary) and holds the launch at a
// barrier on both sides: arrived closes when startProcess reached the launch,
// and the launch starts its child only after release closed. startProcess
// then publishes v.cmd, v.launch and v.exited itself, so the race detector
// sees the production writer and not a test-side assignment.
type publicationFixture struct {
	t *testing.T
	r *Runtime
	v *vm

	arrived chan struct{}
	release chan struct{}
	// launched carries the child once the launch started it; the send
	// happens-before every read of the child in the test.
	launched chan *exec.Cmd
	// done carries the result of startProcess.
	done chan error
	// launch starts the stand-in child. A test replaces it to make the start
	// fail.
	launch func(context.Context, *exec.Cmd) error
	// cancel ends the API readiness wait that follows the publication.
	cancel context.CancelFunc
}

func newPublicationFixture(t *testing.T) *publicationFixture {
	t.Helper()
	requireOrphanCleanupPrerequisites(t)
	vms := t.TempDir()
	r, err := newTestRuntime(Options{Binary: helperBinary(t), VMsDir: vms, Logger: quiet()}, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	r.stopTimeout = barrierWait
	dir := filepath.Join(vms, "racing")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dirFile, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := dirFile.Close(); err != nil {
			t.Errorf("close VM directory: %v", err)
		}
	})
	// Create registers the VM before it starts the process. The fixture
	// leaves v.cmd, v.launch and v.exited unpublished for startProcess.
	v := &vm{id: "racing", dir: dir, dirFile: dirFile, network: ownsandv1.NetworkMode_NETWORK_MODE_NONE}
	r.mu.Lock()
	r.vms[v.id] = v
	r.mu.Unlock()

	f := &publicationFixture{
		t: t, r: r, v: v,
		arrived:  make(chan struct{}),
		release:  make(chan struct{}),
		launched: make(chan *exec.Cmd, 1),
		done:     make(chan error, 1),
		launch:   r.launchProcess,
	}
	r.launchProcess = func(ctx context.Context, cmd *exec.Cmd) error {
		close(f.arrived)
		select {
		case <-f.release:
		case <-ctx.Done():
			return ctx.Err()
		}
		// The environment of the child only, so that the test can stay
		// parallel (t.Setenv cannot).
		cmd.Env = append(os.Environ(), helperEnv+"=1")
		if err := f.launch(ctx, cmd); err != nil {
			return err
		}
		f.launched <- cmd
		return nil
	}
	// A child that is still unpublished or unreaped must not outlive the
	// test, whatever assertion failed. stop signals the process group that
	// the published launch tracks and waits for the completion.
	t.Cleanup(func() {
		if f.cancel != nil {
			f.cancel()
		}
		if err := r.stop(v); err != nil {
			t.Errorf("stop fixture child: %v", err)
		}
	})
	return f
}

// start runs startProcess in the background. The stand-in serves no API
// socket, so startProcess keeps waiting for it after the publication until
// the child exits or the context ends; barrierWait only bounds a hung wait.
func (f *publicationFixture) start() {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), barrierWait)
	f.cancel = cancel
	go func() { f.done <- f.r.startProcess(ctx, f.v) }()
}

// waitLaunched returns the child that the released launch started. A start
// that fails never sends on launched, so it also observes done and returns the
// startup error. t.Context cannot end this wait: it is canceled only after the
// test body returned.
func (f *publicationFixture) waitLaunched() (*exec.Cmd, error) {
	select {
	case cmd := <-f.launched:
		return cmd, nil
	case err := <-f.done:
		// startProcess can return after a successful launch before the test
		// reads launched. Keep its result for stopChild in that case.
		select {
		case cmd := <-f.launched:
			f.done <- err
			return cmd, nil
		default:
		}
		return nil, fmt.Errorf("startProcess returned without a started child: %w", err)
	case <-time.After(barrierWait):
		return nil, errors.New("launch did not start the child in time")
	}
}

// stopChild kills the child and reaps it through the completion that
// startProcess published, then checks the result of startProcess.
func (f *publicationFixture) stopChild(cmd *exec.Cmd) {
	f.t.Helper()
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		f.t.Fatalf("kill fixture child: %v", err)
	}
	recvOrFatal(f.t, f.v.Exited(), "the fixture child exit")
	select {
	case err := <-f.done:
		// The stand-in is killed before it serves the API socket, so the
		// readiness wait must fail, whatever its cause.
		if err == nil {
			f.t.Error("startProcess succeeded without an API socket")
		}
	case <-f.t.Context().Done():
		f.t.Fatal("startProcess did not return after the child exit")
	}
}

func (f *publicationFixture) running() []string {
	f.t.Helper()
	ids, err := f.r.Running(f.t.Context())
	if err != nil {
		f.t.Fatalf("Running: %v", err)
	}
	return ids
}

// awaitPublished returns once startProcess published the launch, which
// Running reports through the exit channel that startProcess installed.
func (f *publicationFixture) awaitPublished() {
	f.t.Helper()
	deadline := f.t.Context()
	for f.v.Exited() == nil {
		select {
		case <-deadline.Done():
			f.t.Fatal("startProcess never published the launch")
		default:
		}
		runtime.Gosched()
	}
}

// A stand-in that cannot start ends the publication fixture with the startup
// error, not with a wait for a child that never exists.
func TestPublicationFixtureReportsLaunchFailure(t *testing.T) {
	t.Parallel()
	f := newPublicationFixture(t)
	f.launch = func(context.Context, *exec.Cmd) error { return os.ErrPermission }
	f.start()
	recvOrFatal(t, f.arrived, "the launch request")
	close(f.release)
	if cmd, err := f.waitLaunched(); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("waitLaunched = %v, %v; want the launch error", cmd, err)
	}
}

// TestRunningExcludesVMBeforeLaunchPublication covers the window in which
// Create has registered a VM but startProcess has not published its process:
// the VM has no confirmed live process, so Running must not report it, and
// must report it once startProcess published the launch and not after the
// process exited.
func TestRunningExcludesVMBeforeLaunchPublication(t *testing.T) {
	t.Parallel()
	f := newPublicationFixture(t)
	f.start()
	recvOrFatal(t, f.arrived, "the launch request")

	// The launch is held, so nothing is published yet.
	if ids := f.running(); len(ids) != 0 {
		t.Fatalf("Running before launch publication = %v; want no sandboxes", ids)
	}
	if got := f.v.Exited(); got != nil {
		t.Fatalf("Exited before launch publication = %v, want nil", got)
	}
	if f.v.hasExited() {
		t.Fatal("hasExited before launch publication")
	}

	close(f.release)
	cmd, err := f.waitLaunched()
	if err != nil {
		t.Fatal(err)
	}
	f.awaitPublished()
	exited := f.v.Exited()
	select {
	case <-exited:
		t.Fatal("exit channel closed while the child runs")
	default:
	}
	if ids := f.running(); !slices.Equal(ids, []string{"racing"}) {
		t.Fatalf("Running after launch publication = %v; want [racing]", ids)
	}

	f.stopChild(cmd)
	select {
	case <-exited:
	default:
		t.Fatal("exit channel still open after the child exit")
	}
	if ids := f.running(); len(ids) != 0 {
		t.Fatalf("Running after exit = %v; want no sandboxes", ids)
	}
}

// TestRunningRacesLaunchPublication overlaps readers of the VM with the
// publication that the production startProcess performs, under the race
// detector. The readers run before, during and after the publication, so a
// startProcess that stopped locking the VM while it assigns v.cmd, v.launch
// and v.exited reports a data race against a real reader.
func TestRunningRacesLaunchPublication(t *testing.T) {
	t.Parallel()
	f := newPublicationFixture(t)
	v := f.v

	stop := make(chan struct{})
	var spinning atomic.Int32
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for first := true; ; first = false {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := f.r.Running(t.Context()); err != nil {
					t.Errorf("Running: %v", err)
				}
				_ = v.hasExited()
				_ = checkGuestExit(v.Exited())
				if first {
					spinning.Add(1)
				}
			}
		})
	}
	// Stop the readers on every exit path so that none outlives the test.
	var stopOnce sync.Once
	stopReaders := func() {
		stopOnce.Do(func() { close(stop) })
		wg.Wait()
	}
	t.Cleanup(stopReaders)

	f.start()
	recvOrFatal(t, f.arrived, "the launch request")
	// Release the launch only after every reader ran, so that the readers
	// overlap the production publication that follows the launch.
	for spinning.Load() < 4 {
		select {
		case <-t.Context().Done():
			t.Fatal("readers did not start")
		default:
		}
		runtime.Gosched()
	}
	close(f.release)
	cmd, err := f.waitLaunched()
	if err != nil {
		t.Fatal(err)
	}
	f.awaitPublished()

	if ids := f.running(); !slices.Equal(ids, []string{"racing"}) {
		t.Fatalf("Running after publication = %v; want [racing]", ids)
	}
	if v.hasExited() {
		t.Fatal("hasExited while the child runs")
	}

	// Join the readers before killing the child so reaping cannot interrupt
	// their launch-record verification.
	stopReaders()
	f.stopChild(cmd)
	if !v.hasExited() {
		t.Fatal("hasExited false after the child exit")
	}
	if ids := f.running(); len(ids) != 0 {
		t.Fatalf("Running after exit = %v; want no sandboxes", ids)
	}
}
