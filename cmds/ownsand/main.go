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
	os.Exit(run(runCLI, interruptHooks{}))
}

// interruptHooks lets the Linux subprocess test synchronize its two signals.
// Both fields may be nil.
type interruptHooks struct {
	// afterCancel runs after the first interrupt cancelled the command context
	// and before run reads again from the interrupt channel. A second interrupt
	// that arrives while it runs stays queued on that channel.
	afterCancel func()
	// afterFirstInterrupt runs after the first interrupt, once run waits for
	// the second one.
	afterFirstInterrupt func()
}

// run passes a context to the command that the first interrupt cancels. It
// owns the one interrupt registration for the whole process lifetime, so no
// interrupt falls into a gap between two registrations: a second interrupt
// stays queued on the channel until run decides how to end the process.
func run(command func(context.Context, []string) int, hooks interruptHooks) int {
	// A parent such as `nohup` or a shell trap can start the process with
	// SIGINT ignored. Go restores that ignore disposition when the last
	// registration ends, so the default action that ends the process never
	// returns. Keep the registration and end the process ourselves instead.
	inheritedIgnore := signal.Ignored(os.Interrupt)
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		select {
		case <-interrupts:
		case <-done:
			return
		}
		cancel()
		if hooks.afterCancel != nil {
			hooks.afterCancel()
		}
		if hooks.afterFirstInterrupt != nil {
			hooks.afterFirstInterrupt()
		}
		// A second interrupt ends a command that does not return after the
		// cancellation, for example one that is blocked in a call that cannot
		// observe ctx.
		select {
		case <-interrupts:
			endAfterSecondInterrupt(inheritedIgnore)
		case <-done:
		}
	}()
	code := command(ctx, os.Args[1:])
	close(done)
	signal.Stop(interrupts)
	cancel()
	return code
}
