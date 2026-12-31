// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// interruptedSend is a fake send that blocks until interrupt runs, like a
// response write that a write deadline makes fail. After the interrupt it
// stays parked until the test calls finish, so the test controls when the
// writer completes.
type interruptedSend struct {
	send func(*ownsandv1.DataFrame) error
	// interrupt releases the blocked send. It is safe to call repeatedly.
	interrupt func() error
	// finish lets a parked send return. It is safe to call repeatedly.
	finish func()
	// entered closes when the first send starts.
	entered <-chan struct{}
	// interrupted closes when interrupt first runs.
	interrupted <-chan struct{}
	// writerDone closes just before the send returns.
	writerDone <-chan struct{}
	// interruptCalls counts every call of interrupt.
	interruptCalls atomic.Int32
}

func newInterruptedSend(t *testing.T) *interruptedSend {
	t.Helper()
	release := make(chan struct{})
	park := make(chan struct{})
	enteredCh := make(chan struct{})
	interruptedCh := make(chan struct{})
	writerDoneCh := make(chan struct{})
	var started, interruptOnce, finishOnce, doneOnce sync.Once
	s := &interruptedSend{
		entered:     enteredCh,
		interrupted: interruptedCh,
		writerDone:  writerDoneCh,
	}
	s.send = func(*ownsandv1.DataFrame) error {
		started.Do(func() { close(enteredCh) })
		<-release
		// Work after the release: Run must still wait for it.
		<-park
		doneOnce.Do(func() { close(writerDoneCh) })
		return errors.New("write deadline exceeded")
	}
	s.interrupt = func() error {
		s.interruptCalls.Add(1)
		interruptOnce.Do(func() {
			close(interruptedCh)
			close(release)
		})
		return nil
	}
	s.finish = func() { finishOnce.Do(func() { close(park) }) }
	// Release both gates when the test fails before it does, so no send
	// stays blocked behind a failed assertion.
	t.Cleanup(func() {
		_ = s.interrupt()
		s.finish()
	})
	return s
}

// wantInterruptDelay is how long Run lets an in-flight send finish after the
// connection closed before it interrupts the send. It is a literal on purpose:
// it does not follow writerGrace, so a change of the production grace period
// fails these tests.
const wantInterruptDelay = 100 * time.Millisecond

// awaitConnClosed waits until c closed and returns the fake time of the
// closing. It then lets Run start its grace wait. Call it inside a synctest
// bubble.
func awaitConnClosed(c *Conn) time.Time {
	<-c.Done()
	closedAt := time.Now()
	synctest.Wait()
	return closedAt
}

// requireGracePending moves the fake clock to one millisecond before the grace
// period of a connection that closed at closedAt ends, and checks that Run
// neither returned nor interrupted the send yet. A grace timer that fires early
// (for example a zero timer) fails here.
func requireGracePending(t *testing.T, closedAt time.Time, interruptCalls *atomic.Int32, done *runResult) {
	t.Helper()
	time.Sleep(time.Until(closedAt.Add(wantInterruptDelay - time.Millisecond)))
	synctest.Wait()
	if n := interruptCalls.Load(); n != 0 {
		t.Fatalf("the send was interrupted %d times %v after the close, before the grace period of %v ended", n, time.Since(closedAt), wantInterruptDelay)
	}
	select {
	case err := <-done.result:
		t.Fatalf("Run returned %v %v after the close, before the grace period of %v ended", err, time.Since(closedAt), wantInterruptDelay)
	default:
	}
	// The grace period ends at the next millisecond.
	time.Sleep(time.Millisecond)
	synctest.Wait()
}

