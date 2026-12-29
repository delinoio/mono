// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"syscall"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"golang.org/x/sys/unix"
)

const supported = true

var (
	sigStop = syscall.SIGSTOP
	sigCont = syscall.SIGCONT
	sigKill = syscall.SIGKILL
)

var hostGuestOS, hostBaseImage = func() (ownsandv1.GuestOs, ownsandv1.BaseImage) {
	if runtime.GOOS == "darwin" {
		return ownsandv1.GuestOs_GUEST_OS_MACOS, ownsandv1.BaseImage_BASE_IMAGE_MACOS
	}
	return ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.BaseImage_BASE_IMAGE_LINUX
}()

// psTimeout bounds one ps invocation.
const psTimeout = 5 * time.Second

// psWaitDelay bounds how long a ps probe waits for its output pipe to close
// after ps exits or its context ends. Without it, a descendant that inherited
// the pipe keeps Output blocked past psTimeout.
const psWaitDelay = time.Second

// runPS runs ps with args and returns its standard output. The wait for the
// output pipe is bounded by psWaitDelay, and a probe whose pipe stayed open
// reports exec.ErrWaitDelay, so the output is incomplete and never evidence.
func runPS(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "ps", args...)
	cmd.WaitDelay = psWaitDelay
	return cmd.Output()
}

// sendSignal is kill(2). Tests replace it to observe group signals without
// signaling real processes.
var sendSignal = syscall.Kill

