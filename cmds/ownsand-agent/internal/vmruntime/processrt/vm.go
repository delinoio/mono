// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"syscall"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// helperProcess keeps the identity and signal path of the guest helper. On
// macOS the agent waits on a separate supervisor, which owns the helper.
type helperProcess struct {
	pid int
	// identity is the PID and start time that the supervisor reported, which
	// verify the original helper after its supervisor ended. Its start is ""
	// when the supervisor could not read it.
	identity identifiedProcess
	signal   func(syscall.Signal) error
	// excludeProcess identifies the Linux session keeper, which reserves the
	// session identity until lifecycle cleanup completes.
	excludeProcess func(process) bool
	// checkWorkerScope and signalWorkers bind Linux worker signals to the
	// reserved session and to the exact processes that are inspected.
	checkWorkerScope func() error
	signalWorkers    func(context.Context, func(context.Context) ([]process, error), []int, syscall.Signal) error
	// shutdownSupervisor closes the Linux supervisor's private control pipe
	// so it can clean up the helper it still owns after a keeper loss.
	shutdownSupervisor func()
	supervisorCleaning func() bool
	// signalLeader signals only the helper process and not its group. It is
	// nil where a group-wide stop cannot block the helper; see signalHelper.
	signalLeader func(syscall.Signal) error
}

type vm struct {
	id  string
	dir string
	// socket is the listen address of the guest helper, and socketDir is the
	// directory that holds it outside dir, or "" when the address needs no
	// directory (see newSocket).
	socket    string
	socketDir string
	helper    helperProcess
	// exited closes when the exit of the original helper is confirmed: its
	// supervisor reaped it, or the process table proved it gone (see
	// helperExit). A supervisor that ended without that proof leaves exited
	// open.
	exited chan struct{}
	// ended closes when the VM that Create returned is over: with exited, or
	// when a memory-state pause froze the processes and gave up that VM. live
	// is the channel of the VM that the processes belong to now, which is ended
	// or that of a later restore, and nil while the sandbox has no VM. ended is
	// nil in tests that build a vm by hand. live is guarded by stateMu.
	ended chan struct{}
	live  chan struct{}
	// completed closes when the supervisor ended and the verdict is recorded,
	// whether or not it confirmed the exit. A nil completed means the same as
	// exited (see completion).
	completed chan struct{}
	// exitOnce and completeOnce close exited and completed once.
	exitOnce     sync.Once
	completeOnce sync.Once
	// stateMu guards unconfirmed and reconfirm.
	stateMu sync.Mutex
	// unconfirmed is true when the supervisor ended without proof that the
	// helper exited. The sandbox stays tracked and its files stay in place,
	// and no signal goes to the helper PID, which may belong to another
	// process now.
	unconfirmed bool
	// reconfirm repeats the verification of an unconfirmed helper.
	reconfirm func(ctx context.Context) helperExit
	restore   ownsandv1.SandboxRestorePath
	// onSignal is a test seam: it is nil in production and records each
	// signal that signalHelper sends to the helper's group, so that a test
	// can assert the signal order that a race would otherwise hide.
	onSignal func(syscall.Signal)
	// observeStopped and stopWait are test seams: they are nil and zero in
	// production. observeStopped replaces the observation of the helper's
	// state (processStopped), so that a test can separate the delivery of
	// SIGSTOP from the moment the runtime observes it. stopWait replaces
	// helperStopTimeout.
	observeStopped func(ctx context.Context, pid int) (bool, error)
	stopWait       time.Duration
	// observeWorkerStopped overrides worker stop observations in tests.
	observeWorkerStopped func(ctx context.Context, pid int) (bool, error)
	// listProcesses and workerStopWait override process listings and the
	// worker confirmation deadline in tests.
	listProcesses  func(context.Context) ([]process, error)
	workerStopWait time.Duration
}

