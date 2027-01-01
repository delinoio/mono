// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/version"
	"github.com/delinoio/mono/internal/procgroup"
	"golang.org/x/sys/unix"
)

const (
	supervisorArg = "--ownsand-process-runtime-supervisor"
	controlFD     = 3
	replyFD       = 4
)

// The process runtime also runs inside Go test binaries. Dispatch the
// re-exec here so that both those binaries and ownsand-agent use the same
// supervisor.
func init() {
	if !version.IsDevelopment() || len(os.Args) < 3 || os.Args[1] != supervisorArg {
		return
	}
	control := os.NewFile(controlFD, "guest-helper-control")
	replies := os.NewFile(replyFD, "guest-helper-replies")
	for _, pipe := range []*os.File{control, replies} {
		info, err := pipe.Stat()
		if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
			fmt.Fprintln(os.Stderr, "processrt: guest supervisor requires inherited pipes")
			os.Exit(1)
		}
	}
	// These inherited descriptors belong only to the supervisor. In
	// particular, the guest must not inherit the supervisor's reply writer.
	unix.CloseOnExec(controlFD)
	unix.CloseOnExec(replyFD)
	cleanup := defaultGuestCleanup()
	cleanup.reservation, cleanup.reservationWriter = inheritedSessionReservation()
	initializeSupervisorCleanup(&cleanup)
	if _, err := superviseGuest(os.Args[2:], control, replies, cleanup); err != nil {
		if errors.Is(err, errGuestSessionIncomplete) {
			os.Exit(2)
		}
		_ = json.NewEncoder(replies).Encode(supervisorReply{Error: err.Error()})
		os.Exit(1)
	}
	os.Exit(0)
}

// supervisorWaitDelay bounds how long the reap of the supervisor waits for the
// output pipes of the supervisor and its helper to close; see startHelper.
const supervisorWaitDelay = time.Second

// supervisorDeathKillsHelper reports whether the kernel kills the helper when
// its supervisor dies, whatever the supervisor was doing. Linux sets a
// parent-death signal on the helper (see configureGuestHelper). macOS has no
// equivalent, so a supervisor that was killed there can leave the helper
// running.
const supervisorDeathKillsHelper = runtime.GOOS == "linux"

// supervisorCleanedUp reports whether the supervisor ended by its own exit,
// after its deferred cleanup reaped the helper or before any helper started.
// The supervisor exits with status 0 or 1 only on those paths (see init). A
// supervisor that a signal ended, including the agent's fallback kill, skipped
// that cleanup, and any other status (for example a Go runtime failure, which
// exits with 2) does not show that the cleanup ran.
func supervisorCleanedUp(state *os.ProcessState) bool {
	if state == nil || !state.Exited() {
		return false
	}
	code := state.ExitCode()
	return code == 0 || code == 1
}

// verifyHelperExit decides the verdict after a supervisor that did not clean
// up. A known identity is verified in the process table. A reported PID
// without its start time leaves cleanup unconfirmed. Linux's parent-death
// signal is sufficient only for startup abandoned before any PID was
// reported, when the agent has not sent the helper any execs.
func verifyHelperExit(ctx context.Context, id identifiedProcess, check helperExitCheck) helperExit {
	if !id.known() {
		if id.pid == 0 && supervisorDeathKillsHelper {
			return helperExitVerified
		}
		return helperExitUnconfirmed
	}
	return confirmHelperExit(ctx, id, check)
}

// defaultHelperExitCheck verifies through the process table and cleans up
// the helper's session after an abnormal supervisor exit.
func defaultHelperExitCheck(id identifiedProcess, reservation *os.File, keeper int, logger *slog.Logger) helperExitCheck {
	cleanup := guestCleanup{list: listProcesses}
	return helperExitCheck{
		probe: probeProcess,
		kill: func(ctx context.Context, _ int) error {
			err := cleanup.recoverSession(ctx, id, reservation, keeper)
			if err != nil {
				logger.Warn("guest session cleanup after supervisor exit failed", "helper_pid", id.pid, "error", err)
			}
			return err
		},
		cleanExitedSession: supervisorDeathKillsHelper,
		poll:               stopPoll,
	}
}

// processStart returns the start time that identifies the process pid.
func processStart(ctx context.Context, pid int) (string, error) {
	probe, err := probeProcess(ctx, pid)
	if err != nil {
		return "", err
	}
	if !probe.exists {
		return "", fmt.Errorf("process %d does not exist", pid)
	}
	return probe.start, nil
}

