// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package fsutil

import (
	"io/fs"
	"os"
)

func copySymlink(link, dst string, _ fs.FileInfo) error {
	return os.Symlink(link, dst)
}
