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
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// forceAfterTerminate: Windows guests terminate the process tree at once.
const forceAfterTerminate = false

// envKeyFold: Windows environment variable names are case-insensitive. Go's
// os/exec folds with strings.ToLower when it removes duplicates, so the merge
// must fold the same way.
func envKeyFold(key string) string { return strings.ToLower(key) }

// hasPathSeparator reports whether a program name is a path and not a bare
// name for the PATH search. A colon counts as in exec.LookPath, which treats
// a drive-relative name such as "C:tool" as a path.
func hasPathSeparator(name string) bool { return strings.ContainsAny(name, `:\/`) }

// defaultPathExt is the extension list that applies when the environment has
// no PATHEXT, the same list as in exec.LookPath.
const defaultPathExt = ".com;.exe;.bat;.cmd"

// lookPathIn finds the program that a bare name selects in the PATH of env,
// like exec.LookPath does for the PATH of the process. The current
// directory is searched first unless env contains
// NoDefaultCurrentDirectoryInExePath. Then it searches each PATH entry. In each
// directory a regular file of exactly that name is a match when the name has
// an extension; then name plus each PATHEXT extension in order is tried. A
// missing program returns an error that wraps exec.ErrNotFound. A relative
// match returns exec.ErrDot unless PATH also selects the same file by an
// absolute path.
func lookPathIn(name string, env []string) (string, error) {
	pathValue, _ := envValue(env, pathEnvKey, envKeyFold)
	pathExt, ok := envValue(env, pathExtEnvKey, envKeyFold)
	if !ok || pathExt == "" {
		pathExt = defaultPathExt
	}
	var exts []string
	for _, e := range filepath.SplitList(strings.ToLower(pathExt)) {
		if e == "" {
			continue
		}
		if e[0] != '.' {
			e = "." + e
		}
		exts = append(exts, e)
	}
	var relative string
	if _, disabled := envValue(env, "NoDefaultCurrentDirectoryInExePath", envKeyFold); !disabled {
		relative, _ = findInDir(filepath.Join(".", name), exts)
	}
	for _, dir := range filepath.SplitList(pathValue) {
		if dir == "" {
			continue
		}
		path, found := findInDir(filepath.Join(dir, name), exts)
		if !found {
			continue
		}
		if relative != "" {
			// As in exec.LookPath, only accept an absolute spelling of the
			// executable already selected by the relative match.
			relInfo, relErr := os.Lstat(relative)
			pathInfo, pathErr := os.Lstat(path)
			if relErr != nil || pathErr != nil || !os.SameFile(relInfo, pathInfo) {
				break
			}
		}
		if filepath.IsAbs(path) {
			return path, nil
		}
		if relative == "" {
			relative = path
		}
	}
	if relative != "" {
		return relative, &exec.Error{Name: name, Err: exec.ErrDot}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

// findInDir returns the file that base selects, with the rules of
// exec.LookPath: base itself when it has an extension and names a regular
// file (CreateProcess then decides whether it runs), otherwise base plus the
// first extension of exts that names a regular file. Without any extension
// to try, base must name a regular file.
func findInDir(base string, exts []string) (string, bool) {
	isFile := func(path string) bool {
		st, err := os.Stat(path)
		return err == nil && !st.IsDir()
	}
	if len(exts) == 0 || filepath.Ext(base) != "" {
		if isFile(base) {
			return base, true
		}
	}
	for _, e := range exts {
		if isFile(base + e) {
			return base + e, true
		}
	}
	return "", false
}

// treeRounds is how often a fallback cleanup lists the processes again, so
// that a process that starts during one round is found by the next.
const treeRounds = 3

// jobDrainTimeout bounds the wait for the processes of a job after their
// termination, which Windows completes asynchronously.
const jobDrainTimeout = 2 * time.Second

// treeFallbackTimeout bounds the fallback cleanup. The exec timeout callback
// holds the lock that the worker needs to publish the terminal event, so a
// fallback that stalls must not hold the exec past this window.
const treeFallbackTimeout = 5 * time.Second

// endPollInterval is how often a cleanup checks that processes have ended.
const endPollInterval = 10 * time.Millisecond

// commandTree is a started command together with what its timeout needs to
// end every process that the command started.
//
// A command with a timeout starts inside its own job object, so that every
// process it starts joins the job, also one whose parent exits before the
// timeout. The job has no limits: closing it ends nothing, so the background
// processes of a command that ended in time keep running. It also allows no
// breakaway, so CREATE_BREAKAWAY_FROM_JOB fails for such a command.
type commandTree struct {
	ops     treeOps
	process *os.Process
	pid     uint32
	// handle is a second handle of the command process. Windows gives pid to
	// no other process while it is open, also after cmd.Wait released the
	// handle of os.Process.
	handle windows.Handle
	// job holds the command and its descendants; 0 when there is none.
	job windows.Handle
	// uncontained is why a command with a timeout has no job.
	uncontained error
	mu          sync.Mutex
	// users counts who still needs the handles: the owner until release, and
	// a fallback, which may outlive its window.
	users int
}

// startCommandTree starts cmd. With contain, the command starts suspended,
// joins a new job and only then runs, so that no process it starts is outside
// the job. A command that cannot join a job still runs; containment reports
// why. A command that cannot be resumed is killed, and the returned error
// wraps errCommandResume.
//
// Workaround: os/exec closes the thread handle of the new process, and
// syscall.SysProcAttr cannot name a job for CreateProcess
// (PROC_THREAD_ATTRIBUTE_JOB_LIST), so the helper starts the command
// suspended and finds its thread in a thread snapshot to resume it. It applies
// to commands with a timeout only. Remove it when os/exec can start a process
// in a job.
func startCommandTree(cmd *exec.Cmd, contain bool) (*commandTree, error) {
	ops := nativeTreeOps
	t := &commandTree{ops: ops, users: 1}
	if !contain {
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		t.process, t.pid = cmd.Process, uint32(cmd.Process.Pid)
		return t, nil
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	job, jobErr := ops.createJob()
	if err := cmd.Start(); err != nil {
		if jobErr == nil {
			ops.closeHandle(job)
		}
		return nil, err
	}
	t.process, t.pid = cmd.Process, uint32(cmd.Process.Pid)
	handleErr := cmd.Process.WithHandle(func(handle uintptr) {
		if dup, err := ops.duplicateHandle(windows.Handle(handle)); err == nil {
			t.handle = dup
		}
		if jobErr != nil {
			return
		}
		if err := ops.assignToJob(job, windows.Handle(handle)); err != nil {
			ops.closeHandle(job)
			jobErr = fmt.Errorf("assign to job: %w", err)
			return
		}
		t.job = job
	})
	switch {
	case jobErr != nil:
		t.uncontained = jobErr
	case handleErr != nil:
		ops.closeHandle(job)
		t.uncontained = fmt.Errorf("process handle: %w", handleErr)
	}
	if err := ops.resume(t.pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.release()
		// %v: the Win32 error must not select the start failure reason.
		return nil, fmt.Errorf("%w: %v", errCommandResume, err)
	}
	return t, nil
}

// containment returns why a command with a timeout is not in a job, or nil.
func (t *commandTree) containment() error { return t.uncontained }

func (t *commandTree) hold() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.users++
}

// release closes the handles of the tree once nothing uses them. It signals
// no process.
func (t *commandTree) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.users--
	if t.users > 0 {
		return
	}
	for _, h := range []windows.Handle{t.job, t.handle} {
		if h != 0 {
			t.ops.closeHandle(h)
		}
	}
}

// terminate ends the command and every process that it started. It terminates
// the job; when that fails or leaves a process running, or when there is no
// job, it ends the processes one by one (endProcesses). No path signals a
// process by its ID alone, so a process that reuses an ID is never signaled.
// The direct child is killed last whatever the outcome, so that the exec
// ends.
func (t *commandTree) terminate() cleanupReport {
	// The fallback can outlive this call, so it releases its own hold.
	t.hold()
	report := cleanupTree(t.terminateJob, func(ctx context.Context) error {
		defer t.release()
		return t.endProcesses(ctx)
	}, t.ops.fallbackWindow)
	if report == (cleanupReport{}) {
		// The fallback did not run.
		t.release()
	}
	_ = t.process.Kill()
	return report
}

// cleanupTree runs primary and, when it fails, fallback. It waits for the
// fallback for at most window: the fallback gets a context that ends then, and
// cleanupTree returns when the window ends even if the fallback ignores its
// context. The report is empty exactly when primary succeeded.
func cleanupTree(primary func() error, fallback func(context.Context) error, window time.Duration) cleanupReport {
	primaryErr := primary()
	if primaryErr == nil {
		return cleanupReport{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), window)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fallback(ctx) }()
	var fallbackErr error
	select {
	case fallbackErr = <-done:
	case <-ctx.Done():
		select {
		case fallbackErr = <-done:
		default:
			fallbackErr = fmt.Errorf("did not finish within %v", window)
		}
	}
	if fallbackErr == nil {
		return cleanupReport{recovered: primaryErr}
	}
	return cleanupReport{unresolved: errors.Join(primaryErr, fmt.Errorf("fallback cleanup: %w", fallbackErr))}
}

