// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package atomicfile

import "os"

// createRandomStage creates a private temporary file in dir.
func createRandomStage(dir, pattern string) (*os.File, error) {
	return os.CreateTemp(dir, pattern)
}

// openFixedStage opens the fixed staging path without truncating it.
func openFixedStage(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
}
