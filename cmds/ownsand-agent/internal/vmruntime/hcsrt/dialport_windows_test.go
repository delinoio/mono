// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/Microsoft/go-winio"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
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

// dialEnd ends a VM while a dial is pending and names the error of that dial.
type dialEnd struct {
	name string
	end  func()
	want error
}

// dialTarget is one guest dial of the runtime over a controlled connect.
type dialTarget struct {
	dial func(context.Context) (net.Conn, error)
	// ends are the ways to end the VM.
	ends []dialEnd
}

// errTestVMStopped is the error text of a dial that the exit of a sandbox VM
// ended.
const errTestVMStopped = "hcsrt: the VM stopped"

// dialTargets are the guest dials of the runtime. Each call of a target builds
// a fresh VM, inside the synctest bubble of its caller.
var dialTargets = []struct {
	name string
	// ways is the number of dialTarget.ends.
	ways int
	new  func(hvsockDialer) dialTarget
}{
	{name: "tunnel", ways: 1, new: func(dial hvsockDialer) dialTarget {
		v := newDialTestVM()
		v.hvDial = dial
		return dialTarget{dial: v.dialTunnel, ends: []dialEnd{{name: "VM exit", end: v.markExited}}}
	}},
	{name: "guest helper", ways: 1, new: func(dial hvsockDialer) dialTarget {
		v := newDialTestVM()
		v.hvDial = dial
		return dialTarget{dial: v.Dial, ends: []dialEnd{{name: "VM exit", end: v.markExited}}}
	}},
	{name: "build VM guest helper", ways: 2, new: func(dial hvsockDialer) dialTarget {
		b := newTestBuildVM()
		b.hvDial = dial
		return dialTarget{dial: b.Dial, ends: []dialEnd{
			{name: "VM exit", end: b.sys.markExited, want: errBuildVMStoppedBeforeReady},
			// Close closes stop before it terminates the VM.
			{name: "stop", end: func() { close(b.stop) }, want: errSystemHandleClosed},
		}}
	}},
}

// eachDialTarget runs test for every guest dial on a fake clock.
func eachDialTarget(t *testing.T, test func(t *testing.T, p *pendingDial, target dialTarget)) {
	t.Helper()
	for _, target := range dialTargets {
		t.Run(target.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				p := newPendingDial()
				test(t, p, target.new(p.dial))
			})
		})
	}
}

type dialResult struct {
	conn net.Conn
	err  error
}

// startDial runs dial and returns after its connect is pending.
func startDial(ctx context.Context, t *testing.T, p *pendingDial, dial func(context.Context) (net.Conn, error)) <-chan dialResult {
	t.Helper()
	result := make(chan dialResult, 1)
	go func() {
		conn, err := dial(ctx)
		result <- dialResult{conn: conn, err: err}
	}()
	<-p.started
	synctest.Wait()
	select {
	case r := <-result:
		t.Fatalf("the dial returned %v before anything ended it", r.err)
	default:
	}
	return result
}

// endedDial returns the result of a dial that must have returned by now.
func endedDial(t *testing.T, result <-chan dialResult) dialResult {
	t.Helper()
	synctest.Wait()
	select {
	case r := <-result:
		return r
	default:
		t.Fatal("the pending dial did not return")
		return dialResult{}
	}
}

func TestDialPortReturnsWhenTheCallerCancels(t *testing.T) {
	t.Parallel()
	eachDialTarget(t, func(t *testing.T, p *pendingDial, target dialTarget) {
		ctx, cancel := context.WithCancel(t.Context())
		result := startDial(ctx, t, p, target.dial)
		cancel()
		if r := endedDial(t, result); r.conn != nil || !errors.Is(r.err, context.Canceled) {
			t.Fatalf("dial = %v, %v, want context.Canceled", r.conn, r.err)
		}
		if p.released.Load() != 1 {
			t.Fatalf("released sockets = %d, want 1", p.released.Load())
		}
	})
}

func TestDialPortReturnsAtTheDialTimeout(t *testing.T) {
	t.Parallel()
	eachDialTarget(t, func(t *testing.T, p *pendingDial, target dialTarget) {
		start := time.Now()
		// The fake clock reaches dialTimeout while the connect is pending.
		conn, err := target.dial(t.Context())
		if conn != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("dial = %v, %v, want a deadline error", conn, err)
		}
		if waited := time.Since(start); waited != dialTimeout {
			t.Fatalf("the dial returned after %v, want %v", waited, dialTimeout)
		}
		if p.released.Load() != 1 {
			t.Fatalf("released sockets = %d, want 1", p.released.Load())
		}
	})
}

