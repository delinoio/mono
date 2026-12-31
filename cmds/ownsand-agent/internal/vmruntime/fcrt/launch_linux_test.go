// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/launcher"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestPrivilegedFirecrackerJail(t *testing.T) {
	t.Parallel()
	if os.Args[0] == "/firecracker" {
		if flag, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0); err != nil || flag != 1 {
			t.Fatalf("no_new_privs = %d, %v", flag, err)
		}
		groups, err := os.Getgroups()
		if err != nil || len(groups) != 0 || os.Getuid() != firstJailID || os.Getgid() != firstJailID || len(os.Environ()) != 0 {
			t.Fatalf("unexpected child identity or environment: %d:%d, %v, %v", os.Getuid(), os.Getgid(), groups, err)
		}
		for _, path := range []string{"/proc", "/dev/net/tun", "../launch.json"} {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected path %s: %v", path, err)
			}
		}
		if err := os.WriteFile("/outside-run", nil, 0o600); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("jail root write: %v", err)
		}
		for _, path := range []string{diskFile, "run/probe"} {
			if err := os.WriteFile(path, []byte("jailed"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	if os.Getenv("OWNSAND_FC_TEST_JAIL") != "1" {
		t.Skip("set OWNSAND_FC_TEST_JAIL=1 and CGO_ENABLED=0 on a privileged Linux host")
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	instance, err := New(Options{Binary: binary})
	if err != nil {
		t.Fatal(err)
	}
	if instance.jailErr != nil {
		t.Fatalf("expected a privileged runtime: %v", instance.jailErr)
	}
	machine := &vm{id: "probe", dir: t.TempDir(), network: ownsandv1.NetworkMode_NETWORK_MODE_NONE}
	if err := instance.register(machine); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{diskFile, "launch.json"} {
		if err := os.WriteFile(filepath.Join(machine.dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := machine.prepareJail(t.Context(), binary); err != nil {
		t.Fatal(err)
	}
	cmd := machine.jailCommand()
	cmd.Args = []string{cmd.Path, "-test.run=^TestPrivilegedFirecrackerJail$"}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := launcher.StartContext(t.Context(), cmd); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("jailed child: %v: %s", err, output.String())
	}
	if data, err := os.ReadFile(filepath.Join(machine.dir, diskFile)); err != nil || string(data) != "jailed" {
		t.Fatalf("disk: %q, %v", data, err)
	}
}

func TestJailLaunchIsolation(t *testing.T) {
	t.Parallel()
	instance := bareRuntime(Options{})
	instance.testCommand = nil
	first := &vm{id: "one", dir: t.TempDir(), network: ownsandv1.NetworkMode_NETWORK_MODE_NONE}
	second := &vm{id: "two", dir: t.TempDir(), network: ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND}
	for _, machine := range []*vm{first, second} {
		instance.nextJailID = 0
		if err := instance.register(machine); err != nil {
			t.Fatal(err)
		}
		cmd := machine.jailCommand()
		attr := cmd.SysProcAttr
		if cmd.Dir != "/" || attr.Chroot != filepath.Join(machine.dir, jailDir) || !attr.Setpgid || cmd.Env == nil || len(cmd.Env) != 0 {
			t.Fatalf("unsafe launch: dir=%s, attributes=%+v, env entries=%d", cmd.Dir, attr, len(cmd.Env))
		}
		if !slices.Equal(cmd.Args, []string{"/firecracker", "--api-sock", "run/api.sock", "--id", idPrefix + machine.id}) {
			t.Fatalf("arguments: %q", cmd.Args)
		}
		cred := attr.Credential
		if cred == nil || cred.Uid == 0 || cred.Uid != uint32(machine.uid) || cred.Gid != cred.Uid || cred.NoSetGroups || len(cred.Groups) != 0 {
			t.Fatalf("credentials: %+v", cred)
		}
		flags := uintptr(unix.CLONE_NEWNS | unix.CLONE_NEWIPC | unix.CLONE_NEWUTS)
		if machine == first {
			flags |= unix.CLONE_NEWNET
		}
		if attr.Cloneflags != flags {
			t.Fatalf("namespace flags: %x, want %x", attr.Cloneflags, flags)
		}
	}
	if first.uid == second.uid {
		t.Fatal("concurrent VMs share credentials")
	}
}

func TestJailSetupFailureNeverStartsDirectly(t *testing.T) {
	t.Parallel()
	instance := bareRuntime(Options{Binary: "unresolved"})
	instance.testCommand = nil
	instance.launchProcess = func(context.Context, *exec.Cmd) error {
		t.Fatal("launched despite jail failure")
		return nil
	}
	machine := &vm{id: "failed", dir: t.TempDir()}
	if err := instance.register(machine); err != nil {
		t.Fatal(err)
	}
	if err := instance.startProcess(t.Context(), machine); err == nil || !strings.Contains(err.Error(), "prepare Firecracker jail") {
		t.Fatalf("start error: %v", err)
	}
	instance.jailErr = errors.New("missing privileges")
	if err := instance.register(&vm{id: "blocked"}); !errors.Is(err, instance.jailErr) {
		t.Fatalf("registration: %v", err)
	}
}

func TestJailSocketRejectsSymlink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	socket := filepath.Join(dir, apiSocket)
	if err := os.Symlink("/nonexistent", socket); err != nil {
		t.Fatal(err)
	}
	if conn, err := dialSocket(t.Context(), socket); err == nil {
		conn.Close()
		t.Fatal("accepted link")
	} else if !strings.Contains(err.Error(), "not a socket") {
		t.Fatalf("did not reject the link itself: %v", err)
	}
}

// barrierWait bounds every wait of a fake-driven ordering test.
const barrierWait = 5 * time.Second

// settle is how long a test waits before it asserts that something did NOT
// happen.
const settle = 100 * time.Millisecond

// fakeChild is one tracked launch with fake observation, reaping and
// finalization. The test controls each step through a channel.
type fakeChild struct {
	v *vm
	l *launch
	// observeResults feeds the observer: each receive of the fake returns
	// the next value, and a nil value reports the (non-reaping) exit.
	observeResults chan error
	// waitCalled closes when the destructive wait starts.
	waitCalled chan struct{}
	waits      atomic.Int32
	// finishRelease unblocks the output/log finalization.
	finishRelease chan struct{}
	finishes      atomic.Int32
}

// fakeLaunch registers a tracked VM whose launch runs with fakes, and starts
// its reaper.
func (f *fixture) fakeLaunch(id string, pid int) *fakeChild {
	f.t.Helper()
	v, exited := f.trackedVM(id, pid)
	c := &fakeChild{
		v: v, observeResults: make(chan error), waitCalled: make(chan struct{}),
		finishRelease: make(chan struct{}),
	}
	c.l = &launch{
		pid: pid, exited: exited,
		observe: func(int) error { return <-c.observeResults },
		wait: func() {
			c.waits.Add(1)
			close(c.waitCalled)
		},
		finish: func() {
			<-c.finishRelease
			c.finishes.Add(1)
		},
	}
	v.launch = c.l
	f.r.observeRetry = time.Millisecond
	go c.l.supervise(f.r.logger, id, f.r.observeRetry)
	// Never leave the reaper blocked after the test.
	f.t.Cleanup(c.release)
	return c
}

// release lets the launch run to its completion from any state: it reports
// the exit to a reaper that still observes and unblocks the finalization.
func (c *fakeChild) release() {
	if closed(c.l.exited) {
		return
	}
	go func() {
		for {
			select {
			case c.observeResults <- nil:
			case <-c.l.exited:
				return
			case <-time.After(barrierWait):
				return
			}
		}
	}()
	c.finish()
}

// exit delivers the observation of the child's exit.
func (c *fakeChild) exit(t *testing.T) {
	t.Helper()
	select {
	case c.observeResults <- nil:
	case <-time.After(barrierWait):
		t.Fatal("the reaper did not take the exit observation")
	}
}

func (c *fakeChild) finish() {
	select {
	case <-c.finishRelease:
	default:
		close(c.finishRelease)
	}
}

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func recvOrFatal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(barrierWait):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// errFixtureDeadline marks a call that outlived the fixture's own deadline.
var errFixtureDeadline = errors.New("fixture deadline passed")

// callBounded runs a call that must return while the fixture still holds a
// launch. Its limit does not depend on the stop timeout under test: when the
// limit passes, release lets the launch end so that the call can return.
func callBounded(limit time.Duration, release func(), call func() error) error {
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
	}
	release()
	select {
	case err := <-done:
		return fmt.Errorf("%w: the call returned only after the release, with error %v", errFixtureDeadline, err)
	case <-time.After(barrierWait):
		return fmt.Errorf("%w: the call did not return after the release", errFixtureDeadline)
	}
}

// whileHeld returns the result of a call that must give up while the launch
// of c stays unfinished.
func (c *fakeChild) whileHeld(t *testing.T, call func() error) error {
	t.Helper()
	err := callBounded(barrierWait, c.release, call)
	if errors.Is(err, errFixtureDeadline) {
		t.Fatal(err)
	}
	return err
}

// Scenario 1: stop is inside its group-signal callback when the exit is
// observed. The destructive wait must not run until the callback returned.
func TestStopSignalFinishesBeforeTheReaperReaps(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	// The fixture's short stop timeout starts when the signal callback
	// returns; this test controls the finalization timing, so a delay
	// between the destructive wait and the release must not fail stop.
	f.r.stopTimeout = barrierWait
	// Cleanups run last-in-first-out. The join is registered before
	// fakeLaunch so that it runs after the fake launch cleanup, which
	// finishes the finalization and the reaper; the signal release is
	// registered after fakeLaunch so that it runs first.
	var stopDone chan struct{}
	t.Cleanup(func() {
		if stopDone == nil {
			return
		}
		select {
		case <-stopDone:
		case <-time.After(barrierWait):
			t.Error("the stop goroutine did not return during cleanup")
		}
	})
	c := f.fakeLaunch("sb1", 321)
	inSignal := make(chan struct{})
	releaseSignal := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseSignal) }) }
	// An early exit of the test must still let the signal callback return.
	t.Cleanup(release)
	var signalled atomic.Int32
	f.r.signalGroup = func(pid int) error {
		signalled.Add(1)
		close(inSignal)
		<-releaseSignal
		if c.waits.Load() != 0 {
			t.Error("the child was reaped while the group signal was in flight")
		}
		return nil
	}
	stopErr := make(chan error, 1)
	stopDone = make(chan struct{})
	go func() {
		defer close(stopDone)
		stopErr <- f.r.stop(c.v)
	}()
	recvOrFatal(t, inSignal, "the signal callback")
	c.exit(t)
	select {
	case <-c.waitCalled:
		t.Fatal("the destructive wait ran inside the signal callback")
	case <-time.After(settle):
	}
	release()
	recvOrFatal(t, c.waitCalled, "the destructive wait")
	if closed(c.l.exited) {
		t.Fatal("completion published before the finalization")
	}
	c.finish()
	if err := <-stopErr; err != nil {
		t.Fatalf("stop: %v", err)
	}
	recvOrFatal(t, c.l.exited, "the completion")
	if c.waits.Load() != 1 || c.finishes.Load() != 1 || signalled.Load() != 1 {
		t.Fatalf("waits %d, finishes %d, signals %d; want 1 each", c.waits.Load(), c.finishes.Load(), signalled.Load())
	}
}

