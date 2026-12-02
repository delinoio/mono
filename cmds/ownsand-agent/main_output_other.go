// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !linux && !darwin

package main

import (
	"io"
	"os"
)

func runCLI(args []string, stdin io.Reader) int {
	return run(args, stdin, os.Stdout, os.Stderr)
}
