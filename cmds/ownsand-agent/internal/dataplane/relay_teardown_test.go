// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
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

// returnAtOnceDispatcher is a dataplane Dispatcher that returns from Handle
// without accepting or sending anything. finished closes when Handle returns.
type returnAtOnceDispatcher struct{ finished chan struct{} }

func (d *returnAtOnceDispatcher) Handle(context.Context, ops.Request, ops.Sink) ops.Outcome {
	defer close(d.finished)
	return ops.Outcome{}
}

func (d *returnAtOnceDispatcher) ExecEnded(string) bool { return false }

// requestWorkerFixture starts a relay request worker whose dispatcher returns
// at once. A worker that is held by hold then still runs after the dispatcher
// returned and after the worker ended the stream, like a worker that has not
// finished its tail. The returned channels close when the dispatcher returned
// and when the worker finished.
func requestWorkerFixture(t *testing.T, hold <-chan struct{}) (f *revokeFixture, st *rstream, dispatched, worker <-chan struct{}) {
	t.Helper()
	f = newRevokeFixture(t, 4)
	g, streams := f.grant(time.Hour, time.Now(), 1)
	st = streams[0]
	st.send, _ = datapath.NewSendWindow(1 << 20)
	st.recv, _ = datapath.NewReceiveWindow(f.r.limits.StreamReceiveWindow)
	f.c.credit = f.r.limits.StreamReceiveWindow
	d := &returnAtOnceDispatcher{finished: make(chan struct{})}
	f.r.d.opts.Dispatcher = d
	worker = watchRelayRequestWorker(f.r, hold)
	req := &ownsandv1.ExecRequest{OrganizationId: orgID, SandboxId: g.sandboxID, ExecId: newID(t), Command: []string{"/bin/sh", "-c", ":"}}
	f.r.onFrame(f.c, datapath.MustNewFrame(st.id, g.sandboxID, req))
	waitJoined(t, "the dispatcher", d.finished)
	// The worker ends the stream after the dispatcher returned.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		f.r.mu.Lock()
		ended := st.ended
		f.r.mu.Unlock()
		if ended {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the worker did not end the stream")
		}
	}
	return f, st, d.finished, worker
}

// TestRunRelayTeardownJoinsHeldRequestWorker checks that a teardown joins the
// request worker itself: the dispatcher has returned and the stream has ended,
// yet the teardown returns only after the gate that holds the worker opened.
func TestRunRelayTeardownJoinsHeldRequestWorker(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(hold) }) }
	f, st, dispatched, worker := requestWorkerFixture(t, hold)
	// A failed assertion must not leave the worker behind.
	t.Cleanup(func() {
		release()
		waitJoined(t, "the held request worker", worker)
	})

	// The two signals that the old fixture joined are ready while the worker runs.
	select {
	case <-dispatched:
	default:
		t.Fatal("the dispatcher did not return")
	}
	select {
	case <-worker:
		t.Fatal("the worker finished before its gate opened")
	default:
	}

	rec := &teardownRecorder{TB: t}
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		runRelayTeardown(rec, f, nil, []*rstream{st}, 5*time.Second, dispatched, worker)
	}()
	select {
	case <-returned:
		t.Fatal("the teardown returned while the request worker still ran")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	waitJoined(t, "the teardown", returned)
	select {
	case <-worker:
	default:
		t.Fatal("the teardown returned before the worker finished")
	}
	if errs := rec.errors(); len(errs) != 0 {
		t.Fatalf("teardown reported %v", errs)
	}
}

// TestRunRelayTeardownReportsHeldRequestWorker checks the failure cleanup:
// a request worker that stays held yields a bounded teardown error and not a
// hang, although the dispatcher returned and the stream ended. The test then
// releases the worker and joins it.
func TestRunRelayTeardownReportsHeldRequestWorker(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(hold) }) }
	f, st, dispatched, worker := requestWorkerFixture(t, hold)
	t.Cleanup(func() {
		release()
		waitJoined(t, "the held request worker", worker)
	})

	rec := &teardownRecorder{TB: t}
	begin := time.Now()
	runRelayTeardown(rec, f, nil, []*rstream{st}, 100*time.Millisecond, dispatched, worker)
	if elapsed := time.Since(begin); elapsed > 4*time.Second {
		t.Fatalf("the teardown took %v, want it bounded by its deadline", elapsed)
	}
	if errs := rec.errors(); len(errs) != 1 {
		t.Fatalf("teardown reported %v, want one error for the held worker", errs)
	}
	select {
	case <-worker:
		t.Fatal("the worker finished before its gate opened")
	default:
	}
	release()
	waitJoined(t, "the released request worker", worker)
}

// TestRunRelayTeardownWithoutWorkerJoinMissesHeldWorker documents why the
// fixture needs the worker join: the dispatcher's return and the ended stream
// alone let the teardown finish while the worker still runs.
func TestRunRelayTeardownWithoutWorkerJoinMissesHeldWorker(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(hold) }) }
	f, st, dispatched, worker := requestWorkerFixture(t, hold)
	t.Cleanup(func() {
		release()
		waitJoined(t, "the held request worker", worker)
	})

	rec := &teardownRecorder{TB: t}
	runRelayTeardown(rec, f, nil, []*rstream{st}, 5*time.Second, dispatched)
	if errs := rec.errors(); len(errs) != 0 {
		t.Fatalf("teardown reported %v", errs)
	}
	select {
	case <-worker:
		t.Fatal("the worker finished before its gate opened")
	default:
	}
	release()
	waitJoined(t, "the released request worker", worker)
}
