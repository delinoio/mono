// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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

// treeRounds is how often terminateTree walks the process tree. A process
// that an unassigned tree member starts during a walk joins no job, so a
// second walk picks it up; children of assigned processes join the job by
// themselves.
const treeRounds = 3

// taskkillCleanupTimeout bounds the taskkill fallback of terminate. The exec
// timeout callback holds the lock that the worker needs to publish the
// terminal event, so a taskkill that stalls (for example on a hung process
// that it cannot open) must not hold the exec past this window. taskkill
// normally ends within a fraction of a second.
const taskkillCleanupTimeout = 5 * time.Second

// treeCleanup selects the functions that terminate uses. The fields are
// replaceable so that a test can cover a failed job cleanup and a stalled
// fallback without a native process tree.
type treeCleanup struct {
	// tree ends the tree of root through a job object.
	tree func(root uint32) error
	// taskkill is the fallback; it must return soon after its context ends.
	taskkill func(ctx context.Context, pid int)
	// window is how long terminate waits for the fallback.
	window time.Duration
}

// nativeTreeCleanup is the production selection.
var nativeTreeCleanup = treeCleanup{
	tree:     terminateTree,
	taskkill: taskkillTree,
	window:   taskkillCleanupTimeout,
}

// terminate ends the process tree of p through a job object: it assigns p
// and every descendant to a new job with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
// and terminates the job, so children that the tree starts meanwhile die
// too. The shared exec code has no hook between process creation and the
// command's first instruction, so the job is created at the timeout and
// finds the tree by parent process ID; a descendant whose parent already
// exited is no longer linked to the tree and survives. taskkill /T /F
// remains the fallback when job cleanup fails or leaves a process that it
// could neither assign to the job nor terminate (see terminateTree). The
// fallback runs for at most taskkillCleanupTimeout, after which the direct
// child is killed regardless, so that a stalled taskkill cannot delay the
// terminal event of the exec.
func terminate(p *os.Process) {
	terminateWith(nativeTreeCleanup, p)
}

func terminateWith(c treeCleanup, p *os.Process) {
	cleanupTree(p.Pid, c.tree, c.taskkill, c.window)
	_ = p.Kill()
}

// cleanupTree ends the tree of pid with tree and runs the taskkill fallback
// when tree reports an error. It waits for the fallback for at most window:
// the fallback gets a context that ends then, and cleanupTree returns when
// the window ends even if the fallback ignores its context. The caller then
// goes on to kill the direct child. The functions are parameters so that a
// test can select the fallback without a native process tree.
func cleanupTree(pid int, tree func(root uint32) error, taskkill func(ctx context.Context, pid int), window time.Duration) {
	if err := tree(uint32(pid)); err == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), window)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		taskkill(ctx, pid)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		slog.Warn("taskkill fallback did not finish within the cleanup window; killing the direct child",
			"pid", pid, "window", window)
	}
}

// taskkillTree ends the tree of pid with taskkill /T /F. A context that ends
// kills the taskkill process. The error is logged and otherwise ignored: the
// caller kills the direct child next whatever taskkill reports.
func taskkillTree(ctx context.Context, pid int) {
	if err := exec.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run(); err != nil {
		slog.Warn("taskkill fallback failed", "pid", pid, "error", err)
	}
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

// treeOps holds the Win32 calls of terminateTree so that a test can replace
// them with a double and cover failures that no native command tree causes on
// demand.
type treeOps struct {
	// createJob creates a job with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE.
	createJob   func() (windows.Handle, error)
	processTree func(root uint32) ([]uint32, error)
	// openProcess opens pid with the rights that terminateTree needs: assign,
	// terminate and wait.
	openProcess      func(pid uint32) (windows.Handle, error)
	assignToJob      func(job, process windows.Handle) error
	terminateProcess func(process windows.Handle) error
	// processEnded reports whether the process of the handle has exited.
	processEnded func(process windows.Handle) bool
	terminateJob func(job windows.Handle) error
	closeHandle  func(h windows.Handle)
}

// nativeTreeOps is the production set of calls.
var nativeTreeOps = treeOps{
	createJob: func() (windows.Handle, error) {
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			return 0, fmt.Errorf("create job object: %w", err)
		}
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
			_ = windows.CloseHandle(job)
			return 0, fmt.Errorf("set job limits: %w", err)
		}
		return job, nil
	},
	processTree: processTree,
	openProcess: func(pid uint32) (windows.Handle, error) {
		return windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
	},
	assignToJob: windows.AssignProcessToJobObject,
	terminateProcess: func(process windows.Handle) error {
		return windows.TerminateProcess(process, 1)
	},
	processEnded: func(process windows.Handle) bool {
		ev, err := windows.WaitForSingleObject(process, 0)
		return err == nil && ev == windows.WAIT_OBJECT_0
	},
	terminateJob: func(job windows.Handle) error {
		return windows.TerminateJobObject(job, 1)
	},
	closeHandle: func(h windows.Handle) { _ = windows.CloseHandle(h) },
}

