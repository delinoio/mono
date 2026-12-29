// SPDX-License-Identifier: Apache-2.0

//go:build windows

package acp

import (
	"os"
	"syscall"
)

// Windows junction targets are reparse points too. Keep all of them unresolved
// here: asking the path API to follow one could probe a network share.
func isWindowsReparsePoint(info os.FileInfo) bool {
	attributes, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && attributes.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
