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

// reapLost reaps a leader whose observation failed. execProcess revoked group
// operations before the call, so no probe or signal follows it.
func (b unixBackend) reapLost() Exit {
	var status syscall.WaitStatus
	pid, err := syscall.Wait4(b.pid, &status, syscall.WNOHANG, nil)
	if err == nil && pid == 0 {
		// The leader still runs and is an unreaped child, which reserves
		// its PID and group ID. End the group now: no later stop can
		// reach it, and Cmd.Wait would wait for it without a bound.
		// Any other result of the probe proves no ownership.
		_ = b.signal(syscall.SIGKILL)
	}
	exit := reapExit(b.cmd)
	if err == nil && pid == b.pid {
		// The probe reaped the leader, so Cmd.Wait only released the
		// resources of the command.
		return exitOfWaitStatus(status)
	}
	return exit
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
