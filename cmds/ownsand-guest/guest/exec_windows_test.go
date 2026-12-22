// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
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

// classifyOpenProcessError decides what a failed OpenProcess says about a
// process: only an error that names a missing process ID (see processGone) is
// a confirmed exit. Any other error (for example ERROR_ACCESS_DENIED) says
// nothing about the process, so it is returned as a failure of the
// observation.
func classifyOpenProcessError(err error) (ended bool, observeErr error) {
	if processGone(err) {
		return true, nil
	}
	return false, err
}

// processEnded reports whether pid is gone, waiting up to wait for it. It
// returns true only for a confirmed exit: a signaled process handle, or an
// OpenProcess error that classifyOpenProcessError accepts. A failed lookup
// fails the test with the PID and the error and never counts as an exit.
func processEnded(t *testing.T, pid uint32, wait time.Duration) bool {
	t.Helper()
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		ended, observeErr := classifyOpenProcessError(err)
		if observeErr != nil {
			t.Fatalf("observe process %d: open process: %v", pid, observeErr)
		}
		return ended
	}
	defer windows.CloseHandle(h)
	ev, err := windows.WaitForSingleObject(h, uint32(wait.Milliseconds()))
	if err != nil {
		t.Fatalf("wait for process %d: %v", pid, err)
	}
	return ev == windows.WAIT_OBJECT_0
}

// TestClassifyOpenProcessError checks that only a missing process ID, plain or
// wrapped, confirms an exit and that every other lookup failure is reported.
func TestClassifyOpenProcessError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		err       error
		wantEnded bool
		wantErr   bool
	}{
		{name: "invalid parameter", err: windows.ERROR_INVALID_PARAMETER, wantEnded: true},
		{name: "not found", err: windows.ERROR_NOT_FOUND, wantEnded: true},
		{name: "wrapped invalid parameter", err: fmt.Errorf("open: %w", windows.ERROR_INVALID_PARAMETER), wantEnded: true},
		{name: "access denied", err: windows.ERROR_ACCESS_DENIED, wantErr: true},
		{name: "invalid handle", err: windows.ERROR_INVALID_HANDLE, wantErr: true},
		{name: "unrelated error", err: errors.New("lookup failed"), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ended, err := classifyOpenProcessError(tc.err)
			if ended != tc.wantEnded {
				t.Fatalf("ended = %v, want %v", ended, tc.wantEnded)
			}
			if (err != nil) != tc.wantErr || (err != nil && !errors.Is(err, tc.err)) {
				t.Fatalf("observation error = %v, want error = %v wrapping %v", err, tc.wantErr, tc.err)
			}
		})
	}
}

