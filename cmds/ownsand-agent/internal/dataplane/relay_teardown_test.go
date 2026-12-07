// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// teardownRecorder collects the errors that a relay teardown reports, so a
// test can assert a teardown failure without failing itself.
type teardownRecorder struct {
	testing.TB
	mu   sync.Mutex
	errs []string
}

func (r *teardownRecorder) Helper() {}

func (r *teardownRecorder) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

func (r *teardownRecorder) errors() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.errs...)
}

// closedJoin returns a join channel of a sender that already returned.
func closedJoin() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

func waitJoined(t *testing.T, what string, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not return", what)
	}
}

// TestRelayTeardownJoinsTerminalAction checks that the teardown frees queue
// capacity for a terminal action that waits on the full queue and joins it,
// also when both sender joins closed already and when the action holds the
// relay mutex during its blocked send.
func TestRelayTeardownJoinsTerminalAction(t *testing.T) {
	t.Parallel()
	for _, holdsLock := range []bool{false, true} {
		name := "action waits on the queue"
		if holdsLock {
			name = "action holds the relay mutex"
		}
		t.Run(name, func(t *testing.T) {
			f, _, st := blockedSendFixture(t)
			done := make(chan struct{})
			started := make(chan struct{})
			go func() {
				defer close(done)
				if holdsLock {
					f.r.mu.Lock()
					defer f.r.mu.Unlock()
				}
				close(started)
				// The queue holds one frame: this send waits for capacity.
				f.c.out <- relayStdout(st.id, "terminal")
			}()
			waitJoined(t, "the fake action start", started)
			select {
			case <-done:
				t.Fatal("the fake action returned although the queue was full")
			case <-time.After(20 * time.Millisecond):
			}

			rec := &teardownRecorder{TB: t}
			begin := time.Now()
			runRelayTeardown(rec, f, nil, nil, 5*time.Second, closedJoin(), closedJoin(), done)
			select {
			case <-done:
			default:
				t.Fatal("the teardown returned before the terminal action completed")
			}
			if errs := rec.errors(); len(errs) != 0 {
				t.Fatalf("teardown reported %v", errs)
			}
			if elapsed := time.Since(begin); elapsed > 4*time.Second {
				t.Fatalf("the teardown took %v", elapsed)
			}
			if f.c.ctx.Err() == nil {
				t.Fatal("the teardown did not cancel the connection")
			}
		})
	}
}

// TestRelayTeardownReportsUnjoinableAction checks that a terminal action that
// stays blocked until the test releases it, also while it holds the relay
// mutex, cannot hold the teardown past its bound: the teardown frees the queue
// and reports the action. The test releases and joins the action afterwards.
func TestRelayTeardownReportsUnjoinableAction(t *testing.T) {
	t.Parallel()
	for _, holdsLock := range []bool{false, true} {
		name := "action does not hold the relay mutex"
		if holdsLock {
			name = "action holds the relay mutex"
		}
		t.Run(name, func(t *testing.T) {
			f, _, _ := blockedSendFixture(t)
			gate := make(chan struct{})
			done := make(chan struct{})
			started := make(chan struct{})
			var once sync.Once
			release := func() { once.Do(func() { close(gate) }) }
			// A failed assertion must not leave the action behind.
			t.Cleanup(func() {
				release()
				waitJoined(t, "the gated action", done)
			})
			go func() {
				defer close(done)
				if holdsLock {
					f.r.mu.Lock()
					defer f.r.mu.Unlock()
				}
				close(started)
				<-gate
			}()
			waitJoined(t, "the gated action start", started)

			rec := &teardownRecorder{TB: t}
			begin := time.Now()
			runRelayTeardown(rec, f, nil, nil, 100*time.Millisecond, closedJoin(), done)
			if elapsed := time.Since(begin); elapsed > 4*time.Second {
				t.Fatalf("the teardown took %v, want it bounded by its deadline", elapsed)
			}
			if errs := rec.errors(); len(errs) != 1 {
				t.Fatalf("teardown reported %v, want one error for the unjoined action", errs)
			}
			if len(f.c.out) != 0 {
				t.Fatalf("the teardown left %d frames in the queue", len(f.c.out))
			}
			release()
			waitJoined(t, "the gated action", done)
		})
	}
}