// process is one row of the process listing. A row with unreadable set only
// carries the PID: the process exists but the kernel denied access to its
// details (for example procfs mounted with hidepid), so its parent and group
// are unknown.
type process struct {
	pid, ppid, pgid int
	unreadable      bool
}

func (v *vm) SandboxID() string                         { return v.id }
func (v *vm) RestorePath() ownsandv1.SandboxRestorePath { return v.restore }
func (v *vm) Exited() <-chan struct{} {
	if v.ended != nil {
		return v.ended
	}
	return v.exited
}
func (v *vm) Dial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", v.socket)
}

// hasExited reports whether the helper was reaped.
func (v *vm) hasExited() bool {
	select {
	case <-v.exited:
		return true
	default:
		return false
	}
}

// completion returns the channel that closes when the supervisor ended.
func (v *vm) completion() <-chan struct{} {
	if v.completed == nil {
		return v.exited
	}
	return v.completed
}

// confirmExit records that the original helper exited and notifies Exited.
func (v *vm) confirmExit() {
	v.stateMu.Lock()
	v.unconfirmed = false
	v.stateMu.Unlock()
	v.exitOnce.Do(func() { close(v.exited) })
	v.endVM()
}

// settle records what the end of the supervisor proved. Only a proof closes
// the exit notification; an unconfirmed verdict keeps the sandbox owned.
func (v *vm) settle(verdict helperExit, reconfirm func(context.Context) helperExit) {
	if verdict.proven() {
		v.confirmExit()
	} else {
		v.stateMu.Lock()
		v.unconfirmed, v.reconfirm = true, reconfirm
		v.stateMu.Unlock()
	}
	if v.completed != nil {
		v.completeOnce.Do(func() { close(v.completed) })
	}
}

// exitUnconfirmed reports whether the supervisor ended without proof that the
// helper exited.
func (v *vm) exitUnconfirmed() bool {
	v.stateMu.Lock()
	defer v.stateMu.Unlock()
	return v.unconfirmed && !v.hasExited()
}

// confirmUnconfirmedExit verifies the exit of the original helper after its
// supervisor ended without proof. It kills the helper only while the process
// table shows its recorded identity. A confirmed exit closes the exit
// notification. The check does not use the caller's cancellation, because an
// agent that shuts down must still clean up, and it has a budget of its own.
func (v *vm) confirmUnconfirmedExit(ctx context.Context) error {
	v.stateMu.Lock()
	reconfirm := v.reconfirm
	v.stateMu.Unlock()
	verdict := helperExitUnconfirmed
	if reconfirm != nil {
		verdict = reconfirm(context.WithoutCancel(ctx))
	}
	if !verdict.proven() {
		return fmt.Errorf("processrt: sandbox %s: %w; its files stay in place and Delete can be retried", v.id, errHelperExitUnconfirmed)
	}
	v.confirmExit()
	return nil
}

// signalHelper sends sig through the platform-specific helper signal path.
// The exit notification lets callers skip signals after cleanup is complete.
func (v *vm) signalHelper(sig syscall.Signal) error {
	if v.hasExited() {
		return errHelperExited
	}
	if v.helper.supervisorCleaning != nil && v.helper.supervisorCleaning() {
		return errHelperExited
	}
	if v.exitUnconfirmed() {
		// The supervisor is gone, so nothing delivers the signal, and the
		// helper PID may belong to another process.
		return errHelperExitUnconfirmed
	}
	if v.onSignal != nil {
		v.onSignal(sig)
	}
	if v.helper.signal == nil {
		return nil
	}
	if sig == sigStop && v.helper.signalLeader != nil {
		// A group-wide SIGSTOP can deadlock the helper on Linux. Go starts a
		// child with clone(CLONE_VFORK): the starting thread sleeps
		// uninterruptibly until the child calls execve. The child is still in
		// the helper's group until then, so the group stop stops it before the
		// execve, and the starting thread never stops or returns. Neither side
		// can make progress until a SIGCONT, so the helper is never observed
		// stopped. Stop only the helper process here: the child keeps running
		// to its execve, the starting thread returns, and the helper then
		// stops. waitHelperStopped stops the rest of the group afterwards.
		return v.helper.signalLeader(sig)
	}
	return v.helper.signal(sig)
}