// signalGroupID sends sig to every process of the process group pgid. A
// group that no longer exists is not an error: its workers ended on their
// own between the listing and the signal.
func signalGroupID(pgid int, sig syscall.Signal) error {
	if err := sendSignal(-pgid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// signalSandboxGroups sends sig to each exec worker group of groups that still
// belongs to the sandbox of the helper helperPID, according to the process
// listing procs. It continues after a failure so it can reach every group.
//
// A group ID is not an identity: after the last member of a worker group is
// gone, the host can give its ID to an unrelated group. A group therefore gets
// the signal only if a member that belongs to the sandbox (see
// inSandbox) is still in it immediately before the signal. A group without
// such a member ended, which is an expected outcome. The host has no portable
// way to check and signal a group in one step, so a group that ends and whose
// ID is assigned again between these two calls is not detected.
func signalSandboxGroups(procs []process, helperPID int, groups []int, sig syscall.Signal) error {
	members, unknown := sandboxMembers(procs, helperPID, groups)
	var errs []error
	for _, pgid := range groups {
		owned := false
		err := unknown[pgid]
		for _, p := range members[pgid] {
			member, memberErr := p.stillInGroup()
			if member {
				owned = true
				break
			}
			err = errors.Join(err, memberErr)
		}
		if !owned {
			if err != nil {
				errs = append(errs, fmt.Errorf("verify exec process group %d: %w", pgid, err))
			}
			continue
		}
		if err := signalGroupID(pgid, sig); err != nil {
			errs = append(errs, fmt.Errorf("signal exec process group %d: %w", pgid, err))
		}
	}
	return errors.Join(errs...)
}

// sandboxMembers returns, for each group of groups, its members in procs that
// belong to the sandbox of the helper. unknown holds, for each group, the
// lookup errors of processes that could not be classified, and the
// incomplete-inventory errors of a hidden parent of a worker of the group.
func sandboxMembers(procs []process, helperPID int, groups []int) (members map[int][]process, unknown map[int]error) {
	members, unknown = map[int][]process{}, map[int]error{}
	below, hidden := sandboxAncestry(procs, helperPID)
	for _, h := range hidden {
		for _, p := range procs {
			if p.pid == h.worker && slices.Contains(groups, p.pgid) {
				unknown[p.pgid] = errors.Join(unknown[p.pgid], h.err)
			}
		}
	}
	for _, p := range procs {
		pgid := p.pgid
		if p.unreadable {
			// The listing hides the group of this process, but the kernel
			// still reports it.
			var err error
			if pgid, err = getProcessGroup(p.pid); err != nil {
				continue
			}
		}
		if !slices.Contains(groups, pgid) {
			continue
		}
		owned, err := inSandbox(p.pid, helperPID, below)
		if err != nil {
			unknown[pgid] = errors.Join(unknown[pgid], err)
			continue
		}
		if owned {
			members[pgid] = append(members[pgid], process{pid: p.pid, pgid: pgid})
		}
	}
	return members, unknown
}

// hiddenParent describes an unreadable process whose parent link the listing
// hides, together with the readable worker that it parents and the walk could
// not reach from the helper.
type hiddenParent struct {
	pid    int
	worker int
	// err is the incomplete-inventory error of this parent. It is nil when the
	// parent is not in the session of the helper and so cannot be below it.
	err error
	// recovered is true when the session of the helper confirms the parent,
	// so that the walk can continue from it.
	recovered bool
}

// sessionConfirmedParents classifies each unreadable process that parents a
// readable process outside seen (the PIDs that the walk from the helper
// reached). A parent in the session of the helper can be below the helper
// behind its hidden parent link: it is recovered, and the inventory is
// incomplete. A parent of another session is unrelated. A parent whose
// session lookup failed has an unknown relation, so the inventory is
// incomplete and the parent is not recovered.
//
// descendantGroups (discovery), sandboxAncestry (signaling) and pendingWorker
// (the stop confirmation) share it, so every scan recovers the same inventory.
func sessionConfirmedParents(procs []process, seen map[int]bool, helperPID int) []hiddenParent {
	var out []hiddenParent
	for _, u := range unreachableUnreadableParents(procs, seen) {
		related, err := inHelperSession(u.pid, helperPID)
		switch {
		case err != nil:
			out = append(out, hiddenParent{pid: u.pid, worker: u.worker, err: fmt.Errorf("worker inventory is incomplete: process details of PID %d, the parent of worker PID %d, are unreadable: %w", u.pid, u.worker, err)})
		case related:
			out = append(out, hiddenParent{pid: u.pid, worker: u.worker, recovered: true, err: fmt.Errorf("worker inventory is incomplete: process details of PID %d, the parent of worker PID %d, are unreadable", u.pid, u.worker)})
		}
	}
	return out
}

// sandboxAncestry returns the PIDs below the helper in the parent-process
// tree, including the PIDs below an unreadable parent that the session of the
// helper confirms (see sessionConfirmedParents), and the hidden parents that
// make the inventory incomplete. A worker that left the session of the helper
// behind such a parent is below the helper too, so it belongs to the sandbox.
func sandboxAncestry(procs []process, helperPID int) (below map[int]bool, hidden []hiddenParent) {
	_, below = walkGroups(procs, []int{helperPID}, nil)
	hidden = sessionConfirmedParents(procs, below, helperPID)
	var roots []int
	for _, h := range hidden {
		if h.recovered {
			roots = append(roots, h.pid)
		}
	}
	if len(roots) > 0 {
		_, more := walkGroups(procs, roots, nil)
		for pid := range more {
			below[pid] = true
		}
	}
	return below, hidden
}

// inSandbox reports whether the process pid belongs to the sandbox of the
// helper: it is below the helper in the parent-process tree (below holds those
// PIDs), or it is in the session of the helper, where a worker stays after its
// parent ended.
func inSandbox(pid, helperPID int, below map[int]bool) (bool, error) {
	if below[pid] {
		return true, nil
	}
	return inHelperSession(pid, helperPID)
}

// descendantGroups returns the distinct process groups of the processes
// below rootPID in the parent-process tree, without the group of rootPID,
// the agent's own group and the groups 0 and 1. The result is sorted.
//
// When a process in a discovered group is unreadable, its stop cannot be
// confirmed, so the error is not nil. The error is also not nil when an
// unreadable process that can be below the helper (it is in the session of
// the helper) is the parent of a readable process that the walk did not
// reach: that parent link is hidden, so the inventory is incomplete. The walk
// then continues from the unreadable process, so the groups of the workers
// behind it are returned too. The groups that the walk found are
// still returned with that error, so that a cleanup can signal them. A caller
// that must not act on an unconfirmed inventory (a pause) ignores the groups
// whenever the error is not nil. An unreadable helper PID returns no groups.
func descendantGroups(ctx context.Context, rootPID int, list func(context.Context) ([]process, error)) ([]int, error) {
	if list == nil {
		list = listProcesses
	}
	procs, err := list(ctx)
	if err != nil {
		return nil, err
	}
	// The helper leads its own session and process group (see superviseGuest),
	// so rootPID is also the group of the helper.
	for _, p := range procs {
		if p.unreadable && p.pid == rootPID {
			return nil, fmt.Errorf("process details of helper PID %d are unreadable", rootPID)
		}
	}
	exclude := map[int]bool{0: true, 1: true, rootPID: true}
	if pgid, err := syscall.Getpgid(os.Getpid()); err == nil {
		exclude[pgid] = true
	}
	groupSet, seen := walkGroups(procs, []int{rootPID}, exclude)
	var errs []error
	// The walk ignores unreadable entries, because their parent is unknown,
	// so a readable worker whose parent is unreadable is not reachable from
	// the helper. Decide for each such parent whether it can be below the
	// helper and, if so, walk on from it.
	var roots []int
	for _, h := range sessionConfirmedParents(procs, seen, rootPID) {
		errs = append(errs, h.err)
		if h.recovered {
			roots = append(roots, h.pid)
		}
	}
	if len(roots) > 0 {
		more, _ := walkGroups(procs, roots, exclude)
		for g := range more {
			groupSet[g] = true
		}
	}
	groups := sortedGroups(groupSet)
	// An unreadable entry can still be a live member of a discovered group.
	tracked := make(map[int]bool, len(groups))
	for _, g := range groups {
		tracked[g] = true
	}
	for _, p := range procs {
		if !p.unreadable {
			continue
		}
		if err := confirmUnreadable(p, tracked); err != nil {
			errs = append(errs, err)
		}
	}
	return groups, errors.Join(errs...)
}

// unreadableParent is an unreadable process that is the parent of a readable
// process that the walk from the helper did not reach.
type unreadableParent struct {
	pid    int
	worker int
}

// unreachableUnreadableParents returns, sorted by PID, the unreadable
// processes that are the parent of a readable process outside seen. The
// worker field names the readable child with the lowest PID.
func unreachableUnreadableParents(procs []process, seen map[int]bool) []unreadableParent {
	unreadable := map[int]bool{}
	for _, p := range procs {
		if p.unreadable {
			unreadable[p.pid] = true
		}
	}
	found := map[int]int{}
	for _, p := range procs {
		if p.unreadable || seen[p.pid] || !unreadable[p.ppid] {
			continue
		}
		if w, ok := found[p.ppid]; !ok || p.pid < w {
			found[p.ppid] = p.pid
		}
	}
	out := make([]unreadableParent, 0, len(found))
	for pid, worker := range found {
		out = append(out, unreadableParent{pid: pid, worker: worker})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].pid < out[j].pid })
	return out
}

