// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// closeTracker is a net.Conn that records Close calls.
type closeTracker struct {
	net.Conn
	closed chan struct{}
	once   atomic.Bool
}

func newCloseTracker() *closeTracker {
	return &closeTracker{closed: make(chan struct{})}
}

func (c *closeTracker) Close() error {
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
