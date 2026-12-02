// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package store

import (
	"context"
	"os"
)

// replaceFile moves the finished temporary file over the destination. A
// rename replaces a destination that another process has open on this
// platform, so no retry is needed. A context that has ended returns its error
// without a rename.
func replaceFile(ctx context.Context, oldPath, newPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(oldPath, newPath)
}
