//go:build !windows

// SPDX-License-Identifier: Apache-2.0

package fsutil

import "os"

func repairTarDirectoryLink(_ *os.Root, _ string) error {
	return nil
}
