// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"

	"github.com/delinoio/mono/cmds/ownsand/internal/cli"
)

func runCLI(ctx context.Context, args []string) int {
	stdout, closeStdout := duplicateOutput(os.Stdout, "stdout")
	defer closeStdout()
	stderr, closeStderr := duplicateOutput(os.Stderr, "stderr")
	defer closeStderr()
	return cli.Run(ctx, cli.Env{Args: args, Stdout: stdout, Stderr: stderr})
}

func duplicateOutput(stream *os.File, name string) (io.Writer, func() error) {
	// Go can terminate the process with SIGPIPE on writes to descriptors 1 and 2.
	// Duplicates above the standard descriptors let cli.Run receive EPIPE.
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