func TestDialPortReturnsWhenTheVMEnds(t *testing.T) {
	t.Parallel()
	for _, target := range dialTargets {
		for way := range target.ways {
			t.Run(fmt.Sprintf("%s/%d", target.name, way), func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					p := newPendingDial()
					target := target.new(p.dial)
					end := target.ends[way]
					result := startDial(t.Context(), t, p, target.dial)
					end.end()
					r := endedDial(t, result)
					switch {
					case r.conn != nil || r.err == nil:
						t.Fatalf("%s: dial = %v, %v, want an error", end.name, r.conn, r.err)
					case end.want != nil && !errors.Is(r.err, end.want):
						t.Fatalf("%s: dial = %v, want %v", end.name, r.err, end.want)
					case end.want == nil && r.err.Error() != errTestVMStopped:
						t.Fatalf("%s: dial = %v, want %s", end.name, r.err, errTestVMStopped)
					}
					if p.released.Load() != 1 {
						t.Fatalf("released sockets = %d, want 1", p.released.Load())
					}
				})
			})
		}
	}
}

func TestDialPortReturnsACompletedConnection(t *testing.T) {
	t.Parallel()
	eachDialTarget(t, func(t *testing.T, p *pendingDial, target dialTarget) {
		client, server := net.Pipe()
		defer server.Close()
		ctx, cancel := context.WithCancel(t.Context())
		result := startDial(ctx, t, p, target.dial)
		p.finish <- client
		r := endedDial(t, result)
		if r.err != nil || r.conn != client {
			t.Fatalf("dial = %v, %v, want the completed connection", r.conn, r.err)
		}
		// The end of the dial context does not close a returned connection.
		cancel()
		synctest.Wait()
		go func() { _, _ = server.Write([]byte("x")) }()
		buf := make([]byte, 1)
		if n, err := r.conn.Read(buf); n != 1 || err != nil {
			t.Fatalf("read = %d, %v, want an open connection", n, err)
		}
		r.conn.Close()
		if p.released.Load() != 0 {
			t.Fatalf("released sockets = %d, want 0", p.released.Load())
		}
	})
}

func TestDialPortClosesAConnectionThatCompletesAfterCancellation(t *testing.T) {
	t.Parallel()
	eachDialTarget(t, func(t *testing.T, p *pendingDial, target dialTarget) {
		p.ignoreContext = true
		ctx, cancel := context.WithCancel(t.Context())
		result := startDial(ctx, t, p, target.dial)
		cancel()
		if r := endedDial(t, result); r.conn != nil || !errors.Is(r.err, context.Canceled) {
			t.Fatalf("dial = %v, %v, want context.Canceled and no connection", r.conn, r.err)
		}
		if p.late == nil || !p.late.closed.Load() {
			t.Fatal("the dial did not close the connection that completed after the cancellation")
		}
	})
}

// A readiness request returns on its own context, and net/http cancels the dial
// that no request waits for when the client closes its idle connections.
func TestCanceledCheckReadyReleasesThePendingGuestHelperConnect(t *testing.T) {
	t.Parallel()
	eachDialTarget(t, func(t *testing.T, p *pendingDial, target dialTarget) {
		client := guestclient.New(target.dial)
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan error, 1)
		go func() {
			_, err := client.CheckReady(ctx)
			result <- err
		}()
		<-p.started
		synctest.Wait()
		start := time.Now()
		cancel()
		synctest.Wait()
		select {
		case err := <-result:
			if connect.CodeOf(err) != connect.CodeCanceled {
				t.Fatalf("CheckReady = %v, want a canceled error", err)
			}
		default:
			t.Fatal("CheckReady did not return after the caller canceled")
		}
		client.Close()
		synctest.Wait()
		if p.released.Load() != 1 {
			t.Fatalf("released sockets = %d, want 1", p.released.Load())
		}
		if waited := time.Since(start); waited != 0 {
			t.Fatalf("the connect was released after %v, want at once", waited)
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
		v.hvDial = func(context.Context, *winio.HvsockAddr) (net.Conn, error) {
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
