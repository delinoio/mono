// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package main

import (
	"os"
	"testing"
)

// runMain runs main in a subprocess, so that a test can use the actual exit
// status.
const runMain = "DELINO_TEST_RUN_MAIN"

// interruptFixture runs in place of the tests when it returns true. The
// interrupt tests of Linux set it.
var interruptFixture = func() bool { return false }

func TestMain(m *testing.M) {
	if os.Getenv(runMain) == "1" {
		main()
	}
	if !interruptFixture() {
		os.Exit(m.Run())
	}
}
