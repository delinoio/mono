// SPDX-License-Identifier: Apache-2.0

// Command ownsand is the OwnSand command-line interface. See
// docs/cmds-ownsand-cli-foundation.md.
package main

import (
	"context"
	"os"
	"os/signal"
)

// exitInterrupted is the documented exit status after an interrupt (128+SIGINT).
const exitInterrupted = 130

func main() {
	os.Exit(run(runCLI, nil))
}

// run calls afterFirstInterrupt after it restores the default interrupt action.
// The Linux subprocess test uses this callback to synchronize its two signals.
func run(command func(context.Context, []string) int, afterFirstInterrupt func()) int {
	// A parent such as `nohup` or a shell trap can start the process with
	// SIGINT ignored. After signal.Stop, Go then restores that ignore
	// disposition, so the default action that ends the process never returns.
	inheritedIgnore := signal.Ignored(os.Interrupt)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	// The first interrupt cancels ctx. Stop catching the signal at that point
	// so that a second interrupt takes the default action and ends a command
	// that does not return after the cancellation, for example one that is
	// blocked in a call that cannot observe ctx.
	go func() {
		<-ctx.Done()
		stop()
		if inheritedIgnore {
			// Workaround for the inherited ignore: catch the second interrupt
			// ourselves and exit with the documented interrupt status.
			// Remove it if Go stops restoring an inherited ignore.
			second := make(chan os.Signal, 1)
			signal.Notify(second, os.Interrupt)
			go func() {
				<-second
				os.Exit(exitInterrupted)
			}()
		}
		if afterFirstInterrupt != nil {
			afterFirstInterrupt()
		}
	}()
	code := command(ctx, os.Args[1:])
	stop()
	return code
}