// getProcessSession looks up the session of a PID. Tests replace it to
// simulate sessions without real processes.
var getProcessSession = unix.Getsid

// inHelperSession reports whether a process is in the session of the helper.
// The helper leads its own session (see superviseGuest) and its workers
// inherit it. The enumeration uses it for an unreadable parent, whose own
// parent link the listing hides: a process in that session can be below the
// helper, while a process of another session (for example a
// root-owned parent that a restricted /proc mount hides) is unrelated. A
// process that no longer exists is not related. Another lookup error leaves
// the relation unknown and is returned, so that the inventory is reported as
// incomplete.
func inHelperSession(pid, helperPID int) (bool, error) {
	sid, err := getProcessSession(pid)
	if errors.Is(err, syscall.ESRCH) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("get session of PID %d: %w", pid, err)
	}
	return sid == helperPID, nil
}

// getProcessGroup looks up the process group of a PID. Tests replace it to
// simulate lookup failures that a real process cannot produce on demand.
var getProcessGroup = syscall.Getpgid

// confirmUnreadable classifies one process that the listing could not read.
// It returns nil when the process can be skipped and an error when the stop
// of a tracked worker cannot be confirmed. The process group of the entry
// decides:
//   - A process that no longer exists (ESRCH) vanished and is skipped.
//   - Another lookup error is returned, because membership is unknown.
//   - A process in a tracked group is a live worker without readable
//     details, so its stop cannot be confirmed and the result is an error.
//   - A process in another group is unrelated and is skipped.
//
// descendantGroups (enumeration) and pendingWorker (both confirmation scans)
// share it, so every scan applies the same rule.
func confirmUnreadable(p process, groups map[int]bool) error {
	pgid, err := getProcessGroup(p.pid)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get process group of unreadable PID %d: %w", p.pid, err)
	}
	if groups[pgid] {
		return fmt.Errorf("process details of worker PID %d in group %d are unreadable", p.pid, pgid)
	}
	return nil
}

