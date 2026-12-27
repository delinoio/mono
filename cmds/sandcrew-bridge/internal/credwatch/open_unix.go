// SPDX-License-Identifier: Apache-2.0

//go:build unix

package credwatch

import (
	"os"
	"syscall"
)

// openFile opens the credential file. The path was a regular file at the type
// check, but the agent can replace it with a FIFO or a device before this
// open, and a plain open of a FIFO without a writer blocks until a writer
// appears. O_NONBLOCK makes that open return at once. The kernel ignores it
// for a regular file, and readInto rejects every other type before it reads.
func openFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
