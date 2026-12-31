// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

var errTestAdmission = errors.New("test admission rejected")

// assertNoOpenState fails when c still holds a stream slot, a grant slot, a
// reserved final, an outbound token or a queued frame.
func assertNoOpenState(t *testing.T, c *Conn, grant string) {
	t.Helper()
	if c.StreamCount() != 0 || perGrantCount(c, grant) != 0 || c.pendingFinals != 0 ||
		len(c.openGate) != 0 || len(c.slots) != 0 || len(c.out) != 0 {
		t.Fatalf("rejected Open retained admission state: streams=%d grant=%d finals=%d gate=%d slots=%d queued=%d",
			c.StreamCount(), perGrantCount(c, grant), c.pendingFinals, len(c.openGate), len(c.slots), len(c.out))
	}
}

// TestOpenAdmissionRechecksAfterWaitingForQueueRoom changes the decision of
// the admission check while an Open waits for room in the full outbound
// queue (the decision between the first check and the final admission). The
// check must run only after the wait, reject the stream, and leave no stream
// open frame, stream close frame, stream slot or outbound token behind.
// It runs in a synctest bubble so that synctest.Wait returns only when the
// Open is durably blocked on the full queue: a check that runs before that
// wait has already run by then.
func TestOpenAdmissionRechecksAfterWaitingForQueueRoom(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := NewConn(context.Background(), "device", 1, testLimits)
		filler := fillOutbound(c)
		var rejecting atomic.Bool
		var calls atomic.Int32
		ctx, cancel := context.WithCancel(context.Background())
		var workers openWorkers
		cleanupOpenWorkers(t, &workers, c, cancel)
		result := make(chan openResult, 1)
		workers.wg.Add(1)
		go func() {
			defer workers.wg.Done()
			s, err := c.Open(ctx, "grant", "sandbox", WithAdmission(func(context.Context) error {
				calls.Add(1)
				if rejecting.Load() {
					return errTestAdmission
				}
				return nil
			}))
			result <- openResult{s, err}
		}()
		synctest.Wait()
		if got := c.StreamCount(); got != 1 {
			t.Fatalf("StreamCount while the Open waits for queue room = %d, want 1", got)
		}
		if len(c.slots) != cap(c.slots) || len(result) != 0 {
			t.Fatalf("Open does not wait for queue room: slots=%d/%d results=%d", len(c.slots), cap(c.slots), len(result))
		}
		if got := calls.Load(); got != 0 {
			t.Fatalf("admission check ran %d times while the Open waits for queue room, want 0", got)
		}
		// The billing state changes while the Open waits; then room appears.
		rejecting.Store(true)
		for i := 0; i < filler; i++ {
			takeOut(c)
		}
		r := waitOpen(t, result, time.Second)
		var ae *AdmissionError
		if r.s != nil || !errors.As(r.err, &ae) || !errors.Is(r.err, errTestAdmission) {
			t.Fatalf("Open = %v, %v, want nil and an AdmissionError that wraps the check error", r.s, r.err)
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("admission check ran %d times, want 1", got)
		}
		assertNoOpenState(t, c, "grant")

		// The rejected stream_id stays used, and the connection admits again.
		s, err := c.Open(context.Background(), "grant", "sandbox")
		if err != nil {
			t.Fatal(err)
		}
		if s.ID != 2 {
			t.Fatalf("stream ID after a rejected Open = %d, want 2", s.ID)
		}
		if f := takeOut(c); f.GetRelayStreamOpen() == nil || f.GetStreamId() != 2 {
			t.Fatalf("first queued frame = %v, want the stream open of stream 2 and no frame of the rejected stream", f)
		}
	})
}

// TestOpenAdmissionRejectionKeepsOpenStreams checks that a rejected admission
// does not affect a stream that was admitted before: it stays open, keeps its
// slots and is not sent a stream close frame.
func TestOpenAdmissionRejectionKeepsOpenStreams(t *testing.T) {
	t.Parallel()
	c := NewConn(context.Background(), "device", 1, testLimits)
	admitted, err := c.Open(context.Background(), "grant", "sandbox", WithAdmission(func(context.Context) error { return nil }))
	if err != nil {
		t.Fatal(err)
	}
	if f := takeOut(c); f.GetRelayStreamOpen() == nil || f.GetStreamId() != admitted.ID {
		t.Fatalf("queued frame = %v, want the stream open of stream %d", f, admitted.ID)
	}
	if s, err := c.Open(context.Background(), "grant", "sandbox", WithAdmission(func(context.Context) error { return errTestAdmission })); s != nil || !errors.Is(err, errTestAdmission) {
		t.Fatalf("rejected Open = %v, %v, want nil and the check error", s, err)
	}
	if got := c.StreamCount(); got != 1 {
		t.Fatalf("StreamCount after the rejection = %d, want 1 (the admitted stream)", got)
	}
	if got := perGrantCount(c, "grant"); got != 1 {
		t.Fatalf("grant streams after the rejection = %d, want 1", got)
	}
	if f, ok := tryTakeOut(c); ok {
		t.Fatalf("unexpected queued frame %v after the rejection", f)
	}
	select {
	case <-admitted.closedCh:
		t.Fatal("the admitted stream closed after a later rejection")
	default:
	}
}

// TestOpenAdmissionChecksOutsideConnectionLock checks that the admission
// check can read a database: it must not run under the connection lock, and
// it runs with the open gate held so that opens keep their stream_id order.
func TestOpenAdmissionChecksOutsideConnectionLock(t *testing.T) {
	t.Parallel()
	c := NewConn(context.Background(), "device", 1, testLimits)
	var locked, gateHeld bool
	s, err := c.Open(context.Background(), "grant", "sandbox", WithAdmission(func(context.Context) error {
		if c.mu.TryLock() {
			c.mu.Unlock()
		} else {
			locked = true
		}
		gateHeld = len(c.openGate) == 1
		return nil
	}))
	if err != nil || s == nil {
		t.Fatalf("Open = %v, %v", s, err)
	}
	if locked {
		t.Fatal("the admission check ran under the connection lock")
	}
	if !gateHeld {
		t.Fatal("the admission check ran without the open gate")
	}
}
