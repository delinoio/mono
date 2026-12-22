// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package main

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// processStdout returns the standard output of the --version command so that
// a closed pipe returns EPIPE to the command.
func processStdout() io.Writer {
	return duplicatedOutput{stream: os.Stdout}
}

// duplicatedOutput writes through a duplicate of stream. Go terminates the
// process with SIGPIPE on a failed write to descriptor 1 or 2; a duplicate
// above the standard descriptors gets EPIPE instead. The duplicate exists
// only during the write, so the service holds no extra descriptor.
type duplicatedOutput struct {
	stream *os.File
}

func (w duplicatedOutput) Write(p []byte) (int, error) {
	fd, err := unix.FcntlInt(w.stream.Fd(), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return 0, fmt.Errorf("duplicate stdout: %w", err)
	}
	file := os.NewFile(uintptr(fd), w.stream.Name())
	defer file.Close()
	return file.Write(p)
}
