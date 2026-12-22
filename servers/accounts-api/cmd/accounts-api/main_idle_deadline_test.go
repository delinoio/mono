// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"
)

// These helpers observe the first read deadline that net/http arms after a
// connection turns idle. net/http uses IdleTimeout for that deadline and falls
// back to ReadTimeout only when IdleTimeout is zero. Closure, elapsed time and
// request logs of a short test cannot tell the two apart when both timeouts
// have the same value, so the keep-alive tests compare the armed deadline.

const (
	// productionReadTimeout is the ReadTimeout that newServer sets. The
	// keep-alive fixtures leave it unchanged, so it stays distinct from the
	// shrunk IdleTimeout.
	productionReadTimeout = 30 * time.Second
	// idleDeadlineSlack bounds how late the server may arm the idle deadline
	// after the recorded StateIdle transition. It covers a CPU-starved run and
	// stays far below productionReadTimeout, so the two settings remain
	// distinguishable.
	idleDeadlineSlack = 5 * time.Second
)

// idleDeadlineViolation reports why deadline, the first read deadline armed
// after the StateIdle transition at idleAt, does not follow idleTimeout. It
// returns nil when the deadline falls between idleTimeout and
// idleTimeout+idleDeadlineSlack after idleAt.
func idleDeadlineViolation(idleAt, deadline time.Time, idleTimeout time.Duration) error {
	if idleAt.IsZero() {
		return errors.New("no StateIdle transition was recorded")
	}
	if deadline.IsZero() {
		return errors.New("the read deadline armed after StateIdle is cleared, want one that follows the idle timeout")
	}
	armed := deadline.Sub(idleAt)
	if armed < idleTimeout {
		return fmt.Errorf("read deadline armed %v after StateIdle, want at least the idle timeout %v", armed, idleTimeout)
	}
	if armed > idleTimeout+idleDeadlineSlack {
		return fmt.Errorf("read deadline armed %v after StateIdle, want at most %v: it does not follow the idle timeout %v", armed, idleTimeout+idleDeadlineSlack, idleTimeout)
	}
	return nil
}

// idleDeadline is the first read deadline armed after a StateIdle transition.
type idleDeadline struct {
	// idleAt is the time that the ConnState callback saw StateIdle.
	idleAt time.Time
	// deadline is the argument of the first SetReadDeadline or SetDeadline call
	// after idleAt. It is the zero time when net/http cleared the deadline.
	deadline time.Time
}

// idleDeadlineListener wraps the connections that it accepts so that they
// record the first read deadline armed after markIdle. serve wraps the accepted
// connection once more, so the ConnState callback never sees the wrapper and
// markIdle takes the listener as its receiver. Each test serves one connection
// per listener, so observed receives at most one value.
type idleDeadlineListener struct {
	net.Listener
	observed chan idleDeadline

	mu     sync.Mutex
	idleAt time.Time
	done   bool
}

func newIdleDeadlineListener(listener net.Listener) *idleDeadlineListener {
	return &idleDeadlineListener{Listener: listener, observed: make(chan idleDeadline, 1)}
}

func (l *idleDeadlineListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &idleDeadlineConn{Conn: conn, listener: l}, nil
}

// markIdle records the StateIdle transition of the connection. Call it from the
// ConnState callback, which net/http runs on the connection goroutine before it
// arms the idle deadline.
func (l *idleDeadlineListener) markIdle(at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.idleAt.IsZero() {
		l.idleAt = at
	}
}

// record keeps the first deadline call after the recorded StateIdle. Calls
// before it belong to the request that net/http served.
func (l *idleDeadlineListener) record(deadline time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done || l.idleAt.IsZero() {
		return
	}
	l.done = true
	l.observed <- idleDeadline{idleAt: l.idleAt, deadline: deadline}
}

// await returns the observed deadline, or fails the test after limit.
func (l *idleDeadlineListener) await(t *testing.T, limit time.Duration) idleDeadline {
	t.Helper()
	select {
	case observed := <-l.observed:
		return observed
	case <-time.After(limit):
		t.Fatalf("server did not arm a read deadline after StateIdle within %v", limit)
		return idleDeadline{}
	}
}

type idleDeadlineConn struct {
	net.Conn
	listener *idleDeadlineListener
}

func (c *idleDeadlineConn) SetReadDeadline(t time.Time) error {
	c.listener.record(t)
	return c.Conn.SetReadDeadline(t)
}

func (c *idleDeadlineConn) SetDeadline(t time.Time) error {
	c.listener.record(t)
	return c.Conn.SetDeadline(t)
}

func TestIdleDeadlineViolation(t *testing.T) {
	t.Parallel()
	const idle = 300 * time.Millisecond
	idleAt := time.Now()
	for _, tc := range []struct {
		name     string
		deadline time.Time
		wantErr  bool
	}{
		{"exactly the idle timeout", idleAt.Add(idle), false},
		{"a little after the idle timeout", idleAt.Add(idle + time.Second), false},
		{"before the idle timeout", idleAt.Add(idle / 2), true},
		{"at the production read timeout", idleAt.Add(productionReadTimeout), true},
		{"cleared", time.Time{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := idleDeadlineViolation(idleAt, tc.deadline, idle); (err != nil) != tc.wantErr {
				t.Errorf("idleDeadlineViolation error = %v, want error: %t", err, tc.wantErr)
			}
		})
	}
	if err := idleDeadlineViolation(time.Time{}, idleAt.Add(idle), idle); err == nil {
		t.Error("idleDeadlineViolation accepted a missing StateIdle transition")
	}
	if idle+idleDeadlineSlack >= productionReadTimeout {
		t.Errorf("idle timeout plus slack %v does not stay below the read timeout %v", idle+idleDeadlineSlack, productionReadTimeout)
	}
}
