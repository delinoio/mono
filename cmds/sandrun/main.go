// SPDX-License-Identifier: Apache-2.0

// Command SandRun is the SandRun command-line interface and the sandrun mcp MCP
// server. See docs/cmds-sandrun-cli-foundation.md.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/delinoio/mono/cmds/sandrun/internal/cli"
)

func main() {
	os.Exit(runSandRun(nil))
}

func runSandRun(interruptRestored func()) int {
	// Go restores an inherited SIG_IGN, not the default action, when
	// notification stops. Record it before NotifyContext changes the state.
	inheritedIgnore := signal.Ignored(os.Interrupt)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	// After cancellation a later interrupt must end a command blocked on
	// credential input. With the default disposition, stop() restores the
	// default action and the signal ends the process. When the parent started
	// the process with SIGINT ignored (a background job of a non-interactive
	// shell, nohup-style wrappers, CI), stop() would keep ignoring it, so keep
	// a handler that exits with the conventional interrupt status instead.
	go func() {
		<-ctx.Done()
		if inheritedIgnore {
			// Register before stop() so no interrupt arrives unhandled.
			second := make(chan os.Signal, 1)
			signal.Notify(second, os.Interrupt)
			go func() {
				<-second
				os.Exit(cli.ExitInterrupted)
			}()
		}
		stop()
		if interruptRestored != nil {
			interruptRestored()
		}
	}()
	code := runCLI(ctx, cli.Env{Args: os.Args[1:]})
	stop()
	return code
}
