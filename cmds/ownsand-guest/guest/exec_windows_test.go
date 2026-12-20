// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"context"
	"errors"
	"fmt"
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

// treeFixture is a cmd.exe root with a ping child. The cleanup does not depend
// on the assertion under test: it ends the tree with taskkill, which the
// job-object path of terminateTree does not use, kills the root and reaps it
// exactly once, so that a failure between Start and the termination (tree
// discovery, handle setup or the job operation) leaves no child running.
type treeFixture struct {
	cmd         *exec.Cmd
	releaseOnce sync.Once
	// waits counts the cmd.Wait calls; the cleanup must make exactly one.
	waits int
}

// startTreeFixture starts the tree and registers its cleanup on t.
func startTreeFixture(t *testing.T) *treeFixture {
	t.Helper()
	f := &treeFixture{cmd: exec.Command("cmd.exe", "/c", "ping -n 60 127.0.0.1 >nul")}
	if err := f.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.release)
	return f
}

// release ends the tree and reaps the root. It is safe to call more than once;
// only the first call acts.
func (f *treeFixture) release() {
	f.releaseOnce.Do(func() {
		// taskkill walks the tree while the unreaped root still holds its
		// PID, so the walk cannot hit a reused ID.
		taskkillTree(context.Background(), f.cmd.Process.Pid)
		_ = f.cmd.Process.Kill()
		f.waits++
		_ = f.cmd.Wait()
	})
}

