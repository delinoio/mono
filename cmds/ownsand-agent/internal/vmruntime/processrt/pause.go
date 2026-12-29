// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"syscall"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// Pause stops the helper's process group and the process groups of the
// exec workers below the helper.
//
// The guest helper starts every exec in a process group of its own, so a
// signal to the helper's group does not reach the exec workers. Pause stops
// the helper's group first and waits until the helper is observed stopped, so
// that the helper cannot start another worker while Pause enumerates the
// process tree. Pause signals each worker group and waits until all its
// live members have stopped, also the members of a group that the process
// tree shows only after the first enumeration.
//
// After a partial pause, rollback continues the helper and every enumerated
// worker group. Rollback can run after the caller's context ends. If rollback
// fails, the caller must reconcile the uncertain runtime state.
func (r *Runtime) Pause(ctx context.Context, m vmruntime.VM) error {
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return err
	}
	if err := v.signalHelper(sigStop); err != nil {
		return fmt.Errorf("processrt: pause sandbox %s: %w", v.id, err)
	}
	// SIGSTOP is only queued when signalHelper returns, so the helper can
	// still start a worker. Enumerate the process tree after the stop took
	// effect.
	var groups []int
	err = v.waitHelperStopped(ctx)
	if err == nil && v.hasExited() {
		// The wait counts a reaped helper as stopped, which is right for
		// Delete cleanup. A pause of a helper that exited cannot succeed:
		// the sandbox is gone, not paused. The rollback would only signal a
		// dead process, so return before it.
		return fmt.Errorf("processrt: pause sandbox %s: %w", v.id, errHelperExited)
	}
	if err == nil {
		groups, err = r.execGroups(ctx, v)
		if err != nil {
			// Pause must not act on an inventory with an unconfirmed member.
			groups = nil
		}
	}
	if err == nil {
		err = r.signalGroups(ctx, v, groups, sigStop)
	}
	if err == nil {
		// The confirmation can find more groups, and the rollback below must
		// continue those too.
		groups, err = v.waitWorkersStopped(ctx, groups)
	}
	if err != nil {
		// groups is empty when the wait or the enumeration failed, so only
		// the helper was stopped. A group that was not stopped ignores SIGCONT.
		rollbackErr := errors.Join(r.signalGroups(ctx, v, groups, sigCont), ignoreExited(v.signalHelper(sigCont)))
		if rollbackErr != nil {
			r.logger.Error("process sandbox pause rollback failed; the sandbox may stay stopped", "sandbox_id", v.id, "error", rollbackErr)
			return errors.Join(err, rollbackErr, vmruntime.ErrStateUncertain)
		}
		return err
	}
	if err := v.workerScope(); err != nil {
		return fmt.Errorf("processrt: pause sandbox %s: %w", v.id, err)
	}
	return nil
}