// terminateJob terminates the job and waits until it holds no process.
func (t *commandTree) terminateJob() error {
	if t.job == 0 {
		return fmt.Errorf("the command is not in a job: %w", t.uncontained)
	}
	if err := t.ops.terminateJob(t.job); err != nil {
		return fmt.Errorf("terminate job: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), jobDrainTimeout)
	defer cancel()
	return t.drainJob(ctx)
}

// drainJob waits until the job holds no process or ctx ends.
func (t *commandTree) drainJob(ctx context.Context) error {
	for {
		pids, err := t.ops.jobProcesses(t.job)
		if err != nil {
			return fmt.Errorf("list the processes of the job: %w", err)
		}
		if len(pids) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("processes of the job that still run: %d", len(pids))
		case <-time.After(endPollInterval):
		}
	}
}

// endProcesses is the fallback cleanup. With a job it ends the members of the
// job, which include the processes whose parent exited. Without a job it can
// only follow parent process IDs from the command.
func (t *commandTree) endProcesses(ctx context.Context) error {
	if t.job != 0 {
		return t.endJobMembers(ctx)
	}
	return t.endDescendants(ctx)
}

// endJobMembers terminates each process of the job through a handle, and only
// after the handle shows that the process is in the job.
func (t *commandTree) endJobMembers(ctx context.Context) error {
	var failures []error
	for range treeRounds {
		pids, err := t.ops.jobProcesses(t.job)
		if err != nil {
			return fmt.Errorf("list the processes of the job: %w", err)
		}
		failures = nil
		for _, pid := range pids {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := t.endJobMember(pid); err != nil {
				failures = append(failures, err)
			}
		}
		// Bound the wait of one round, so that later rounds still run.
		roundCtx, cancel := context.WithTimeout(ctx, jobDrainTimeout/treeRounds)
		err = t.drainJob(roundCtx)
		cancel()
		if err == nil {
			return nil
		}
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

func (t *commandTree) endJobMember(pid uint32) error {
	h, err := t.ops.openProcess(pid, windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE)
	if err != nil {
		if processGone(err) {
			return nil
		}
		return fmt.Errorf("open process %d: %w", pid, err)
	}
	defer t.ops.closeHandle(h)
	member, err := t.ops.inJob(h, t.job)
	if err != nil {
		return fmt.Errorf("check the job of process %d: %w", pid, err)
	}
	// Outside the job: the member ended and the ID names another process.
	if !member {
		return nil
	}
	if err := t.ops.terminateProcess(h); err != nil && !t.ops.processEnded(h) {
		return fmt.Errorf("terminate process %d: %w", pid, err)
	}
	return nil
}

// endDescendants terminates the command and the descendants that parent
// process IDs still link to it. It holds a handle of every process that it
// verifies, so that the ID stays with that process until the end of the
// cleanup. A descendant whose parent already exited has no link to the command
// and is not found.
func (t *commandTree) endDescendants(ctx context.Context) error {
	if t.handle == 0 {
		return errors.New("no handle of the command process")
	}
	held := map[uint32]windows.Handle{t.pid: t.handle}
	defer func() {
		for pid, h := range held {
			if pid != t.pid {
				t.ops.closeHandle(h)
			}
		}
	}()
	identify := func(pid uint32) (int64, error) {
		h, known := held[pid]
		if !known {
			var err error
			h, err = t.ops.openProcess(pid, windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE)
			if err != nil {
				if processGone(err) {
					return 0, nil
				}
				return 0, fmt.Errorf("open process %d: %w", pid, err)
			}
			held[pid] = h
		}
		return t.ops.createdAt(h)
	}
	var failures []error
	reported := map[string]bool{}
	fail := func(err error) {
		// Later rounds repeat a persistent failure; record it once.
		if !reported[err.Error()] {
			reported[err.Error()] = true
			failures = append(failures, err)
		}
	}
	handled := map[uint32]bool{}
	var terminating []uint32
	for range treeRounds {
		before, err := t.ops.snapshot()
		if err != nil {
			fail(err)
			break
		}
		if _, err := processTreeFrom(t.pid, before, identify); err != nil {
			fail(err)
		}
		// An ID can move to another process between the first snapshot and
		// the open of its handle. A second snapshot, taken while the handles
		// keep the IDs, confirms the parent of each process.
		after, err := t.ops.snapshot()
		if err != nil {
			fail(err)
			break
		}
		tree, err := processTreeFrom(t.pid, confirmedChildren(before, after), identify)
		if err != nil {
			fail(err)
		}
		added := 0
		for _, pid := range tree {
			if handled[pid] {
				continue
			}
			handled[pid] = true
			added++
			if err := t.endHeld(pid, held[pid]); err != nil {
				fail(err)
				continue
			}
			terminating = append(terminating, pid)
		}
		if added == 0 || ctx.Err() != nil {
			break
		}
	}
	// Termination is asynchronous: wait for the processes that took it. A
	// failed one is reported already and would only use up the window.
	waitCtx, cancel := context.WithTimeout(ctx, jobDrainTimeout)
	defer cancel()
	for _, pid := range terminating {
		for !t.ops.processEnded(held[pid]) {
			select {
			case <-waitCtx.Done():
				return errors.Join(append(failures, fmt.Errorf("process %d still runs", pid))...)
			case <-time.After(endPollInterval):
			}
		}
	}
	return errors.Join(failures...)
}

// endHeld terminates the process pid, whose identity handle is identity.
func (t *commandTree) endHeld(pid uint32, identity windows.Handle) error {
	h := identity
	// The handle of the command has all access; the others only identify.
	if pid != t.pid {
		var err error
		h, err = t.ops.openProcess(pid, windows.PROCESS_TERMINATE|windows.SYNCHRONIZE)
		if err != nil {
			if processGone(err) || t.ops.processEnded(identity) {
				return nil
			}
			return fmt.Errorf("open process %d: %w", pid, err)
		}
		defer t.ops.closeHandle(h)
	}
	if err := t.ops.terminateProcess(h); err != nil && !t.ops.processEnded(identity) {
		return fmt.Errorf("terminate process %d: %w", pid, err)
	}
	return nil
}

// confirmedChildren returns the parent links that both snapshots list.
func confirmedChildren(before, after map[uint32][]uint32) map[uint32][]uint32 {
	confirmed := map[uint32][]uint32{}
	for parent, children := range before {
		for _, c := range children {
			if slices.Contains(after[parent], c) {
				confirmed[parent] = append(confirmed[parent], c)
			}
		}
	}
	return confirmed
}

func kill(p *os.Process) {
	_ = p.Kill()
}

// processGroupAlive is never consulted on Windows because forceAfterTerminate
// is false; taskkill ends the tree at once.
func processGroupAlive(*os.Process) bool { return false }

// processExited reports whether the direct child has ended, which happens
// before cmd.Wait drains the output pipes that a descendant may still hold.
// The shared timeout code uses it so that a command whose direct child ended
// before the deadline is not timed out, and its exit code is not reported
// with timed_out set, while Wait finishes.
//
// The child can have ended while os.Process still holds an open handle: from
// the moment the process object becomes signaled until Wait releases the
// handle. The handle is the only way to tell that apart from a running
// child, because os.Process.Signal returns syscall.EWINDOWS for any signal
// except Kill in both states. So processExited borrows the handle through
// os.Process.WithHandle, which guarantees that the handle refers to this
// process (no PID reuse) until the callback returns, and polls it with
// WaitForSingleObject and a zero timeout. Once Wait released the handle,
// WithHandle returns an error and the process has ended.
//
// os.ErrNoHandle means that this os.Process has no handle, which does not
// happen for a process that cmd.Start created on Windows. The fallback reads
// the state with signal 0: it returns os.ErrProcessDone or syscall.EINVAL
// after Wait. That fallback cannot see a child that ended but is not yet
// waited for, so it is the previous behavior and not a goal.
// TestProcessExited pins all of these outcomes.
func processExited(p *os.Process) bool {
	exited := false
	err := p.WithHandle(func(handle uintptr) {
		// An unreadable state counts as running: the timeout then ends the
		// command as it did before this probe existed.
		event, waitErr := windows.WaitForSingleObject(windows.Handle(handle), 0)
		exited = waitErr == nil && event == windows.WAIT_OBJECT_0
	})
	switch {
	case err == nil:
		return exited
	case errors.Is(err, os.ErrNoHandle):
		sigErr := p.Signal(syscall.Signal(0))
		return errors.Is(sigErr, os.ErrProcessDone) || errors.Is(sigErr, syscall.EINVAL)
	default:
		// os.ErrProcessDone, or the unexported error that Wait leaves: Wait
		// or Release already released the handle.
		return true
	}
}

// exitStatus keeps the full 32-bit exit code; Windows has no signals.
func exitStatus(state *os.ProcessState) (code int64, signal int32, signaled bool) {
	if ws, ok := state.Sys().(syscall.WaitStatus); ok {
		return int64(ws.ExitCode), 0, false
	}
	return int64(state.ExitCode()), 0, false
}

// treeOps holds the Win32 calls of commandTree so that a test can replace
// them with a double and cover failures that no native command causes on
// demand.
type treeOps struct {
	// createJob creates a job without limits.
	createJob       func() (windows.Handle, error)
	duplicateHandle func(h windows.Handle) (windows.Handle, error)
	assignToJob     func(job, process windows.Handle) error
	// resume runs the threads of a process that started suspended.
	resume       func(pid uint32) error
	terminateJob func(job windows.Handle) error
	// jobProcesses lists the IDs of the processes that run in the job.
	jobProcesses func(job windows.Handle) ([]uint32, error)
	inJob        func(process, job windows.Handle) (bool, error)
	openProcess  func(pid, access uint32) (windows.Handle, error)
	// createdAt returns the creation time of a process in 100 ns units.
	createdAt func(process windows.Handle) (int64, error)
	// snapshot maps each process ID to the IDs of its children.
	snapshot         func() (map[uint32][]uint32, error)
	terminateProcess func(process windows.Handle) error
	// processEnded reports whether the process of the handle has exited.
	processEnded func(process windows.Handle) bool
	closeHandle  func(h windows.Handle)
	// fallbackWindow is how long terminate waits for the fallback cleanup.
	fallbackWindow time.Duration
}

// nativeTreeOps is the production set of calls.
var nativeTreeOps = treeOps{
	createJob: func() (windows.Handle, error) {
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			return 0, fmt.Errorf("create job object: %w", err)
		}
		return job, nil
	},
	duplicateHandle: func(h windows.Handle) (windows.Handle, error) {
		var dup windows.Handle
		current := windows.CurrentProcess()
		err := windows.DuplicateHandle(current, h, current, &dup, 0, false, windows.DUPLICATE_SAME_ACCESS)
		return dup, err
	},
	assignToJob: windows.AssignProcessToJobObject,
	resume:      resumeProcess,
	terminateJob: func(job windows.Handle) error {
		return windows.TerminateJobObject(job, 1)
	},
	jobProcesses: jobProcesses,
	inJob:        processInJob,
	openProcess: func(pid, access uint32) (windows.Handle, error) {
		return windows.OpenProcess(access, false, pid)
	},
	createdAt: func(process windows.Handle) (int64, error) {
		var created, exited, kernel, user windows.Filetime
		if err := windows.GetProcessTimes(process, &created, &exited, &kernel, &user); err != nil {
			return 0, fmt.Errorf("get process times: %w", err)
		}
		return created.Nanoseconds() / 100, nil
	},
	snapshot: snapshotChildren,
	terminateProcess: func(process windows.Handle) error {
		return windows.TerminateProcess(process, 1)
	},
	processEnded: func(process windows.Handle) bool {
		ev, err := windows.WaitForSingleObject(process, 0)
		return err == nil && ev == windows.WAIT_OBJECT_0
	},
	closeHandle:    func(h windows.Handle) { _ = windows.CloseHandle(h) },
	fallbackWindow: treeFallbackTimeout,
}

// resumeProcess resumes every thread of the process pid. A process that
// started suspended has its initial thread only, unless other software
// injected one, for which a resume does nothing.
func resumeProcess(pid uint32) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("thread snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)
	var e windows.ThreadEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	resumed := 0
	for err = windows.Thread32First(snap, &e); err == nil; err = windows.Thread32Next(snap, &e) {
		if e.OwnerProcessID != pid {
			continue
		}
		thread, openErr := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, e.ThreadID)
		if openErr != nil {
			return fmt.Errorf("open thread: %w", openErr)
		}
		_, resumeErr := windows.ResumeThread(thread)
		_ = windows.CloseHandle(thread)
		if resumeErr != nil {
			return fmt.Errorf("resume thread: %w", resumeErr)
		}
		resumed++
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return fmt.Errorf("enumerate threads: %w", err)
	}
	if resumed == 0 {
		return errors.New("no thread to resume")
	}
	return nil
}

// jobProcesses returns the IDs of the processes that run in job.
func jobProcesses(job windows.Handle) ([]uint32, error) {
	// JOBOBJECT_BASIC_PROCESS_ID_LIST: two 32-bit counts (assigned and
	// listed), then one pointer-sized ID per listed process.
	const header = int(8 / unsafe.Sizeof(uintptr(0)))
	for capacity := 64; ; capacity *= 2 {
		buf := make([]uintptr, header+capacity)
		err := windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList,
			uintptr(unsafe.Pointer(&buf[0])), uint32(len(buf))*uint32(unsafe.Sizeof(buf[0])), nil)
		if errors.Is(err, windows.ERROR_MORE_DATA) {
			continue
		}
		if err != nil {
			return nil, err
		}
		counts := (*[2]uint32)(unsafe.Pointer(&buf[0]))
		pids := make([]uint32, 0, counts[1])
		for _, id := range buf[header : header+int(counts[1])] {
			pids = append(pids, uint32(id))
		}
		return pids, nil
	}
}

