// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !darwin && !linux && !windows

package guest

import (
	"errors"
	"os"
	"syscall"
)

// processExited reports whether the direct child was already reaped by
// cmd.Wait, which happens before the output pipes are drained.
func processExited(p *os.Process) bool {
	return errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone)
}