// ownedGroups returns the groups of groups that belong to the sandbox
// according to procs. A group belongs to it when at least one current member
// belongs to the sandbox (see inSandbox). That member proves the group ID
// names a worker group and not an unrelated group that took the ID over, so
// every current member of the group, also one that was reparented to another
// process and fails the ancestry test itself, must be stopped. below holds the
// PIDs below the helper (see sandboxAncestry). When a lookup fails, it
// returns the process and the error.
func ownedGroups(procs []process, helperPID int, below map[int]bool, groups map[int]bool) (map[int]bool, process, error) {
	owned := map[int]bool{}
	for _, p := range procs {
		if p.unreadable || !groups[p.pgid] || owned[p.pgid] {
			continue
		}
		member, err := p.stillInGroup()
		if err != nil {
			return nil, p, err
		}
		if !member {
			continue
		}
		inside, err := inSandbox(p.pid, helperPID, below)
		if err != nil {
			return nil, p, err
		}
		if inside {
			owned[p.pgid] = true
		}
	}
	return owned, process{}, nil
}

// pendingWorker returns the first worker whose stop still needs confirmation.
// A zero process and a nil error mean that no workers remain unconfirmed.
// It adds to groups the groups that a listing shows below the helper.
//
// Each scan decides for each tracked group, from its own listing, whether the
// group belongs to the sandbox (see ownedGroups), then checks every current
// member of an owned group. Before it sends the stop again, it checks that
// the group still has a member that belongs to the sandbox.
func (v *vm) pendingWorker(ctx context.Context, groups map[int]bool) (process, error) {
	// Without a helper there is no process tree to find more groups in.
	if len(groups) == 0 && v.helper.pid == 0 {
		return process{}, nil
	}
	list := v.workerProcessList()
	observe := workerStopped
	if v.observeWorkerStopped != nil {
		observe = v.observeWorkerStopped
	}
	procs, err := list(ctx)
	if err != nil {
		return process{}, err
	}
	if err := v.workerScope(); err != nil {
		return process{}, err
	}
	if err := v.trackDescendants(ctx, procs, groups); err != nil {
		return process{}, err
	}
	confirmed := make(map[int]int)
	below, _ := sandboxAncestry(procs, v.helper.pid)
	owned, failed, err := ownedGroups(procs, v.helper.pid, below, groups)
	if err != nil {
		return failed, err
	}
	for _, p := range procs {
		if err := ctx.Err(); err != nil {
			return process{}, err
		}
		if p.unreadable {
			// The listing could not read this process. It matters only when
			// it belongs to a tracked worker group.
			if err := confirmUnreadable(p, groups); err != nil {
				return p, err
			}
			continue
		}
		if !groups[p.pgid] {
			continue
		}
		if !owned[p.pgid] {
			// The worker group ended and its ID names an unrelated group now.
			continue
		}
		member, err := p.stillInGroup()
		if err != nil {
			return p, err
		}
		if !member {
			continue
		}
		stopped, err := observe(ctx, p.pid)
		if err != nil {
			return p, fmt.Errorf("observe worker PID %d in group %d: %w", p.pid, p.pgid, err)
		}
		if err := ctx.Err(); err != nil {
			return p, err
		}
		if !stopped {
			member, err := p.stillInGroup()
			if err != nil || !member {
				return p, err
			}
			// A child forked after the first signal can still be running
			// in a discovered group. Send the stop again to reach it, as
			// long as a member of the sandbox keeps the group ID.
			stillOwned, err := groupHasSandboxMember(procs, v.helper.pid, below, p.pgid)
			if err != nil || !stillOwned {
				return p, err
			}
			var signalErr error
			if v.helper.signalWorkers == nil {
				if signalErr = v.workerScope(); signalErr == nil {
					signalErr = signalGroupID(p.pgid, sigStop)
				}
			} else {
				signalErr = v.signalWorkerGroups(ctx, []int{p.pgid}, sigStop)
			}
			if signalErr != nil {
				return p, fmt.Errorf("stop exec worker group %d again: %w", p.pgid, signalErr)
			}
			return p, nil
		}
		confirmed[p.pid] = p.pgid
	}

	// A member could fork after the first listing and before we observed it
	// stop. Check for members that did not appear in the confirmed set.
	procs, err = list(ctx)
	if err != nil {
		return process{}, err
	}
	if err := v.workerScope(); err != nil {
		return process{}, err
	}
	if err := v.trackDescendants(ctx, procs, groups); err != nil {
		return process{}, err
	}
	below, _ = sandboxAncestry(procs, v.helper.pid)
	owned, failed, err = ownedGroups(procs, v.helper.pid, below, groups)
	if err != nil {
		return failed, err
	}
	for _, p := range procs {
		if p.unreadable {
			// A worker that became unreadable after the first listing is
			// still unconfirmed. Classify it as the first scan does.
			if err := confirmUnreadable(p, groups); err != nil {
				return p, err
			}
			continue
		}
		if !groups[p.pgid] || confirmed[p.pid] == p.pgid {
			continue
		}
		if !owned[p.pgid] {
			continue
		}
		member, err := p.stillInGroup()
		if err != nil {
			return p, err
		}
		if member {
			return p, nil
		}
	}
	return process{}, nil
}

