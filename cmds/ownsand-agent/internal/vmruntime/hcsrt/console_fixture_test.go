// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"errors"
	"fmt"
	"net"
	"os"
	"time"
)

// consoleFixtureBound is the failure bound of one accept or one guest write
// in the console fixtures. A passing test never waits for it: it only turns a
// hang, for example a runtime that never dials, into a named failure. It is
// generous, so it does not depend on the timer granularity of the host or on
// the load of CI.
const consoleFixtureBound = 30 * time.Second

// errConsoleFixtureTimeout marks an accept or a write that exceeded its bound.
var errConsoleFixtureTimeout = errors.New("console fixture timeout")

// acceptWithin accepts one connection on l and fails after d. The error names
// the attempt number. On timeout, it closes the listener and returns
// errConsoleFixtureTimeout. The accept goroutine closes any late connection.
func acceptWithin(l net.Listener, attempt int, d time.Duration) (net.Conn, error) {
	type result struct {
		conn net.Conn
		err  error
	}
	// A send transfers ownership only when the caller receives the result.
	results := make(chan result)
	abandoned := make(chan struct{})
	go func() {
		conn, err := l.Accept()
		select {
		case results <- result{conn, err}:
		case <-abandoned:
			if conn != nil {
				conn.Close()
			}
		}
	}()

	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case r := <-results:
		if r.err != nil {
			return nil, fmt.Errorf("accept attempt %d failed: %w", attempt, r.err)
		}
		return r.conn, nil
	case <-timer.C:
		close(abandoned)
		l.Close()
		return nil, fmt.Errorf("accept attempt %d timed out after %s: %w", attempt, d, errConsoleFixtureTimeout)
	}
}

// writeWithin writes data to conn and fails after d. The error names the
// attempt number, and conn is closed when the write times out. It returns
// errConsoleFixtureTimeout for a timeout.
func writeWithin(conn net.Conn, attempt int, data []byte, d time.Duration) error {
	if err := conn.SetWriteDeadline(time.Now().Add(d)); err != nil {
		conn.Close()
		return fmt.Errorf("guest write attempt %d: set the write deadline: %w", attempt, err)
	}
	_, err := conn.Write(data)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, os.ErrDeadlineExceeded):
		conn.Close()
		return fmt.Errorf("guest write attempt %d timed out after %s, so the console copy may have stopped draining the pipe: %w", attempt, d, errConsoleFixtureTimeout)
	default:
		return fmt.Errorf("guest write attempt %d failed: %w", attempt, err)
	}
}
