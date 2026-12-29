// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"golang.org/x/sys/unix"
)

var errNeedSessionInventory = errors.New("direct children do not prove the guest session empty")

// Reap routine orphans while the guest runs. Stop and join this goroutine
// before verification so an exiting direct child stays in both inventories.
func (c guestCleanup) startOrphanReaper(helper int) func() {
	if !c.childReaper {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		reapGuestOrphans(ctx, helper)
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.childExits:
				reapGuestOrphans(ctx, helper)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func reapGuestOrphans(ctx context.Context, helper int) {
	procs, err := listProcesses(ctx)
	if err != nil {
		return
	}
	for _, p := range procs {
		if p.pid != helper && (p.ppid == os.Getpid() || p.unreadable) {
			// wait4 only reaps our children, and cannot reap the helper
			// before the session proof has finished. It can also reap
			// children whose stat is unreadable on a hidepid=1 mount.
			_, _ = unix.Wait4(p.pid, nil, unix.WNOHANG|unix.WALL, nil)
		}
	}
}

func (c guestCleanup) reapFinishedOrphans() {
	if c.childReaper {
		reapGuestOrphans(context.Background(), 0)
	}
}

// A detached child may still parent a member of the original session. Use
// the guarded whole-session scan when we cannot prove cleanup through the
// subreaper's direct children.
func (c guestCleanup) killAdoptedSession(ctx context.Context, session, keeper int) error {
	list := func(ctx context.Context) ([]int, error) {
		procs, err := listProcesses(ctx)
		if err != nil {
			return nil, err
		}
		return supervisorChildPIDs(procs, os.Getpid(), session, isSupervisorChild)
	}
	return scanSupervisorChildren(ctx, list, func(pid int) (bool, error) {
		if pid == keeper && checkReservationEndpoint(c.reservationWriter) == nil {
			// The keeper only waits on a socket. It has no descendants.
			return false, nil
		}
		return killAdoptedChild(session, pid)
	})
}

func supervisorChildPIDs(procs []process, supervisor, helper int, unreadableChild func(int) (bool, error)) ([]int, error) {
	var children []int
	for _, p := range procs {
		owned := p.ppid == supervisor
		if p.unreadable {
			var err error
			owned, err = unreadableChild(p.pid)
			if err != nil {
				return nil, fmt.Errorf("check whether unreadable PID %d is a supervisor child: %w", p.pid, err)
			}
		}
		if owned {
			children = append(children, p.pid)
		}
	}
	if !slices.Contains(children, helper) {
		// The held helper must remain a direct child until this proof
		// completes. Otherwise this is not the expected inventory.
		return nil, errNeedSessionInventory
	}
	slices.Sort(children)
	return children, nil
}

// A validated hidepid=1 inventory still lists every PID. A nonblocking wait
// succeeds for our children even when their status has not changed yet.
// WNOWAIT leaves exited children in both cleanup inventories.
func isSupervisorChild(pid int) (bool, error) {
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOHANG|unix.WNOWAIT|unix.WALL, nil)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, unix.ECHILD):
			return false, nil
		case !errors.Is(err, unix.EINTR):
			return false, err
		}
	}
}

// The subreaper does not reap any child until this check completes. A child
// that exits remains in the inventory, and its orphans are adopted before it
// becomes waitable. An unchanged second inventory after checking exits
// therefore rules out an orphan that the first inventory could have missed.
func scanSupervisorChildren(ctx context.Context, list func(context.Context) ([]int, error), kill func(int) (bool, error)) error {
	for {
		children, err := list(ctx)
		if err != nil {
			return err
		}
		var killErr error
		pending := false
		for _, pid := range children {
			if err := ctx.Err(); err != nil {
				return errors.Join(killErr, err)
			}
			alive, err := kill(pid)
			pending = pending || alive
			killErr = errors.Join(killErr, err)
		}
		if killErr != nil {
			return killErr
		}
		if !pending {
			current, err := list(ctx)
			if err != nil {
				return err
			}
			if slices.Equal(children, current) {
				return ctx.Err()
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(stopPoll):
		}
	}
}

func killAdoptedChild(session, pid int) (bool, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return false, fmt.Errorf("open adopted process %d: %w", pid, err)
	}
	defer unix.Close(fd)
	alive, err := liveWorkerFD(fd)
	if err != nil || !alive {
		return false, err
	}
	sid, err := unix.Getsid(pid)
	if err != nil {
		return false, fmt.Errorf("inspect session of adopted process %d: %w", pid, err)
	}
	if sid != session {
		return false, errNeedSessionInventory
	}
	if err := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return false, fmt.Errorf("kill adopted session process %d: %w", pid, err)
	}
	return true, nil
}
