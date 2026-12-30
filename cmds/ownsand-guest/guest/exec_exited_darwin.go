// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// processExited checks the process state because signal 0 can succeed for a
// zombie. The sysctl includes zombies and leaves the exit status for cmd.Wait.
func processExited(p *os.Process) bool {
	const zombie = 5 // SZOMB from Darwin's sys/proc.h.
	info, err := unix.SysctlKinfoProc("kern.proc.pid", p.Pid)
	if err == nil && info.Proc.P_stat == zombie {
		return true
	}
	// Check after the lookup so a concurrent reap also counts as an exit,
	// including when the lookup returned no process record.
	return errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone)
}
