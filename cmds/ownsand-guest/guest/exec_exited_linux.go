// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux

package guest

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// processExited reports whether the direct child has ended, whether or not
// cmd.Wait has reaped it yet. cmd.Wait reaps the child before it drains the
// output pipes. Between the exit and the reap, a signal 0 to a Linux child
// still succeeds, because the zombie holds its process ID, so the check also
// asks waitid for an exit that is pending. WNOWAIT leaves the child
// unreaped, so cmd.Wait still collects the real exit status.
func processExited(p *os.Process) bool {
	if errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone) {
		return true
	}
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, p.Pid, &info, unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, nil)
		switch {
		case err == nil:
			// With WNOHANG, waitid leaves the info zeroed while the child runs.
			return info.Signo != 0
		case errors.Is(err, unix.EINTR):
			continue
		default:
			// ECHILD: cmd.Wait reaped the child after the signal check above.
			// Any other error leaves no proof of an exit, so report the child
			// as running and keep the timeout cleanup.
			return errors.Is(err, unix.ECHILD)
		}
	}
}