// TestProcessEndedReportsARunningProcess checks that a process that runs is
// not reported as ended: the test process is alive for the whole test.
func TestProcessEndedReportsARunningProcess(t *testing.T) {
	t.Parallel()
	if processEnded(t, uint32(os.Getpid()), 0) {
		t.Fatal("the running test process counts as ended")
	}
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
			helperWaitFileEnv+"=",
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

// TestProcessTreeFromReportsUnexpectedLookupFailures checks the identity
// lookup of processTreeFrom: an unexpected failure for a candidate or for the
// root is reported and keeps the unverified process out of the tree, while a
// confirmed-gone process (zero start time without an error) is dropped
// silently and verified processes stay in the tree.
func TestProcessTreeFromReportsUnexpectedLookupFailures(t *testing.T) {
	t.Parallel()

	const root, child, sibling, grandchild = 10, 11, 12, 13
	errLookup := errors.New("lookup failed")
	children := map[uint32][]uint32{root: {child, sibling}, child: {grandchild}}
	for _, tc := range []struct {
		name       string
		starts     map[uint32]int64
		errs       map[uint32]error
		wantTree   []uint32
		wantErrFor []uint32
	}{
		{
			name:     "every process verified",
			starts:   map[uint32]int64{root: 100, child: 200, sibling: 200, grandchild: 300},
			wantTree: []uint32{root, child, sibling, grandchild},
		},
		{
			name:     "confirmed-gone candidate is benign",
			starts:   map[uint32]int64{root: 100, child: 0, sibling: 200, grandchild: 300},
			wantTree: []uint32{root, sibling},
		},
		{
			name:     "confirmed-gone root is benign",
			starts:   map[uint32]int64{root: 0, child: 200, sibling: 200},
			wantTree: []uint32{root},
		},
		{
			name:       "unexpected candidate failure is reported",
			starts:     map[uint32]int64{root: 100, sibling: 200},
			errs:       map[uint32]error{child: errLookup},
			wantTree:   []uint32{root, sibling},
			wantErrFor: []uint32{child},
		},
		{
			name:       "unexpected parent failure is reported",
			starts:     map[uint32]int64{child: 200, sibling: 200},
			errs:       map[uint32]error{root: errLookup},
			wantTree:   []uint32{root},
			wantErrFor: []uint32{root},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			lookup := func(pid uint32) (int64, error) { return tc.starts[pid], tc.errs[pid] }
			tree, err := processTreeFrom(root, children, lookup)
			if !slices.Equal(tree, tc.wantTree) {
				t.Fatalf("tree = %v, want %v", tree, tc.wantTree)
			}
			if len(tc.wantErrFor) == 0 {
				if err != nil {
					t.Fatalf("error = %v, want none", err)
				}
				return
			}
			if !errors.Is(err, errLookup) {
				t.Fatalf("error = %v, want it to wrap %v", err, errLookup)
			}
			for _, pid := range tc.wantErrFor {
				if want := fmt.Sprintf("identify process %d:", pid); !strings.Contains(err.Error(), want) {
					t.Fatalf("error = %q, want it to name process %d", err, pid)
				}
			}
		})
	}
}

// TestStartedAtClassifiesLookupErrors checks the native identity calls: a live
// process has a creation time, and an ID that no process holds is confirmed
// gone.
func TestStartedAtClassifiesLookupErrors(t *testing.T) {
	t.Parallel()
	h, err := nativeTreeOps.openProcess(uint32(os.Getpid()), windows.PROCESS_QUERY_LIMITED_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	defer nativeTreeOps.closeHandle(h)
	if got, err := nativeTreeOps.createdAt(h); err != nil || got == 0 {
		t.Fatalf("createdAt(self) = %d, %v; want a creation time", got, err)
	}
	// Process IDs are multiples of four and far below this value.
	if _, err := nativeTreeOps.openProcess(0xFFFFFFF0, windows.PROCESS_QUERY_LIMITED_INFORMATION); !processGone(err) {
		t.Fatalf("open of an unused ID = %v, want a gone process", err)
	}
}

// TestCleanupTreeReportsOutcome checks which results of the two cleanups run
// the fallback and what the report carries.
func TestCleanupTreeReportsOutcome(t *testing.T) {
	t.Parallel()

	errPrimary := errors.New("job cleanup failed")
	errFallback := errors.New("fallback failed")
	for _, tc := range []struct {
		name           string
		primary        error
		fallback       error
		wantFallback   bool
		wantRecovered  bool
		wantUnresolved bool
	}{
		{name: "primary succeeds"},
		{name: "fallback succeeds", primary: errPrimary, wantFallback: true, wantRecovered: true},
		{name: "both fail", primary: errPrimary, fallback: errFallback, wantFallback: true, wantUnresolved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ran := false
			report := cleanupTree(func() error { return tc.primary }, func(context.Context) error {
				ran = true
				return tc.fallback
			}, time.Minute)
			if ran != tc.wantFallback {
				t.Fatalf("fallback ran = %v, want %v", ran, tc.wantFallback)
			}
			if got := errors.Is(report.recovered, errPrimary); got != tc.wantRecovered {
				t.Fatalf("recovered = %v, want set = %v", report.recovered, tc.wantRecovered)
			}
			if tc.wantUnresolved {
				if !errors.Is(report.unresolved, errPrimary) || !errors.Is(report.unresolved, errFallback) {
					t.Fatalf("unresolved = %v, want both failures", report.unresolved)
				}
			} else if report.unresolved != nil {
				t.Fatalf("unresolved = %v, want none", report.unresolved)
			}
		})
	}
}

