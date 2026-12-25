// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !linux && !windows

package guest

import (
	"errors"
	"os"
	"syscall"
)

// processExited reports whether the direct child was already reaped by
// cmd.Wait, which happens before the output pipes are drained. Only Linux
// guests also detect an exited child that is not reaped yet: macOS has no
// waitid with WNOWAIT.
func processExited(p *os.Process) bool {
	return errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone)
}