func startHelper(ctx context.Context, cmd *exec.Cmd, logger *slog.Logger) (helperProcess, helperEnd, error) {
	self, err := os.Executable()
	if err != nil {
		return helperProcess{}, neverStartedEnd(), err
	}
	controlRead, controlWrite, err := os.Pipe()
	if err != nil {
		return helperProcess{}, neverStartedEnd(), err
	}
	defer controlRead.Close()
	replyRead, replyWrite, err := os.Pipe()
	if err != nil {
		controlWrite.Close()
		return helperProcess{}, neverStartedEnd(), err
	}
	defer replyWrite.Close()
	sessionRead, sessionWrite, err := newSessionReservation()
	if err != nil {
		controlWrite.Close()
		replyRead.Close()
		return helperProcess{}, neverStartedEnd(), err
	}
	lifecycleSupervisor, lifecycleAgent, err := newSupervisorLifecycle()
	if err != nil {
		controlWrite.Close()
		replyRead.Close()
		if sessionRead != nil {
			sessionRead.Close()
			sessionWrite.Close()
		}
		return helperProcess{}, neverStartedEnd(), err
	}

	supervisor := exec.Command(self, append([]string{supervisorArg}, cmd.Args...)...)
	supervisor.Dir, supervisor.Env = cmd.Dir, cmd.Env
	supervisor.Stdout, supervisor.Stderr = cmd.Stdout, cmd.Stderr
	// A writer that is not an *os.File makes os/exec copy the output through a
	// pipe that the helper inherits, and Wait blocks until every holder of the
	// pipe is gone. A helper that outlived a killed supervisor holds it on
	// macOS (no parent-death signal), so the reap would wait for the helper and
	// the identity check that kills it would never run. WaitDelay bounds that
	// wait. Remove it when the helper can no longer outlive its supervisor.
	supervisor.WaitDelay = supervisorWaitDelay
	supervisor.ExtraFiles = []*os.File{controlRead, replyWrite}
	if sessionRead != nil {
		supervisor.ExtraFiles = append(supervisor.ExtraFiles, sessionRead, sessionWrite)
	}
	if lifecycleSupervisor != nil {
		supervisor.ExtraFiles = append(supervisor.ExtraFiles, lifecycleSupervisor)
	}
	// Keep the supervisor out of both the agent's and helper's process
	// groups. It must survive their signals long enough to reap the helper.
	procgroup.Set(supervisor)
	if err := supervisor.Start(); err != nil {
		// No supervisor started, so no helper did.
		controlWrite.Close()
		replyRead.Close()
		if sessionRead != nil {
			sessionRead.Close()
			sessionWrite.Close()
		}
		if lifecycleSupervisor != nil {
			lifecycleSupervisor.Close()
			lifecycleAgent.Close()
		}
		return helperProcess{}, neverStartedEnd(), err
	}
	// The agent retains only the control writer and reply reader. EOF on
	// the control pipe then reports an agent exit, including SIGKILL.
	controlRead.Close()
	replyWrite.Close()
	if sessionRead != nil {
		sessionRead.Close()
	}
	if lifecycleSupervisor != nil {
		lifecycleSupervisor.Close()
	}
	cleaning := func() bool { return supervisorCleanupStarted(lifecycleAgent) }
	killUnresponsive := func() {
		if !cleaning() {
			_ = supervisor.Process.Kill()
		}
	}
	// Keep the supervisor's first reply even when startup was abandoned. The
	// lock orders descriptor receipt and closure if startup readback races
	// with the exit verdict.
	var verdictMu sync.Mutex
	var observed *supervisorReply
	var verified bool
	// supervisorExited ends when wait has reaped the supervisor.
	supervisorExited := make(chan struct{})
	// startupRead ends when the read of the first reply returned.
	startupRead := make(chan struct{})
	channel := newSupervisorChannel(controlWrite, replyRead, supervisorSignalTimeout, func() {
		// The supervisor stopped answering signals. Treat it like a supervisor
		// that never answered startup: EOF on the control pipe makes a live
		// supervisor kill the helper, and SIGKILL covers a stuck one. Either
		// way the runtime learns how the supervisor ended and what that proves
		// about the helper; a killed supervisor leaves the helper's exit to be
		// verified by its identity.
		go reapUnresponsiveSupervisor(func() { controlWrite.Close() }, killUnresponsive, supervisorExited, supervisorReapGrace)
	})
	wait := func() {
		_ = supervisor.Wait()
		controlWrite.Close()
		channel.closeReplies(replyRead, startupRead, supervisorWaitDelay)
		if lifecycleAgent != nil {
			lifecycleAgent.Close()
		}
		close(supervisorExited)
	}
	// verdict is the proof that the original helper exited, for the reaped
	// supervisor. It needs the exit status of the supervisor, so call it after
	// supervisorExited ended.
	verdict := func(ctx context.Context) helperExit {
		verdictMu.Lock()
		defer verdictMu.Unlock()
		if verified {
			return helperExitVerified
		}
		result := helperExitVerified
		reply := observed
		if !supervisorCleanedUp(supervisor.ProcessState) {
			var id identifiedProcess
			var keeper int
			var keeperProcess *os.File
			if reply != nil {
				id, keeper = identifiedProcess{pid: reply.PID, start: reply.Start}, reply.KeeperPID
				keeperProcess = reply.keeperProcess
			}
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), supervisorCleanupBudget)
			defer cancel()
			result = verifyHelperExit(ctx, id, defaultHelperExitCheck(id, keeperProcess, keeper, logger))
			if !result.proven() {
				logger.Error("guest supervisor ended without confirmed cleanup", "supervisor_status", supervisor.ProcessState.String(), "helper_pid", id.pid, "helper_identity_known", id.known())
			}
		}
		verified = result.proven()
		if verified && sessionWrite != nil {
			sessionWrite.Close()
			if reply != nil && reply.keeperProcess != nil {
				reply.keeperProcess.Close()
			}
		}
		return result
	}
	done := make(chan helperExit, 1)
	go func() {
		wait()
		done <- verdict(context.Background())
	}()
	end := helperEnd{done: done, reconfirm: func(ctx context.Context) helperExit {
		select {
		case <-supervisorExited:
			return verdict(ctx)
		default:
			// A supervisor that still runs owns the helper.
			return helperExitUnconfirmed
		}
	}}
	// settled returns the end of a start that failed after the supervisor
	// started and is already over, for the caller to decide at once.
	settled := func() helperEnd {
		select {
		case verdict := <-done:
			ready := make(chan helperExit, 1)
			ready <- verdict
			return helperEnd{done: ready, reconfirm: end.reconfirm}
		case <-time.After(stopTimeout):
			// Linux may still own the helper while verification is retried.
			return end
		}
	}

	ready, err := awaitSupervisorReply(ctx, supervisorStartTimeout, func() (supervisorReply, error) {
		var reply supervisorReply
		defer close(startupRead)
		err := channel.decoder.Decode(&reply)
		if err == nil && reply.PID > 0 {
			verdictMu.Lock()
			defer verdictMu.Unlock()
			if verified {
				return reply, errHelperExited
			}
			if reply.KeeperPID > 0 {
				reply.keeperProcess, err = receiveSessionKeeper(sessionWrite)
			}
			observed = &reply
		}
		return reply, err
	})
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			// The supervisor may never reply. Return now and let a goroutine
			// own its cleanup: EOF on the control pipe makes a live
			// supervisor kill the helper, and SIGKILL covers a stuck one.
			// The exit of the supervisor ends the blocked decode. The caller
			// keeps the sandbox until end.done shows proof.
			go reapUnresponsiveSupervisor(func() { controlWrite.Close() }, killUnresponsive, supervisorExited, supervisorReapGrace)
			return helperProcess{}, end, err
		}
		controlWrite.Close()
		return helperProcess{}, settled(), fmt.Errorf("read guest supervisor startup: %w", err)
	}
	if ready.PID <= 0 {
		controlWrite.Close()
		end = settled()
		if ready.Error == "" {
			return helperProcess{}, end, errors.New("guest supervisor did not report a helper PID")
		}
		return helperProcess{}, end, fmt.Errorf("guest supervisor startup: %s", ready.Error)
	}
	if supervisorDeathKillsHelper {
		if ready.Start == "" {
			controlWrite.Close()
			return helperProcess{}, settled(), errors.New("guest supervisor did not report the helper start time")
		}
		if err := checkSessionReservation(ready.keeperProcess); err != nil {
			controlWrite.Close()
			return helperProcess{}, settled(), fmt.Errorf("guest supervisor did not establish a session reservation: %w", err)
		}
	}

	helper := helperProcess{pid: ready.PID, identity: identifiedProcess{pid: ready.PID, start: ready.Start}, signal: channel.signal}
	if ready.KeeperPID > 0 {
		helper.supervisorCleaning = cleaning
		helper.shutdownSupervisor = func() { _ = controlWrite.Close() }
		helper.excludeProcess = func(p process) bool {
			return p.pid == ready.KeeperPID && checkSessionReservation(ready.keeperProcess) == nil
		}
		configureWorkerOwnership(&helper, ready)
	}
	if runtime.GOOS == "linux" {
		// A Linux pause stops the helper alone before its group; see
		// vm.signalHelper. macOS has no such deadlock.
		helper.signalLeader = channel.signalLeader
	}
	return helper, end, nil
}

