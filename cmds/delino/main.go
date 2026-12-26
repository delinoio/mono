// SPDX-License-Identifier: Apache-2.0

// Command delino is the command-line interface of the Delino services. See
// docs/cmds-delino-cli-foundation.md.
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
// Every field may be nil.
type interruptHooks struct {
	// beforeFirstReceive runs before run reads the interrupt channel for the
	// first time. It gets the channel so that the test can see that a signal
	// is queued.
	beforeFirstReceive func(queued <-chan os.Signal)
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
// stays queued on the channel until run decides how to end the process, also
// when run has not received the first one yet.
func run(command func(context.Context, []string) int, hooks interruptHooks) int {
	// A parent such as `nohup` or a shell trap can start the process with
	// SIGINT ignored. Go restores that ignore disposition when the last
	// registration ends, so the default action that ends the process never
	// returns. Keep the registration and end the process ourselves instead.
	inheritedIgnore := signal.Ignored(os.Interrupt)
	// signal.Notify drops a notification when the channel is full. Two slots
	// keep the second interrupt even when it is dispatched before the
	// goroutine below received the first one.
	interrupts := make(chan os.Signal, 2)
	signal.Notify(interrupts, os.Interrupt)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		if hooks.beforeFirstReceive != nil {
			hooks.beforeFirstReceive(interrupts)
		}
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
