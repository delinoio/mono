// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"fmt"
	"net"
	"runtime"
	"syscall"
	"time"
)

const listenerProbeTimeout = time.Second

// Winsock reports WSAECONNREFUSED. On Windows syscall.ECONNREFUSED is a
// synthetic error code and does not match the error returned by connect.
const winsockConnRefused syscall.Errno = 10061

func tcpRefusalCode() syscall.Errno {
	if runtime.GOOS == "windows" {
		return winsockConnRefused
	}
	return syscall.ECONNREFUSED
}

func probeTCPRefusal(addr string, dial func(network, addr string) (net.Conn, error)) (bool, error) {
	conn, err := dial("tcp", addr)
	switch {
	case err == nil:
		_ = conn.Close()
		return false, nil
	case errors.Is(err, tcpRefusalCode()):
		return true, nil
	default:
		return false, fmt.Errorf("dial public listener at %s: %w", addr, err)
	}
}