// guestEvent is what a guestWatch reports.
type guestEvent int

const (
	// guestHelperExited reports that the helper exited. It is not reaped yet.
	guestHelperExited guestEvent = iota
	// guestControlReadable reports data or EOF on the control pipe.
	guestControlReadable
	// guestControlClosed reports that the agent closed its end of the control
	// pipe, so the agent exited.
	guestControlClosed
)

// guestWatch waits for the first of the control pipe and the helper exit.
// Reporting the helper exit must not reap the helper, so that no signal can
// reach a reused PID.
type guestWatch interface {
	next() (guestEvent, error)
	close()
}

var errGuestSessionIncomplete = errors.New("guest session cleanup is incomplete")

// Keep the unreaped helper across attempts. Reaping it on an incomplete
// attempt would discard the session identity if the keeper also died.
func retryGuestSessionCleanup(ctx context.Context, budget time.Duration, attempt func(context.Context) error, retry func() bool) error {
	err := attempt(ctx)
	for err != nil && retry() {
		attemptCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), budget)
		err = attempt(attemptCtx)
		cancel()
	}
	return err
}

func superviseGuest(args []string, control, replies *os.File, cleanup guestCleanup) (state *os.ProcessState, result error) {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	// The helper leads a session of its own, and so also a process group of
	// its own (procgroup.Signal relies on that). Exec workers move to other
	// process groups but stay in the session, which identifies them after
	// the helper exited and their parent links are gone; see killSession.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	configureGuestHelper(cmd)
	keeper, err := launchGuestWithReservation(cmd, cleanup.reservation)
	if err != nil {
		return nil, err
	}
	if keeper > 0 {
		reservationWriter := cleanup.reservationWriter
		cleanup.list = filterProcesses(cleanup.list, func(p process) bool {
			return p.pid == keeper && checkReservationEndpoint(reservationWriter) == nil
		})
	}
	var exited, reported bool
	stopReaper := cleanup.startOrphanReaper(cmd.Process.Pid)
	defer func() {
		notifySupervisorCleanup(cleanup.lifecycle)
		stopReaper()
		ctx, cancel := context.WithTimeout(context.Background(), cleanup.budget)
		defer cancel()
		var workerErr error
		if !exited {
			workerErr = cleanup.killWorkers(ctx, cmd.Process.Pid, keeper > 0)
			// SIGKILL also ends a paused helper. Keep the child PID reserved
			// until all signals to its process group have finished.
			_ = procgroup.Signal(cmd.Process, syscall.SIGKILL)
		}
		// Runs on every path, because the helper can also die while the
		// supervisor handles the control pipe. The helper is not reaped yet,
		// so its PID, which names its session, cannot be reused.
		sessionCtx, cancelSession := cleanup.sessionContext(ctx)
		defer cancelSession()
		var sessionErr error
		if keeper > 0 {
			var warned bool
			sessionErr = retryGuestSessionCleanup(sessionCtx, cleanup.budget, func(ctx context.Context) error {
				err := cleanup.killReservedSession(ctx, cmd.Process.Pid, keeper)
				if err != nil && reported && !warned {
					slog.Warn("guest session cleanup is unconfirmed", "helper_pid", cmd.Process.Pid, "error", err)
					warned = true
				}
				return err
			}, func() bool { return reported && waitSupervisorRetry(cleanup.lifecycle) })
		} else {
			sessionErr = cleanup.killSession(sessionCtx, cmd.Process.Pid)
		}
		_ = cmd.Wait()
		state = cmd.ProcessState
		cleanup.reapFinishedOrphans()
		if err := errors.Join(workerErr, sessionErr); err != nil {
			slog.Error("guest supervisor could not clean up exec workers", "helper_pid", cmd.Process.Pid, "helper_exited", exited, "error", err)
		}
		if keeper > 0 && sessionErr != nil {
			// A Linux supervisor exit is proof only when its session
			// inventory and signals succeeded. The agent still holds the
			// keeper and can retry without relying on this exit status.
			result = errors.Join(result, errGuestSessionIncomplete, sessionErr)
		}
	}()

	watch, err := watchGuest(control, cmd.Process.Pid)
	if err != nil {
		return nil, fmt.Errorf("watch guest helper %d: %w", cmd.Process.Pid, err)
	}
	defer watch.close()
	encoder := json.NewEncoder(replies)
	// Report the identity of the helper with its PID. The helper is not reaped
	// yet, so the PID cannot belong to another process. Without a start time
	// the agent cannot verify the exit of this helper after the supervisor is
	// gone, and keeps the sandbox for a later check.
	reply := supervisorReply{PID: cmd.Process.Pid, KeeperPID: keeper}
	if cleanup.start != nil {
		startCtx, cancelStart := context.WithTimeout(context.Background(), cleanup.budget)
		start, err := cleanup.start(startCtx, cmd.Process.Pid)
		cancelStart()
		if err != nil {
			slog.Warn("guest supervisor could not read the start time of the guest helper", "helper_pid", cmd.Process.Pid, "error", err)
		}
		reply.Start = start
	}
	if err := encoder.Encode(reply); err != nil {
		return nil, nil // The agent closed its reply reader.
	}
	reported = reply.Start != ""

	// One event loop owns all group signals and the wait. The watch reports
	// the child's exit without reaping it, so no signal can hit a reused PID.
	for {
		event, err := watch.next()
		if err != nil {
			return nil, fmt.Errorf("wait for guest helper %d: %w", cmd.Process.Pid, err)
		}
		switch event {
		case guestHelperExited:
			exited = true
			return nil, nil
		case guestControlClosed:
			return nil, nil
		}
		var request [1]byte
		if _, err := control.Read(request[:]); err != nil {
			return nil, nil
		}
		sig := syscall.Signal(request[0] &^ leaderOnly)
		switch sig {
		case syscall.SIGSTOP, syscall.SIGCONT, syscall.SIGKILL:
		default:
			return nil, fmt.Errorf("unsupported guest helper signal %d", sig)
		}
		var reply supervisorReply
		send := procgroup.Signal
		if request[0]&leaderOnly != 0 {
			send = func(p *os.Process, sig syscall.Signal) error { return p.Signal(sig) }
		}
		if err := send(cmd.Process, sig); err != nil {
			if !errors.As(err, &reply.Errno) {
				reply.Error = err.Error()
			}
		}
		if err := encoder.Encode(reply); err != nil {
			return nil, nil
		}
	}
}

