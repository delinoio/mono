// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package sandrun

import (
	"context"
	"os"
)

func (archiveExtractor) repairDirectorySymlinks(context.Context, *os.Root, string, *extractStats) error {
	return nil
}
