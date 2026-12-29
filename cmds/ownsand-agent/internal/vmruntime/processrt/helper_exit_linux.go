// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// recoverSession uses a different member to prove the helper's session
// survives unchanged, including after the original leader has been reaped.
func (guestCleanup) recoverSession(ctx context.Context, id identifiedProcess, keeperProcess *os.File, keeper int) error {
	if keeper <= 1 {
		return errSessionReservationLost
	}
	// The keeper stays in the original session for its lifetime. While its
	// pidfd reports it alive, Linux cannot have reassigned the session ID.
	check := func() error { return checkSessionReservation(keeperProcess) }
	return killLinuxSession(ctx, id.pid, check, func(pid int) bool { return pid == keeper })
}

// killReservedSession runs in the Linux supervisor. The original session ID
// remains reserved until it reaps the helper, regardless of keeper liveness.
func (c guestCleanup) killReservedSession(ctx context.Context, session, keeper int) error {
	if c.childReaper {
		err := c.killAdoptedSession(ctx, session, keeper)
		if !errors.Is(err, errNeedSessionInventory) {
			return err
		}
	}
	return killLinuxSession(ctx, session, func() error { return nil }, func(pid int) bool {
		return pid == keeper && checkReservationEndpoint(c.reservationWriter) == nil
	})
}

func killLinuxSession(ctx context.Context, session int, check func() error, skip func(int) bool) error {
	// Keep the same validated procfs mount for the counter and every PID
	// inventory. Recheck visibility after the scan, outside the interval
	// where unrelated host forks would force another pass.
	proc, err := openVisibleProc()
	if err != nil {
		return err
	}
	defer proc.Close()
	list := func(ctx context.Context) ([]int, error) { return sessionCandidates(ctx, proc) }
	starts := func() (uint64, error) { return processStarts(proc) }
	err = scanGuestSession(ctx, list, starts, check, func(pid int) (bool, error) {
		if skip(pid) {
			return false, nil
		}
		return killSessionMember(session, pid, check)
	})
	if err != nil {
		return err
	}
	return checkProcVisibility(proc)
}

// Recovery needs only PID numbers. Reading every /proc stat file would
// lengthen the interval in which an unrelated host fork forces a retry.
func sessionCandidates(ctx context.Context, proc *os.File) ([]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := proc.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	names, err := proc.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	pids := make([]int, 0, len(names))
	for _, name := range names {
		if pid, err := strconv.Atoi(name); err == nil && pid > 1 {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

// scanGuestSession waits for a scan with no live members and no concurrent
// forks. A member can fork and exit while the inventory is being checked, so
// seeing only exited processes in a snapshot does not prove the session empty.
func scanGuestSession(
	ctx context.Context,
	list func(context.Context) ([]int, error),
	starts func() (uint64, error),
	check func() error,
	kill func(int) (bool, error),
) error {
	for {
		if err := check(); err != nil {
			return err
		}
		before, err := starts()
		if err != nil {
			return err
		}
		pids, err := list(ctx)
		if err != nil {
			return fmt.Errorf("list guest session processes: %w", err)
		}
		var killErr error
		pending := false
		for _, pid := range pids {
			if err := ctx.Err(); err != nil {
				return errors.Join(killErr, err)
			}
			mayHaveWorkers, err := kill(pid)
			pending = pending || mayHaveWorkers
			killErr = errors.Join(killErr, err)
		}
		if killErr != nil {
			return killErr
		}
		if !pending {
			after, err := starts()
			if err != nil {
				return err
			}
			if before == after {
				if err := ctx.Err(); err != nil {
					return err
				}
				return check()
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(stopPoll):
		}
	}
}

// Linux counts successful forks when it publishes the new task, before the
// child can run. A host-wide count also covers children that have already
// exited or that appear outside the part of /proc that has been scanned.
func processStarts(proc *os.File) (uint64, error) {
	stat, err := readProcFile(proc, "stat")
	if err != nil {
		return 0, fmt.Errorf("read host process count: %w", err)
	}
	for line := range bytes.SplitSeq(stat, []byte{'\n'}) {
		if value, ok := bytes.CutPrefix(line, []byte("processes ")); ok {
			count, err := strconv.ParseUint(string(value), 10, 64)
			if err != nil {
				return 0, fmt.Errorf("parse host process count: %w", err)
			}
			return count, nil
		}
	}
	return 0, errors.New("host process count absent from /proc/stat")
}

// killSessionMember reports whether a member may have been running during the
// scan. A pidfd keeps the signal tied to the process opened here even if it
// exits and its numerical PID is reused after the membership check.
func killSessionMember(session, pid int, check func() error) (bool, error) {
	sid, err := unix.Getsid(pid)
	if errors.Is(err, unix.ESRCH) || err == nil && sid != session {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspect session of PID %d: %w", pid, err)
	}
	fd, err := unix.PidfdOpen(pid, 0)
	if errors.Is(err, unix.ESRCH) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("open guest session process %d: %w", pid, err)
	}
	defer unix.Close(fd)
	// The first session lookup only selects candidates. Repeat it after opening
	// the pidfd to cover reuse between the lookup and the open.
	sid, err = unix.Getsid(pid)
	if errors.Is(err, unix.ESRCH) || err == nil && sid != session {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("recheck session of PID %d: %w", pid, err)
	}
	n, err := pollSessionFD(fd, unix.POLLIN)
	if err != nil {
		return false, fmt.Errorf("check exit of guest session process %d: %w", pid, err)
	}
	if n != 0 {
		// An exited process, including a zombie, needs no signal.
		return false, nil
	}
	// Prove the same session remained reserved through the member check.
	if err := check(); err != nil {
		return false, err
	}
	if err := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return false, fmt.Errorf("kill guest session process %d: %w", pid, err)
	}
	return true, nil
}
