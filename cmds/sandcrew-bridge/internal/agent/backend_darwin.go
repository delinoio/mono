// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package agent

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// darwinBackend observes the leader exit without reaping through the process
// table: macOS has no waitid with WNOWAIT, and the cgo-disabled build has no
// libproc. A zombie leader keeps its PID and process group ID reserved until
// release, as on Linux.
type darwinBackend struct{ unixBackend }

func newBackend(cmd *exec.Cmd) groupBackend {
	return darwinBackend{newUnixBackend(cmd)}
}

// processStateZombie is SZOMB of <sys/proc.h>.
const processStateZombie = 5

// observePollInterval is the interval at which observe reads the process
// table. The cost of a read is one sysctl for one process.
const observePollInterval = 20 * time.Millisecond

func (b darwinBackend) observe() (Exit, observation, error) {
	for {
		kp, err := unix.SysctlKinfoProc("kern.proc.pid", b.pid)
		switch {
		case err == nil && kp.Proc.P_stat == processStateZombie:
			// P_xstat holds the wait(2) status of the zombie.
			return exitOfWaitStatus(syscall.WaitStatus(kp.Proc.P_xstat)), observationRetained, nil
		case err == nil:
		case errors.Is(err, syscall.EINTR):
			continue
		default:
			// The process table has no entry for the leader or cannot
			// be read.
			return Exit{}, observationLost, fmt.Errorf("sysctl kern.proc.pid: %w", err)
		}
		time.Sleep(observePollInterval)
	}
}

// othersAlive lists the process group in the process table. A zombie does not
// count: the retained leader is one. It answers true when the table cannot
// be read, which leaves the group to the SIGTERM and SIGKILL sequence.
func (b darwinBackend) othersAlive() bool {
	members, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", b.pid)
	if err != nil {
		return true
	}
	for _, member := range members {
		if int(member.Proc.P_pid) != b.pid && member.Proc.P_stat != processStateZombie {
			return true
		}
	}
	return false
}

func (b darwinBackend) release() { _ = b.cmd.Wait() }