// waitHelperStopped waits until the helper has been observed stopped, or has
// exited, after the caller sent it SIGSTOP.
//
// A signal that signalHelper sent is only queued when the call returns: the
// helper keeps running until the kernel delivers it, so it can still handle a
// request and start an exec worker. A process listing taken before the stop
// would miss that worker, and Pause would leave it running and Delete would
// leave it orphaned after the helper died. Waiting until the helper is
// stopped makes the listing complete, because a stopped helper starts no
// further worker.
//
// A helper that was reaped counts as stopped: it starts no worker, and the
// runtime sends no signal to it (see signalHelper). All observations share
// the earlier of the caller's deadline and helperStopTimeout. A timeout
// includes the last probe failure to help diagnose a broken or missing `ps`.
func (v *vm) waitHelperStopped(ctx context.Context) error {
	if v.helper.pid == 0 {
		return nil
	}
	timeout := helperStopTimeout
	if v.stopWait > 0 {
		timeout = v.stopWait
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	observe := processStopped
	if v.observeStopped != nil {
		observe = v.observeStopped
	}
	stopped, observeErr := pollProcessStopped(waitCtx, v.helper.pid, v.exited, observe)
	if stopped {
		if v.helper.signalLeader == nil || v.hasExited() || v.helper.supervisorCleaning != nil && v.helper.supervisorCleaning() {
			return nil
		}
		// The helper is stopped, so no child can be mid-clone any more. Stop
		// the remaining members of its group, which signalHelper skipped.
		return ignoreExited(v.helper.signal(sigStop))
	}
	deadline, _ := waitCtx.Deadline()
	callerErr := ctx.Err()
	if callerDeadline, ok := ctx.Deadline(); callerErr == nil && ok && callerDeadline.Equal(deadline) {
		callerErr = context.DeadlineExceeded
	}
	var err error
	if callerErr == nil {
		err = fmt.Errorf("processrt: sandbox %s helper did not stop within %s: %w", v.id, timeout, context.DeadlineExceeded)
	} else {
		err = fmt.Errorf("processrt: wait for the helper of sandbox %s to stop: %w", v.id, callerErr)
	}
	if observeErr != nil && errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", err, observeErr)
	}
	return err
}

// pollProcessStopped shares a deadline across stop observations and returns the
// last probe failure if the deadline expires. The supervisor owns the child
// until Wait and can pass a nil exit channel.
func pollProcessStopped(ctx context.Context, pid int, exited <-chan struct{}, observe func(context.Context, int) (bool, error)) (bool, error) {
	deadline, _ := ctx.Deadline()
	active := func() bool {
		// The deadline can pass before the context's timer has run.
		return ctx.Err() == nil && time.Now().Before(deadline)
	}
	ticker := time.NewTicker(stopPoll)
	defer ticker.Stop()
	var observeErr error
	for active() {
		// Check for an exit before every observation: the process ID of a
		// reaped helper can belong to another process.
		select {
		case <-exited:
			return true, nil
		default:
		}
		stopped, err := observe(ctx, pid)
		if err == nil && stopped && active() {
			return true, nil
		}
		// Keep the last probe failure if the current probe was canceled
		// by the wait deadline.
		if err != nil && !errors.Is(err, ctx.Err()) {
			observeErr = err
		}
		select {
		case <-exited:
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return false, observeErr
}

// ignoreExited drops errHelperExited from err. A rollback that finds the
// helper gone has nothing left to undo for it.
func ignoreExited(err error) error {
	if errors.Is(err, errHelperExited) {
		return nil
	}
	return err
}
