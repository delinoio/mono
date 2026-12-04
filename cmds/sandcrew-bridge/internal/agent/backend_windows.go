// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/delinoio/mono/internal/procgroup"
)

// windowsBackend keeps the Windows behaviour: the bridge cannot signal a
// process group there, SIGKILL ends only the leader, and the process handle
// stays valid after the reap, so there is no identity to retain.
type windowsBackend struct{ cmd *exec.Cmd }

func newBackend(cmd *exec.Cmd) groupBackend { return windowsBackend{cmd} }

func (b windowsBackend) observe() (Exit, bool) { return reapExit(b.cmd), false }

// othersAlive is false on Windows: no process group is visible.
func (windowsBackend) othersAlive() bool { return false }

func (b windowsBackend) signal(sig syscall.Signal) error {
	return procgroup.Signal(b.cmd.Process, sig)
}

func (windowsBackend) release() {}

// Windows processes end with an exit code only.
func exitOf(state *os.ProcessState) Exit {
	return Exit{Code: state.ExitCode()}
}
