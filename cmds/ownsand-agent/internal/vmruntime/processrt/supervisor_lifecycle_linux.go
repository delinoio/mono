// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"time"

	"golang.org/x/sys/unix"
)

const supervisorLifecycleFD = 7

func newSupervisorLifecycle() (*os.File, *os.File, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(fds[0]), "supervisor lifecycle"), os.NewFile(uintptr(fds[1]), "agent lifecycle"), nil
}

func initializeSupervisorCleanup(cleanup *guestCleanup) {
	cleanup.lifecycle = os.NewFile(supervisorLifecycleFD, "supervisor lifecycle")
	unix.CloseOnExec(supervisorLifecycleFD)
	// Only the dedicated supervisor is a subreaper. Orphans from other
	// sandboxes or other agent subprocesses are never assigned to it.
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		slog.Warn("guest supervisor could not adopt orphaned exec workers", "error", err)
		return
	}
	cleanup.childReaper = true
	// Keep SIGCHLD subscribed for the supervisor's lifetime. The cleanup
	// proof requires dead direct children to stay waitable, even if the
	// signal was ignored before the supervisor started.
	exits := make(chan os.Signal, 1)
	signal.Notify(exits, unix.SIGCHLD)
	cleanup.childExits = exits
}

// Leave one notification in the socket. The agent polls it without consuming
// it, so every lifecycle caller sees that the supervisor has begun cleanup.
func notifySupervisorCleanup(lifecycle *os.File) {
	if lifecycle == nil {
		return
	}
	conn, err := lifecycle.SyscallConn()
	if err != nil {
		return
	}
	_ = conn.Control(func(fd uintptr) {
		_ = unix.Sendmsg(int(fd), []byte{1}, nil, nil, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL)
	})
}

func supervisorCleanupStarted(lifecycle *os.File) bool {
	return lifecycle != nil && checkSessionReservation(lifecycle) != nil
}

// Wait on the agent endpoint instead of the control pipe, which Delete
// itself closes to ask the supervisor to take over after keeper loss.
func waitSupervisorRetry(lifecycle *os.File) bool {
	if lifecycle == nil {
		return false
	}
	const interval = 100 * time.Millisecond
	fds := []unix.PollFd{{Fd: int32(lifecycle.Fd())}}
	for {
		events, err := unix.Poll(fds, int(interval.Milliseconds()))
		if !errors.Is(err, unix.EINTR) {
			return err == nil && events == 0
		}
	}
}
