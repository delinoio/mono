// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"os"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// execWaitEvent maps the process state that Cmd.Wait left to the final event
// of an exec. os/exec leaves the state nil when Wait could not reap the
// process, and then the fake publishes the same failure as the OwnSand guest
// so that the admitted exec still finishes. Otherwise the event is an exit
// event with the platform's exit status.
func execWaitEvent(state *os.ProcessState, timedOut bool, end time.Time) *sandrunv1.DevSessionExecEvent {
	if state == nil {
		return &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Failed{Failed: &sandrunv1.DevSessionExecFailed{
			Reason:  sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER,
			Message: "process state unavailable",
		}}}
	}
	ex := &sandrunv1.DevSessionExecExited{TimedOut: timedOut, EndTime: timestamppb.New(end)}
	if code, signal, signaled := execExitStatus(state); signaled {
		ex.Status = &sandrunv1.DevSessionExecExited_Signal{Signal: signal}
	} else {
		ex.Status = &sandrunv1.DevSessionExecExited_ExitCode{ExitCode: code}
	}
	return &sandrunv1.DevSessionExecEvent{Event: &sandrunv1.DevSessionExecEvent_Exited{Exited: ex}}
}

// windowsExitCode widens the unsigned 32-bit Windows exit status without a
// sign change, so a status such as 0xC0000005 or 0xFFFFFFFF reaches the event
// unchanged on 32-bit and 64-bit hosts. A conversion through the host int
// that os.ProcessState.ExitCode returns would make it negative on 32-bit
// hosts. The function has no build tag so that a test can call it with a
// synthetic status on any host.
func windowsExitCode(status uint32) int64 { return int64(status) }
