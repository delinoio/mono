// SPDX-License-Identifier: Apache-2.0

//go:build windows

package sandruntest

import (
	"os/exec"
	"testing"
	"time"
)

// Not run on Linux; it needs a native Windows host. It checks that a real
// Windows exit status above the int32 range reaches the event unchanged.
func TestExecWaitEventWindowsHighExitCode(t *testing.T) {
	t.Parallel()

	cmd := exec.Command("cmd", "/c", "exit 3221225477") // 0xC0000005
	if err := cmd.Run(); err == nil || cmd.ProcessState == nil {
		t.Fatalf("Run() = %v, process state %v, want an exit error with a process state", err, cmd.ProcessState)
	}
	exited := execWaitEvent(cmd.ProcessState, false, time.Now()).GetExited()
	if exited == nil || exited.GetExitCode() != 0xC0000005 {
		t.Fatalf("exited = %v, want exit code %d", exited, int64(0xC0000005))
	}
}
