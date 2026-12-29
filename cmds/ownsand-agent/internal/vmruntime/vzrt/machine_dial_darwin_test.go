// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"context"
	"errors"
	"net"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Code-Hex/vz/v3"
)

// closeTracker is a net.Conn that records Close calls.
type closeTracker struct {
	net.Conn
	closed chan struct{}
	once   atomic.Bool
	calls  atomic.Int32
}

func newCloseTracker() *closeTracker {
	return &closeTracker{closed: make(chan struct{})}
}

func (c *closeTracker) Close() error {
	c.calls.Add(1)
	if c.once.CompareAndSwap(false, true) {
		close(c.closed)
	}
	return nil
}

func waitClosed(t *testing.T, c *closeTracker) {
	t.Helper()
	select {
	case <-c.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the connection was not closed")
	}
}

func TestDialGuestWithPreCanceledContextDoesNotConnect(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var calls atomic.Int32
	conn, err := dialGuestWith(ctx, func(uint32) (net.Conn, error) {
		calls.Add(1)
		return newCloseTracker(), nil
	}, 1024, nil, time.Minute)
	if conn != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("got (%v, %v), want (nil, context.Canceled)", conn, err)
	}
	// Give a wrongly started goroutine time to run before asserting.
	time.Sleep(50 * time.Millisecond)
	if n := calls.Load(); n != 0 {
		t.Fatalf("connect called %d times, want 0", n)
	}
}

func TestDialGuestWithClosesConnectionWhenContextEndsWithResult(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	tracker := newCloseTracker()
	// connect cancels ctx and then returns a connection, so the result
	// and the ended ctx are both ready by the time the dial selects.
	conn, err := dialGuestWith(ctx, func(uint32) (net.Conn, error) {
		cancel()
		return tracker, nil
	}, 1024, nil, time.Minute)
	if conn != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("got (%v, %v), want (nil, context.Canceled)", conn, err)
	}
	waitClosed(t, tracker)
}

// closeCounter is a net.Conn that counts Close calls.
type closeCounter struct {
	net.Conn
	closes atomic.Int32
}

func (c *closeCounter) Close() error {
	c.closes.Add(1)
	return nil
}

func TestDialGuestWithDiscardsConnectionWhenVMExitedBeforeResult(t *testing.T) {
	t.Parallel()
	// Both the result and the exit signal are ready when the dial selects;
	// run it repeatedly so that every select outcome is exercised.
	for range 200 {
		exited := make(chan struct{})
		counter := &closeCounter{}
		// connect publishes the VM exit and then returns a connection.
		conn, err := dialGuestWith(context.Background(), func(uint32) (net.Conn, error) {
			close(exited)
			return counter, nil
		}, 1024, exited, time.Minute)
		if conn != nil || err == nil || errors.Is(err, context.Canceled) {
			t.Fatalf("got (%v, %v), want a failure for the exited VM", conn, err)
		}
		// The rejected connection is closed once, whichever path rejected it.
		deadline := time.Now().Add(5 * time.Second)
		for counter.closes.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(time.Millisecond)
		if n := counter.closes.Load(); n != 1 {
			t.Fatalf("connection closed %d times, want 1", n)
		}
	}
}

func TestDialGuestWithClosesLateConnection(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	tracker := newCloseTracker()
	exited := make(chan struct{})
	close(exited)
	conn, err := dialGuestWith(context.Background(), func(uint32) (net.Conn, error) {
		<-release
		return tracker, nil
	}, 1024, exited, time.Minute)
	if conn != nil || err == nil {
		t.Fatalf("got (%v, %v), want a failure", conn, err)
	}
	close(release)
	waitClosed(t, tracker)
}

