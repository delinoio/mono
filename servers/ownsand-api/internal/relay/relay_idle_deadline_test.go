// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// idleDeadlineLimits uses the production keepalive and idle intervals, so a
// test shows the ten-second gap that a keepalive-sized idle ticker would add.
var idleDeadlineLimits = Limits{
	StreamBuffer:       datapath.MinWindowSize,
	MaxStreamsPerConn:  4,
	MaxStreamsPerGrant: 4,
	Keepalive:          30 * time.Second,
	IdleTimeout:        90 * time.Second,
}

// idleDeadlineConn runs a connection on the system clock inside a synctest
// bubble, where that clock is fake and moves only when every goroutine
// blocks. It returns the connection, the feed for received frames and a
// function that reports when the connection closed, relative to start.
//
// deliver hands one keepalive to the connection and returns the connection's
// close cause when the connection closed before the handoff or while the
// reader settled after it, and nil otherwise. It never blocks on a connection
// whose reader has exited, so a test can report an early close and still run
// its cleanup.
func idleDeadlineConn(t *testing.T) (c *Conn, deliver func() error, closedAfter func() time.Duration) {
	t.Helper()
	start := time.Now()
	c = NewConn(context.Background(), "device", 1, idleDeadlineLimits)
	recvCh := make(chan *ownsandv1.DataFrame)
	recv := func() (*ownsandv1.DataFrame, error) {
		select {
		case f := <-recvCh:
			return f, nil
		case <-c.Done():
			return nil, c.Err()
		}
	}
	// The send never blocks, so only the receive deadline can close the
	// connection.
	send := func(*ownsandv1.DataFrame) error { return nil }
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		_ = c.Run(recv, send)
	}()
	var closedAt time.Duration
	closed := make(chan struct{})
	go func() {
		<-c.Done()
		closedAt = time.Since(start)
		close(closed)
	}()
	t.Cleanup(func() {
		c.Close(errors.New("test done"))
		<-runDone
		<-closed
	})
	deliver = func() error {
		select {
		case recvCh <- datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{}):
		case <-c.Done():
			return c.Err()
		}
		synctest.Wait()
		// The close may have happened while the reader consumed the frame.
		return c.Err()
	}
	closedAfter = func() time.Duration {
		synctest.Wait()
		select {
		case <-closed:
			return closedAt
		default:
			t.Fatal("the connection is still open")
			return 0
		}
	}
	return c, deliver, closedAfter
}

// requireOpenFor sleeps for d and fails the test if the connection closed.
func requireOpenFor(t *testing.T, c *Conn, d time.Duration) {
	t.Helper()
	time.Sleep(d)
	synctest.Wait()
	if err := c.Err(); err != nil {
		t.Fatalf("connection closed with %v after a %v wait, want it open", err, d)
	}
}

func TestIdleClosesAtLastReceivePlusIdleTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, deliver, closedAfter := idleDeadlineConn(t)
		time.Sleep(time.Second)
		// A complete frame at t=1s.
		if err := deliver(); err != nil {
			t.Fatalf("relay closed (%v) before keepalive scheduled at %v", err, time.Second)
		}
		// One nanosecond before t=91s the connection is still open.
		requireOpenFor(t, c, idleDeadlineLimits.IdleTimeout-time.Nanosecond)
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if got, want := closedAfter(), time.Second+idleDeadlineLimits.IdleTimeout; got != want {
			t.Fatalf("closed at %v, want %v", got, want)
		}
		if err := c.Err(); !errors.Is(err, ErrIdle) {
			t.Fatalf("close cause = %v, want ErrIdle", err)
		}
	})
}

func TestIdleDeadlineRenewedByTimelyFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, deliver, closedAfter := idleDeadlineConn(t)
		time.Sleep(time.Second)
		if err := deliver(); err != nil { // t=1s
			t.Fatalf("relay closed (%v) before keepalive scheduled at %v", err, time.Second)
		}
		time.Sleep(60 * time.Second)
		// t=61s, before the first deadline of t=91s.
		if err := deliver(); err != nil {
			t.Fatalf("relay closed (%v) before keepalive scheduled at %v", err, 61*time.Second)
		}
		// The old deadline passes and the connection stays open.
		requireOpenFor(t, c, 40*time.Second) // t=101s
		// The renewed deadline is t=61s+90s=151s.
		requireOpenFor(t, c, 50*time.Second-time.Nanosecond)
		time.Sleep(time.Nanosecond)
		if got, want := closedAfter(), 61*time.Second+idleDeadlineLimits.IdleTimeout; got != want {
			t.Fatalf("closed at %v, want %v", got, want)
		}
		if err := c.Err(); !errors.Is(err, ErrIdle) {
			t.Fatalf("close cause = %v, want ErrIdle", err)
		}
	})
}

// TestIdleDeadlineDeliverReportsEarlyClose pins the fixture: a delivery after
// the connection closed returns the close cause and does not block, so the
// test can report the cause and run its cleanup.
func TestIdleDeadlineDeliverReportsEarlyClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, deliver, _ := idleDeadlineConn(t)
		sentinel := errors.New("early close")
		time.Sleep(time.Second)
		if err := deliver(); err != nil { // t=1s
			t.Fatalf("relay closed (%v) before keepalive scheduled at %v", err, time.Second)
		}
		c.Close(sentinel)
		synctest.Wait() // The reader exits on the close.
		time.Sleep(60 * time.Second)
		// t=61s: no reader remains, so a plain send would deadlock here.
		if err := deliver(); !errors.Is(err, sentinel) {
			t.Fatalf("deliver after close = %v, want %v", err, sentinel)
		}
	})
}
