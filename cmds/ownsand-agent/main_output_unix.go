// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// runCLI runs the command with duplicates of standard output and standard
// error so that a closed pipe returns EPIPE to the command.
func runCLI(args []string, stdin io.Reader) int {
	stdout, closeStdout := duplicateOutput(os.Stdout, "stdout")
	defer closeStdout()
	stderr, closeStderr := duplicateOutput(os.Stderr, "stderr")
	defer closeStderr()
	return run(args, stdin, stdout, stderr)
}

func duplicateOutput(stream *os.File, name string) (io.Writer, func() error) {
	// Go terminates the process with SIGPIPE on a failed write to descriptor 1
	// or 2. Duplicates above the standard descriptors let the command receive
	// EPIPE and exit with its documented write diagnostic.
	fd, err := unix.FcntlInt(stream.Fd(), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		// Defer the error until a command uses this stream.
		return outputError{err: fmt.Errorf("duplicate %s: %w", name, err)}, func() error { return nil }
	}
	file := os.NewFile(uintptr(fd), stream.Name())
	return file, file.Close
}

type outputError struct {
	err error
}

func (w outputError) Write([]byte) (int, error) {
	return 0, w.err
}
