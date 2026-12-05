// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package main

import (
	"errors"
	"syscall"
)

// isAddrInUse reports whether err is the platform's address-in-use bind error.
// The Windows variant in addrinuse_windows_test.go also accepts the native
// WSAEADDRINUSE that bind returns there.
func isAddrInUse(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE)
}
