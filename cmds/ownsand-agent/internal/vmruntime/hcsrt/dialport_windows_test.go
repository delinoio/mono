// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/Microsoft/go-winio"
)

// pendingDial is a controlled hvsockDialer: its connect stays pending until
// the test completes it or the dial context ends, like an overlapped
// ConnectEx that the caller can cancel.
type pendingDial struct {
	started chan struct{}
	// finish completes the pending connect with a connection.
	finish chan net.Conn
	// ignoreContext models a connect that completes as the context ends: the
	// dial still returns the connection, not the context error.
	ignoreContext bool
	// released counts the native sockets that the dial gave up.
	released atomic.Int32
	// late is the connection that completed after the context ended.
	late *closeTrackingConn
}

// closeTrackingConn records that it was closed.
type closeTrackingConn struct {
	net.Conn
	closed atomic.Bool
}

func (c *closeTrackingConn) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}

func newPendingDial() *pendingDial {
	return &pendingDial{started: make(chan struct{}), finish: make(chan net.Conn, 1)}
}

func (p *pendingDial) dial(ctx context.Context, _ *winio.HvsockAddr) (net.Conn, error) {
	close(p.started)
	if p.ignoreContext {
		<-ctx.Done()
		client, server := net.Pipe()
		go func() { _, _ = io.Copy(io.Discard, server) }()
		p.late = &closeTrackingConn{Conn: client}
		return p.late, nil
	}
	select {
	case conn := <-p.finish:
		return conn, nil
	case <-ctx.Done():
		p.released.Add(1)
		return nil, ctx.Err()
	}
}

func newDialTestVM() *vm {
	return &vm{id: "sb", exited: make(chan struct{}), stopping: make(chan struct{})}
}

func TestDialPortReturnsWhenTheCallerCancels(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v, p := newDialTestVM(), newPendingDial()
		ctx, cancel := context.WithCancel(t.Context())
		v.tunnelDial = p.dial
		result := make(chan error, 1)
		go func() {
			conn, err := v.dialTunnel(ctx)
			if conn != nil {
				conn.Close()
			}
			result <- err
		}()
		<-p.started
		synctest.Wait()
		select {
		case err := <-result:
			t.Fatalf("dialTunnel returned %v before the context ended", err)
		default:
		}
		cancel()
		synctest.Wait()
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("dialTunnel = %v, want context.Canceled", err)
			}
		default:
			t.Fatal("dialTunnel did not return after the caller canceled")
		}
		if p.released.Load() != 1 {
			t.Fatalf("released sockets = %d, want 1", p.released.Load())
		}
	})
}

func TestDialPortReturnsAtTheDialTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v, p := newDialTestVM(), newPendingDial()
		v.tunnelDial = p.dial
		// The fake clock reaches dialTimeout while the connect is pending.
		conn, err := v.dialTunnel(t.Context())
		if conn != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("dialTunnel = %v, %v, want a deadline error", conn, err)
		}
		if p.released.Load() != 1 {
			t.Fatalf("released sockets = %d, want 1", p.released.Load())
		}
	})
}

func TestDialPortReturnsWhenTheVMExits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v, p := newDialTestVM(), newPendingDial()
		v.tunnelDial = p.dial
		result := make(chan error, 1)
		go func() {
			_, err := v.dialTunnel(t.Context())
			result <- err
		}()
		<-p.started
		synctest.Wait()
		v.markExited()
		synctest.Wait()
		select {
		case err := <-result:
			if err == nil || err.Error() != "hcsrt: the VM stopped" {
				t.Fatalf("dialTunnel = %v, want the VM stopped", err)
			}
		default:
			t.Fatal("dialTunnel did not return after the VM exited")
		}
		if p.released.Load() != 1 {
			t.Fatalf("released sockets = %d, want 1", p.released.Load())
		}
	})
}

func TestDialPortReturnsACompletedConnection(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v, p := newDialTestVM(), newPendingDial()
		v.tunnelDial = p.dial
		client, server := net.Pipe()
		defer server.Close()
		result := make(chan net.Conn, 1)
		go func() {
			conn, err := v.dialTunnel(t.Context())
			if err != nil {
				t.Errorf("dialTunnel: %v", err)
			}
			result <- conn
		}()
		<-p.started
		p.finish <- client
		synctest.Wait()
		conn := <-result
		if conn != client {
			t.Fatalf("dialTunnel returned %v, want the completed connection", conn)
		}
		// The connection is open: dialPort did not close it.
		go func() { _, _ = server.Write([]byte("x")) }()
		buf := make([]byte, 1)
		if n, err := conn.Read(buf); n != 1 || err != nil {
			t.Fatalf("read = %d, %v, want an open connection", n, err)
		}
		conn.Close()
		if p.released.Load() != 0 {
			t.Fatalf("released sockets = %d, want 0", p.released.Load())
		}
	})
}

func TestDialPortClosesAConnectionThatCompletesAfterCancellation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		v, p := newDialTestVM(), newPendingDial()
		p.ignoreContext = true
		v.tunnelDial = p.dial
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan error, 1)
		var conn net.Conn
		go func() {
			var err error
			conn, err = v.dialTunnel(ctx)
			result <- err
		}()
		<-p.started
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case err := <-result:
			if conn != nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("dialTunnel = %v, %v, want context.Canceled and no connection", conn, err)
			}
			if p.late == nil || !p.late.closed.Load() {
				t.Fatal("dialTunnel did not close the connection that completed after the cancellation")
			}
		default:
			t.Fatal("dialTunnel did not return after the caller canceled")
		}
	})
}

func TestDialPortClosesAConnectionWhenTheVMAlreadyExited(t *testing.T) {
	t.Parallel()
	// The exit watcher of dialPort runs on its own goroutine and usually has
	// not canceled the dial context yet when the result arrives. Repeat so
	// that the result check meets an active context.
	for range 100 {
		v := newDialTestVM()
		client, server := net.Pipe()
		late := &closeTrackingConn{Conn: client}
		v.tunnelDial = func(context.Context, *winio.HvsockAddr) (net.Conn, error) {
			v.markExited()
			return late, nil
		}
		conn, err := v.dialTunnel(t.Context())
		server.Close()
		if conn != nil || err == nil || err.Error() != "hcsrt: the VM stopped" {
			t.Fatalf("dialTunnel = %v, %v, want the VM stopped and no connection", conn, err)
		}
		if !late.closed.Load() {
			t.Fatal("dialTunnel did not close the connection")
		}
	}
}
