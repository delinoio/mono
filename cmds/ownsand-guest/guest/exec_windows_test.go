// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestProcessChildren(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		firstErr error
		nextErr  error
		want     []uint32
		wantErr  error
	}{
		{name: "empty snapshot", firstErr: windows.ERROR_NO_MORE_FILES},
		{name: "complete snapshot", nextErr: windows.ERROR_NO_MORE_FILES, want: []uint32{20}},
		{name: "first entry fails", firstErr: windows.ERROR_ACCESS_DENIED, wantErr: windows.ERROR_ACCESS_DENIED},
		{name: "next entry fails", nextErr: windows.ERROR_INVALID_HANDLE, wantErr: windows.ERROR_INVALID_HANDLE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const parent = 10
			first := func(_ windows.Handle, e *windows.ProcessEntry32) error {
				e.ProcessID = 20
				e.ParentProcessID = parent
				return tc.firstErr
			}
			next := func(_ windows.Handle, _ *windows.ProcessEntry32) error {
				if tc.firstErr != nil {
					t.Fatal("enumeration continued after Process32First returned an error")
				}
				return tc.nextErr
			}
			children, err := processChildren(0, first, next)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("processChildren error = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr != nil && children != nil {
				t.Fatalf("processChildren returned partial results with an error: %v", children)
			}
			if !slices.Equal(children[parent], tc.want) {
				t.Fatalf("children[%d] = %v, want %v", parent, children[parent], tc.want)
			}
		})
	}
}