// TestCleanupTreeBoundsStalledFallback checks that a fallback that never
// returns stops delaying the caller when the window ends and is reported, with
// a fallback that honors its context and one that ignores it.
func TestCleanupTreeBoundsStalledFallback(t *testing.T) {
	t.Parallel()

	const window = 100 * time.Millisecond
	for _, tc := range []struct {
		name  string
		stall func(ctx context.Context, release <-chan struct{}) error
	}{
		{name: "fallback honors its context", stall: func(ctx context.Context, release <-chan struct{}) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-release:
				return nil
			}
		}},
		{name: "fallback ignores its context", stall: func(_ context.Context, release <-chan struct{}) error {
			<-release
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			returned := make(chan cleanupReport, 1)
			go func() {
				returned <- cleanupTree(func() error { return errors.New("terminate job: access denied") },
					func(ctx context.Context) error { return tc.stall(ctx, release) }, window)
			}()
			select {
			case report := <-returned:
				if report.unresolved == nil {
					t.Fatalf("report %+v, want unresolved cleanup", report)
				}
			case <-time.After(execFixtureBound):
				t.Fatal("cleanupTree still waits for a stalled fallback after its window")
			}
		})
	}
}

// fakeProcesses is a treeOps double. An identity or termination handle of a
// process is its ID, plus fakeEndAccess for a handle that can terminate.
type fakeProcesses struct {
	running map[uint32]bool
	created map[uint32]int64
	// members are the running processes that the job lists; inJob denies
	// the ones in outsiders, which models a reused ID.
	members   []uint32
	outsiders map[uint32]bool
	// snapshots are returned in order; the last one repeats.
	snapshots []map[uint32][]uint32

	openErr      map[uint32]error
	terminateErr map[uint32]error
	listErr      error

	opened     []uint32
	terminated []uint32
	open       map[windows.Handle]int
	// onTerminate runs after a process was terminated.
	onTerminate func(pid uint32)
}

const (
	fakeJob       = windows.Handle(1 << 20)
	fakeRoot      = windows.Handle(1 << 21)
	fakeEndAccess = windows.Handle(1 << 16)
)

func (f *fakeProcesses) pid(h windows.Handle) uint32 {
	if h == fakeRoot {
		return fakeRootPID
	}
	return uint32(h &^ fakeEndAccess)
}

const fakeRootPID = 100

func (f *fakeProcesses) ops() treeOps {
	f.open = map[windows.Handle]int{}
	snapshots := 0
	return treeOps{
		openProcess: func(pid, access uint32) (windows.Handle, error) {
			f.opened = append(f.opened, pid)
			if err := f.openErr[pid]; err != nil {
				return 0, err
			}
			if !f.running[pid] {
				return 0, windows.ERROR_INVALID_PARAMETER
			}
			h := windows.Handle(pid)
			if access&windows.PROCESS_TERMINATE != 0 {
				h |= fakeEndAccess
			}
			f.open[h]++
			return h, nil
		},
		closeHandle: func(h windows.Handle) { f.open[h]-- },
		createdAt:   func(h windows.Handle) (int64, error) { return f.created[f.pid(h)], nil },
		snapshot: func() (map[uint32][]uint32, error) {
			s := f.snapshots[min(snapshots, len(f.snapshots)-1)]
			snapshots++
			return s, nil
		},
		jobProcesses: func(windows.Handle) ([]uint32, error) {
			var live []uint32
			for _, pid := range f.members {
				if f.running[pid] {
					live = append(live, pid)
				}
			}
			return live, f.listErr
		},
		inJob: func(h, _ windows.Handle) (bool, error) { return !f.outsiders[f.pid(h)], nil },
		terminateProcess: func(h windows.Handle) error {
			pid := f.pid(h)
			if err := f.terminateErr[pid]; err != nil {
				return err
			}
			f.terminated = append(f.terminated, pid)
			delete(f.running, pid)
			if f.onTerminate != nil {
				f.onTerminate(pid)
			}
			return nil
		},
		processEnded: func(h windows.Handle) bool { return !f.running[f.pid(h)] },
	}
}

