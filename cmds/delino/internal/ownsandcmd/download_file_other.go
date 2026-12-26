// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package ownsandcmd

import (
	"context"
	"io"
	"os"
)

// stagingCreateMode is the mode that the exclusive create of a download's
// staging file requests. The platform has no POSIX permission bits to
// restrict, so a new and a replacing download both request 0666.
func stagingCreateMode(os.FileInfo) os.FileMode {
	return 0o666
}

// preserveDownloadGroup does nothing here: the platform has no numeric group
// ID to preserve.
func preserveDownloadGroup(*os.File, os.FileInfo) error {
	return nil
}

func downloadFileWriter(_ context.Context, f *os.File) (io.Writer, error) {
	return f, nil
}