// waitWorkersStopped uses one deadline for process listings and observations
// after the worker group signals have been sent. The deadline is the earlier of
// the caller's deadline and the worker stop budget. A scan that finishes after
// that instant does not confirm the stop, even when the context's timer has not
// published the cancellation yet.
//
// Every scan also walks the process tree below the helper again and adds the
// groups that are not in groups yet (see trackDescendants). It returns all
// tracked groups, also with an error, so that the caller can signal them.
func (v *vm) waitWorkersStopped(ctx context.Context, groups []int) ([]int, error) {
	timeout := workerStopTimeout
	if v.workerStopWait > 0 {
		timeout = v.workerStopWait
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	groupIDs := make(map[int]bool, len(groups))
	for _, pgid := range groups {
		groupIDs[pgid] = true
	}
	var pending process
	// deadlinePassed records that the clock reached the deadline before the
	// context reported it. It names the last unconfirmed worker like a context
	// deadline error does.
	deadlinePassed := false
	confirmationError := func(err error) error {
		if pending.pid != 0 && (deadlinePassed || errors.Is(ctx.Err(), context.DeadlineExceeded)) {
			err = fmt.Errorf("worker PID %d in group %d: %w", pending.pid, pending.pgid, err)
		}
		return fmt.Errorf("processrt: confirm exec workers of sandbox %s stopped: %w", v.id, err)
	}
	ticker := time.NewTicker(stopPoll)
	defer ticker.Stop()
	for {
		worker, err := v.pendingWorker(ctx, groupIDs)
		if worker.pid != 0 {
			pending = worker
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		} else if !time.Now().Before(deadline) {
			// The deadline can pass before the context's timer has run, as
			// in pollProcessStopped. Discard the scan result.
			deadlinePassed = true
			err = context.DeadlineExceeded
		}
		if err != nil {
			return slices.Sorted(maps.Keys(groupIDs)), confirmationError(err)
		}
		if worker.pid == 0 {
			if err := v.workerScope(); err != nil {
				return slices.Sorted(maps.Keys(groupIDs)), confirmationError(err)
			}
			return slices.Sorted(maps.Keys(groupIDs)), nil
		}
		select {
		case <-ctx.Done():
			return slices.Sorted(maps.Keys(groupIDs)), confirmationError(ctx.Err())
		case <-ticker.C:
		}
	}
}

// Resume continues the process groups of the exec workers and then the
// helper's process group.
//
// The helper stays stopped while Resume enumerates workers. If a signal fails,
// rollback stops the worker groups and the helper again and waits, within a
// bounded deadline that ignores the caller's cancellation, until the helper
// and the groups are observed stopped. If rollback or that confirmation fails,
// the caller must reconcile the uncertain runtime state.
func (r *Runtime) Resume(ctx context.Context, m vmruntime.VM) error {
	v, err := r.lookup(m.SandboxID())
	if err != nil {
		return err
	}
	if v.hasExited() {
		// No signal reaches a reaped helper, and the workers below it are not
		// resumed on its behalf.
		return fmt.Errorf("processrt: resume sandbox %s: %w", v.id, errHelperExited)
	}
	groups, err := r.execGroups(ctx, v)
	if err != nil {
		// Resume must not act on an inventory with an unconfirmed member, so
		// it drops the groups that come with the error.
		return err
	}
	err = r.signalGroups(ctx, v, groups, sigCont)
	if err == nil {
		err = v.signalHelper(sigCont)
	}
	if err != nil {
		// SIGSTOP to a group that is still stopped changes nothing, so the
		// rollback can signal every enumerated group. SIGSTOP does not use ctx.
		rollbackErr := errors.Join(r.signalGroups(ctx, v, groups, sigStop), ignoreExited(v.signalHelper(sigStop)))
		if rollbackErr == nil {
			// A signal is only queued when the call returns, so delivery does
			// not show that the sandbox stopped. Confirm the observed stop,
			// like Pause does, so that the manager keeps the confirmed PAUSED
			// state only for a sandbox that is stopped. The confirmation does
			// not use the caller's cancellation: a canceled caller must not
			// leave a running sandbox recorded as paused.
			rollbackErr = v.confirmRollbackStopped(ctx, groups)
		}
		if rollbackErr != nil {
			r.logger.Error("process sandbox resume rollback failed; the sandbox may run partly", "sandbox_id", v.id, "error", rollbackErr)
			return errors.Join(err, rollbackErr, vmruntime.ErrStateUncertain)
		}
		return err
	}
	return nil
}

// confirmRollbackStopped waits until the helper and every worker group in
// groups have been observed stopped after a Resume rollback sent SIGSTOP. It
// runs under its own rollbackStopTimeout deadline and ignores the caller's
// cancellation, because the rollback must also finish for a canceled caller.
// A helper that was reaped counts as stopped (see waitHelperStopped).
func (v *vm) confirmRollbackStopped(ctx context.Context, groups []int) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackStopTimeout)
	defer cancel()
	// Wait for the helper first: it stops the rest of its own group once it is
	// stopped. Always check the workers, so one failure does not hide the other.
	helperErr := v.waitHelperStopped(ctx)
	_, workerErr := v.waitWorkersStopped(ctx, groups)
	return errors.Join(helperErr, workerErr)
}

// killDescendants kills the process group of every process below the helper,
// except the helper's own group, which the caller kills with the helper.
//
// It stops the groups and confirms the stop before it kills them. The
// confirmation walks the process tree again, so it also finds a worker that
// moved to another group after the first listing. The stopped parents keep
// such a worker in the tree; after a kill, it would no longer be below the
// helper.
//
// execGroups and waitWorkersStopped return the groups they know together with
// an error when the inventory or the stop is not confirmed. Kill those groups
// anyway and report the error afterwards: Delete keeps the helper alive after
// an error, but the workers that it found must not outlive a failed attempt,
// like the supervisor cleanup (killWorkers) does.
func (r *Runtime) killDescendants(ctx context.Context, v *vm) error {
	groups, err := r.execGroups(ctx, v)
	if err == nil {
		err = r.signalGroups(ctx, v, groups, sigStop)
	}
	if err == nil && !v.hasExited() {
		groups, err = v.waitWorkersStopped(ctx, groups)
	}
	groups = slices.DeleteFunc(groups, func(pgid int) bool { return pgid == v.helper.pid })
	return errors.Join(err, r.signalGroups(ctx, v, groups, sigKill))
}

