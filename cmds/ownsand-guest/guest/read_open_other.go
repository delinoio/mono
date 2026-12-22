// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !unix && !windows

package guest

import "os"

// openSource opens the source of a read snapshot. A platform that is neither
// Unix nor Windows has no FIFO that a plain open blocks on that this package
// handles, and statSource and the identity check after the open already detect
// a swapped path there. Windows has its own open in read_open_windows.go.
func openSource(path string) (*os.File, error) {
	return os.Open(path)
}
