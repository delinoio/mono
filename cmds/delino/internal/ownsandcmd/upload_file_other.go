// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package ownsandcmd

import (
	"context"
	"io"
	"os"
)

func inputFileReader(_ context.Context, f *os.File) (io.Reader, error) {
	return f, nil
}
