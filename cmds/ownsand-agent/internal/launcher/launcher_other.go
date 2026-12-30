// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !darwin && !linux

package launcher

import "os/exec"

// Start starts cmd directly. Windows VMs are bound through the Host Compute
// Service, so no parent-death signal is needed here. Linux callers use
// StartContext. macOS VMs run inside the agent process and need no launcher.
func Start(cmd *exec.Cmd) error {
	return cmd.Start()
}