// guestCleanup configures the supervisor's cleanup of the helper's exec
// workers. Production uses defaultGuestCleanup; tests inject slow or failing
// steps to check that the helper is killed whatever happens to the workers.
type guestCleanup struct {
	lifecycle         *os.File
	childReaper       bool
	childExits        <-chan os.Signal
	reservation       *os.File
	reservationWriter *os.File
	// budget bounds the stop confirmations and the process listings together;
	// only the session kill can run past it, by at most sessionReserve.
	// The agent's reaper (supervisorReapGrace) gives the supervisor longer
	// than this budget before it kills the supervisor.
	budget time.Duration
	// sessionReserve is the least time that the session kill gets, also after
	// the budget ended; see sessionContext.
	sessionReserve time.Duration
	// observeStopped reports whether the process is stopped (processStopped).
	observeStopped func(ctx context.Context, pid int) (bool, error)
	// list lists the process table (listProcesses).
	list func(context.Context) ([]process, error)
	// start reads the start time of the helper (processStart). A nil start
	// reports no start time.
	start func(ctx context.Context, pid int) (string, error)
}

func defaultGuestCleanup() guestCleanup {
	return guestCleanup{budget: supervisorCleanupBudget, sessionReserve: supervisorSessionKillReserve, observeStopped: processStopped, list: listProcesses, start: processStart}
}