// Scenarios 2 and 3: the reaper committed to reap and released the child,
// but the finalization keeps exited open. stop must not signal, must time
// out with its retry state retained, and a retry after the finalization
// succeeds without a signal. The released identity never reaches the
// callback; a later launch has its own gate and stays stoppable.
func TestStopAfterReapingCommitDoesNotSignal(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const firstStopTimeout = 150 * time.Millisecond
	f.r.stopTimeout = firstStopTimeout
	const firstPID, otherPID = 321, 654
	c := f.fakeLaunch("sb1", firstPID)
	other := f.fakeLaunch("sb2", otherPID)
	var firstSignalled atomic.Bool
	otherSignalled := make(chan struct{})
	f.r.signalGroup = func(pid int) error {
		switch pid {
		case firstPID:
			firstSignalled.Store(true)
		case otherPID:
			close(otherSignalled)
		}
		return nil
	}
	c.exit(t)
	recvOrFatal(t, c.waitCalled, "the destructive wait")
	err := c.whileHeld(t, func() error { return f.r.stop(c.v) })
	if err == nil || !strings.Contains(err.Error(), "did not stop") {
		t.Fatalf("stop while the finalization is pending: %v", err)
	}
	if closed(c.l.exited) {
		t.Fatal("completion published before the finalization")
	}
	if firstSignalled.Load() {
		t.Fatal("signalled a child whose reaping began")
	}
	if c.v.cmd == nil {
		t.Fatal("process reference dropped while the stop failed")
	}
	// Give the second stop its own budget after the first stop returns.
	f.r.stopTimeout = barrierWait
	otherDone := make(chan error, 1)
	go func() { otherDone <- f.r.stop(other.v) }()
	recvOrFatal(t, otherSignalled, "the other launch's signal")
	other.exit(t)
	recvOrFatal(t, other.waitCalled, "the other launch's destructive wait")
	// Keep finalization pending past the first stop's deadline.
	select {
	case err := <-otherDone:
		t.Fatalf("stop of the other launch returned before finalization: %v", err)
	case <-time.After(2 * firstStopTimeout):
	}
	other.finish()
	select {
	case err := <-otherDone:
		if err != nil {
			t.Fatalf("stop of the other launch: %v", err)
		}
	case <-time.After(barrierWait):
		t.Fatal("timed out waiting for the other launch's stop")
	}
	if closed(c.l.exited) {
		t.Fatal("first launch completed before its finalization was released")
	}
	c.finish()
	recvOrFatal(t, c.l.exited, "the completion")
	if err := f.r.stop(c.v); err != nil {
		t.Fatalf("retry after the finalization: %v", err)
	}
	if firstSignalled.Load() {
		t.Fatal("signalled the first launch after reaping began")
	}
	if c.v.cmd != nil {
		t.Fatal("stopped child still referenced")
	}
	if c.waits.Load() != 1 || c.finishes.Load() != 1 {
		t.Fatalf("waits %d, finishes %d; want 1 each", c.waits.Load(), c.finishes.Load())
	}
}

