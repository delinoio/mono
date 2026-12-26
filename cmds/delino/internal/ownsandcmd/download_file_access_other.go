// SPDX-License-Identifier: Apache-2.0

//go:build !windows && !linux && !darwin

package ownsandcmd

import "os"

// preserveDownloadAccess does nothing here: the CLI knows no access control
// list on these systems, and the mode of the staging file carries the mode bits
// of the destination. Linux, macOS and Windows copy an access control list, see
// download_file_access_linux.go, download_file_access_darwin.go and
// download_file_access_windows.go.
func preserveDownloadAccess(*os.File, string) error {
	return nil
}
