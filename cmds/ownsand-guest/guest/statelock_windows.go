// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package guest

import (
	"os"

	"golang.org/x/sys/windows"
)

func closeStateLockFile(f *os.File) {
	// Windows can delay lock release after Close. Unlock the same byte range
	// explicitly so a replacement can acquire it immediately.
	ol := new(windows.Overlapped)
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
	_ = f.Close()
}