// requireClosed fails when a handle that the cleanup opened stays open.
func (f *fakeProcesses) requireClosed(t *testing.T) {
	t.Helper()
	for h, n := range f.open {
		if n != 0 {
			t.Errorf("handle %#x of process %d stays open (%d)", h, f.pid(h), n)
		}
	}
}

// TestEndJobMembers checks the fallback of a job cleanup: it signals only a
// process that its handle shows in the job, and reports what it cannot end.
func TestEndJobMembers(t *testing.T) {
	t.Parallel()

	errRefused := errors.New("terminate refused")
	errList := errors.New("list failed")
	for _, tc := range []struct {
		name     string
		setup    func(f *fakeProcesses)
		wantTerm []uint32
		wantErr  []error
	}{
		{name: "ends every member", wantTerm: []uint32{100, 11}},
		{
			name: "leaves a process that reuses the id of a member",
			setup: func(f *fakeProcesses) {
				f.outsiders = map[uint32]bool{11: true}
				// The job stops listing the ended member after the check.
				f.onTerminate = func(uint32) { f.members = nil }
			},
			wantTerm: []uint32{100},
		},
		{
			name: "member exited before it opened",
			setup: func(f *fakeProcesses) {
				f.openErr = map[uint32]error{11: windows.ERROR_INVALID_PARAMETER}
				f.onTerminate = func(uint32) { f.members = nil }
			},
			wantTerm: []uint32{100},
		},
		{
			name:     "member cannot be opened",
			setup:    func(f *fakeProcesses) { f.openErr = map[uint32]error{11: windows.ERROR_ACCESS_DENIED} },
			wantTerm: []uint32{100},
			wantErr:  []error{windows.ERROR_ACCESS_DENIED},
		},
		{
			name:     "member refuses termination",
			setup:    func(f *fakeProcesses) { f.terminateErr = map[uint32]error{11: errRefused} },
			wantTerm: []uint32{100},
			wantErr:  []error{errRefused},
		},
		{
			name: "member appears during the cleanup",
			setup: func(f *fakeProcesses) {
				f.onTerminate = func(pid uint32) {
					if pid == 11 {
						f.running[12] = true
						f.members = append(f.members, 12)
					}
				}
			},
			wantTerm: []uint32{100, 11, 12},
		},
		{name: "job cannot be listed", setup: func(f *fakeProcesses) { f.listErr = errList }, wantErr: []error{errList}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &fakeProcesses{running: map[uint32]bool{100: true, 11: true}, members: []uint32{100, 11}}
			if tc.setup != nil {
				tc.setup(f)
			}
			tree := &commandTree{ops: f.ops(), pid: fakeRootPID, job: fakeJob}
			err := tree.endProcesses(t.Context())
			for _, want := range tc.wantErr {
				if !errors.Is(err, want) {
					t.Fatalf("error = %v, want it to wrap %v", err, want)
				}
			}
			if len(tc.wantErr) == 0 && err != nil {
				t.Fatalf("error = %v, want none", err)
			}
			if !slices.Equal(f.terminated, tc.wantTerm) {
				t.Fatalf("terminated %v, want %v", f.terminated, tc.wantTerm)
			}
			f.requireClosed(t)
		})
	}
}