// Scenario 4: a live child (and its same-group descendants) is stopped with
// the group callback; a leader that does not end keeps the registration,
// the directory handle and the retry state; after the exit, a retry cleans
// up without another signal.
func TestDeleteTrackedLaunchKeepsStateUntilExit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.r.stopTimeout = 100 * time.Millisecond
	c := f.fakeLaunch("sb1", 321)
	var mu sync.Mutex
	var groups []int
	f.r.signalGroup = func(pid int) error {
		mu.Lock()
		groups = append(groups, pid)
		mu.Unlock()
		return nil // delivered, but the leader does not end
	}
	err := c.whileHeld(t, func() error { return f.r.Delete(context.Background(), "sb1") })
	if err == nil || !strings.Contains(err.Error(), "did not stop") {
		t.Fatalf("Delete of an immortal leader: %v", err)
	}
	if _, lerr := f.r.lookup("sb1"); lerr != nil {
		t.Fatal("registration dropped while the leader lives")
	}
	if _, serr := c.v.dirFile.Stat(); serr != nil || !f.exists(c.v.dir) {
		t.Fatal("VM directory or its handle gone while the leader lives")
	}
	c.exit(t)
	c.finish()
	recvOrFatal(t, c.l.exited, "the completion")
	if err := f.r.Delete(context.Background(), "sb1"); err != nil {
		t.Fatalf("Delete after the exit: %v", err)
	}
	if f.exists(c.v.dir) {
		t.Fatal("VM directory kept")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(groups) != 1 || groups[0] != 321 {
		t.Fatalf("group signals %v, want one for the leader's group", groups)
	}
}

