// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !unix && !windows

package guest

import "os"

func closeStateLockFile(f *os.File) {
	_ = f.Close()
}
