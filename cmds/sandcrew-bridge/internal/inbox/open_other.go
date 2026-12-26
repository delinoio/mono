// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package inbox

import "os"

// openEntry opens a listed inbox entry. Windows has no FIFO in the file
// system, so a plain open does not wait for a writer.
func openEntry(path string) (*os.File, error) {
	return os.Open(path)
}