// Scenario 5: an interrupted observation is retried and keeps the signal
// path open; another failure disables group signals, is logged, publishes
// no completion and never reaps; the recovered observation reaps once.
func TestObservationErrorsNeitherExitNorReap(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.r.stopTimeout = 100 * time.Millisecond
	c := f.fakeLaunch("sb1", 321)
	var signalled atomic.Int32
	send := func(int) error { signalled.Add(1); return nil }
	push := func(err error) {
		t.Helper()
		select {
		case c.observeResults <- err:
		case <-time.After(barrierWait):
			t.Fatal("the reaper did not take the observation result")
		}
	}
	push(syscall.EINTR)
	push(syscall.EINTR)
	// The reaper is back in its observation: the child is still owned.
	if state, _ := c.l.signal(send); state != signalAllowed {
		t.Fatalf("state %q after interrupted observations", state)
	}
	push(syscall.EINVAL)
	deadline := time.Now().Add(barrierWait)
	for {
		c.l.mu.Lock()
		uncertain := c.l.uncertain
		c.l.mu.Unlock()
		if uncertain {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a failed observation did not disable group signals")
		}
		time.Sleep(time.Millisecond)
	}
	push(syscall.ECHILD)
	f.r.signalGroup = func(int) error { t.Error("signalled with uncertain ownership"); return nil }
	if err := c.whileHeld(t, func() error { return f.r.stop(c.v) }); err == nil {
		t.Fatal("stop succeeded without an observed exit")
	}
	if closed(c.l.exited) || c.waits.Load() != 0 {
		t.Fatal("an observation error looked like an exit")
	}
	if out := f.logs.String(); !strings.Contains(out, `"sandbox_id":"sb1"`) || !strings.Contains(out, "observe firecracker exit failed") {
		t.Fatalf("no structured diagnostic for the observation failure: %s", out)
	}
	if signalled.Load() != 1 {
		t.Fatalf("%d signals, want the one before the failure", signalled.Load())
	}
	c.exit(t)
	c.finish()
	recvOrFatal(t, c.l.exited, "the completion")
	if c.waits.Load() != 1 || c.finishes.Load() != 1 {
		t.Fatalf("waits %d, finishes %d; want 1 each", c.waits.Load(), c.finishes.Load())
	}
	if err := f.r.stop(c.v); err != nil {
		t.Fatalf("stop after the recovery: %v", err)
	}
}