// groupHasSandboxMember reports whether the group pgid still has a current
// member in procs that belongs to the sandbox. below holds the PIDs below the
// helper.
func groupHasSandboxMember(procs []process, helperPID int, below map[int]bool, pgid int) (bool, error) {
	owned, _, err := ownedGroups(procs, helperPID, below, map[int]bool{pgid: true})
	return owned[pgid], err
}

// trackDescendants adds to groups the process group of every process that
// procs shows below the helper. A worker can move to a group that the first
// enumeration did not see, and the scans confirm only tracked groups; the
// scan then sends the stop to a new group like to any group with a running
// member. A descendant can also move to the group of the helper, which was
// stopped before it arrived, so that group is tracked then too.
//
// An incomplete inventory (see descendantGroups) is returned as an error,
// after the groups that were found are added.
func (v *vm) trackDescendants(ctx context.Context, procs []process, groups map[int]bool) error {
	helper := v.helper.pid
	// The PID of a reaped helper, or of one whose supervisor ended, can belong
	// to another process now, whose descendants are not the workers.
	if helper == 0 || v.hasExited() || v.exitUnconfirmed() {
		return nil
	}
	found, err := descendantGroups(ctx, helper, func(context.Context) ([]process, error) { return procs, nil })
	for _, pgid := range found {
		groups[pgid] = true
	}
	_, below := walkGroups(procs, []int{helper}, nil)
	for _, p := range procs {
		if p.pid != helper && p.pgid == helper && below[p.pid] {
			groups[helper] = true
		}
	}
	return err
}