// TestEndDescendants checks the fallback without a job against simulated
// process identities: it uses the held handle for the command and never
// signals a process that only reuses an ID of the tree.
func TestEndDescendants(t *testing.T) {
	t.Parallel()

	const root, child, grandchild = fakeRootPID, 11, 12
	links := map[uint32][]uint32{root: {child}, child: {grandchild}}
	errRefused := errors.New("terminate refused")
	for _, tc := range []struct {
		name     string
		setup    func(f *fakeProcesses)
		wantTerm []uint32
		wantErr  []error
	}{
		{name: "ends the linked tree", wantTerm: []uint32{root, child, grandchild}},
		{
			// The child is older than the command: its parent ID is left
			// from an earlier process that had the ID of the command.
			name:     "leaves a child of an earlier holder of an id",
			setup:    func(f *fakeProcesses) { f.created[child] = 50 },
			wantTerm: []uint32{root},
		},
		{
			// The ID of the child names another process when its handle
			// opens, which the second snapshot shows.
			name: "leaves a process that took the id of a child",
			setup: func(f *fakeProcesses) {
				f.snapshots = []map[uint32][]uint32{links, {root: nil, 999: {child}, child: {grandchild}}}
			},
			wantTerm: []uint32{root},
		},
		{
			name: "command exited before the walk",
			setup: func(f *fakeProcesses) {
				delete(f.running, root)
				f.terminateErr = map[uint32]error{root: windows.ERROR_ACCESS_DENIED}
			},
			wantTerm: []uint32{child, grandchild},
		},
		{
			name:     "child cannot be identified",
			setup:    func(f *fakeProcesses) { f.openErr = map[uint32]error{child: windows.ERROR_ACCESS_DENIED} },
			wantTerm: []uint32{root},
			wantErr:  []error{windows.ERROR_ACCESS_DENIED},
		},
		{
			name:     "child refuses termination",
			setup:    func(f *fakeProcesses) { f.terminateErr = map[uint32]error{child: errRefused} },
			wantTerm: []uint32{root, grandchild},
			wantErr:  []error{errRefused},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &fakeProcesses{
				running:   map[uint32]bool{root: true, child: true, grandchild: true},
				created:   map[uint32]int64{root: 100, child: 200, grandchild: 300},
				snapshots: []map[uint32][]uint32{maps.Clone(links)},
			}
			if tc.setup != nil {
				tc.setup(f)
			}
			tree := &commandTree{ops: f.ops(), pid: root, handle: fakeRoot}
			start := time.Now()
			err := tree.endProcesses(t.Context())
			for _, want := range tc.wantErr {
				if !errors.Is(err, want) {
					t.Fatalf("error = %v, want it to wrap %v", err, want)
				}
			}
			if len(tc.wantErr) == 0 && err != nil {
				t.Fatalf("error = %v, want none", err)
			}
			if !slices.Equal(f.terminated, tc.wantTerm) {
				t.Fatalf("terminated %v, want %v", f.terminated, tc.wantTerm)
			}
			if slices.Contains(f.opened, uint32(root)) {
				t.Fatal("the command was opened by its ID instead of its held handle")
			}
			// A refused termination is not waited for.
			if elapsed := time.Since(start); elapsed >= jobDrainTimeout {
				t.Fatalf("the cleanup took %v", elapsed)
			}
			f.requireClosed(t)
		})
	}
}

func TestEndDescendantsNeedsTheCommandHandle(t *testing.T) {
	t.Parallel()
	f := &fakeProcesses{}
	tree := &commandTree{ops: f.ops(), pid: fakeRootPID}
	if err := tree.endProcesses(t.Context()); err == nil {
		t.Fatal("a cleanup without a handle of the command reports success")
	}
	if len(f.opened) != 0 || len(f.terminated) != 0 {
		t.Fatalf("opened %v and terminated %v without the command handle", f.opened, f.terminated)
	}
}

// replaceTreeOps changes the production calls for one test. The caller must not
// run in parallel: every exec with a timeout reads them.
func replaceTreeOps(t *testing.T, mutate func(*treeOps)) {
	t.Helper()
	prev := nativeTreeOps
	t.Cleanup(func() { nativeTreeOps = prev })
	mutate(&nativeTreeOps)
}

const (
	msgUnresolved  = "exec timeout cleanup unresolved"
	msgFallback    = "exec timeout cleanup used the fallback"
	msgUncontained = "exec command is not in a job"
)

