// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package credwatch

import "os"

// openFile opens the credential file. Windows has no FIFO in the file system,
// so a plain open does not wait for a writer.
func openFile(path string) (*os.File, error) {
	return os.Open(path)
}