// requireRunPendingWhileWriterHeld checks, for a connection that closed at
// closedAt, that Run stays pending until the grace period ends, interrupts the
// send once at that time, and then stays pending while the send is parked.
// Finally it lets the send finish. It returns the result of Run. Call it inside
// a synctest bubble.
func requireRunPendingWhileWriterHeld(t *testing.T, s *interruptedSend, closedAt time.Time, done *runResult) error {
	t.Helper()
	requireGracePending(t, closedAt, &s.interruptCalls, done)
	select {
	case <-s.interrupted:
	default:
		t.Fatalf("Run did not interrupt the blocked send when the grace period of %v ended", wantInterruptDelay)
	}
	if n := s.interruptCalls.Load(); n != 1 {
		t.Fatalf("interrupt ran %d times, want once", n)
	}
	if got := time.Since(closedAt); got != wantInterruptDelay {
		t.Fatalf("interrupt ran %v after the close, want %v", got, wantInterruptDelay)
	}
	// Run has interrupted the send and now waits for the writer, which stays
	// parked: the clock moves on and Run must still not return early.
	time.Sleep(pendingCheckWait)
	synctest.Wait()
	select {
	case err := <-done.result:
		t.Fatalf("Run returned %v while a send was still in flight", err)
	default:
	}
	s.finish()
	synctest.Wait()
	var err error
	select {
	case err = <-done.result:
	default:
		t.Fatal("Run did not return after the send finished")
	}
	// Run returned, so the handler that called it may finish the response:
	// the send must have completed.
	select {
	case <-s.writerDone:
	default:
		t.Fatal("Run returned before the send completed")
	}
	if n := s.interruptCalls.Load(); n != 1 {
		t.Fatalf("interrupt ran %d times in total, want once", n)
	}
	return err
}

// pendingCheckWait is how long, in fake time, Run must stay pending after the
// interrupt while the send is parked.
const pendingCheckWait = 200 * time.Millisecond

func TestRunWaitsForInterruptedSend(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// A long idle timeout keeps the idle check out of the way; the test
		// closes the connection itself.
		limits := testLimits
		limits.IdleTimeout = time.Minute
		c := NewConn(context.Background(), "device", 1, limits)
		s := newInterruptedSend(t)
		t.Cleanup(func() { c.Close(ErrConnClosed) })
		c.SetSendInterrupt(s.interrupt)
		done := runConn(c, blockingRecv(c), s.send)
		awaitSendEntry(t, s.entered, done)
		c.Close(ErrReplaced)
		closedAt := awaitConnClosed(c)
		if err := requireRunPendingWhileWriterHeld(t, s, closedAt, done); !errors.Is(err, ErrReplaced) {
			t.Fatalf("Run = %v, want %v", err, ErrReplaced)
		}
	})
}

func TestRunInterruptsBlockedSendOfIdleConnection(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// The clock stands still until the send is blocked, so the idle
		// interval starts only then. The idle timer closes the connection
		// IdleTimeout after Run started; the grace period starts at that close.
		c, clk := newIdleTestConn(t)
		s := newInterruptedSend(t)
		c.SetSendInterrupt(s.interrupt)
		done := runConn(c, blockingRecv(c), s.send)
		awaitSendEntry(t, s.entered, done)
		clk.advance(testLimits.IdleTimeout + time.Millisecond)
		closedAt := awaitConnClosed(c)
		if err := requireRunPendingWhileWriterHeld(t, s, closedAt, done); !errors.Is(err, ErrIdle) {
			t.Fatalf("Run = %v, want %v", err, ErrIdle)
		}
	})
}

func TestRunBoundsWaitWhenInterruptFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		limits := testLimits
		limits.IdleTimeout = time.Minute
		c := NewConn(context.Background(), "device", 1, limits)
		send, entered := blockedSend(t)
		t.Cleanup(func() { c.Close(ErrConnClosed) })
		var interrupts atomic.Int32
		c.SetSendInterrupt(func() error {
			interrupts.Add(1)
			return errors.New("interrupt not supported")
		})
		done := runConn(c, blockingRecv(c), send)
		awaitSendEntry(t, entered, done)
		c.Close(ErrReplaced)
		closedAt := awaitConnClosed(c)
		// The send stays blocked, so Run falls back to the bounded wait: it
		// returns when the grace period ends, not earlier.
		requireGracePending(t, closedAt, &interrupts, done)
		var err error
		select {
		case err = <-done.result:
		default:
			t.Fatalf("Run did not return when the grace period of %v ended", wantInterruptDelay)
		}
		// The original close cause survives the failed interrupt.
		if !errors.Is(err, ErrReplaced) {
			t.Fatalf("Run = %v, want %v", err, ErrReplaced)
		}
		if got := time.Since(closedAt); got != wantInterruptDelay || got > time.Second {
			t.Fatalf("Run returned %v after the close, want %v (within 1s)", got, wantInterruptDelay)
		}
		// The wait is bounded only because the interrupt failed: Run must have
		// tried it exactly once before it gave up on the blocked send.
		if n := interrupts.Load(); n != 1 {
			t.Fatalf("interrupt ran %d times, want once", n)
		}
	})
}