func TestDialGuestWithClosesConnectionAfterTimeout(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	tracker := newCloseTracker()
	conn, err := dialGuestWith(context.Background(), func(uint32) (net.Conn, error) {
		<-release
		return tracker, nil
	}, 1024, nil, 10*time.Millisecond)
	if conn != nil || err == nil || errors.Is(err, context.Canceled) {
		t.Fatalf("got (%v, %v), want a timeout error", conn, err)
	}
	close(release)
	waitClosed(t, tracker)
}

// steppedClock returns base on its first call (the deadline stamp) and
// base+late on every later call (the completion stamp).
func steppedClock(late time.Duration) func() time.Time {
	base := time.Unix(1_000_000, 0)
	var calls atomic.Int32
	return func() time.Time {
		if calls.Add(1) == 1 {
			return base
		}
		return base.Add(late)
	}
}

func TestDialGuestAtRejectsConnectionCompletedAfterDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		late time.Duration
	}{
		{name: "at the deadline", late: time.Minute},
		{name: "after the deadline", late: time.Minute + time.Nanosecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tracker := newCloseTracker()
			// The result is ready before the dial selects, but the clock
			// reports it completed at or after the local deadline.
			conn, err := dialGuestAt(context.Background(), func(uint32) (net.Conn, error) {
				return tracker, nil
			}, 1024, nil, time.Minute, steppedClock(tc.late))
			if conn != nil || !errors.Is(err, errDialTimeout) {
				t.Fatalf("got (%v, %v), want (nil, errDialTimeout)", conn, err)
			}
			waitClosed(t, tracker)
			// A late drain of the result channel must not close it twice.
			time.Sleep(50 * time.Millisecond)
			if n := tracker.calls.Load(); n != 1 {
				t.Fatalf("connection closed %d times, want 1", n)
			}
		})
	}
}

func TestDialGuestAtRejectsLateNativeErrorAsTimeout(t *testing.T) {
	t.Parallel()
	conn, err := dialGuestAt(context.Background(), func(uint32) (net.Conn, error) {
		return nil, errors.New("refused")
	}, 1024, nil, time.Minute, steppedClock(time.Hour))
	if conn != nil || !errors.Is(err, errDialTimeout) {
		t.Fatalf("got (%v, %v), want (nil, errDialTimeout)", conn, err)
	}
}

func TestDialGuestWithRejectsTypedNilConnectionOnNativeError(t *testing.T) {
	t.Parallel()
	var nativeConn *vz.VirtioSocketConnection
	var conn net.Conn = nativeConn
	wantErr := errors.New("native connect failed")
	gotConn, err := dialGuestWith(context.Background(), func(uint32) (net.Conn, error) {
		return conn, wantErr
	}, 1024, nil, time.Minute)
	if gotConn != nil || !errors.Is(err, wantErr) {
		t.Fatalf("got (%v, %v), want (nil, native connect error)", gotConn, err)
	}
}

func TestDialGuestWithIgnoresLateTypedNilConnectionOnNativeError(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	connectStarted := make(chan struct{})
	release := make(chan struct{})
	connectReturned := make(chan struct{})
	var nativeConn *vz.VirtioSocketConnection
	var conn net.Conn = nativeConn
	wantErr := errors.New("native connect failed")
	go func() {
		<-connectStarted
		cancel()
		close(release)
	}()
	gotConn, err := dialGuestWith(ctx, func(uint32) (net.Conn, error) {
		close(connectStarted)
		<-release
		defer close(connectReturned)
		return conn, wantErr
	}, 1024, nil, time.Minute)
	if gotConn != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("got (%v, %v), want (nil, context.Canceled)", gotConn, err)
	}
	select {
	case <-connectReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("connect did not return")
	}
	// Let the abandoned-result goroutine drain the failed result. It must not
	// call Close on the typed nil connection.
	time.Sleep(50 * time.Millisecond)
}

