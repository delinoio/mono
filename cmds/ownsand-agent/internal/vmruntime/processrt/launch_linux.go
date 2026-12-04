// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"errors"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

// configureGuestHelper makes the kernel kill the helper if the supervisor is
// killed. The supervisor starts the helper from its main thread, which lives
// as long as the supervisor process: init runs on it, and the supervisor
// event loop never leaves it. The supervisor cleans up the helper's exec
// workers itself on every other exit path.
func configureGuestHelper(cmd *exec.Cmd) {
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
}

type pidfdWatch struct {
	pidfd   int
	control int
}

// watchGuest watches the control pipe and the helper with poll. A pidfd of the
// helper becomes readable when the helper exits, without reaping it, so no
// signal can reach a reused PID.
func watchGuest(control *os.File, helperPID int) (guestWatch, error) {
	pidfd, err := unix.PidfdOpen(helperPID, 0)
	if err != nil {
		return nil, err
	}
	unix.CloseOnExec(pidfd)
	return &pidfdWatch{pidfd: pidfd, control: int(control.Fd())}, nil
}

func (w *pidfdWatch) next() (guestEvent, error) {
	for {
		fds := [2]unix.PollFd{
			{Fd: int32(w.pidfd), Events: unix.POLLIN},
			{Fd: int32(w.control), Events: unix.POLLIN},
		}
		_, err := unix.Poll(fds[:], -1)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return 0, err
		}
		switch {
		case fds[0].Revents != 0:
			return guestHelperExited, nil
		case fds[1].Revents&unix.POLLIN != 0:
			return guestControlReadable, nil
		case fds[1].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0:
			// The agent closed the pipe without pending data. POLLIN with
			// pending data is read first, so a signal sent just before an
			// exit still gets its reply.
			return guestControlClosed, nil
		}
	}
}

func (w *pidfdWatch) close() { unix.Close(w.pidfd) }
