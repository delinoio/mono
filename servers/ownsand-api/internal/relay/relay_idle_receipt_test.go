// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// idleReceiptLimits keeps the keepalive out of the way. The real idle timer
// fires after IdleTimeout of real time; the stepClock decides what elapsed
// time the idle check reads.
var idleReceiptLimits = Limits{
	StreamBuffer:       datapath.MinWindowSize,
	MaxStreamsPerConn:  2,
	MaxStreamsPerGrant: 2,
	Keepalive:          time.Hour,
	IdleTimeout:        100 * time.Millisecond,
}

// idleReceiptSettle is how long a test waits to show that the idle check did
// not close the connection. It covers several idle timer rounds.
const idleReceiptSettle = 400 * time.Millisecond

// sampleGateClock stops the reader right after it samples the monotonic
// clock for a receipt, still inside the receipt critical section. The sample
// is the reading that the idle check must honor.
type sampleGateClock struct {
	*stepClock
	armed       atomic.Bool
	sampled     chan struct{}
	release     chan struct{}
	releaseOnce sync.Once
}

func newSampleGateClock() *sampleGateClock {
	return &sampleGateClock{stepClock: newStepClock(), sampled: make(chan struct{}), release: make(chan struct{})}
}

func (c *sampleGateClock) Elapsed() time.Duration {
	elapsed := c.stepClock.Elapsed()
	if c.armed.Swap(false) {
		close(c.sampled)
		<-c.release
	}
	return elapsed
}

// open releases the reader. It is safe to call more than once.
func (c *sampleGateClock) open() { c.releaseOnce.Do(func() { close(c.release) }) }

// TestIdleCheckHonorsReceiptSampledBeforeDeadline covers a reader that
// sampled a frame inside the idle interval and then paused before it
// finished the bookkeeping. The idle timer fires at the old deadline and
// reads a clock that is past it. The frame still counts: the connection must
// stay open.
//
// The test arms the gate and waits for the reader's sample before it starts
// the idle watcher. The watcher's own startup clock read then cannot take the
// one-shot gate, so the reader is the goroutine that is held at 60ms while it
// owns receiptMu.
func TestIdleCheckHonorsReceiptSampledBeforeDeadline(t *testing.T) {
	t.Parallel()
	clock := newSampleGateClock()
	c := NewConnWithClock(t.Context(), "device", 1, idleReceiptLimits, clock)
	defer func() {
		clock.open()
		c.Close(ErrConnClosed)
	}()

	// The old deadline is IdleTimeout after the last receipt at 0.
	clock.advance(60 * time.Millisecond)
	clock.armed.Store(true)
	dispatched := make(chan error, 1)
	go func() { dispatched <- c.dispatch(datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})) }()
	select {
	case <-clock.sampled:
	case <-time.After(5 * time.Second):
		t.Fatal("the reader did not sample the receipt clock")
	}
	// The reader sampled 60ms and is held inside the receipt critical
	// section. The clock moves past the old deadline at 100ms before the
	// reader publishes the receipt. Only then does the watcher start: its
	// startup timer is already due, so it enters the idle check at once.
	clock.advance(90 * time.Millisecond)
	go c.watchIdle()

	// While the reader is held, the idle check must wait for receiptMu and
	// must not close the connection.
	select {
	case <-c.Done():
		t.Fatalf("the idle check closed the connection (%v) although a frame was sampled inside the idle interval", c.Err())
	case <-time.After(idleReceiptSettle):
	}
	clock.open()
	select {
	case err := <-dispatched:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the reader did not finish after the gate opened")
	}
	// The reader published the receipt that it sampled, not the later
	// clock reading. Read it under receiptMu as the idle check does.
	c.receiptMu.Lock()
	lastRecv := time.Duration(c.lastRecv.Load())
	c.receiptMu.Unlock()
	if lastRecv != 60*time.Millisecond {
		t.Fatalf("lastRecv = %v, want the sampled 60ms", lastRecv)
	}
	// 150ms is inside the renewed deadline at 160ms.
	select {
	case <-c.Done():
		t.Fatalf("the connection closed (%v) after the reader published a receipt inside the idle interval", c.Err())
	case <-time.After(idleReceiptSettle):
	}
}

// TestIdleCheckClosesTrulyIdleConnection is the control: when no frame
// arrives, the idle check closes the connection with ErrIdle once the clock
// passes the deadline, and a frame sampled before the deadline moves it.
func TestIdleCheckClosesTrulyIdleConnection(t *testing.T) {
	t.Parallel()
	clock := newSampleGateClock()
	c := NewConnWithClock(t.Context(), "device", 1, idleReceiptLimits, clock)
	defer c.Close(ErrConnClosed)
	go c.watchIdle()

	clock.advance(60 * time.Millisecond)
	if err := c.dispatch(datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})); err != nil {
		t.Fatal(err)
	}
	// 150ms is past the old deadline (100ms) and inside the new one (160ms).
	clock.advance(90 * time.Millisecond)
	select {
	case <-c.Done():
		t.Fatalf("the idle check closed the connection (%v) before the moved deadline", c.Err())
	case <-time.After(idleReceiptSettle):
	}
	// Past the moved deadline with no further frame.
	clock.advance(20 * time.Millisecond)
	select {
	case <-c.Done():
		if err := c.Err(); !errors.Is(err, ErrIdle) {
			t.Fatalf("close cause = %v, want ErrIdle", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the idle check did not close a truly idle connection")
	}
}
