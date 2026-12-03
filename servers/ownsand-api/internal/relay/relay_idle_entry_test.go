// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// sendEntryWait bounds fixture setup while the writer enters the fake send.
const sendEntryWait = 2 * time.Second

// sendEntryError waits for the fake send to close entered. If Run returns
// first, the error wraps its result. If neither signal arrives by the
// deadline, the error reports the wait duration.
func sendEntryError(entered <-chan struct{}, done <-chan error, within time.Duration) error {
	timer := time.NewTimer(within)
	defer timer.Stop()
	return sendEntryErrorUntil(entered, done, within, timer.C)
}

// sendEntryErrorUntil is sendEntryError with the deadline injected as a
// channel, so a test controls when the deadline fires. within only appears in
// the timeout diagnostic.
//
// The fake send closes entered before the Run result lands on done, and Go
// picks a ready select case at random. Each non-entry branch therefore
// re-checks entered, so an entry that preceded the result or the deadline is
// never reported as an early exit or a timeout. A probe before the select
// would hide that race from tests, so there is none.
func sendEntryErrorUntil(entered <-chan struct{}, done <-chan error, within time.Duration, deadline <-chan time.Time) error {
	select {
	case <-entered:
		return nil
	case err := <-done:
		if sendEntered(entered) {
			return nil
		}
		return fmt.Errorf("Run exited before the send was entered: %w", err)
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

// awaitSendEntry fails the test if the fake send does not start.
func awaitSendEntry(t *testing.T, entered <-chan struct{}, done <-chan error) {
	t.Helper()
	if err := sendEntryError(entered, done, sendEntryWait); err != nil {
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
	done := make(chan error, 1)
	done <- ErrIdle
	if err := sendEntryError(entered, done, time.Second); err != nil {
		t.Fatalf("entered send: %v", err)
	}
	pending := make(chan struct{})
	go func() {
		time.Sleep(10 * time.Millisecond)
		close(pending)
	}()
	if err := sendEntryError(pending, make(chan error), 2*time.Second); err != nil {
		t.Fatalf("send entered later: %v", err)
	}
}

func TestSendEntryErrorReportsRunExitBeforeEntry(t *testing.T) {
	done := make(chan error, 1)
	done <- ErrIdle
	err := sendEntryError(make(chan struct{}), done, 2*time.Second)
	if err == nil || !strings.Contains(err.Error(), "Run exited before the send was entered") || !errors.Is(err, ErrIdle) {
		t.Fatalf("Run exit before entry: %v, want a Run-exited error that wraps ErrIdle", err)
	}
}

// TestSendEntryErrorReportsEntryThenRunWhileWaiting covers an entry signal
// followed at once by the Run result, with both ready when the helper
// selects. The helper must report the entry on every run, whichever ready
// case Go picks. The loop makes a missing re-check fail with near certainty.
func TestSendEntryErrorReportsEntryThenRunWhileWaiting(t *testing.T) {
	for i := 0; i < 500; i++ {
		entered := make(chan struct{})
		done := make(chan error, 1)
		got := make(chan error, 1)
		go func() {
			got <- sendEntryErrorUntil(entered, done, time.Second, make(chan time.Time))
		}()
		close(entered)
		done <- ErrIdle
		if err := <-got; err != nil {
			t.Fatalf("iteration %d: entry then Run result: %v, want nil", i, err)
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
		got <- sendEntryErrorUntil(make(chan struct{}), make(chan error), within, deadline)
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
	if err := sendEntryErrorUntil(entered, make(chan error), time.Second, deadline); err != nil {
		t.Fatalf("entry at the deadline: %v, want nil", err)
	}
}

// TestSendEntryErrorUsesRealTimerDeadline keeps the real-time wrapper honest.
func TestSendEntryErrorUsesRealTimerDeadline(t *testing.T) {
	err := sendEntryError(make(chan struct{}), make(chan error), 10*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "the send was not entered within 10ms") {
		t.Fatalf("missing entry: %v, want a not-entered error", err)
	}
}
