// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package ownsandcmd

import "os"

// createStagingFile creates the staging file name of a download. The mode of
// the exclusive create limits the access to the new file, so the destination
// path is not needed here. Windows needs it, see
// download_file_access_windows.go.
func createStagingFile(openStaging openStagingFunc, name, _ string, info os.FileInfo) (*os.File, error) {
	return openStaging(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, stagingCreateMode(info))
}
