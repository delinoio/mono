// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"errors"

	"golang.org/x/sys/unix"
)

func execChildStartTime(pid int) int64 {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return 0
	}
	started := info.Proc.P_starttime
	return int64(started.Sec)*1_000_000 + int64(started.Usec)
}

func execChildExited(pid int, startTime int64) bool {
	// XNU's sys/proc.h defines SZOMB as the state of an exited child
	// awaiting collection. SysctlKinfoProc returns EIO for an absent PID.
	const zombieState = 5
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	return errors.Is(err, unix.EIO) || err == nil && execChildStatusIsExited(startTime, info.Proc.P_starttime.Sec, int64(info.Proc.P_starttime.Usec), info.Proc.P_stat, zombieState)
}

func execChildStatusIsExited(startTime, currentSeconds, currentMicroseconds int64, state, zombieState int8) bool {
	currentStartTime := currentSeconds*1_000_000 + currentMicroseconds
	return startTime != 0 && currentStartTime == startTime && state == zombieState
}
