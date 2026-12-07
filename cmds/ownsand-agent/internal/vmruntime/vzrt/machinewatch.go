// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"context"
	"sync"
	"time"
)

// machineWatcher belongs to one VM attempt. Exited signals a terminal state
// and state holds the first terminal state that was published, either by a
// state notification or by a cleanup that read it from the machine. Done
// signals that the notification goroutine has returned.
type machineWatcher[S any] struct {
	exited   chan struct{}
	done     chan struct{}
	cancel   context.CancelFunc
	exitOnce sync.Once
	// state is written once, before exited closes. Read it only after exited
	// closed.
	state   S
	stopper machineStopper[S]
}

func watchMachine[S any](notify <-chan S, terminal func(S) bool) *machineWatcher[S] {
	ctx, cancel := context.WithCancel(context.Background())
	w := &machineWatcher[S]{exited: make(chan struct{}), done: make(chan struct{}), cancel: cancel}
	go func() {
		defer close(w.done)
		for {
			select {
			case <-ctx.Done():
				return
			case state, ok := <-notify:
				if !ok {
					return
				}
				if terminal(state) {
					w.publishExit(state)
					return
				}
			}
		}
	}()
	return w
}

// publishExit records state as the terminal state and signals exit. Only the
// first call has an effect, so a later competing observation of the same exit
// cannot change the published state.
func (w *machineWatcher[S]) publishExit(state S) {
	w.exitOnce.Do(func() {
		w.state = state
		close(w.exited)
	})
}

// exitState waits for the exit signal and returns the published terminal
// state.
func (w *machineWatcher[S]) exitState() S {
	<-w.exited
	return w.state
}

// release ends the notification goroutine and waits for it to return. It does
// not signal exit, and it is safe to call after the watcher already returned
// and to call more than once.
func (w *machineWatcher[S]) release() {
	w.cancel()
	<-w.done
}

// stop releases the watcher only after stopMachine confirms termination. A
// state read can confirm termination before a notification arrives; stopMachine
// then publishes the state that it read, so the exit signal never carries a
// state that nobody observed.
func (w *machineWatcher[S]) stop(m stoppableMachine[S], timeout time.Duration) error {
	if err := w.stopper.stopMachine(m, w.exited, timeout, w.publishExit); err != nil {
		return err
	}
	w.release()
	return nil
}
