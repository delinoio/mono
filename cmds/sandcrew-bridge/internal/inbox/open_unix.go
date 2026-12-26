// SPDX-License-Identifier: Apache-2.0

//go:build unix

package inbox

import (
	"os"
	"syscall"
)

// openEntry opens a listed inbox entry. The entry was a regular file in the
// listing, but a local process can replace it with a FIFO or a device before
// this open, and a plain open of a FIFO without a writer blocks until a writer
// appears. O_NONBLOCK makes that open return at once. The kernel ignores it
// for a regular file, and Read rejects every other type before it reads.
func openEntry(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
