// SPDX-License-Identifier: Apache-2.0

//go:build windows

package sandruntest

import (
	"os"
	"syscall"
)

// execExitStatus keeps the full 32-bit exit code; Windows has no signals.
func execExitStatus(state *os.ProcessState) (code int64, signal int32, signaled bool) {
	if ws, ok := state.Sys().(syscall.WaitStatus); ok {
		return windowsExitCode(ws.ExitCode), 0, false
	}
	return int64(state.ExitCode()), 0, false
}
