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
	os.Exit(runSandRun(nil, nil))
}

// runSandRun runs the CLI. The first interrupt cancels the command context.
// The test hooks are nil in production. interruptCanceled runs after that
// cancellation and before the handoff to the restored disposition.
// interruptRestored runs after the handoff.
func runSandRun(interruptCanceled, interruptRestored func()) int {
	// Go restores an inherited SIG_IGN, not the default action, when
	// notification stops. Record it before Notify changes the state.
	inheritedIgnore := signal.Ignored(os.Interrupt)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// One registration receives every interrupt until the handoff completes. A
	// context from signal.NotifyContext would drop an interrupt that arrives
	// after the cancellation and before the handoff, which would leave a command
	// that is blocked on credential input running. The buffer holds the second
	// interrupt for that window.
	interrupts := make(chan os.Signal, 2)
	signal.Notify(interrupts, os.Interrupt)
	finished := make(chan struct{})
	// After cancellation a later interrupt must end a command blocked on
	// credential input. With the default disposition, Stop restores the default
	// action and the signal ends the process. When the parent started the
	// process with SIGINT ignored (a background job of a non-interactive
	// shell, nohup-style wrappers, CI), Stop would keep ignoring it, so keep
	// a handler that exits with the conventional interrupt status instead.
	go func() {
		select {
		case <-interrupts:
		case <-finished:
			return
		}
		cancel()
		if interruptCanceled != nil {
			interruptCanceled()
		}
		if inheritedIgnore {
			// Register before Stop so no interrupt arrives unhandled.
			second := make(chan os.Signal, 1)
			signal.Notify(second, os.Interrupt)
			go func() {
				<-second
				os.Exit(cli.ExitInterrupted)
			}()
		}
		signal.Stop(interrupts)
		// Stop guarantees that no more signals reach the channel, so a second
		// interrupt that arrived before the handoff is visible here. Apply the
		// effect that the restored disposition would have had.
		select {
		case <-interrupts:
			endByInterrupt(inheritedIgnore)
		default:
		}
		if interruptRestored != nil {
			interruptRestored()
		}
	}()
	code := runCLI(ctx, cli.Env{Args: os.Args[1:]})
	close(finished)
	signal.Stop(interrupts)
	return code
}