// processStopped reports whether the process pid is stopped (by SIGSTOP) or
// dead, so that it starts no further child. A process that no longer exists
// counts as stopped.
//
// On Linux it reads the state of every thread from /proc. The main thread
// can report the stop before other threads stop. On macOS, and on Linux
// without a readable /proc, it reads the process state from `ps`. ctx bounds
// the `ps` command.
func processStopped(ctx context.Context, pid int) (bool, error) {
	if runtime.GOOS == "linux" {
		if stopped, err := procThreadsStopped(ctx, pid); err == nil {
			return stopped, nil
		} else if !errors.Is(err, errProcUnavailable) {
			return false, err
		}
	}
	return psStopped(ctx, pid)
}

// errProcUnavailable reports that /proc does not describe processes.
var errProcUnavailable = errors.New("/proc is unavailable")

// procThreadsStopped reports whether every thread of pid is stopped or dead
// according to /proc. A process that does not exist is stopped.
func procThreadsStopped(ctx context.Context, pid int) (bool, error) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		return false, errProcUnavailable
	}
	taskDir := "/proc/" + strconv.Itoa(pid) + "/task"
	tids, err := os.ReadDir(taskDir)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", taskDir, err)
	}
	for _, tid := range tids {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		data, err := os.ReadFile(taskDir + "/" + tid.Name() + "/stat")
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			// The thread ended between the listing and the read.
			continue
		}
		if err != nil {
			return false, fmt.Errorf("read thread state: %w", err)
		}
		state, err := parseProcStatState(data)
		if err != nil {
			return false, err
		}
		if !stateIsStopped(state) {
			return false, nil
		}
	}
	// A thread can start after the first listing and before its parent stops.
	current, err := os.ReadDir(taskDir)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", taskDir, err)
	}
	return slices.EqualFunc(tids, current, func(a, b os.DirEntry) bool {
		return a.Name() == b.Name()
	}), nil
}

// parseProcStatState returns the state letter of the contents of
// /proc/<pid>/stat: the first field after the last ')', because the command
// name between the parentheses can hold spaces and parentheses.
func parseProcStatState(data []byte) (byte, error) {
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return 0, errors.New("unexpected /proc stat format: no command name")
	}
	fields := bytes.Fields(data[end+1:])
	if len(fields) == 0 || len(fields[0]) != 1 {
		return 0, errors.New("unexpected /proc stat format: no state")
	}
	return fields[0][0], nil
}

// stateIsStopped reports whether a process state letter means that the
// process runs no code: stopped (T, t) or dead (Z, X, x).
func stateIsStopped(state byte) bool {
	switch state {
	case 'T', 't', 'Z', 'X', 'x':
		return true
	}
	return false
}

// psStopped reports whether `ps -o stat= -p pid` shows a stopped or dead
// process. Exit status 1 with blank stdout and stderr indicates that the
// process no longer exists, which counts as stopped. Other failures and
// successful probes without a state return an error.
func psStopped(ctx context.Context, pid int) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, psTimeout)
	defer cancel()
	out, err := runPS(ctx, "-o", "stat=", "-p", strconv.Itoa(pid))
	return psStoppedResult(out, err, ctx.Err())
}

func psStoppedResult(out []byte, err, ctxErr error) (bool, error) {
	// An incomplete probe (output pipe held open) proves nothing about the state.
	if errors.Is(err, exec.ErrWaitDelay) {
		return false, fmt.Errorf("ps: %w", err)
	}
	stat := bytes.TrimSpace(out)
	var exitErr *exec.ExitError
	missing := errors.As(err, &exitErr) && exitErr.ExitCode() == 1 &&
		len(stat) == 0 && len(bytes.TrimSpace(exitErr.Stderr)) == 0
	// The deadline invalidates a stop confirmation and can kill the command.
	// Keep a completed probe failure so the wait can report it with its timeout.
	if ctxErr != nil && (err == nil || missing || (exitErr != nil && exitErr.ExitCode() < 0)) {
		return false, fmt.Errorf("ps: %w", ctxErr)
	}
	if missing {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("ps: %w", err)
	}
	if len(stat) == 0 {
		return false, errors.New("ps: missing process state")
	}
	return stateIsStopped(stat[0]), nil
}

