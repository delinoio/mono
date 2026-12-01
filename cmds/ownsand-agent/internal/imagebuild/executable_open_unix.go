// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package imagebuild

import (
	"os"

	"golang.org/x/sys/unix"
)

func openExecutableFile(path string) (*os.File, error) {
	// Open without waiting for a FIFO writer.
	return os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
}