// waitForTree polls discover until the root has a child.
func (f *treeFixture) waitForTree(discover func(root uint32) ([]uint32, error)) ([]uint32, error) {
	var tree []uint32
	deadline := time.Now().Add(10 * time.Second)
	for {
		var err error
		tree, err = discover(uint32(f.cmd.Process.Pid))
		if err != nil {
			return nil, err
		}
		if len(tree) >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(tree) < 2 {
		return nil, fmt.Errorf("process tree %v has no child", tree)
	}
	return tree, nil
}

// openTreeHandles opens a SYNCHRONIZE handle for every process; the caller
// closes them with closeHandles.
func openTreeHandles(tree []uint32) ([]windows.Handle, error) {
	var handles []windows.Handle
	for _, pid := range tree {
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
		if err != nil {
			closeHandles(handles)
			return nil, fmt.Errorf("open process %d: %w", pid, err)
		}
		handles = append(handles, h)
	}
	return handles, nil
}

func closeHandles(handles []windows.Handle) {
	for _, h := range handles {
		_ = windows.CloseHandle(h)
	}
}

// verifyTerminated finds the tree with discover, runs the job-based
// termination terminate on the root and returns an error unless terminate
// reports success and every process of the tree is signaled. An error from
// terminate fails the check even when the processes ended anyway, as they do
// after the cleanup or a fallback, because the job path is what the check
// covers.
func (f *treeFixture) verifyTerminated(discover func(root uint32) ([]uint32, error), terminate func(root uint32) error) error {
	tree, err := f.waitForTree(discover)
	if err != nil {
		return fmt.Errorf("find the process tree: %w", err)
	}
	handles, err := openTreeHandles(tree)
	if err != nil {
		return err
	}
	defer closeHandles(handles)
	if err := terminate(uint32(f.cmd.Process.Pid)); err != nil {
		return fmt.Errorf("terminate the process tree %v: %w", tree, err)
	}
	for i, h := range handles {
		if ev, err := windows.WaitForSingleObject(h, 10000); err != nil || ev != windows.WAIT_OBJECT_0 {
			return fmt.Errorf("process %d still runs after terminate (%#x, %v)", tree[i], ev, err)
		}
	}
	return nil
}

// TestTerminateEndsTheProcessTree starts cmd.exe with a ping child and
// checks that terminateTree, called directly, ends both through the job
// object without reporting an error and without the taskkill fallback that
// terminate adds.
func TestTerminateEndsTheProcessTree(t *testing.T) {
	t.Parallel()
	f := startTreeFixture(t)
	if err := f.verifyTerminated(processTree, terminateTree); err != nil {
		t.Fatal(err)
	}
}

// TestTreeFixtureFailsOnJobTerminationError is the negative control of
// TestTerminateEndsTheProcessTree: a job operation that reports a failure
// fails the check although the processes end, because the job really
// terminates before the injected error.
func TestTreeFixtureFailsOnJobTerminationError(t *testing.T) {
	t.Parallel()
	f := startTreeFixture(t)
	errJob := errors.New("injected job termination failure")
	jobTerminated := false
	ops := nativeTreeOps
	ops.terminateJob = func(job windows.Handle) error {
		if err := nativeTreeOps.terminateJob(job); err != nil {
			return err
		}
		jobTerminated = true
		return errJob
	}
	err := f.verifyTerminated(processTree, func(root uint32) error { return terminateTreeWith(ops, root) })
	if !jobTerminated {
		t.Fatalf("the job was not terminated, so the control did not reach the injected failure: %v", err)
	}
	if !errors.Is(err, errJob) {
		t.Fatalf("verifyTerminated error = %v, want it to wrap the job failure %v", err, errJob)
	}
}

// TestTreeFixtureEndsTheTreeOnEarlyFailure checks the cleanup of the fixture:
// when the setup fails after the child exists and before the termination, the
// check reports the original error, the cleanup ends both processes, and the
// root is reaped exactly once however often the cleanup runs.
func TestTreeFixtureEndsTheTreeOnEarlyFailure(t *testing.T) {
	t.Parallel()
	f := startTreeFixture(t)
	errDiscover := errors.New("injected tree discovery failure")
	var handles []windows.Handle
	defer func() { closeHandles(handles) }()
	// The discovery succeeds until the child exists, keeps a handle on every
	// process to watch it, and then fails as a failing enumeration would.
	discover := func(root uint32) ([]uint32, error) {
		tree, err := processTree(root)
		if err != nil || len(tree) < 2 {
			return tree, err
		}
		opened, err := openTreeHandles(tree)
		if err != nil {
			return nil, err
		}
		handles = opened
		return nil, errDiscover
	}
	err := f.verifyTerminated(discover, func(uint32) error {
		t.Error("the termination ran after the tree discovery failed")
		return nil
	})
	if !errors.Is(err, errDiscover) {
		t.Fatalf("verifyTerminated error = %v, want the original failure %v", err, errDiscover)
	}
	if len(handles) < 2 {
		t.Fatalf("the control did not reach the failure after the child existed (%d handles)", len(handles))
	}
	// Without the cleanup, the processes would still run here.
	for _, h := range handles {
		if ev, err := windows.WaitForSingleObject(h, 0); err != nil || ev != uint32(windows.WAIT_TIMEOUT) {
			t.Fatalf("a process of the tree ended before the cleanup (%#x, %v)", ev, err)
		}
	}
	f.release()
	f.release()
	for i, h := range handles {
		if ev, err := windows.WaitForSingleObject(h, 10000); err != nil || ev != windows.WAIT_OBJECT_0 {
			t.Fatalf("process %d of the tree still runs after the cleanup (%#x, %v)", i, ev, err)
		}
	}
	if f.waits != 1 {
		t.Fatalf("the root was waited for %d times, want once", f.waits)
	}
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
			}, func(_ context.Context, p int) { killed = append(killed, p) }, time.Minute)
			if got := len(killed) == 1 && killed[0] == pid; got != tc.wantKill || (!tc.wantKill && len(killed) != 0) {
				t.Fatalf("taskkill ran for %v, want run = %v", killed, tc.wantKill)
			}
		})
	}
}

