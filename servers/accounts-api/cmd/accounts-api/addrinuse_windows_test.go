// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package main

import (
	"errors"
	"syscall"
)

// wsaEAddrInUse is the native Winsock WSAEADDRINUSE error number. The syscall
// package defines no constant for it on Windows.
const wsaEAddrInUse = syscall.Errno(10048)

// isAddrInUse reports whether err is an address-in-use bind error on Windows.
// A bind conflict returns the native WSAEADDRINUSE (Errno 10048), which is
// distinct from the synthetic syscall.EADDRINUSE, so both are accepted. The
// non-Windows variant lives in addrinuse_test.go.
func isAddrInUse(err error) bool {
	return errors.Is(err, wsaEAddrInUse) || errors.Is(err, syscall.EADDRINUSE)
}
