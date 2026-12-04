// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package sandruntest

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestExecWaitEventSignal(t *testing.T) {
	t.Parallel()

	cmd := exec.Command("sh", "-c", "kill -KILL $$")
	if err := cmd.Run(); err == nil || cmd.ProcessState == nil {
		t.Fatalf("Run() = %v, process state %v, want an exit error with a process state", err, cmd.ProcessState)
	}
	exited := execWaitEvent(cmd.ProcessState, false, time.Now()).GetExited()
	if exited == nil || exited.GetSignal() != int32(syscall.SIGKILL) || exited.GetExitCode() != 0 {
		t.Fatalf("exited = %v, want signal %d", exited, syscall.SIGKILL)
	}
}
