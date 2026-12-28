// SPDX-License-Identifier: FSL-1.1-ALv2

package snapxfer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
)

// ErrInsufficientExportSpace reports that the estimated temporary archive
// cannot fit on the state volume.
var ErrInsufficientExportSpace = errors.New("snapxfer: not enough free disk space to pack snapshot")

// checkExportSpace accounts for the logical bytes of each regular file plus
// an allowance for the headers and padding of every archived entry. Long
// names and extended headers can exceed the allowance, so packing must
// still handle write errors. Subtracting from the available bytes avoids
// overflow even when the logical sizes add up to more than int64.
func checkExportSpace(ctx context.Context, dir string, free int64) error {
	const entryAllowance = 2 << 10
	remaining := max(free, 0) - (1 << 10) // Two 512-byte tar terminator blocks.
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == dir {
			if !d.IsDir() {
				return fmt.Errorf("tar source %q is not a directory", dir)
			}
			if remaining < 0 {
				return ErrInsufficientExportSpace
			}
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return err
		}
		// Match fsutil.WriteTarContext's entry policy. It validates links
		// during packing; the estimate only accounts for their headers.
		mode := info.Mode()
		if !mode.IsRegular() && !mode.IsDir() && mode&fs.ModeSymlink == 0 {
			return nil
		}
		if remaining < entryAllowance {
			return ErrInsufficientExportSpace
		}
		remaining -= entryAllowance
		if mode.IsRegular() {
			size := info.Size()
			if size < 0 || size > remaining {
				return ErrInsufficientExportSpace
			}
			remaining -= size
		}
		return nil
	})
	if err != nil {
		return err
	}
	return ctx.Err()
}
