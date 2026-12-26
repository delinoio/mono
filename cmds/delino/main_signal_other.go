// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package main

import "os"

// endAfterSecondInterrupt ends the process after a second interrupt. This
// platform has no way to end the process by a re-raised SIGINT, so the process
// exits with the documented interrupt status in both cases.
func endAfterSecondInterrupt(bool) {
	os.Exit(exitInterrupted)
}