// TestCleanupTreeBoundsStalledTaskkill checks that a taskkill fallback that
// never returns stops delaying the caller when the cleanup window ends, with
// a fallback that honors its context and one that ignores it.
func TestCleanupTreeBoundsStalledTaskkill(t *testing.T) {
	t.Parallel()

	const pid = 4242
	const window = 100 * time.Millisecond
	failedJob := func(uint32) error { return errors.New("terminate job: access denied") }
	for _, tc := range []struct {
		name string
		// stall blocks until the context ends (cooperative) or until the
		// test releases it (ignores the context).
		stall func(ctx context.Context, release <-chan struct{})
	}{
		{name: "fallback honors its context", stall: func(ctx context.Context, release <-chan struct{}) {
			select {
			case <-ctx.Done():
			case <-release:
			}
		}},
		{name: "fallback ignores its context", stall: func(_ context.Context, release <-chan struct{}) { <-release }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			release := make(chan struct{})
			started := make(chan struct{})
			finished := make(chan struct{})
			t.Cleanup(func() {
				close(release)
				<-finished
			})
			returned := make(chan struct{})
			go func() {
				defer close(returned)
				cleanupTree(pid, failedJob, func(ctx context.Context, p int) {
					defer close(finished)
					if p != pid {
						t.Errorf("taskkill ran for %d, want %d", p, pid)
					}
					close(started)
					tc.stall(ctx, release)
				}, window)
			}()
			select {
			case <-returned:
			case <-time.After(execFixtureBound):
				t.Fatal("cleanupTree still waits for a stalled taskkill after its window")
			}
			select {
			case <-started:
			default:
				t.Fatal("the taskkill fallback never ran")
			}
		})
	}
}

// TestCleanupTreeWaitsForPromptTaskkill checks that a fallback that ends
// within the window, with or without an error, takes the normal path: the
// caller returns only after the fallback returned and nothing waits for the
// window to end.
func TestCleanupTreeWaitsForPromptTaskkill(t *testing.T) {
	t.Parallel()

	var finished bool
	start := time.Now()
	cleanupTree(7, func(uint32) error { return errors.New("job cleanup failed") },
		func(ctx context.Context, _ int) {
			time.Sleep(50 * time.Millisecond)
			if ctx.Err() != nil {
				t.Error("the fallback context ended before the window")
			}
			finished = true
		}, time.Minute)
	if !finished {
		t.Fatal("cleanupTree returned before the fallback finished")
	}
	if elapsed := time.Since(start); elapsed > execFixtureBound {
		t.Fatalf("cleanupTree took %v for a prompt fallback", elapsed)
	}
}

// TestTaskkillTreeEndsWithContext runs the native fallback with a context
// that has ended and checks that it neither blocks nor panics.
func TestTaskkillTreeEndsWithContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		taskkillTree(ctx, 0x7fffffff)
	}()
	select {
	case <-done:
	case <-time.After(execFixtureBound):
		t.Fatal("taskkillTree ignored its ended context")
	}
}

