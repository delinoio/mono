// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"fmt"
	"net"
	"time"
)

// listenerClosed reports whether listener is closed. It asks the listener's own
// socket and does not dial its address. Close releases the port, and another
// socket can then use it and accept the dial.
func listenerClosed(listener net.Listener) (bool, error) {
	tcp, ok := listener.(*net.TCPListener)
	if !ok {
		return false, fmt.Errorf("listener %T is not a *net.TCPListener", listener)
	}
	// Clearing the deadline changes nothing on an open listener and fails on a
	// closed one.
	if err := tcp.SetDeadline(time.Time{}); err != nil {
		if errors.Is(err, net.ErrClosed) {
			return true, nil
		}
		return false, fmt.Errorf("check listener at %s: %w", listener.Addr(), err)
	}
	return false, nil
}