// procIsProcessInJob has no wrapper in golang.org/x/sys/windows.
var procIsProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

func processInJob(process, job windows.Handle) (bool, error) {
	var result int32
	ok, _, err := procIsProcessInJob.Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&result)))
	if ok == 0 {
		return false, err
	}
	return result != 0, nil
}

// processGone reports whether an OpenProcess error says that no process has
// the ID anymore. Windows returns ERROR_INVALID_PARAMETER for an ID that no
// process holds. Any other error (for example ERROR_ACCESS_DENIED) leaves the
// process in an unknown state.
func processGone(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_PARAMETER) || errors.Is(err, windows.ERROR_NOT_FOUND)
}

// snapshotChildren maps each running process ID to the IDs of its children.
func snapshotChildren() (map[uint32][]uint32, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("process snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)
	return processChildren(snap, windows.Process32First, windows.Process32Next)
}

// processTreeFrom walks children from root and verifies each process with
// lookup, which returns the creation time of a process, zero without an error
// when the process is confirmed gone, or an error when the identity is
// unknown. A confirmed-gone process is dropped silently. A process whose
// lookup fails is never added to the tree, because an unverified process must
// not be assigned to a job or terminated; the failure goes to the error
// result instead. The lookup is a parameter so that a test can inject
// failures that no native process causes on demand.
func processTreeFrom(root uint32, children map[uint32][]uint32, lookup func(pid uint32) (int64, error)) ([]uint32, error) {
	var unresolved []error
	tree := []uint32{root}
	rootStart, err := lookup(root)
	if err != nil {
		// Without the start time of root no descendant can be verified, so
		// the walk keeps root only.
		unresolved = append(unresolved, fmt.Errorf("identify process %d: %w", root, err))
	}
	start := map[uint32]int64{root: rootStart}
	for i := 0; i < len(tree); i++ {
		parent := tree[i]
		for _, c := range children[parent] {
			if _, seen := start[c]; seen {
				continue
			}
			if start[parent] == 0 {
				// The parent is gone or unverified (reported above for
				// root), so its children are not verified.
				continue
			}
			t, err := lookup(c)
			if err != nil {
				unresolved = append(unresolved, fmt.Errorf("identify process %d: %w", c, err))
				continue
			}
			if t == 0 || t < start[parent] {
				continue
			}
			start[c] = t
			tree = append(tree, c)
		}
	}
	return tree, errors.Join(unresolved...)
}

func processChildren(snap windows.Handle, first, next func(windows.Handle, *windows.ProcessEntry32) error) (map[uint32][]uint32, error) {
	children := map[uint32][]uint32{}
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	err := first(snap, &e)
	for ; err == nil; err = next(snap, &e) {
		if e.ProcessID != e.ParentProcessID {
			children[e.ParentProcessID] = append(children[e.ParentProcessID], e.ProcessID)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, fmt.Errorf("enumerate processes: %w", err)
	}
	return children, nil
}
