// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

func configureWorkerOwnership(helper *helperProcess, ready supervisorReply) {
	session := helper.pid
	check := func() error { return checkSessionReservation(ready.keeperProcess) }
	helper.checkWorkerScope = check
	helper.signalWorkers = func(ctx context.Context, list func(context.Context) ([]process, error), groups []int, sig syscall.Signal) error {
		return signalLinuxWorkers(ctx, list, groups, sig, session, check)
	}
}

type workerGroup struct {
	sid  int
	pgid int
}

type workerTarget struct {
	pid int
	fd  int
	workerGroup
}

// The supervisor still owns its unreaped helper, which pins the session ID.
func signalReservedSessionWorkers(ctx context.Context, procs []process, session int, groups []int) error {
	return signalLinuxWorkerInventory(ctx, procs, groups, sigKill, session, func() error { return nil })
}

// signalLinuxWorkers binds a signal to each verified member's pidfd. The
// keeper proves that an observed member of the helper session is still owned
// even if the supervisor exits while the caller is processing the inventory.
func signalLinuxWorkers(ctx context.Context, list func(context.Context) ([]process, error), groups []int, sig syscall.Signal, session int, check func() error) error {
	procs, err := list(ctx)
	if err != nil {
		return err
	}
	return signalLinuxWorkerInventory(ctx, procs, groups, sig, session, check)
}

func signalLinuxWorkerInventory(ctx context.Context, procs []process, groups []int, sig syscall.Signal, session int, check func() error) error {
	if err := check(); err != nil {
		return err
	}
	targets, err := bindWorkerTargets(ctx, procs, groups)
	defer func() {
		for _, target := range targets {
			_ = unix.Close(target.fd)
		}
	}()
	witnesses, witnessErr := detachedGroupWitnesses(ctx, targets, session)
	err = errors.Join(err, witnessErr)
	// Verify the entire set before signaling. Killing a detached group's
	// witness must not make the rest of its already identified members
	// impossible to classify.
	var owned []workerTarget
	for _, target := range targets {
		if target.sid != session {
			witness, ok := witnesses[target.workerGroup]
			if !ok {
				continue
			}
			targetInGroup, targetErr := target.currentMember()
			witnessInGroup, witnessErr := witness.currentMember()
			err = errors.Join(err, targetErr, witnessErr)
			if !targetInGroup || !witnessInGroup {
				continue
			}
		}
		owned = append(owned, target)
	}
	for _, target := range owned {
		if scopeErr := check(); scopeErr != nil {
			return errors.Join(err, scopeErr)
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return errors.Join(err, ctxErr)
		}
		if sendErr := unix.PidfdSendSignal(target.fd, unix.Signal(sig), nil, 0); sendErr != nil && !errors.Is(sendErr, unix.ESRCH) {
			err = errors.Join(err, fmt.Errorf("signal exec worker PID %d in group %d: %w", target.pid, target.pgid, sendErr))
		}
	}
	return err
}

func detachedGroupWitnesses(ctx context.Context, targets []workerTarget, session int) (map[workerGroup]workerTarget, error) {
	witnesses := map[workerGroup]workerTarget{}
	var proc *os.File
	var proofErr error
	for _, target := range targets {
		if target.sid == session || witnesses[target.workerGroup].pid != 0 {
			continue
		}
		if proc == nil {
			var err error
			proc, err = openVisibleProc()
			if err != nil {
				return nil, err
			}
			defer proc.Close()
		}
		below, err := workerDescendsFromSession(ctx, proc, target, session)
		if err != nil {
			proofErr = errors.Join(proofErr, fmt.Errorf("verify ancestry of exec worker PID %d: %w", target.pid, err))
		}
		if below {
			witnesses[target.workerGroup] = target
		}
	}
	return witnesses, proofErr
}

// A detached session has no keeper of its own. Prove descent by checking each
// parent link while descriptors for both ends of the link still name live
// processes. A recycled PID cannot supply a link in this walk.
func workerDescendsFromSession(ctx context.Context, proc *os.File, target workerTarget, session int) (bool, error) {
	pid, fd := target.pid, target.fd
	defer func() {
		if fd != target.fd {
			_ = unix.Close(fd)
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		sid, err := unix.Getsid(pid)
		if errors.Is(err, unix.ESRCH) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if sid == session {
			return liveWorkerFD(fd)
		}
		parent, err := workerParent(proc, pid)
		if err != nil || parent <= 1 {
			return false, err
		}
		parentFD, err := unix.PidfdOpen(parent, 0)
		if errors.Is(err, unix.ESRCH) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		observed, observeErr := workerParent(proc, pid)
		childAlive, childErr := liveWorkerFD(fd)
		parentAlive, parentErr := liveWorkerFD(parentFD)
		if observed != parent || !childAlive || !parentAlive || observeErr != nil || childErr != nil || parentErr != nil {
			_ = unix.Close(parentFD)
			return false, errors.Join(observeErr, childErr, parentErr)
		}
		if fd != target.fd {
			_ = unix.Close(fd)
		}
		pid, fd = parent, parentFD
	}
}

func workerParent(proc *os.File, pid int) (int, error) {
	stat, err := readProcFile(proc, strconv.Itoa(pid)+"/stat")
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ESRCH) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	member, err := parseProcProcess(pid, stat)
	return member.ppid, err
}

func liveWorkerFD(fd int) (bool, error) {
	ready, err := pollSessionFD(fd, unix.POLLIN)
	return ready == 0 && err == nil, err
}

func (target workerTarget) currentMember() (bool, error) {
	group, err := unix.Getpgid(target.pid)
	if errors.Is(err, unix.ESRCH) || err == nil && group != target.pgid {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	sid, err := unix.Getsid(target.pid)
	if errors.Is(err, unix.ESRCH) || err == nil && sid != target.sid {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return liveWorkerFD(target.fd)
}

func bindWorkerTargets(ctx context.Context, procs []process, groups []int) ([]workerTarget, error) {
	var targets []workerTarget
	var bindErr error
	for _, p := range procs {
		if err := ctx.Err(); err != nil {
			return targets, errors.Join(bindErr, err)
		}
		if p.pid <= 1 {
			continue
		}
		pgid := p.pgid
		if p.unreadable {
			var err error
			pgid, err = unix.Getpgid(p.pid)
			if err != nil {
				if !errors.Is(err, unix.ESRCH) {
					bindErr = errors.Join(bindErr, fmt.Errorf("get group of unreadable process %d: %w", p.pid, err))
				}
				continue
			}
		}
		if !slices.Contains(groups, pgid) {
			continue
		}
		target, err := bindWorkerTarget(p.pid, pgid)
		if err != nil {
			bindErr = errors.Join(bindErr, fmt.Errorf("inspect exec worker PID %d in group %d: %w", p.pid, pgid, err))
		}
		if target.pid != 0 {
			targets = append(targets, target)
		}
	}
	return targets, bindErr
}

func bindWorkerTarget(pid, group int) (workerTarget, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if errors.Is(err, unix.ESRCH) {
		return workerTarget{}, nil
	}
	if err != nil {
		return workerTarget{}, err
	}
	pgid, err := unix.Getpgid(pid)
	if err == nil && pgid == group {
		var sid int
		sid, err = unix.Getsid(pid)
		if err == nil {
			return workerTarget{pid: pid, fd: fd, workerGroup: workerGroup{sid: sid, pgid: pgid}}, nil
		}
	}
	_ = unix.Close(fd)
	if errors.Is(err, unix.ESRCH) {
		err = nil
	}
	return workerTarget{}, err
}
