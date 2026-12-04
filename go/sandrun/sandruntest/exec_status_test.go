// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"os"
	"os/exec"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestExecWaitEventNilProcessState(t *testing.T) {
	t.Parallel()

	ev := execWaitEvent(nil, true, time.Now())
	failed := ev.GetFailed()
	if failed == nil {
		t.Fatalf("event = %v, want a failed event", ev)
	}
	if failed.GetReason() != sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER || failed.GetMessage() != "process state unavailable" {
		t.Fatalf("failed = %v, want reason OTHER and message %q", failed, "process state unavailable")
	}
}

func TestExecWaitEventExitCode(t *testing.T) {
	t.Parallel()

	// The test binary rejects an unknown flag and exits with status 2 on
	// every platform, so the test needs no shell and no extra helper.
	cmd := exec.Command(os.Args[0], "-test.sandruntest-unknown-flag")
	if err := cmd.Run(); err == nil || cmd.ProcessState == nil {
		t.Fatalf("Run() = %v, process state %v, want an exit error with a process state", err, cmd.ProcessState)
	}
	end := time.Now()
	ev := execWaitEvent(cmd.ProcessState, true, end)
	exited := ev.GetExited()
	if exited == nil {
		t.Fatalf("event = %v, want an exited event", ev)
	}
	if exited.GetExitCode() != 2 || exited.GetSignal() != 0 || !exited.GetTimedOut() || !exited.GetEndTime().AsTime().Equal(end) {
		t.Fatalf("exited = %v, want exit code 2, timed out, end time %v", exited, end)
	}
}

func TestWindowsExitCodeKeepsUnsignedStatus(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		status uint32
		want   int64
	}{
		{"zero", 0, 0},
		{"one", 1, 1},
		{"largest int32", 0x7fffffff, 0x7fffffff},
		{"access violation", 0xC0000005, 0xC0000005},
		{"all bits", 0xFFFFFFFF, 0xFFFFFFFF},
	} {
		if got := windowsExitCode(tt.status); got != tt.want || got < 0 {
			t.Errorf("%s: windowsExitCode(%#x) = %d, want %d", tt.name, tt.status, got, tt.want)
		}
	}
}
