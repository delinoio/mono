// SPDX-License-Identifier: FSL-1.1-ALv2

// Package acceptlistener keeps the permanent Accept error of a listener that
// an http.Server serves. When Shutdown or Close starts before Accept returns,
// Serve reports http.ErrServerClosed in place of that error, so the caller
// reads it from the listener to still report the listener failure.
package acceptlistener

import (
	"errors"
	"net"
	"sync"
)

// Listener is a net.Listener that keeps the first permanent error of Accept.
// Set the embedded Listener before the first Accept.
type Listener struct {
	net.Listener

	mu  sync.Mutex
	err error
}

// Accept accepts from the embedded listener and returns its result unchanged.
// It keeps the first error that is permanent. net.ErrClosed, also when wrapped,
// is the normal end of a closed listener, and net/http retries a temporary
// error, so neither one is kept.
func (l *Listener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err == nil || errors.Is(err, net.ErrClosed) {
		return conn, err
	}
	// Match net/http's retry rule for the error returned directly by Accept.
	if ne, ok := err.(net.Error); ok && ne.Temporary() {
		return conn, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err == nil {
		l.err = err
	}
	return conn, err
}

// Err returns the first permanent error that Accept returned, or nil. It is
// safe to call while another goroutine accepts.
func (l *Listener) Err() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}
