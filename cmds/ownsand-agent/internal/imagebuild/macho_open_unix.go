// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package imagebuild

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func openMachO(path string) (*os.File, error) {
	// Open without waiting for a FIFO writer. Inspect the opened descriptor
	// so a symlink or path replacement cannot bypass the check.
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	if info.Mode()&os.ModeNamedPipe != 0 {
		file.Close()
		return nil, errors.New("a regular executable file is required")
	}
	return file, nil
}
