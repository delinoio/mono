// SPDX-License-Identifier: Apache-2.0

// Command byoa runs the coding agents that the user installed. See
// docs/cmds-byoa-foundation.md.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/delinoio/mono/oss/byoa/internal/cli"
)

// version is set by the release build.
var version = "0.0.0-dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop) // a second signal ends the process at once
	os.Exit(cli.Run(ctx, cli.Env{
		Args:    os.Args[1:],
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Version: version,
		Drivers: cli.Drivers,
	}))
}
