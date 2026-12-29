// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// recoverSession confirms that no live processes remain in the helper's
// session after its supervisor skipped cleanup. Scan again after signaling:
// SIGKILL is asynchronous and a worker can fork before it takes effect.
func (c guestCleanup) recoverSession(ctx context.Context, id identifiedProcess) error {
	for {
		procs, err := c.list(ctx)
		if err != nil {
			return fmt.Errorf("list guest session processes: %w", err)
		}
		var killErr error
		pending := false
		for _, p := range procs {
			if p.pid <= 1 {
				continue
			}
			if err := ctx.Err(); err != nil {
				return errors.Join(killErr, err)
			}
			mayHaveWorkers, err := killSessionMember(ctx, id, p.pid)
			pending = pending || mayHaveWorkers
			killErr = errors.Join(killErr, err)
		}
		if killErr != nil || !pending {
			return killErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(stopPoll):
		}
	}
}

// killSessionMember reports whether a member may have been running during the
// scan. A pidfd keeps the signal tied to the process opened here even if it
// exits and its numerical PID is reused after the membership check.
func killSessionMember(ctx context.Context, id identifiedProcess, pid int) (bool, error) {
	sid, err := unix.Getsid(pid)
	if errors.Is(err, unix.ESRCH) || err == nil && sid != id.pid {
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
	if errors.Is(err, unix.ESRCH) || err == nil && sid != id.pid {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("recheck session of PID %d: %w", pid, err)
	}
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	n, err := unix.Poll(fds, 0)
	if err != nil {
		return false, fmt.Errorf("check exit of guest session process %d: %w", pid, err)
	}
	if n != 0 {
		// An exited process, including a zombie, needs no signal.
		return false, nil
	}
	// Linux keeps the session ID reserved while any member remains. If its
	// numerical value now names another process, the old session is gone.
	leader, err := probeProcess(ctx, id.pid)
	if err != nil {
		return false, fmt.Errorf("recheck guest session leader %d: %w", id.pid, err)
	}
	if leader.exists && leader.start != id.start {
		return false, nil
	}
	if err := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return false, fmt.Errorf("kill guest session process %d: %w", pid, err)
	}
	return true, nil
}
