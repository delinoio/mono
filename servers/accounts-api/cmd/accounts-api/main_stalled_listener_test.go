// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

// newStalledListener returns a loopback listener that accepts connections and
// never answers them. Every accepted connection is closed before the cleanup
// that it registers returns.
func newStalledListener(t *testing.T) net.Listener {
	t.Helper()
	listener := newTestListener(t)
	t.Cleanup(holdConnections(listener))
	return listener
}

// holdConnections accepts connections from listener in a goroutine and holds
// them without an answer. release closes the listener, waits for that goroutine
// to return, and only then closes the held connections, so a connection that
// Accept returns while release runs is closed too.
func holdConnections(listener net.Listener) (release func()) {
	// held belongs to the accept goroutine until done is closed.
	var held []net.Conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			held = append(held, conn)
		}
	}()
	return func() {
		_ = listener.Close()
		<-done
		for _, conn := range held {
			_ = conn.Close()
		}
	}
}

// lateAcceptDelay widens the window in which a release that does not wait for
// the accept goroutine would miss the connection. A correct release passes for
// any value.
const lateAcceptDelay = 50 * time.Millisecond

// gatedListener publishes each accepted connection. With returnAfterClose set,
// Accept returns that connection only after Close was called.
type gatedListener struct {
	net.Listener
	returnAfterClose bool
	accepted         chan net.Conn
	closed           chan struct{}
	closeOnce        sync.Once
}

func (l *gatedListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.accepted <- conn
	if l.returnAfterClose {
		<-l.closed
		time.Sleep(lateAcceptDelay)
	}
	return conn, nil
}

func (l *gatedListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return l.Listener.Close()
}

func TestHoldConnectionsClosesEveryAcceptedConnection(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name             string
		returnAfterClose bool
	}{
		{name: "accepted before release"},
		{name: "accepted during release", returnAfterClose: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			listener := &gatedListener{
				Listener:         newTestListener(t),
				returnAfterClose: tc.returnAfterClose,
				accepted:         make(chan net.Conn, 1),
				closed:           make(chan struct{}),
			}
			release := holdConnections(listener)
			t.Cleanup(release)

			client, err := net.Dial("tcp", listener.Addr().String())
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			t.Cleanup(func() { _ = client.Close() })

			var conn net.Conn
			select {
			case conn = <-listener.accepted:
			case <-time.After(5 * time.Second):
				t.Fatal("the listener did not accept the connection")
			}

			release()
			// Setting a deadline fails with net.ErrClosed only on a closed
			// connection, so this checks the server side without waiting.
			if err := conn.SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
				t.Errorf("SetDeadline() after release error = %v, want %v", err, net.ErrClosed)
			}
		})
	}
}
