// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"errors"
	"testing"
	"time"
)

type watchTestState uint8

const (
	watchTestRunning watchTestState = iota
	watchTestStopped
	watchTestError
)

func watchTestTerminal(state watchTestState) bool {
	return state == watchTestStopped || state == watchTestError
}

func TestMachineWatchReleasesEachDiscardedAttempt(t *testing.T) {
	for range 3 {
		notify := make(chan watchTestState)
		w := watchMachine(notify, watchTestTerminal)
		t.Cleanup(w.cancel)
		m := &fakeMachine{terminal: true}
		for range 2 {
			if err := w.stop(m, testStopTimeout); err != nil {
				t.Fatal(err)
			}
		}
		if m.stops != 0 {
			t.Fatal("cleanup called Stop for a machine that never started")
		}
		select {
		case <-w.done:
		default:
			t.Fatal("cleanup returned while the discarded machine's watcher was still active")
		}
	}
}

func TestMachineWatchRetainedWhenStopFails(t *testing.T) {
	rejected := errors.New("framework rejected the stop")
	m := &fakeMachine{canStop: true, stopErr: rejected}
	notify := make(chan watchTestState)
	w := watchMachine(notify, watchTestTerminal)
	t.Cleanup(w.cancel)

	if err := w.stop(m, testStopTimeout); !errors.Is(err, rejected) {
		t.Fatalf("stop error = %v, want %v", err, rejected)
	}
	// The watcher must still be active after the rejected stop, checked on its own
	// so that it does not depend on which select case happens to be ready.
	assertWatcherActive(t, w, "after a rejected stop")
	select {
	case notify <- watchTestRunning:
	case <-time.After(time.Second):
		t.Fatal("the retained watcher did not read a state change")
	}
	assertWatcherActive(t, w, "after reading a state change")
	if stops := fakeMachineStops(m); stops != 1 {
		t.Fatalf("Stop called %d times before the retry, want 1", stops)
	}

	m.set(func(f *fakeMachine) {
		f.stopErr = nil
		f.stopEnds = true
	})
	if err := w.stop(m, testStopTimeout); err != nil {
		t.Fatal(err)
	}
	// The retry must reach the machine before the exit signal is accepted.
	if stops := fakeMachineStops(m); stops != 2 {
		t.Fatalf("Stop called %d times after the retry, want 2", stops)
	}
	select {
	case <-w.exited:
	default:
		t.Fatal("the terminal state observed by the stop retry did not signal exit")
	}
	select {
	case <-w.done:
	default:
		t.Fatal("the stop retry did not release the watcher")
	}
}

// assertWatcherActive fails when the watcher has exited or ended, without blocking.
func assertWatcherActive(t *testing.T, w *machineWatcher, when string) {
	t.Helper()
	select {
	case <-w.exited:
		t.Fatalf("the watcher signaled exit %s", when)
	default:
	}
	select {
	case <-w.done:
		t.Fatalf("the watcher ended %s", when)
	default:
	}
}

// fakeMachineStops reads the number of Stop calls under the machine's lock.
func fakeMachineStops(m *fakeMachine) int {
	var stops int
	m.set(func(f *fakeMachine) { stops = f.stops })
	return stops
}

func TestMachineWatchSignalsTerminalEvents(t *testing.T) {
	for name, state := range map[string]watchTestState{"stopped": watchTestStopped, "error": watchTestError} {
		t.Run(name, func(t *testing.T) {
			notify := make(chan watchTestState, 2)
			w := watchMachine(notify, watchTestTerminal)
			t.Cleanup(w.cancel)
			notify <- watchTestRunning
			notify <- state
			select {
			case <-w.done:
			case <-time.After(time.Second):
				t.Fatal("the terminal event did not end the watcher")
			}
			select {
			case <-w.exited:
			default:
				t.Fatal("the terminal event did not signal exit")
			}
		})
	}
}

func TestMachineWatchCancellationDoesNotSignalExit(t *testing.T) {
	w := watchMachine(make(chan watchTestState), watchTestTerminal)
	w.cancel()
	select {
	case <-w.done:
	case <-time.After(time.Second):
		t.Fatal("cancellation did not end the watcher")
	}
	select {
	case <-w.exited:
		t.Fatal("cancellation was reported as a terminal event")
	default:
	}
}

func TestMachineWatchReleaseEndsIdleWatcher(t *testing.T) {
	w := watchMachine(make(chan watchTestState), watchTestTerminal)
	w.release()
	select {
	case <-w.done:
	default:
		t.Fatal("release returned while the watcher goroutine was still active")
	}
	select {
	case <-w.exited:
		t.Fatal("release was reported as a terminal event")
	default:
	}
	w.release() // Safe to repeat.
}

func TestMachineWatchReleaseAfterTerminalEvent(t *testing.T) {
	notify := make(chan watchTestState, 1)
	w := watchMachine(notify, watchTestTerminal)
	notify <- watchTestStopped
	<-w.exited
	w.release()
	select {
	case <-w.done:
	default:
		t.Fatal("release returned before the watcher goroutine ended")
	}
}
