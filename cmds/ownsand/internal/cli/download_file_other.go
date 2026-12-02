// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package cli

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

func downloadFileWriter(_ context.Context, f *os.File) (io.Writer, error) {
	return f, nil
}
