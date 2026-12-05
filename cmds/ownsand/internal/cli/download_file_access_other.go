// SPDX-License-Identifier: Apache-2.0

//go:build !windows && !linux

package cli

import "os"

// preserveDownloadAccess does nothing here: macOS and the other Unix systems
// keep the access restrictions of a file in its mode bits and group, which the
// download preserves through preserveDownloadGroup and the mode of the
// staging file. Linux also keeps POSIX access ACLs, see
// download_file_access_linux.go.
func preserveDownloadAccess(*os.File, string) error {
	return nil
}
