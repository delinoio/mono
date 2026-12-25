// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package agent

import (
	"os/exec"
	"syscall"

	"github.com/delinoio/mono/internal/procgroup"
)

// stopFixtureGroup is the cleanup of a fixture leader. It kills the group and
// reaps the leader only while the fixture still owns it. After a reap, the
// operating system can give the group ID to an unrelated process group.
func stopFixtureGroup(cmd *exec.Cmd) {
	if cmd.ProcessState != nil {
		return
	}
	_ = procgroup.Signal(cmd.Process, syscall.SIGKILL)
	_ = cmd.Wait()
}