// execGroups returns the process groups of the processes below the helper,
// except the helper's own group. It finds the processes through their parent
// links, so a worker that detached from the helper's process tree (a double
// fork that the init process adopted) is not found. The supervisor still kills
// such a worker when the helper ends, unless it started a new session; see the
// process runtime entry in docs/cmds-ownsand-agent-foundation.md.
//
// When a process in a discovered group is unreadable, it returns the groups
// that it found together with the error; see descendantGroups. It returns no
// groups with an unconfirmed helper exit.
func (r *Runtime) execGroups(ctx context.Context, v *vm) ([]int, error) {
	if v.helper.pid == 0 {
		return nil, nil
	}
	if v.hasExited() {
		// The helper was reaped, so its process ID may belong to another
		// process now.
		return nil, nil
	}
	if err := v.workerScope(); err != nil {
		return nil, fmt.Errorf("processrt: list exec process groups of sandbox %s: %w", v.id, err)
	}
	// The groups that the walk found come back with the error when a member
	// of a discovered group is unreadable. A caller that must not act on an
	// inventory with an unconfirmed member (Pause, Resume) drops them whenever
	// the error is not nil. A cleanup (killDescendants for Delete, and the
	// supervisor's killWorkers) signals them, or the workers stay orphaned.
	groups, err := descendantGroups(ctx, v.helper.pid, v.workerProcessList())
	if scopeErr := v.workerScope(); scopeErr != nil {
		return nil, fmt.Errorf("processrt: list exec process groups of sandbox %s: %w", v.id, scopeErr)
	}
	if err != nil {
		return groups, fmt.Errorf("processrt: list exec process groups of sandbox %s: %w", v.id, err)
	}
	return groups, nil
}

// signalGroups sends sig to the worker groups of groups that still belong to
// the sandbox. It reads a new process listing for that check, because groups
// come from an earlier enumeration. It does not use the cancellation of ctx:
// a rollback and a cleanup must also signal for a canceled caller.
func (r *Runtime) signalGroups(ctx context.Context, v *vm, groups []int, sig syscall.Signal) error {
	if len(groups) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), groupListTimeout)
	defer cancel()
	if err := v.signalWorkerGroups(ctx, groups, sig); err != nil {
		return fmt.Errorf("processrt: signal exec process groups of sandbox %s: %w", v.id, err)
	}
	return nil
}

// workerScope checks whether the observations for a lifecycle operation may
// still belong to this sandbox.
func (v *vm) workerScope() error {
	if v.hasExited() {
		return errHelperExited
	}
	if v.exitUnconfirmed() {
		return errHelperExitUnconfirmed
	}
	if v.helper.checkWorkerScope != nil {
		return v.helper.checkWorkerScope()
	}
	return nil
}

func (v *vm) signalWorkerGroups(ctx context.Context, groups []int, sig syscall.Signal) error {
	if err := v.workerScope(); err != nil {
		return err
	}
	list := v.workerProcessList()
	if v.helper.signalWorkers != nil {
		return v.helper.signalWorkers(ctx, list, groups, sig)
	}
	procs, err := list(ctx)
	if err != nil {
		return err
	}
	if err := v.workerScope(); err != nil {
		return err
	}
	return signalSandboxGroups(procs, v.helper.pid, groups, sig)
}

func (v *vm) workerProcessList() func(context.Context) ([]process, error) {
	return filterProcesses(v.listProcesses, v.helper.excludeProcess)
}

func filterProcesses(list func(context.Context) ([]process, error), exclude func(process) bool) func(context.Context) ([]process, error) {
	if list == nil {
		list = listProcesses
	}
	if exclude == nil {
		return list
	}
	return func(ctx context.Context) ([]process, error) {
		procs, err := list(ctx)
		return slices.DeleteFunc(slices.Clone(procs), exclude), err
	}
}
