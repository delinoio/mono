// SPDX-License-Identifier: Apache-2.0

//go:build unix

package main

import (
	"os"
	"syscall"

	"github.com/delinoio/mono/cmds/sandrun/internal/cli"
)

// endByInterrupt ends the process for a second interrupt that arrived before
// the handoff restored the SIGINT disposition. A default disposition ends the
// process by SIGINT, as the same interrupt would after the handoff. An
// inherited ignore exits with the conventional interrupt status.
func endByInterrupt(inheritedIgnore bool) {
	if !inheritedIgnore && syscall.Kill(os.Getpid(), syscall.SIGINT) == nil {
		// The default action ends the process; wait for it to take effect.
		select {}
	}
	os.Exit(cli.ExitInterrupted)
}
