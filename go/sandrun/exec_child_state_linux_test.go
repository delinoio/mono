// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"
)

// childTerminated reports whether the process with the given PID has ended.
// A signal-0 probe keeps succeeding for a zombie until a reaper collects it,
// and in a container or test runner without a reaper that never happens, so a
// successful probe is followed by a /proc state check. A process that
// disappears from /proc counts as gone. Any other read or parse failure is an
// error and never a pass.
func childTerminated(pid int) (bool, error) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			return true, nil
		}
		return false, fmt.Errorf("reading state of process %d: %w", pid, err)
	}
	state, err := parseProcStatState(string(raw))
	if err != nil {
		return false, err
	}
	return procStateExited(state), nil
}