// TestTerminateEndsTheProcessTree starts cmd.exe with a ping child and
// checks that terminate ends both through the job object.
func TestTerminateEndsTheProcessTree(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("cmd.exe", "/c", "ping -n 60 127.0.0.1 >nul")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Release the command on every path, including early failures: kill the
	// tree root, then Wait exactly once so Go closes the process handle.
	var waitOnce sync.Once
	reap := func() { waitOnce.Do(func() { _ = cmd.Wait() }) }
	defer func() {
		_ = cmd.Process.Kill()
		reap()
	}()
	var tree []uint32
	deadline := time.Now().Add(10 * time.Second)
	for {
		var err error
		tree, err = processTree(uint32(cmd.Process.Pid))
		if err != nil {
			t.Fatal(err)
		}
		if len(tree) >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(tree) < 2 {
		t.Fatalf("process tree %v has no child", tree)
	}
	var handles []windows.Handle
	for _, pid := range tree {
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
		if err != nil {
			t.Fatalf("open process %d: %v", pid, err)
		}
		defer windows.CloseHandle(h)
		handles = append(handles, h)
	}
	terminate(cmd.Process)
	for i, h := range handles {
		if ev, err := windows.WaitForSingleObject(h, 10000); err != nil || ev != windows.WAIT_OBJECT_0 {
			t.Fatalf("process %d still runs after terminate (%#x, %v)", tree[i], ev, err)
		}
	}
	reap()
}

// fakeTree is a treeOps double: processes are numbered like their handles,
// and the maps select the failure of each call per process ID.
type fakeTree struct {
	tree         []uint32
	treeErr      error
	openErr      map[uint32]error
	assignErr    map[uint32]error
	terminateErr map[uint32]error
	ended        map[uint32]bool
	jobErr       error

	opened        []uint32
	assigned      []uint32
	terminated    []uint32
	closed        []windows.Handle
	jobTerminated int
}

const fakeJob = windows.Handle(1 << 20)

func (f *fakeTree) ops() treeOps {
	return treeOps{
		createJob:   func() (windows.Handle, error) { return fakeJob, nil },
		processTree: func(uint32) ([]uint32, error) { return f.tree, f.treeErr },
		openProcess: func(pid uint32) (windows.Handle, error) {
			f.opened = append(f.opened, pid)
			if err := f.openErr[pid]; err != nil {
				return 0, err
			}
			return windows.Handle(pid), nil
		},
		assignToJob: func(job, process windows.Handle) error {
			if job != fakeJob {
				return errors.New("assigned to an unknown job")
			}
			f.assigned = append(f.assigned, uint32(process))
			return f.assignErr[uint32(process)]
		},
		terminateProcess: func(process windows.Handle) error {
			f.terminated = append(f.terminated, uint32(process))
			return f.terminateErr[uint32(process)]
		},
		processEnded: func(process windows.Handle) bool { return f.ended[uint32(process)] },
		terminateJob: func(job windows.Handle) error {
			if job != fakeJob {
				return errors.New("terminated an unknown job")
			}
			f.jobTerminated++
			return f.jobErr
		},
		closeHandle: func(h windows.Handle) { f.closed = append(f.closed, h) },
	}
}

// TestTerminateTreeReportsUnresolvedProcesses checks that terminateTree
// returns an error, which selects the taskkill fallback, for a process that
// is neither in the job nor ended, also when terminating the job succeeds,
// and that a process which exited meanwhile is no error.
func TestTerminateTreeReportsUnresolvedProcesses(t *testing.T) {
	t.Parallel()

	const root, child, grandchild = 10, 11, 12
	errAssign := errors.New("assign failed")
	errTerminate := errors.New("terminate failed")
	errJob := errors.New("job failed")
	errEnumerate := errors.New("enumerate failed")
	for _, tc := range []struct {
		name string
		fake fakeTree
		// wantErrs lists the errors that the result must wrap; none means
		// that terminateTree must succeed.
		wantErrs []error
		// wantJobTerminated is whether the job terminates; the tree
		// enumeration error returns before.
		wantJobTerminated bool
	}{
		{
			name:              "every process joins the job",
			fake:              fakeTree{tree: []uint32{root, child, grandchild}},
			wantJobTerminated: true,
		},
		{
			name: "process exited before it opened",
			fake: fakeTree{
				tree:    []uint32{root, child, grandchild},
				openErr: map[uint32]error{child: windows.ERROR_INVALID_PARAMETER},
			},
			wantJobTerminated: true,
		},
		{
			name: "process not found when it opened",
			fake: fakeTree{
				tree:    []uint32{root, child},
				openErr: map[uint32]error{child: windows.ERROR_NOT_FOUND},
			},
			wantJobTerminated: true,
		},
		{
			name: "open fails and the process may run",
			fake: fakeTree{
				tree:    []uint32{root, child, grandchild},
				openErr: map[uint32]error{child: windows.ERROR_ACCESS_DENIED},
			},
			wantErrs:          []error{windows.ERROR_ACCESS_DENIED},
			wantJobTerminated: true,
		},
		{
			name: "job refuses the process and terminate ends it",
			fake: fakeTree{
				tree:      []uint32{root, child},
				assignErr: map[uint32]error{child: errAssign},
			},
			wantJobTerminated: true,
		},
		{
			name: "job refuses the process and terminate fails after it exited",
			fake: fakeTree{
				tree:         []uint32{root, child},
				assignErr:    map[uint32]error{child: errAssign},
				terminateErr: map[uint32]error{child: windows.ERROR_ACCESS_DENIED},
				ended:        map[uint32]bool{child: true},
			},
			wantJobTerminated: true,
		},
		{
			name: "job refuses the process and terminate fails while it runs",
			fake: fakeTree{
				tree:         []uint32{root, child, grandchild},
				assignErr:    map[uint32]error{child: errAssign},
				terminateErr: map[uint32]error{child: errTerminate},
			},
			wantErrs:          []error{errAssign, errTerminate},
			wantJobTerminated: true,
		},
		{
			name: "job termination fails",
			fake: fakeTree{
				tree:   []uint32{root, child},
				jobErr: errJob,
			},
			wantErrs:          []error{errJob},
			wantJobTerminated: true,
		},
		{
			name: "unresolved process and job termination failure",
			fake: fakeTree{
				tree:    []uint32{root, child},
				openErr: map[uint32]error{child: windows.ERROR_ACCESS_DENIED},
				jobErr:  errJob,
			},
			wantErrs:          []error{windows.ERROR_ACCESS_DENIED, errJob},
			wantJobTerminated: true,
		},
		{
			name:     "tree enumeration fails",
			fake:     fakeTree{treeErr: errEnumerate},
			wantErrs: []error{errEnumerate},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := tc.fake
			err := terminateTreeWith(fake.ops(), root)
			if len(tc.wantErrs) == 0 && err != nil {
				t.Fatalf("terminateTree error = %v, want none", err)
			}
			for _, want := range tc.wantErrs {
				if !errors.Is(err, want) {
					t.Fatalf("terminateTree error = %v, want it to wrap %v", err, want)
				}
			}
			if got := fake.jobTerminated == 1; got != tc.wantJobTerminated {
				t.Fatalf("job terminated %d times, want terminated = %v", fake.jobTerminated, tc.wantJobTerminated)
			}
			// A failure of one process does not stop the walk: every
			// process of the tree is still opened.
			if tc.fake.treeErr == nil && !slices.Equal(fake.opened, tc.fake.tree) {
				t.Fatalf("opened processes %v, want %v", fake.opened, tc.fake.tree)
			}
			if !slices.Contains(fake.closed, fakeJob) {
				t.Fatal("the job handle is not closed")
			}
		})
	}
}

