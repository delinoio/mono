// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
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
