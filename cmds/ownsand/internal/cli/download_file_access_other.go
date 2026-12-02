// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package cli

import "os"

// preserveDownloadAccess does nothing here: Linux and macOS keep the access
// restrictions of a file in its mode bits and group, which the download
// preserves through preserveDownloadGroup and the mode of the staging file.
func preserveDownloadAccess(*os.File, string) error {
	return nil
}
