// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/procgroup"
)

type imageFixtureProcess struct {
	done    chan struct{}
	waitErr error // read only after done closes
	ready   bool  // set when the test can clean up the child by PID
	// stopGroup makes the cleanup after readiness kill the wrapper's whole
	// process group instead of the wrapper alone. A fixture needs it when a
	// child of the wrapper keeps running after the wrapper dies and the
	// readiness marker gives the test no PID for that child, as in the stage
	// creation stub of the kernel cache helper.
	stopGroup bool
	// teardown, when set, replaces the SIGKILL-only cleanup that runs before
	// readiness. A wrapper that runs its worker in a separate process group
	// needs it: SIGKILL bypasses the wrapper's traps, so the worker would
	// outlive the wrapper.
	teardown *preReadinessTeardown
}

// defaultPreReadinessTeardownTimeout bounds how long the cleanup waits for the
// wrapper to stop its own children after SIGTERM, before it forces the stop.
const defaultPreReadinessTeardownTimeout = 10 * time.Second

// preReadinessTeardown stops a wrapper that never became ready through the
// wrapper's own TERM and EXIT traps, which stop and reap the active worker
// before the wrapper removes its staging directory.
type preReadinessTeardown struct {
	// release opens every test-controlled gate that holds a foreground child
	// of the wrapper. Bash defers a trapped signal until its foreground
	// command ends, so a held child would keep the wrapper from stopping.
	release func()
	// workers returns the PIDs of children that lead a process group of their
	// own. The group kill of the wrapper does not reach them, so the forced
	// fallback signals them explicitly and the cleanup checks that they ended.
	workers func() []int
	// timeout bounds each wait. Zero means defaultPreReadinessTeardownTimeout.
	timeout time.Duration
}

// run stops the wrapper and joins it. A wrapper that does not stop within the
// bound is killed with its group and the workers, and the test fails.
func (td *preReadinessTeardown) run(t *testing.T, wrapper *os.Process, done <-chan struct{}) {
	t.Helper()
	timeout := td.timeout
	if timeout <= 0 {
		timeout = defaultPreReadinessTeardownTimeout
	}
	var workers []int
	if td.workers != nil {
		workers = td.workers()
	}
	if td.release != nil {
		td.release()
	}
	_ = wrapper.Signal(syscall.SIGTERM)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		t.Errorf("the wrapper did not stop within %v after SIGTERM and the gate release; killing it", timeout)
		_ = procgroup.Signal(wrapper, syscall.SIGKILL)
		for _, pid := range workers {
			killWorkerGroup(pid)
		}
		join := time.NewTimer(timeout)
		defer join.Stop()
		select {
		case <-done:
		case <-join.C:
			t.Errorf("the wrapper was still running %v after SIGKILL", timeout)
		}
	}
	for _, pid := range workers {
		if !waitForProcessExit(pid, timeout) {
			t.Errorf("worker %d was still running after the wrapper stopped; killing it", pid)
			killWorkerGroup(pid)
		}
	}
}

// killWorkerGroup kills the process group that the worker with the given PID
// leads. procgroup.Signal keeps this file buildable on Windows, where
// syscall.Kill does not exist.
func killWorkerGroup(pid int) {
	if proc, err := os.FindProcess(pid); err == nil {
		_ = procgroup.Signal(proc, syscall.SIGKILL)
		_ = proc.Release()
	}
}

// waitForProcessExit reports whether the process with the given PID is gone
// within timeout. A process that its parent has not reaped still counts as
// running, so a success also means the parent reaped it.
func waitForProcessExit(pid int, timeout time.Duration) bool {
	// os.FindProcess and Process.Signal keep this file buildable on Windows,
	// where syscall.Kill does not exist; the tests that call it skip there.
	proc, err := os.FindProcess(pid)
	if err != nil {
		return true
	}
	deadline := time.Now().Add(timeout)
	for {
		if err := proc.Signal(syscall.Signal(0)); errors.Is(err, os.ErrProcessDone) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func startImageFixtureProcess(t *testing.T, cmd *exec.Cmd) *imageFixtureProcess {
	t.Helper()
	return startImageFixtureProcessWithTeardown(t, cmd, nil)
}

// startImageFixtureProcessWithTeardown is startImageFixtureProcess with a
// teardown for the cleanup before readiness. A nil teardown keeps the
// SIGKILL of the whole process group.
func startImageFixtureProcessWithTeardown(t *testing.T, cmd *exec.Cmd, teardown *preReadinessTeardown) *imageFixtureProcess {
	t.Helper()
	fixture := &imageFixtureProcess{done: make(chan struct{}), teardown: teardown}
	procgroup.Set(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		switch {
		case fixture.ready && fixture.stopGroup:
			// The group may hold children that the test cannot name. The
			// wrapper is joined below, before the test removes its files.
			_ = procgroup.Signal(cmd.Process, syscall.SIGKILL)
		case fixture.ready:
			_ = cmd.Process.Kill()
		case fixture.teardown != nil:
			// Every wait of the teardown is bounded and ends with a join or
			// a failure report, so no unconditional wait follows.
			fixture.teardown.run(t, cmd.Process, fixture.done)
			return
		default:
			// A failed readiness check may leave a child whose PID is unknown.
			_ = procgroup.Signal(cmd.Process, syscall.SIGKILL)
		}
		<-fixture.done
	})
	go func() {
		fixture.waitErr = cmd.Wait()
		close(fixture.done)
	}()
	return fixture
}

func TestImageFixtureCleanupBeforeReadiness(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix process-group signals")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash is not available: %v", err)
	}

	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	notify := bufio.NewReader(read)
	var fixture *imageFixtureProcess
	var child *os.Process
	defer func() {
		if child != nil {
			_ = child.Kill()
			_ = child.Release()
		}
	}()
	if !t.Run("setup", func(t *testing.T) {
		// The stub reports its PID on a separate pipe and stays alive without
		// writing the readiness file. The pipe remains open in both processes.
		cmd := exec.Command(bash, "-c", `"$1" -c 'printf "%s\n" "$$"; exec sleep 60' & wait`, "wrapper", bash)
		cmd.Stdout = write
		fixture = startImageFixtureProcess(t, cmd)
		if err := write.Close(); err != nil {
			t.Fatal(err)
		}
		if err := read.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		line, err := notify.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil || pid <= 1 {
			t.Fatalf("invalid stub PID %q", line)
		}
		child, err = os.FindProcess(pid)
		if err != nil {
			t.Fatal(err)
		}
		if err := child.Signal(syscall.Signal(0)); err != nil {
			t.Fatalf("stub stopped before setup failed: %v", err)
		}
		// Reading a directory as the marker triggers an error before PID collection.
		ready := filepath.Join(t.TempDir(), "ready")
		if err := os.Mkdir(ready, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := os.ReadFile(ready); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatalf("readiness check returned %v, want a marker read error", err)
		}
	}) {
		return
	}

	select {
	case <-fixture.done:
		var exit *exec.ExitError
		if !errors.As(fixture.waitErr, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			t.Fatalf("wrapper exit = %v, want SIGKILL", fixture.waitErr)
		}
	default:
		t.Fatal("cleanup did not join the wrapper")
	}
	if err := read.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if line, err := notify.ReadString('\n'); line != "" || err != io.EOF {
		t.Fatalf("stub pipe after cleanup = %q, %v, want EOF", line, err)
	}
}