// TestExecTimeoutCleanupDiagnostics runs real execs and checks the terminal
// event and what the helper logs about the cleanup, for successful and failed
// cleanups and for a command that ended before its timeout.
//
//nolint:paralleltest // Not parallel: replaces the package-level tree calls.
func TestExecTimeoutCleanupDiagnostics(t *testing.T) {
	denied := func(uint32, uint32) (windows.Handle, error) { return 0, windows.ERROR_ACCESS_DENIED }
	failJob := func(windows.Handle) error { return errors.New("injected job termination failure") }
	failAssign := func(_, _ windows.Handle) error { return errors.New("injected assignment failure") }
	for _, tc := range []struct {
		name       string
		mode       string
		timeout    time.Duration
		mutate     func(*treeOps)
		wantTimed  bool
		wantLogs   []string
		absentLogs []string
	}{
		{
			name: "job cleanup succeeds", mode: "sleep", timeout: 500 * time.Millisecond,
			mutate: func(*treeOps) {}, wantTimed: true,
			absentLogs: []string{msgUnresolved, msgFallback, msgUncontained},
		},
		{
			name: "fallback succeeds", mode: "sleep", timeout: 500 * time.Millisecond,
			mutate: func(o *treeOps) { o.terminateJob = failJob }, wantTimed: true,
			wantLogs: []string{msgFallback}, absentLogs: []string{msgUnresolved},
		},
		{
			name: "command not in a job", mode: "sleep", timeout: 500 * time.Millisecond,
			mutate: func(o *treeOps) { o.assignToJob = failAssign }, wantTimed: true,
			wantLogs: []string{msgUncontained, msgFallback}, absentLogs: []string{msgUnresolved},
		},
		{
			name: "both cleanups fail", mode: "sleep", timeout: 500 * time.Millisecond,
			mutate: func(o *treeOps) {
				o.terminateJob = failJob
				o.openProcess = denied
			},
			wantTimed: true, wantLogs: []string{msgUnresolved, "Access is denied"}, absentLogs: []string{msgFallback},
		},
		{
			name: "command ends before the timeout", mode: "exit", timeout: time.Minute,
			mutate: func(o *treeOps) {
				o.terminateJob = failJob
				o.openProcess = denied
			},
			absentLogs: []string{msgUnresolved, msgFallback, "exec timeout reached"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replaceTreeOps(t, tc.mutate)
			out := &syncBuffer{}
			h := newHarness(t, func(cfg *Config) { cfg.Logger = slog.New(slog.NewTextHandler(out, nil)) })
			req := helperExecReq(t, tc.mode, "", tc.timeout)
			evs := h.runExec(req)
			ex := evs[len(evs)-1].GetExited()
			if ex == nil || ex.GetTimedOut() != tc.wantTimed {
				t.Fatalf("terminal event %v, want exited with timed_out = %v", evs[len(evs)-1], tc.wantTimed)
			}
			// The exit record is the last one of an exec.
			h.srv.execs.wg.Wait()
			deadline := time.Now().Add(execFixtureBound)
			for !strings.Contains(out.String(), "exec exited") && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			logs := out.String()
			for _, want := range tc.wantLogs {
				if !strings.Contains(logs, want) {
					t.Errorf("logs do not contain %q:\n%s", want, logs)
				}
			}
			for _, absent := range tc.absentLogs {
				if strings.Contains(logs, absent) {
					t.Errorf("logs contain %q:\n%s", absent, logs)
				}
			}
			if len(tc.wantLogs) > 0 && !strings.Contains(logs, "exec_id="+req.GetExecId()) {
				t.Errorf("logs do not name the exec:\n%s", logs)
			}
		})
	}
}