// TestTerminateTreeWalksNewProcesses checks that a later round picks up a
// process that an earlier round could not see, within treeRounds, also after
// an unresolved process in an earlier round.
func TestTerminateTreeWalksNewProcesses(t *testing.T) {
	t.Parallel()

	const root, denied, late = 10, 11, 12
	rounds := 0
	fake := fakeTree{openErr: map[uint32]error{denied: windows.ERROR_ACCESS_DENIED}}
	ops := fake.ops()
	ops.processTree = func(uint32) ([]uint32, error) {
		rounds++
		if rounds == 1 {
			return []uint32{root, denied}, nil
		}
		return []uint32{root, denied, late}, nil
	}
	err := terminateTreeWith(ops, root)
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("terminateTree error = %v, want it to wrap %v", err, windows.ERROR_ACCESS_DENIED)
	}
	if want := []uint32{root, late}; !slices.Equal(fake.assigned, want) {
		t.Fatalf("assigned processes %v, want %v", fake.assigned, want)
	}
	if fake.jobTerminated != 1 {
		t.Fatalf("job terminated %d times, want once", fake.jobTerminated)
	}
}

// TestCleanupTreeRunsTaskkillOnError checks which result of the job cleanup
// selects the taskkill fallback.
func TestCleanupTreeRunsTaskkillOnError(t *testing.T) {
	t.Parallel()

	const pid = 4242
	for _, tc := range []struct {
		name     string
		result   error
		wantKill bool
	}{
		{name: "job cleanup succeeded"},
		{name: "job cleanup left a process", result: errors.New("open process 7: access denied"), wantKill: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var killed []int
			cleanupTree(pid, func(root uint32) error {
				if root != pid {
					t.Fatalf("cleaned up root %d, want %d", root, pid)
				}
				return tc.result
			}, func(p int) { killed = append(killed, p) })
			if got := len(killed) == 1 && killed[0] == pid; got != tc.wantKill || (!tc.wantKill && len(killed) != 0) {
				t.Fatalf("taskkill ran for %v, want run = %v", killed, tc.wantKill)
			}
		})
	}
}

// waitForPidFile waits for a helper to write its pid file.
func waitForPidFile(t *testing.T, path string) uint32 {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 32); err == nil && pid > 0 {
				return uint32(pid)
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pid file %s was not written", path)
	return 0
}

// processEnded reports whether pid is gone, waiting up to wait for it.
func processEnded(t *testing.T, pid uint32, wait time.Duration) bool {
	t.Helper()
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return true
	}
	defer windows.CloseHandle(h)
	ev, err := windows.WaitForSingleObject(h, uint32(wait.Milliseconds()))
	if err != nil {
		t.Fatalf("wait for process %d: %v", pid, err)
	}
	return ev == windows.WAIT_OBJECT_0
}

