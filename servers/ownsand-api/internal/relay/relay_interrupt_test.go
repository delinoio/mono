// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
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

// requireRunPendingWhileWriterHeld waits until the send was interrupted, then
// checks that Run stays pending while the send is parked, and finally lets
// the send finish. It returns the result of Run.
func requireRunPendingWhileWriterHeld(t *testing.T, s *interruptedSend, done *runResult) error {
	t.Helper()
	select {
	case <-s.interrupted:
	case err := <-done.result:
		t.Fatalf("Run returned %v before it interrupted the send", err)
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not interrupt the blocked send")
	}
	// Run has interrupted the send and now waits for the writer, which stays
	// parked: a short negative check that Run does not return early.
	select {
	case err := <-done.result:
		t.Fatalf("Run returned %v while a send was still in flight", err)
	case <-time.After(pendingCheckWait):
	}
	s.finish()
	err := waitRun(t, done, 5*time.Second)
	// Run returned, so the handler that called it may finish the response:
	// the send must have completed.
	select {
	case <-s.writerDone:
	default:
		t.Fatal("Run returned before the send completed")
	}
	return err
}

// pendingCheckWait bounds the negative check that Run stays pending.
const pendingCheckWait = 200 * time.Millisecond

func TestRunWaitsForInterruptedSend(t *testing.T) {
	// A long idle timeout keeps the idle check out of the way; the test
	// closes the connection itself.
	limits := testLimits
	limits.IdleTimeout = time.Minute
	c := NewConn(context.Background(), "device", 1, limits)
	s := newInterruptedSend(t)
	t.Cleanup(func() { c.Close(ErrConnClosed) })
	var interrupts atomic.Int32
	c.SetSendInterrupt(func() error {
		interrupts.Add(1)
		return s.interrupt()
	})
	done := runConn(c, blockingRecv(c), s.send)
	awaitSendEntry(t, s.entered, done)
	c.Close(ErrReplaced)
	if err := requireRunPendingWhileWriterHeld(t, s, done); !errors.Is(err, ErrReplaced) {
		t.Fatalf("Run = %v, want %v", err, ErrReplaced)
	}
	if n := interrupts.Load(); n != 1 {
		t.Fatalf("interrupt ran %d times, want once", n)
	}
}

func TestRunInterruptsBlockedSendOfIdleConnection(t *testing.T) {
	// The clock stands still until the send is blocked, so the idle interval
	// starts only then.
	c, clk := newIdleTestConn(t)
	s := newInterruptedSend(t)
	c.SetSendInterrupt(s.interrupt)
	done := runConn(c, blockingRecv(c), s.send)
	awaitSendEntry(t, s.entered, done)
	clk.advance(testLimits.IdleTimeout + time.Millisecond)
	if err := requireRunPendingWhileWriterHeld(t, s, done); !errors.Is(err, ErrIdle) {
		t.Fatalf("Run = %v, want %v", err, ErrIdle)
	}
}

func TestRunBoundsWaitWhenInterruptFails(t *testing.T) {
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
	// The send stays blocked, so Run falls back to the bounded wait.
	if err := waitRun(t, done, time.Second); !errors.Is(err, ErrReplaced) {
		t.Fatalf("Run = %v, want %v", err, ErrReplaced)
	}
	// The wait is bounded only because the interrupt failed: Run must have
	// tried it exactly once before it gave up on the blocked send.
	if n := interrupts.Load(); n != 1 {
		t.Fatalf("interrupt ran %d times, want once", n)
	}
}