// TestExecTimeoutWithStalledFallback runs a real exec whose job cleanup fails
// and whose fallback stalls. The exec ends after the cleanup window with its
// direct child killed, and the job handle stays open while the fallback uses
// it.
//
//nolint:paralleltest // Not parallel: replaces the package-level tree calls.
func TestExecTimeoutWithStalledFallback(t *testing.T) {
	const window = 300 * time.Millisecond
	release := make(chan struct{})
	var mu sync.Mutex
	var job windows.Handle
	jobClosed := make(chan struct{})
	replaceTreeOps(t, func(o *treeOps) {
		create, closeHandle := o.createJob, o.closeHandle
		o.fallbackWindow = window
		o.createJob = func() (windows.Handle, error) {
			h, err := create()
			mu.Lock()
			defer mu.Unlock()
			job = h
			return h, err
		}
		o.closeHandle = func(h windows.Handle) {
			mu.Lock()
			defer mu.Unlock()
			closeHandle(h)
			if h == job {
				close(jobClosed)
				job = 0
			}
		}
		o.terminateJob = func(windows.Handle) error { return errors.New("injected job cleanup failure") }
		o.jobProcesses = func(windows.Handle) ([]uint32, error) {
			<-release
			return nil, nil
		}
	})

	h := newHarness(t, nil)
	releaseOnce := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseOnce)
	collect := h.startExecWithin(helperExecReq(t, "sleep", "", 300*time.Millisecond))
	begin := time.Now()
	evs := collect()
	ex := evs[len(evs)-1].GetExited()
	if ex == nil || !ex.GetTimedOut() {
		t.Fatalf("terminal event %v, want exited with timed_out set", evs[len(evs)-1])
	}
	// The helper sleeps for helperLifetime, so only the direct-child kill
	// after the window can have ended it before that.
	if elapsed := time.Since(begin); elapsed < window || elapsed > helperLifetime/2 {
		t.Fatalf("exec ended after %v, want it to end after the %v cleanup window", elapsed, window)
	}
	h.srv.execs.wg.Wait()
	select {
	case <-jobClosed:
		t.Fatal("the job handle closed while the fallback still used it")
	default:
	}
	releaseOnce()
	select {
	case <-jobClosed:
	case <-time.After(execFixtureBound):
		t.Fatal("the job handle stays open after the fallback ended")
	}
}

// TestExecReportsFailedResume checks that a command that cannot be resumed
// is a start failure and leaves no process.
//
//nolint:paralleltest // Not parallel: replaces the package-level tree calls.
func TestExecReportsFailedResume(t *testing.T) {
	var pid uint32
	replaceTreeOps(t, func(o *treeOps) {
		o.resume = func(p uint32) error {
			pid = p
			return windows.ERROR_ACCESS_DENIED
		}
	})
	h := newHarness(t, nil)
	evs := h.runExec(helperExecReq(t, "sleep", "", time.Minute))
	failed := evs[len(evs)-1].GetFailed()
	if failed.GetReason() != ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER {
		t.Fatalf("terminal event %v, want a failed event with reason OTHER", evs[len(evs)-1])
	}
	if pid == 0 || !processEnded(t, pid, 10*time.Second) {
		t.Fatalf("the suspended process %d still exists", pid)
	}
}

const (
	treeHelperEnv = "OWNSAND_GUEST_TEST_TREE_HELPER"
	// treeHelperPidFileEnv names the file where "orphan" records its own ID.
	treeHelperPidFileEnv = "OWNSAND_GUEST_TEST_TREE_HELPER_PID_FILE"
	// treeHelperOrphan starts a "spawn" helper, which starts a "sleep"
	// grandchild and exits, and then stays alive.
	treeHelperOrphan = "orphan"
	// treeHelperBreakaway checks that it cannot start a process outside its
	// job.
	treeHelperBreakaway = "breakaway"
)

// TestTreeHelperProcess runs in a separate test process, as TestHelperProcess.
func TestTreeHelperProcess(t *testing.T) {
	t.Parallel()
	if !isHelperChild() {
		return
	}
	switch os.Getenv(treeHelperEnv) {
	case treeHelperOrphan:
		if err := os.WriteFile(os.Getenv(treeHelperPidFileEnv), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			os.Exit(4)
		}
		middle := exec.Command(helperCommand()[0], helperCommand()[1:]...)
		middle.Env = append(os.Environ(), helperModeEnv+"=spawn", helperWaitFileEnv+"=")
		if err := middle.Run(); err != nil {
			os.Exit(2)
		}
		time.Sleep(helperLifetime)
	case treeHelperBreakaway:
		cmd := exec.Command(helperCommand()[0], helperCommand()[1:]...)
		cmd.Env = append(os.Environ(), helperModeEnv+"=exit", helperWaitFileEnv+"=")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_BREAKAWAY_FROM_JOB}
		if err := cmd.Run(); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			os.Exit(3)
		}
	}
	os.Exit(0)
}

