// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// sendEntryWait bounds fixture setup while the writer enters the fake send.
const sendEntryWait = 2 * time.Second

// sendEntryError waits for the fake send to close entered. If Run returns
// first, the error wraps its result. If neither signal arrives by the
// deadline, the error reports the wait duration. When the send was entered,
// the Run result stays unread for a later waitRun.
func sendEntryError(entered <-chan struct{}, run *runResult, within time.Duration) error {
	timer := time.NewTimer(within)
	defer timer.Stop()
	return sendEntryErrorUntil(entered, run, within, timer.C)
}

// sendEntryErrorUntil is sendEntryError with the deadline injected as a
// channel, so a test controls when the deadline fires. within only appears in
// the timeout diagnostic.
//
// The fake send closes entered before the Run result lands, and Go picks a
// ready select case at random. Each non-entry branch therefore re-checks
// entered, so an entry that preceded the result or the deadline is never
// reported as an early exit or a timeout. A probe before the select would hide
// that race from tests, so there is none.
//
// The helper observes Run's completion through run.finished and never receives
// from run.result unless it reports an early exit. A caller that saw the entry
// can therefore still read the single buffered result with waitRun.
func sendEntryErrorUntil(entered <-chan struct{}, run *runResult, within time.Duration, deadline <-chan time.Time) error {
	select {
	case <-entered:
		return nil
	case <-run.finished:
		if sendEntered(entered) {
			return nil
		}
		// publish stores the result before it closes finished, so the result
		// is ready here unless another reader already took it.
		select {
		case err := <-run.result:
			return fmt.Errorf("Run exited before the send was entered: %w", err)
		default:
			return errors.New("Run exited before the send was entered, and its result was already read")
		}
	case <-deadline:
		if sendEntered(entered) {
			return nil
		}
		return fmt.Errorf("the send was not entered within %v", within)
	}
}

// sendEntered reports without blocking whether entered is closed.
func sendEntered(entered <-chan struct{}) bool {
	select {
	case <-entered:
		return true
	default:
		return false
	}
}

// awaitSendEntry fails the test if the fake send does not start. It leaves
// the Run result unread when the send was entered.
func awaitSendEntry(t *testing.T, entered <-chan struct{}, run *runResult) {
	t.Helper()
	if err := sendEntryError(entered, run, sendEntryWait); err != nil {
		t.Fatal(err)
	}
}

// newIdleTestConn returns a connection on a stepClock, which stands still
// until the test advances it. The idle interval then starts when the test
// advances the clock, after it has blocked the send and opened what it needs,
// and not at the construction of the connection, so a slow test machine
// cannot let the idle check win the race against the setup. The connection
// closes when the test ends, so an early failure leaves no Run behind.
func newIdleTestConn(t *testing.T) (*Conn, *stepClock) {
	t.Helper()
	clk := newStepClock()
	c := NewConnWithClock(context.Background(), "device", 1, testLimits, clk)
	t.Cleanup(func() { c.Close(errors.New("test done")) })
	return c, clk
}

func TestSendEntryErrorReportsEntry(t *testing.T) {
	entered := make(chan struct{})
	close(entered)
	// Entry wins over a result that is also ready.
	run := newRunResult()
	run.publish(ErrIdle)
	if err := sendEntryError(entered, run, time.Second); err != nil {
		t.Fatalf("entered send: %v", err)
	}
	pending := make(chan struct{})
	go func() {
		time.Sleep(10 * time.Millisecond)
		close(pending)
	}()
	if err := sendEntryError(pending, newRunResult(), 2*time.Second); err != nil {
		t.Fatalf("send entered later: %v", err)
	}
}

func TestSendEntryErrorReportsRunExitBeforeEntry(t *testing.T) {
	run := newRunResult()
	run.publish(ErrIdle)
	err := sendEntryError(make(chan struct{}), run, 2*time.Second)
	if err == nil || !strings.Contains(err.Error(), "Run exited before the send was entered") || !errors.Is(err, ErrIdle) {
		t.Fatalf("Run exit before entry: %v, want a Run-exited error that wraps ErrIdle", err)
	}
}

// TestSendEntryErrorReportsRunExitWithConsumedResult covers a Run result that
// another reader already took: the diagnostic still reports the early exit
// and does not block on the empty result channel.
func TestSendEntryErrorReportsRunExitWithConsumedResult(t *testing.T) {
	run := newRunResult()
	run.publish(ErrIdle)
	<-run.result
	err := sendEntryError(make(chan struct{}), run, 2*time.Second)
	if err == nil || !strings.Contains(err.Error(), "Run exited before the send was entered") {
		t.Fatalf("Run exit with a consumed result: %v, want a Run-exited error", err)
	}
}