// TestProcessExited pins the os.Process states that processExited reads, so
// that a Go release that changes them fails here instead of timing out
// finished commands again.
func TestProcessExited(t *testing.T) {
	t.Parallel()
	// start returns the running command and a wait function. The wait function
	// calls cmd.Wait at most once, and the cleanup calls it after Kill, so every
	// started command is waited for exactly once whether or not a subtest
	// waits for it itself.
	start := func(t *testing.T, mode string) (*exec.Cmd, func() error) {
		t.Helper()
		cmd := exec.Command(helperCommand()[0], helperCommand()[1:]...)
		cmd.Env = append(os.Environ(),
			helperModeEnv+"="+mode,
			helperPidFileEnv+"=",
			helperLifetimeEnv+"="+helperLifetime.String(),
			helperStopFileEnv+"=",
		)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		var (
			once    sync.Once
			waitErr error
		)
		wait := func() error {
			once.Do(func() { waitErr = cmd.Wait() })
			return waitErr
		}
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_ = wait()
		})
		return cmd, wait
	}

	t.Run("running", func(t *testing.T) {
		cmd, _ := start(t, "sleep")
		if processExited(cmd.Process) {
			t.Fatal("a running process counts as exited")
		}
	})
	t.Run("killed and waited", func(t *testing.T) {
		cmd, wait := start(t, "sleep")
		if err := cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		_ = wait()
		if !processExited(cmd.Process) {
			t.Fatal("a killed process that Wait reaped does not count as exited")
		}
	})
	// The child has ended but cmd.Wait has not run, so os.Process still holds
	// its handle and os.Process.Signal reports it as running. The wait on a
	// second handle only makes the test sure that the child ended; it does
	// not release anything that processExited reads. Go keeps the process
	// object, and so the PID, alive while its own handle is open.
	t.Run("exited and not waited", func(t *testing.T) {
		cmd, wait := start(t, "exit")
		if !processEnded(t, uint32(cmd.Process.Pid), 30*time.Second) {
			t.Fatal("the helper did not exit")
		}
		if !processExited(cmd.Process) {
			t.Fatal("a process that exited before Wait released its handle does not count as exited")
		}
		if err := wait(); err != nil {
			t.Fatalf("the exit status was lost: %v", err)
		}
	})
	t.Run("exited and waited", func(t *testing.T) {
		cmd, wait := start(t, "exit")
		if err := wait(); err != nil {
			t.Fatal(err)
		}
		if !processExited(cmd.Process) {
			t.Fatal("a process that exited and that Wait reaped does not count as exited")
		}
	})
}

// TestExecNoTimeoutWhenDescendantHoldsPipeAfterExit runs a command whose
// direct child exits at once and leaves a descendant that holds stdout, so
// cmd.Wait drains the pipe for pipeWaitDelay. The test holds the timeout
// until it observes that the direct child ended, then delivers it while the
// drain is still pending: the command already ended, so the timeout must not
// terminate the descendant or turn the exit into a timed-out one, and the
// exec still ends with a plain success once the drain finishes.
func TestExecNoTimeoutWhenDescendantHoldsPipeAfterExit(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	pidFile, stopFile := execSurvivorFiles(t)
	leaderFile := filepath.Join(filepath.Dir(pidFile), "leader.pid")
	req := helperExecReq(t, "spawn", pidFile, 1500*time.Millisecond)
	req.Env[helperStopFileEnv] = stopFile
	req.Env[helperLeaderPidFileEnv] = leaderFile
	armed := controlExecTimeout(h)
	collect := h.startExecWithin(req)
	leaderPid := waitForPidFile(t, leaderFile)
	pid := waitForPidFile(t, pidFile)
	if !processEnded(t, leaderPid, 30*time.Second) {
		t.Fatal("the direct child did not end")
	}
	log, ok := h.srv.execs.lookup(req.GetExecId())
	if !ok {
		t.Fatal("exec log is missing")
	}
	if ev := log.Final(); ev != nil {
		t.Fatalf("exec ended before timeout delivery during drain: %v", ev)
	}
	deliverExecTimeout(t, armed)
	if ev := log.Final(); ev != nil {
		t.Fatalf("timeout ended the exec while the drain was pending: %v", ev)
	}
	evs := collect()
	if err := requireExplicitSuccess(evs[len(evs)-1]); err != nil {
		t.Fatal(err)
	}
	if processEnded(t, pid, 500*time.Millisecond) {
		t.Fatal("a command that exited before its timeout had its descendant terminated")
	}
}

// TestExecTimeoutKillsLiveChild checks that a direct child that outlives its
// timeout is still terminated and reported as timed out.
func TestExecTimeoutKillsLiveChild(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	req := helperExecReq(t, "sleep", pidFile, 1500*time.Millisecond)
	start := time.Now()
	evs := h.runExec(req)
	ex := evs[len(evs)-1].GetExited()
	if !ex.GetTimedOut() {
		t.Fatalf("exited %v after %v", ex, time.Since(start))
	}
	// The helper sleeps for helperLifetime, so an exit well before that came
	// from the termination.
	if time.Since(start) > 20*time.Second {
		t.Fatalf("the timeout took %v", time.Since(start))
	}
	// A helper that the timeout ended before it wrote its pid file leaves
	// nothing to check; the timed-out result above already covers it.
	if b, err := os.ReadFile(pidFile); err == nil {
		if pid, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 32); err == nil && !processEnded(t, uint32(pid), 10*time.Second) {
			t.Fatal("the child still runs after its timeout")
		}
	}
}