// TestExecTimeoutWithStalledTaskkillFallback runs a real exec whose timeout
// starts a cleanup with a failed job cleanup and a taskkill fallback that
// stalls. The exec must still end after the cleanup window, with its direct
// child killed and timed_out set.
//
// Not parallel: the test replaces the package-level cleanup selection that
// every exec timeout on Windows reads.
//
//nolint:paralleltest // Not parallel: see the comment above.
func TestExecTimeoutWithStalledTaskkillFallback(t *testing.T) {
	const window = 300 * time.Millisecond
	release := make(chan struct{})
	started := make(chan struct{})
	var startedOnce sync.Once
	var taskkillRuns sync.WaitGroup
	prev := nativeTreeCleanup
	nativeTreeCleanup = treeCleanup{
		tree: func(uint32) error { return errors.New("injected job cleanup failure") },
		taskkill: func(_ context.Context, _ int) {
			taskkillRuns.Add(1)
			defer taskkillRuns.Done()
			startedOnce.Do(func() { close(started) })
			<-release
		},
		window: window,
	}
	t.Cleanup(func() { nativeTreeCleanup = prev })

	h := newHarness(t, nil)
	// Registered after the harness so that it runs first: the harness cleanup
	// waits for the exec, which a stalled fallback would hold forever.
	t.Cleanup(func() {
		close(release)
		taskkillRuns.Wait()
	})
	collect := h.startExecWithin(helperExecReq(t, "sleep", "", 300*time.Millisecond))
	begin := time.Now()
	evs := collect()
	select {
	case <-started:
	default:
		t.Fatal("the taskkill fallback never ran")
	}
	ex := evs[len(evs)-1].GetExited()
	if ex == nil || !ex.GetTimedOut() {
		t.Fatalf("terminal event %v, want exited with timed_out set", evs[len(evs)-1])
	}
	// The helper sleeps for helperLifetime, so only the direct-child kill
	// after the window can have ended it before that.
	if elapsed := time.Since(begin); elapsed < window || elapsed > helperLifetime/2 {
		t.Fatalf("exec ended after %v, want it to end after the %v cleanup window", elapsed, window)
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

// TestStartTimeClassifiesLookupErrors checks the native lookup: a live process
// has a creation time, and an ID that no process holds is confirmed gone
// without an error.
func TestStartTimeClassifiesLookupErrors(t *testing.T) {
	t.Parallel()
	if got, err := startTime(uint32(os.Getpid())); err != nil || got == 0 {
		t.Fatalf("startTime(self) = %d, %v; want a creation time", got, err)
	}
	// Process IDs are multiples of four and far below this value.
	if got, err := startTime(0xFFFFFFF0); err != nil || got != 0 {
		t.Fatalf("startTime(unused ID) = %d, %v; want zero without an error", got, err)
	}
}

// TestTerminateTreeCleansVerifiedTreeOnLookupFailure checks that an identity
// lookup failure reported with a partial tree keeps the verified processes
// cleaned up (assigned to the job, job terminated), never opens or terminates
// the unverified process, and still returns the error that selects the
// taskkill fallback. The confirmed-exit control returns no error.
func TestTerminateTreeCleansVerifiedTreeOnLookupFailure(t *testing.T) {
	t.Parallel()

	const root, child, unverified = 10, 11, 12
	errLookup := errors.New("lookup failed")
	for _, tc := range []struct {
		name    string
		lookup  error
		wantErr bool
	}{
		{name: "unexpected lookup failure", lookup: errLookup, wantErr: true},
		{name: "confirmed exit control"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := fakeTree{tree: []uint32{root, child}}
			ops := fake.ops()
			ops.processTree = func(uint32) ([]uint32, error) { return fake.tree, tc.lookup }
			err := terminateTreeWith(ops, root)
			if (err != nil) != tc.wantErr || (tc.wantErr && !errors.Is(err, errLookup)) {
				t.Fatalf("terminateTree error = %v, want error = %v wrapping %v", err, tc.wantErr, errLookup)
			}
			if want := []uint32{root, child}; !slices.Equal(fake.assigned, want) {
				t.Fatalf("assigned processes %v, want %v", fake.assigned, want)
			}
			if slices.Contains(fake.opened, unverified) || slices.Contains(fake.terminated, unverified) {
				t.Fatalf("the unverified process was opened %v or terminated %v", fake.opened, fake.terminated)
			}
			if fake.jobTerminated != 1 {
				t.Fatalf("job terminated %d times, want once", fake.jobTerminated)
			}
		})
	}
}

// TestCleanupTreeRunsTaskkillOnLookupFailure checks the whole chain: an
// identity lookup failure in the tree walk makes cleanupTree run the taskkill
// fallback after the verified processes were cleaned up.
func TestCleanupTreeRunsTaskkillOnLookupFailure(t *testing.T) {
	t.Parallel()

	const root, child = 10, 11
	errLookup := errors.New("lookup failed")
	children := map[uint32][]uint32{root: {child}}
	fake := fakeTree{}
	ops := fake.ops()
	ops.processTree = func(r uint32) ([]uint32, error) {
		return processTreeFrom(r, children, func(pid uint32) (int64, error) {
			if pid == child {
				return 0, errLookup
			}
			return 100, nil
		})
	}
	taskkills := 0
	cleanupTree(root, func(r uint32) error { return terminateTreeWith(ops, r) },
		func(context.Context, int) { taskkills++ }, time.Second)
	if taskkills != 1 {
		t.Fatalf("taskkill ran %d times, want once", taskkills)
	}
	if want := []uint32{root}; !slices.Equal(fake.assigned, want) || fake.jobTerminated != 1 {
		t.Fatalf("assigned %v, job terminated %d times; want %v and once", fake.assigned, fake.jobTerminated, want)
	}
}