// stillInGroup verifies membership after the process listing, through
// getProcessGroup.
func (p process) stillInGroup() (bool, error) {
	pgid, err := getProcessGroup(p.pid)
	if errors.Is(err, syscall.ESRCH) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("get process group of PID %d: %w", p.pid, err)
	}
	return pgid == p.pgid, nil
}

// parseProcessList parses the output of `ps -A -o pid=,ppid=,pgid=`: three
// integer columns per line. A malformed line is an error, so that a changed
// output format never silently yields an empty tree.
func parseProcessList(out []byte) ([]process, error) {
	var procs []process
	for _, line := range bytes.Split(out, []byte("\n")) {
		fields := bytes.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 3 {
			return nil, fmt.Errorf("unexpected process list line with %d columns", len(fields))
		}
		var cols [3]int
		for i, f := range fields {
			n, err := strconv.Atoi(string(f))
			if err != nil {
				return nil, fmt.Errorf("unexpected process list column: %w", err)
			}
			cols[i] = n
		}
		procs = append(procs, process{pid: cols[0], ppid: cols[1], pgid: cols[2]})
	}
	return procs, nil
}

// walkGroups walks the parent links of the readable processes from roots. It
// returns the distinct process groups of the descendants that are not in
// exclude, and every PID that it reached, the roots included. An unreadable
// entry has no parent link, so the walk never reaches it.
func walkGroups(procs []process, roots []int, exclude map[int]bool) (groups, seen map[int]bool) {
	children := map[int][]process{}
	for _, p := range procs {
		if p.unreadable {
			continue
		}
		children[p.ppid] = append(children[p.ppid], p)
	}
	seen = map[int]bool{}
	groups = map[int]bool{}
	for _, r := range roots {
		seen[r] = true
	}
	queue := slices.Clone(roots)
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		for _, c := range children[pid] {
			if seen[c.pid] {
				continue
			}
			seen[c.pid] = true
			queue = append(queue, c.pid)
			if !exclude[c.pgid] {
				groups[c.pgid] = true
			}
		}
	}
	return groups, seen
}

func sortedGroups(groups map[int]bool) []int {
	out := make([]int, 0, len(groups))
	for g := range groups {
		out = append(out, g)
	}
	sort.Ints(out)
	return out
}

// parsePSProbe reads the output of `ps -o stat=,lstart= -p <pid>`. Exit status
// 1 with blank stdout and stderr means that the process does not exist. Any
// other failure, a probe whose output pipe stayed open, and a probe that the
// deadline ended prove nothing and return an error.
func parsePSProbe(out []byte, err, ctxErr error) (processProbe, error) {
	if errors.Is(err, exec.ErrWaitDelay) {
		return processProbe{}, fmt.Errorf("ps: %w", err)
	}
	text := bytes.TrimSpace(out)
	var exitErr *exec.ExitError
	missing := errors.As(err, &exitErr) && exitErr.ExitCode() == 1 &&
		len(text) == 0 && len(bytes.TrimSpace(exitErr.Stderr)) == 0
	if ctxErr != nil && (err == nil || missing || (exitErr != nil && exitErr.ExitCode() < 0)) {
		return processProbe{}, fmt.Errorf("ps: %w", ctxErr)
	}
	if missing {
		return processProbe{}, nil
	}
	if err != nil {
		return processProbe{}, fmt.Errorf("ps: %w", err)
	}
	fields := bytes.Fields(text)
	if len(fields) < 2 {
		return processProbe{}, errors.New("ps: missing process state or start time")
	}
	start := string(bytes.Join(fields[1:], []byte(" ")))
	return processProbe{exists: true, dead: fields[0][0] == 'Z', start: start}, nil
}
