// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package metrics_test

import (
	"errors"
	"syscall"
)

// isConnReset reports whether err is the platform's connection-reset error.
// Reads on a connection that the server closed with unread data can report a
// reset instead of io.EOF. The Windows variant in connreset_windows_test.go
// also accepts the native WSAECONNRESET that net reads return there.
func isConnReset(err error) bool {
	return errors.Is(err, syscall.ECONNRESET)
}

// connResetCases lists the errors that isConnReset must accept or reject on
// this platform.
func connResetCases() []connResetCase {
	return []connResetCase{
		{name: "ECONNRESET", err: syscall.ECONNRESET, want: true},
		{name: "wrapped ECONNRESET", err: wrapReadError(syscall.ECONNRESET), want: true},
	}
}