func TestDialGuestAtReturnsConnectionCompletedBeforeDeadline(t *testing.T) {
	t.Parallel()
	tracker := newCloseTracker()
	conn, err := dialGuestAt(context.Background(), func(uint32) (net.Conn, error) {
		return tracker, nil
	}, 1024, nil, time.Minute, steppedClock(time.Minute-time.Nanosecond))
	if err != nil || conn != net.Conn(tracker) {
		t.Fatalf("got (%v, %v), want the connection", conn, err)
	}
	if n := tracker.calls.Load(); n != 0 {
		t.Fatalf("a timely connection was closed %d times", n)
	}
}

func TestDialGuestWithEndedContextWinsOverNativeError(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	// connect cancels ctx and then fails, so the native error and the
	// ended ctx are both ready by the time the dial selects.
	conn, err := dialGuestWith(ctx, func(uint32) (net.Conn, error) {
		cancel()
		return nil, errors.New("refused")
	}, 1024, nil, time.Minute)
	if conn != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("got (%v, %v), want (nil, context.Canceled)", conn, err)
	}
}

func TestDialGuestWithReturnsConnectionOnSuccess(t *testing.T) {
	t.Parallel()
	tracker := newCloseTracker()
	var gotPort atomic.Uint32
	conn, err := dialGuestWith(context.Background(), func(port uint32) (net.Conn, error) {
		gotPort.Store(port)
		return tracker, nil
	}, 4242, nil, time.Minute)
	if err != nil || conn != net.Conn(tracker) {
		t.Fatalf("got (%v, %v), want the connection", conn, err)
	}
	if gotPort.Load() != 4242 {
		t.Fatalf("connected to port %d, want 4242", gotPort.Load())
	}
	select {
	case <-tracker.closed:
		t.Fatal("a successful connection was closed")
	default:
	}
}

func TestDialGuestWithPropagatesConnectError(t *testing.T) {
	t.Parallel()
	want := errors.New("refused")
	conn, err := dialGuestWith(context.Background(), func(uint32) (net.Conn, error) {
		return nil, want
	}, 1024, nil, time.Minute)
	if conn != nil || !errors.Is(err, want) {
		t.Fatalf("got (%v, %v), want (nil, %v)", conn, err, want)
	}
}

// retainedOwner stands in for the *vz.VirtualMachine: it reports through
// finalized when the garbage collector finalizes it.
type retainedOwner struct {
	_         [64]byte
	finalized chan struct{}
}

func newRetainedOwner() *retainedOwner {
	o := &retainedOwner{finalized: make(chan struct{})}
	runtime.SetFinalizer(o, func(o *retainedOwner) { close(o.finalized) })
	return o
}

// TestDialGuestWithRetainsOwnerUntilPendingConnectReturns abandons a pending
// connect, drops every other reference to the owner and forces collections: the
// owner must survive until connect returns, and the late connection is closed.
func TestDialGuestWithRetainsOwnerUntilPendingConnectReturns(t *testing.T) {
	t.Parallel()
	owner := newRetainedOwner()
	finalized := owner.finalized
	entered := make(chan struct{})
	release := make(chan struct{})
	tracker := newCloseTracker()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := dialGuestWith(ctx, connectRetaining(owner, func(uint32) (net.Conn, error) {
			close(entered)
			<-release
			return tracker, nil
		}), 1024, nil, time.Minute)
		done <- err
	}()
	<-entered
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("dialGuestWith error = %v, want context.Canceled", err)
	}
	// The caller and the tracked reference are gone; only the pending
	// connect can keep the owner alive.
	owner = nil
	for range 20 {
		runtime.GC()
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-finalized:
		t.Fatal("the owner was finalized while its connect was still pending")
	default:
	}
	close(release)
	waitClosed(t, tracker)
	// Once connect returned nothing retains the owner any more.
	deadline := time.After(5 * time.Second)
	for {
		runtime.GC()
		select {
		case <-finalized:
			return
		case <-deadline:
			t.Fatal("the owner was never released after connect returned")
		case <-time.After(10 * time.Millisecond):
		}
	}
}