// killWorkers runs while the supervisor still owns the unreaped helper.
// Stop the helper before listing its descendants so it cannot start an exec
// between the listing and its death. The caller bounds ctx with c.budget,
// so the cleanup ends within that budget (plus the signals, which do not
// block) and the caller always reaches the helper-group SIGKILL.
func (c guestCleanup) killWorkers(ctx context.Context, pid int, reservedSession bool) error {
	if runtime.GOOS == "linux" {
		// A group-wide SIGSTOP can deadlock a helper that is inside a
		// vfork-style clone (see vm.signalHelper). Stop the helper alone
		// first. Once it is stopped, no child can be mid-clone, so the group
		// stop that follows is safe.
		if err := syscall.Kill(pid, sigStop); err != nil {
			return fmt.Errorf("stop guest helper: %w", err)
		}
		if stopped, err := pollProcessStopped(ctx, pid, nil, c.observeStopped); !stopped {
			return fmt.Errorf("confirm guest helper stopped: %w", errors.Join(context.DeadlineExceeded, err))
		}
	}
	if err := signalGroupID(pid, sigStop); err != nil {
		return fmt.Errorf("stop guest helper: %w", err)
	}
	if stopped, err := pollProcessStopped(ctx, pid, nil, c.observeStopped); !stopped {
		return fmt.Errorf("confirm guest helper stopped: %w", errors.Join(context.DeadlineExceeded, err))
	}
	// descendantGroups returns the groups it found together with an error
	// when a member of a discovered group is unreadable. Kill those groups
	// anyway: the helper dies right after this step, and an unsignaled worker
	// would be orphaned with no retry.
	// The identity check before the signals uses the listing of the
	// enumeration, so that an exhausted budget cannot stop the signals.
	var procs []process
	groups, err := descendantGroups(ctx, pid, func(ctx context.Context) ([]process, error) {
		var listErr error
		procs, listErr = c.list(ctx)
		return procs, listErr
	})
	var killErr error
	if reservedSession {
		killErr = signalReservedSessionWorkers(ctx, procs, pid, groups)
	} else {
		killErr = signalSandboxGroups(procs, pid, groups, sigKill)
	}
	if err != nil {
		err = fmt.Errorf("list guest exec process groups: %w", err)
	}
	return errors.Join(err, killErr)
}

