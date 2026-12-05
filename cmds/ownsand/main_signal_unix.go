// SPDX-License-Identifier: Apache-2.0

//go:build unix

package main

import (
	"os"
	"os/signal"
	"syscall"
	"time"
)

// endAfterSecondInterrupt ends the process after a second interrupt. A process
// that started with SIGINT ignored exits with the documented interrupt status
// because no default action applies. Otherwise it restores the default action
// and raises SIGINT again, so that the process ends by the signal, as it would
// without a handler.
func endAfterSecondInterrupt(inheritedIgnore bool) {
	if inheritedIgnore {
		os.Exit(exitInterrupted)
	}
	signal.Reset(os.Interrupt)
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err == nil {
		// The signal ends the process. Wait for it, with a bound in case the
		// delivery never happens.
		time.Sleep(5 * time.Second)
	}
	os.Exit(exitInterrupted)
}