// TestSendEntryErrorLeavesRunResultReadable covers the entry check and the
// later read of the Run result: the check must observe that Run finished
// without consuming the single buffered result, so waitRun still returns it,
// exactly once. The result is ready together with the entry on every
// iteration, so a helper that took the result would lose it on some of them.
func TestSendEntryErrorLeavesRunResultReadable(t *testing.T) {
	for i := 0; i < 500; i++ {
		entered := make(chan struct{})
		run := newRunResult()
		close(entered)
		run.publish(ErrIdle)
		if err := sendEntryErrorUntil(entered, run, time.Second, make(chan time.Time)); err != nil {
			t.Fatalf("iteration %d: entry with a ready result: %v, want nil", i, err)
		}
		if err := waitRun(t, run, time.Second); !errors.Is(err, ErrIdle) {
			t.Fatalf("iteration %d: Run result after the entry check = %v, want ErrIdle", i, err)
		}
		select {
		case err := <-run.result:
			t.Fatalf("iteration %d: the Run result was readable twice: %v", i, err)
		default:
		}
	}
}

// TestSendEntryErrorReportsEntryThenRunWhileWaiting covers an entry signal
// followed at once by the Run result, with both ready when the helper
// selects. The helper must report the entry on every run, whichever ready
// case Go picks, and must leave the result for waitRun. The loop makes a
// missing re-check fail with near certainty.
func TestSendEntryErrorReportsEntryThenRunWhileWaiting(t *testing.T) {
	for i := 0; i < 500; i++ {
		entered := make(chan struct{})
		run := newRunResult()
		got := make(chan error, 1)
		go func() {
			got <- sendEntryErrorUntil(entered, run, time.Second, make(chan time.Time))
		}()
		close(entered)
		run.publish(ErrIdle)
		if err := <-got; err != nil {
			t.Fatalf("iteration %d: entry then Run result: %v, want nil", i, err)
		}
		if err := waitRun(t, run, time.Second); !errors.Is(err, ErrIdle) {
			t.Fatalf("iteration %d: Run result after the entry check = %v, want ErrIdle", i, err)
		}
	}
}

// TestSendEntryErrorReportsMissingEntryAtDeadline drives the deadline by hand:
// no error appears before it fires, and the error appears once it does.
func TestSendEntryErrorReportsMissingEntryAtDeadline(t *testing.T) {
	const within = 20 * time.Millisecond
	deadline := make(chan time.Time)
	got := make(chan error, 1)
	go func() {
		got <- sendEntryErrorUntil(make(chan struct{}), newRunResult(), within, deadline)
	}()
	// The deadline has not fired, so the helper must still wait. The pause
	// only gives an early return time to show; it does not decide the result.
	select {
	case err := <-got:
		t.Fatalf("helper returned before the deadline: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	deadline <- time.Now()
	err := <-got
	if err == nil || !strings.Contains(err.Error(), "the send was not entered within 20ms") {
		t.Fatalf("missing entry: %v, want a not-entered error", err)
	}
}

// TestSendEntryErrorPrefersEntryAtDeadline covers entry and the deadline that
// are both ready: entry wins.
func TestSendEntryErrorPrefersEntryAtDeadline(t *testing.T) {
	entered := make(chan struct{})
	close(entered)
	deadline := make(chan time.Time, 1)
	deadline <- time.Now()
	if err := sendEntryErrorUntil(entered, newRunResult(), time.Second, deadline); err != nil {
		t.Fatalf("entry at the deadline: %v, want nil", err)
	}
}

// TestSendEntryErrorUsesRealTimerDeadline keeps the real-time wrapper honest.
func TestSendEntryErrorUsesRealTimerDeadline(t *testing.T) {
	err := sendEntryError(make(chan struct{}), newRunResult(), 10*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "the send was not entered within 10ms") {
		t.Fatalf("missing entry: %v, want a not-entered error", err)
	}
}

// TestAwaitSendEntryKeepsResultOfRunThatExitsAfterEntry runs a real
// connection whose first send is entered and then fails, so Run returns right
// after the entry. The entry check must leave that result for waitRun, which
// used to report "Run did not return in time" when the check consumed it.
func TestAwaitSendEntryKeepsResultOfRunThatExitsAfterEntry(t *testing.T) {
	sendErr := errors.New("send failed after entry")
	for i := 0; i < 50; i++ {
		c := NewConn(context.Background(), "device", 1, testLimits)
		entered := make(chan struct{})
		var once sync.Once
		run := runConn(c, blockingRecv(c), func(*ownsandv1.DataFrame) error {
			once.Do(func() { close(entered) })
			return sendErr
		})
		// Let Run finish before the check, so the entry and the result are
		// both ready when it looks.
		<-run.finished
		awaitSendEntry(t, entered, run)
		if err := waitRun(t, run, time.Second); !errors.Is(err, sendErr) {
			t.Fatalf("iteration %d: Run = %v, want %v", i, err, sendErr)
		}
		c.Close(ErrConnClosed)
	}
}
