// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package snapxfer

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// IsDiskExhausted reports whether err means that the volume is full or that a
// disk quota is used up.
//
// The syscall package on Windows defines ENOSPC and EDQUOT only as invented
// placeholder values above the range of Win32 error codes, so a real
// filesystem call never returns them. A write on a full volume or over a
// quota returns one of the Win32 codes below.
func IsDiskExhausted(err error) bool {
	return errors.Is(err, windows.ERROR_DISK_FULL) ||
		errors.Is(err, windows.ERROR_HANDLE_DISK_FULL) ||
		errors.Is(err, windows.ERROR_DISK_QUOTA_EXCEEDED) ||
		errors.Is(err, syscall.ENOSPC) ||
		errors.Is(err, syscall.EDQUOT)
}