// Against real children: stop races the exit of the child. A group signal
// must never begin after the reaping transition, and every stop ends with
// the child gone and the completion published.
func TestStopRacesRealChildExit(t *testing.T) {
	bin := helperBinary(t)
	t.Setenv(helperEnv, "1")
	for range 20 {
		t.Run("launch", func(t *testing.T) {
			vms := t.TempDir()
			r, err := newTestRuntime(Options{Binary: bin, VMsDir: vms, Logger: quiet()}, func() error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			r.stopTimeout = barrierWait
			dir := filepath.Join(vms, "sb1")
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
			v := &vm{id: "sb1", dir: dir, dirFile: dirFile, network: ownsandv1.NetworkMode_NETWORK_MODE_NONE}
			t.Cleanup(func() {
				if v.cmd != nil {
					if err := v.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
						t.Errorf("kill fixture child during cleanup: %v", err)
					}
				}
				if v.launch != nil {
					recvOrFatal(t, v.launch.exited, "fixture child cleanup")
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), barrierWait)
			defer cancel()
			launchProcess := r.launchProcess
			r.launchProcess = func(ctx context.Context, cmd *exec.Cmd) error {
				// Pass the former 30 ms deadline before starting the child.
				time.Sleep(50 * time.Millisecond)
				if err := launchProcess(ctx, cmd); err != nil {
					return err
				}
				// The child has started and serves no API socket.
				cancel()
				return nil
			}
			err = r.startProcess(ctx, v)
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "fcrt: API socket not ready:") {
				t.Fatalf("startProcess error = %v, want API readiness cancellation", err)
			}
			if v.cmd == nil {
				t.Fatal("no child started")
			}
			l := v.launch
			realSignal := r.signalGroup
			r.signalGroup = func(pid int) error {
				// The callback runs under the launch gate.
				if l.reaping {
					t.Error("a group signal began after the reaping transition")
				}
				return realSignal(pid)
			}
			proc := v.cmd.Process // stop clears v.cmd
			forced := make(chan struct{})
			go func() {
				defer close(forced)
				// os.Process.Kill never signals a reaped child's PID.
				if err := proc.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
					t.Errorf("force the exit: %v", err)
				}
			}()
			err = r.stop(v)
			<-forced
			if err != nil {
				t.Fatalf("stop: %v", err)
			}
			if !closed(l.exited) {
				t.Fatal("stop returned before the completion")
			}
		})
	}
}

func TestUnprivilegedFirecrackerRequiresJail(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("run as a non-root user")
	}
	instance, err := New(Options{Binary: "/bin/true", Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	caps := instance.Capabilities(t.Context())
	if len(caps.GuestOSes) != 0 || len(caps.BaseImages) != 0 || len(failedCheckProblems(caps.Checks, "firecracker-jail")) != 0 {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}
	if err := instance.register(&vm{id: "blocked"}); err == nil {
		t.Fatal("registered Firecracker without a jail")
	}
}

func TestMissingJailStopsCreateAndRestore(t *testing.T) {
	t.Parallel()
	r := bareRuntime(Options{})
	r.testCommand = nil
	r.jailErr = errors.New("missing jail capabilities")
	for _, mode := range []ownsandv1.NetworkMode{ownsandv1.NetworkMode_NETWORK_MODE_NONE, ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND} {
		spec := vmruntime.Spec{SandboxID: "blocked", GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX, NetworkMode: mode, Dir: filepath.Join(t.TempDir(), "vm")}
		if _, err := r.Create(t.Context(), spec); !errors.Is(err, r.jailErr) || !errors.Is(err, vmruntime.ErrUnsupported) {
			t.Fatalf("create %v: %v", mode, err)
		}
		if _, err := r.RestoreFromMemoryState(t.Context(), spec, t.TempDir()); !errors.Is(err, r.jailErr) || !errors.Is(err, vmruntime.ErrUnsupported) {
			t.Fatalf("restore %v: %v", mode, err)
		}
		if _, err := os.Stat(spec.Dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("VM directory after failed preflight: %v", err)
		}
	}
}