// sessionContext returns the context of the session kill that follows the
// cleanup steps that run under ctx. Those steps can use the whole budget, for
// example on a stop that is never confirmed, and only a listing finds the
// session members outside the helper's group. So when ctx leaves less than
// c.sessionReserve, the session kill gets that much time of its own.
func (c guestCleanup) sessionContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < c.sessionReserve {
		return context.WithTimeout(context.WithoutCancel(ctx), c.sessionReserve)
	}
	return ctx, func() {}
}

// killSession is the portable cleanup used without a Linux reservation. It
// kills the processes still in the session of the helper:
// the helper's group and the exec worker groups, whether or not the helper is
// alive to be their ancestor. Call it only while the helper is not reaped.
//
// Membership of the session proves ownership. A process enters a session only
// by being born into it or by starting a new one, so neither the agent nor the
// supervisor can be a member, and a process group of a member holds only
// members. A worker that started a new session (setsid) is not found.
//
// A worker can move to a new process group between a listing and the signal,
// so the listing repeats until it shows no group that was not signaled.
func (c guestCleanup) killSession(ctx context.Context, helperPID int) error {
	// The helper's group needs no listing. The error is not evidence: macOS
	// reports EPERM for a group that holds only the exited helper. A member
	// that survives this signal is signaled again from the listing below.
	_ = signalGroupID(helperPID, sigKill)
	signaled := map[int]bool{}
	var errs []error
	var inspectErr error
	// Each further pass needs a group that was not signaled, so the loop ends.
	for found := true; found; {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, inspectErr, fmt.Errorf("kill guest session: %w", err))...)
		}
		procs, err := c.list(ctx)
		if err != nil {
			return errors.Join(append(errs, inspectErr, fmt.Errorf("list guest session processes: %w", err))...)
		}
		found = false
		for _, p := range procs {
			if p.pid <= 1 || p.pid == helperPID {
				continue
			}
			// Read the session and the group now, not from the listing, so
			// that a PID that was reused since the listing is not signaled.
			// Neither call needs the process details that a hidden /proc
			// entry withholds.
			sid, err := unix.Getsid(p.pid)
			if err == nil && sid != helperPID {
				continue
			}
			var pgid int
			if err == nil {
				pgid, err = unix.Getpgid(p.pid)
			}
			if err != nil {
				if !errors.Is(err, syscall.ESRCH) && inspectErr == nil {
					inspectErr = fmt.Errorf("inspect session of PID %d: %w", p.pid, err)
				}
				continue
			}
			// kill(-0) and kill(-1) would reach unrelated processes.
			if pgid <= 1 || signaled[pgid] {
				continue
			}
			signaled[pgid] = true
			found = true
			if err := signalGroupID(pgid, sigKill); err != nil {
				errs = append(errs, fmt.Errorf("kill guest session process group %d: %w", pgid, err))
			}
		}
	}
	return errors.Join(append(errs, inspectErr)...)
}
