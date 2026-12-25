// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"fmt"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func requireExplicitSuccess(ev *ownsandv1.ExecEvent) error {
	return requireExplicitZeroExit(ev, false)
}

// Check the oneof variants because the scalar getters also return zero for
// missing fields and other variants.
func requireExplicitZeroExit(ev *ownsandv1.ExecEvent, wantTimedOut bool) error {
	exit, ok := ev.GetEvent().(*ownsandv1.ExecEvent_Exited)
	if !ok || exit == nil || exit.Exited == nil {
		return fmt.Errorf("terminal event is not an exit: %v", ev)
	}
	code, ok := exit.Exited.GetStatus().(*ownsandv1.ExecExited_ExitCode)
	if !ok || code == nil {
		return fmt.Errorf("exit has no explicit exit code: %v", ev)
	}
	if code.ExitCode != 0 || exit.Exited.GetTimedOut() != wantTimedOut {
		return fmt.Errorf("want exit code 0 and timed_out=%t, got: %v", wantTimedOut, ev)
	}
	return nil
}
