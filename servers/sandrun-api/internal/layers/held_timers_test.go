// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// waitEventKind is one entry of the ordered event stream of heldTimers.
type waitEventKind int

const (
	// waitStatus is the entry of a sandbox status handler.
	waitStatus waitEventKind = iota
	// waitArmed is the creation of a driver wait timer.
	waitArmed
	// waitStopped is the end of a driver wait, whatever ended it.
	waitStopped
)

type waitEvent struct {
	kind  waitEventKind
	timer *heldTimer
}

func (e waitEvent) String() string {
	switch e.kind {
	case waitStatus:
		return "status step"
	case waitArmed:
		return fmt.Sprintf("timer armed for %v", e.timer.duration)
	default:
		return fmt.Sprintf("timer stopped (delivered by the fixture: %v)", e.timer.isDelivered())
	}
}

// heldTimers is the timer factory of a fixture. It never lets a timer expire on
// its own: the test delivers a timer when it wants the driver to continue
// because of it. It records the creation of timers and the entry of status
// handlers in one ordered stream, so a test can tell which event preceded which
// without comparing wall-clock times that include SQL and RPC latency.
//
// Recording never blocks, so a driver cannot stall on a test that stopped
// reading.
type heldTimers struct {
	mu       sync.Mutex
	events   []waitEvent
	notify   chan struct{}
	held     []*heldTimer
	statuses int
}

func newHeldTimers() *heldTimers {
	return &heldTimers{notify: make(chan struct{}, 1)}
}

// heldTimer is a work.WaitTimer that expires only when the test delivers it.
type heldTimer struct {
	owner     *heldTimers
	duration  time.Duration
	ch        chan time.Time
	delivered bool
}

func (t *heldTimer) C() <-chan time.Time { return t.ch }

func (t *heldTimer) Stop() { t.owner.record(waitEvent{kind: waitStopped, timer: t}) }

func (t *heldTimer) isDelivered() bool {
	t.owner.mu.Lock()
	defer t.owner.mu.Unlock()
	return t.delivered
}

// deliver makes the timer expire now.
func (t *heldTimer) deliver() {
	t.owner.mu.Lock()
	t.delivered = true
	t.owner.mu.Unlock()
	select {
	case t.ch <- time.Now():
	default:
	}
}

func (h *heldTimers) record(ev waitEvent) {
	h.mu.Lock()
	h.events = append(h.events, ev)
	if ev.kind == waitStatus {
		h.statuses++
	}
	h.mu.Unlock()
	select {
	case h.notify <- struct{}{}:
	default:
	}
}

// factory is the work.WaitTimerFactory to pass to layers.Options.
func (h *heldTimers) factory() work.WaitTimerFactory {
	return func(d time.Duration) work.WaitTimer {
		t := &heldTimer{owner: h, duration: d, ch: make(chan time.Time, 1)}
		h.mu.Lock()
		h.held = append(h.held, t)
		h.mu.Unlock()
		h.record(waitEvent{kind: waitArmed, timer: t})
		return t
	}
}

// status records the entry of a status handler.
func (h *heldTimers) status() { h.record(waitEvent{kind: waitStatus}) }

// statusCount returns the number of status handler entries so far.
func (h *heldTimers) statusCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.statuses
}

// releaseAll expires every timer that exists now, so that a failed test never
// leaves a driver parked on a timer that nobody delivers.
func (h *heldTimers) releaseAll() {
	h.mu.Lock()
	held := append([]*heldTimer(nil), h.held...)
	h.mu.Unlock()
	for _, t := range held {
		t.deliver()
	}
}

// next returns the next unread event, or false after timeout.
func (h *heldTimers) next(timeout time.Duration) (waitEvent, bool) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		h.mu.Lock()
		if len(h.events) > 0 {
			ev := h.events[0]
			h.events = h.events[1:]
			h.mu.Unlock()
			return ev, true
		}
		h.mu.Unlock()
		select {
		case <-h.notify:
		case <-deadline.C:
			return waitEvent{}, false
		}
	}
}

// mustNext is next, and it fails the test when no event arrives in time.
func (h *heldTimers) mustNext(t *testing.T, what string) waitEvent {
	t.Helper()
	ev, ok := h.next(15 * time.Second)
	if !ok {
		t.Fatalf("timed out waiting for %s", what)
	}
	return ev
}

// unread returns the events that nobody read yet.
func (h *heldTimers) unread() []waitEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]waitEvent(nil), h.events...)
}
