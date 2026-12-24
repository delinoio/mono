// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package process

import (
	"os"
	"syscall"

	"github.com/delinoio/mono/internal/procgroup"
)

// killTree kills the program and its children.
func killTree(p *os.Process) { _ = procgroup.Signal(p, syscall.SIGKILL) }
