// SPDX-License-Identifier: FSL-1.1-ALv2

package metrics_test

import (
	"errors"
	"io"
	"net"
	"os"
	"syscall"
	"testing"
)

type connResetCase struct {
	name string
	err  error
	want bool
}

// wrapReadError mirrors the wrapping that net applies to a failed socket read.
func wrapReadError(errno error) error {
	return &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("wsarecv", errno)}
}

func TestIsConnReset(t *testing.T) {
	t.Parallel()

	cases := append([]connResetCase{
		{name: "nil", err: nil, want: false},
		{name: "EOF", err: io.EOF, want: false},
		{name: "unexpected EOF", err: io.ErrUnexpectedEOF, want: false},
		{name: "ECONNABORTED", err: syscall.ECONNABORTED, want: false},
		{name: "EPIPE", err: syscall.EPIPE, want: false},
		{name: "unrelated error", err: errors.New("connection reset"), want: false},
		{name: "deadline exceeded", err: os.ErrDeadlineExceeded, want: false},
	}, connResetCases()...)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isConnReset(tc.err); got != tc.want {
				t.Fatalf("isConnReset(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
