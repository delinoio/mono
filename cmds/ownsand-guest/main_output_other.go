// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !linux && !darwin

package main

import "io"

// processStdout returns nil, which keeps os.Stdout as the --version output.
func processStdout() io.Writer {
	return nil
}
