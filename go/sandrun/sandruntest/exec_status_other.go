// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package sandruntest

import (
	"os"
	"syscall"
)

// execExitStatus reports the signal that ended the process, or its exit code.
func execExitStatus(state *os.ProcessState) (code int64, signal int32, signaled bool) {
	if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 0, int32(ws.Signal()), true
	}
	return int64(state.ExitCode()), 0, false
}