func treeHelperExecReq(t *testing.T, mode, pidFile string, timeout time.Duration) *ownsandv1.ExecRequest {
	t.Helper()
	req := helperExecReq(t, "", pidFile, timeout)
	req.Command = helperCommandFor(os.Args[0], "TestTreeHelperProcess")
	req.Env[treeHelperEnv] = mode
	return req
}

// orphanExec starts a command that stays alive and whose grandchild lost its
// parent, and returns the handles of the command and the grandchild.
func orphanExec(t *testing.T, h *harness) (collect func() []*ownsandv1.ExecEvent, commandPID uint32, grandchild windows.Handle, armed <-chan func() bool) {
	t.Helper()
	dir := t.TempDir()
	pidFile, middleFile := filepath.Join(dir, "grandchild.pid"), filepath.Join(dir, "middle.pid")
	req := treeHelperExecReq(t, treeHelperOrphan, pidFile, time.Minute)
	req.Env[helperLeaderPidFileEnv] = middleFile
	commandFile := filepath.Join(dir, "command.pid")
	req.Env[treeHelperPidFileEnv] = commandFile
	armed = controlExecTimeout(h)
	collect = h.startExecWithin(req)
	middle := waitForPidFile(t, middleFile)
	pid := waitForPidFile(t, pidFile)
	grandchild, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = windows.TerminateProcess(grandchild, 1)
		_ = windows.CloseHandle(grandchild)
	})
	if !processEnded(t, middle, 30*time.Second) {
		t.Fatal("the intermediate process did not end")
	}
	return collect, waitForPidFile(t, commandFile), grandchild, armed
}

func requireTimedOutAndEnded(t *testing.T, evs []*ownsandv1.ExecEvent, grandchild windows.Handle) {
	t.Helper()
	if ex := evs[len(evs)-1].GetExited(); !ex.GetTimedOut() {
		t.Fatalf("terminal event %v, want exited with timed_out set", evs[len(evs)-1])
	}
	if ev, err := windows.WaitForSingleObject(grandchild, 10000); err != nil || ev != windows.WAIT_OBJECT_0 {
		t.Fatalf("the grandchild still runs after the timeout (%#x, %v)", ev, err)
	}
}

// TestExecTimeoutEndsOrphanedDescendant checks that the timeout ends a
// descendant whose intermediate parent exited before it.
func TestExecTimeoutEndsOrphanedDescendant(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	collect, _, grandchild, armed := orphanExec(t, h)
	deliverExecTimeout(t, armed)
	requireTimedOutAndEnded(t, collect(), grandchild)
}

// TestExecTimeoutEndsDescendantWhenCommandExitsDuringCleanup covers a command
// that runs when the timeout checks it and exits before the cleanup reaches
// it.
//
//nolint:paralleltest // Not parallel: replaces the package-level tree calls.
func TestExecTimeoutEndsDescendantWhenCommandExitsDuringCleanup(t *testing.T) {
	var command windows.Handle
	replaceTreeOps(t, func(o *treeOps) {
		terminate := o.terminateJob
		o.terminateJob = func(job windows.Handle) error {
			if err := windows.TerminateProcess(command, 0); err != nil {
				t.Errorf("end the command: %v", err)
			}
			_, _ = windows.WaitForSingleObject(command, 10000)
			return terminate(job)
		}
	})
	h := newHarness(t, nil)
	collect, pid, grandchild, armed := orphanExec(t, h)
	command, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		t.Fatalf("open the command %d: %v", pid, err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(command) })
	deliverExecTimeout(t, armed)
	evs := collect()
	requireTimedOutAndEnded(t, evs, grandchild)
	if code := evs[len(evs)-1].GetExited().GetExitCode(); code != 0 {
		t.Fatalf("exit code %d, want the code of the exit before the cleanup", code)
	}
}

// TestExecWithTimeoutCannotBreakAway pins that the job of a command allows no
// process outside it.
func TestExecWithTimeoutCannotBreakAway(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	evs := h.runExec(treeHelperExecReq(t, treeHelperBreakaway, "", time.Minute))
	if err := requireExplicitSuccess(evs[len(evs)-1]); err != nil {
		t.Fatal(err)
	}
}
