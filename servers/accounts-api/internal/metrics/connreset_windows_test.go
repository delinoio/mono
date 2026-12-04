// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package metrics_test

import (
	"errors"
	"syscall"
)

// isConnReset reports whether err is a connection-reset error on Windows. Go's
// net package returns the native WSAECONNRESET (Errno 10054) from reads, and
// that value is distinct from the synthetic syscall.ECONNRESET, so both are
// accepted. The non-Windows variant lives in connreset_test.go.
func isConnReset(err error) bool {
	return errors.Is(err, syscall.WSAECONNRESET) || errors.Is(err, syscall.ECONNRESET)
}

// connResetCases lists the errors that isConnReset must accept or reject on
// this platform.
func connResetCases() []connResetCase {
	return []connResetCase{
		{name: "ECONNRESET", err: syscall.ECONNRESET, want: true},
		{name: "WSAECONNRESET", err: syscall.WSAECONNRESET, want: true},
		{name: "wrapped WSAECONNRESET", err: wrapReadError(syscall.WSAECONNRESET), want: true},
		{name: "WSAECONNABORTED", err: syscall.Errno(10053), want: false},
	}
}