// processGone reports whether an OpenProcess error says that no process has
// the ID anymore. Windows returns ERROR_INVALID_PARAMETER for an ID that no
// process holds. Any other error (for example ERROR_ACCESS_DENIED) leaves the
// process in an unknown state.
func processGone(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_PARAMETER) || errors.Is(err, windows.ERROR_NOT_FOUND)
}

// terminateTree terminates the process root and its descendants. It returns
// an error when the job cleanup is not complete, so that terminate runs the
// taskkill fallback: a failure to enumerate the tree, a failed identity
// lookup of a process (the process is then neither assigned to the job nor
// terminated, and the verified processes are still cleaned up), a process
// that is neither in the job nor terminated nor confirmed gone, and a failure
// to terminate the job. A process that exited meanwhile is not an error. The walk
// continues after such a failure, so the other processes and the job are
// still ended within treeRounds, and the returned error joins all failures,
// also when terminating the job succeeds.
func terminateTree(root uint32) error {
	return terminateTreeWith(nativeTreeOps, root)
}

func terminateTreeWith(ops treeOps, root uint32) error {
	job, err := ops.createJob()
	if err != nil {
		return err
	}
	defer ops.closeHandle(job)
	var unresolved []error
	assigned := map[uint32]bool{}
	lookupFailures := map[string]bool{}
	for range treeRounds {
		tree, err := ops.processTree(root)
		if err != nil {
			if len(tree) == 0 {
				// The enumeration failed; there is nothing to clean up.
				return errors.Join(append(unresolved, err)...)
			}
			// Some identity lookups failed. The verified tree is still
			// cleaned up, and the failure keeps the cleanup incomplete so
			// that terminate runs the taskkill fallback. Later rounds repeat
			// a persistent failure, so it is recorded once.
			if msg := err.Error(); !lookupFailures[msg] {
				lookupFailures[msg] = true
				unresolved = append(unresolved, err)
			}
		}
		added := 0
		for _, pid := range tree {
			if assigned[pid] {
				continue
			}
			assigned[pid] = true
			h, err := ops.openProcess(pid)
			if err != nil {
				if !processGone(err) {
					unresolved = append(unresolved, fmt.Errorf("open process %d: %w", pid, err))
				}
				continue
			}
			if err := ops.assignToJob(job, h); err != nil {
				// A process that cannot join the job ends on its own. It is
				// unresolved when the termination fails and the process still
				// runs.
				if termErr := ops.terminateProcess(h); termErr != nil && !ops.processEnded(h) {
					unresolved = append(unresolved, fmt.Errorf("process %d: assign to job: %w; terminate: %w", pid, err, termErr))
				}
			}
			ops.closeHandle(h)
			added++
		}
		if added == 0 {
			break
		}
	}
	if !assigned[root] {
		return errors.Join(append(unresolved, fmt.Errorf("process %d is not running", root))...)
	}
	if err := ops.terminateJob(job); err != nil {
		unresolved = append(unresolved, fmt.Errorf("terminate job: %w", err))
	}
	return errors.Join(unresolved...)
}

// processTree returns root and its descendants by parent process ID. A
// descendant must have started after its parent, so a reused parent ID does
// not pull in unrelated processes.
//
// The returned tree holds only processes whose identity was verified. When
// the identity lookup of a process fails for a reason other than a confirmed
// exit, the process is left out of the tree and the returned error, which
// joins every such failure, reports the cleanup as incomplete; the tree is
// still returned so that the caller ends the verified processes. An error
// with an empty tree means that the enumeration itself failed.
func processTree(root uint32) ([]uint32, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("process snapshot: %w", err)
	}
	defer windows.CloseHandle(snap)
	children, err := processChildren(snap, windows.Process32First, windows.Process32Next)
	if err != nil {
		return nil, err
	}
	return processTreeFrom(root, children, startTime)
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
		// the walk keeps root only; terminateTree still ends root itself.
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

// startTime returns the creation time of a process in 100 ns units. It
// returns zero and no error when the process is confirmed gone (processGone).
// Any other failure of OpenProcess or GetProcessTimes (for example
// ERROR_ACCESS_DENIED) leaves the identity unknown and is returned, so that a
// caller does not treat an unverifiable process as an exited one.
func startTime(pid uint32) (int64, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		if processGone(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("open process %d: %w", pid, err)
	}
	defer windows.CloseHandle(h)
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		if processGone(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("get process times %d: %w", pid, err)
	}
	return created.Nanoseconds() / 100, nil
}
