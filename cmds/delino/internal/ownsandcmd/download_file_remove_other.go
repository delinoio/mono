// SPDX-License-Identifier: Apache-2.0

//go:build !darwin

package ownsandcmd

import "os"

// removeStagingFile removes the staging file of a download that the CLI does
// not publish. A failure is ignored, because the caller already reports the
// error that ended the download. macOS needs more steps, see
// download_file_access_darwin.go.
func removeStagingFile(name string) {
	_ = os.Remove(name)
}
