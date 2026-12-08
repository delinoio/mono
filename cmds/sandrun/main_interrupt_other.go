// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package main

import (
	"os"

	"github.com/delinoio/mono/cmds/sandrun/internal/cli"
)

// endByInterrupt ends the process with the conventional interrupt status.
// Windows and other non-Unix platforms have no signal to re-raise. The
// documented second-interrupt rule covers Unix only.
func endByInterrupt(bool) {
	os.Exit(cli.ExitInterrupted)
}
