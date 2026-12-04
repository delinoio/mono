// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package agent

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/delinoio/mono/internal/procgroup"
)

// unixBackend holds what the Unix backends share: the command, and the
// leader PID that names the process group (procgroup.Set makes the leader
// the group leader).
type unixBackend struct {
	cmd *exec.Cmd
	pid int
}

func newUnixBackend(cmd *exec.Cmd) unixBackend {
	return unixBackend{cmd: cmd, pid: cmd.Process.Pid}
}

func (b unixBackend) signal(sig syscall.Signal) error {
	return procgroup.Signal(b.cmd.Process, sig)
}

func exitOf(state *os.ProcessState) Exit {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return Exit{Code: -1, Signal: status.Signal().String()}
	}
	return Exit{Code: state.ExitCode()}
}

// exitOfWaitStatus converts a wait(2) status word that was read without
// reaping the process.
func exitOfWaitStatus(status syscall.WaitStatus) Exit {
	if status.Signaled() {
		return Exit{Code: -1, Signal: status.Signal().String()}
	}
	return Exit{Code: status.ExitStatus()}
}
