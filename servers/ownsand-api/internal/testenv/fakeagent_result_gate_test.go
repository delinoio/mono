// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"fmt"
	"testing"
	"time"
)

// recordingT is a gateT that records cleanups and errors instead of ending a
// test, so a test can run the cleanup of a gate the way a failed test does.
type recordingT struct {
	cleanups []func()
	errors   []string
}

func (r *recordingT) Helper()                   {}
func (r *recordingT) Cleanup(f func())          { r.cleanups = append(r.cleanups, f) }
func (r *recordingT) Errorf(f string, a ...any) { r.errors = append(r.errors, fmt.Sprintf(f, a...)) }

// runCleanups runs the cleanups in reverse order, like testing.T.
func (r *recordingT) runCleanups() {
	for i := len(r.cleanups) - 1; i >= 0; i-- {
		r.cleanups[i]()
	}
}

// A test that stops during setup, before it releases the gate, still gets its
// blocked result worker released and joined by the cleanup of the gate.
func TestResultGateCleanupReleasesWorkerAfterSetupFailure(t *testing.T) {
	t.Parallel()

	rec := &recordingT{}
	gate := newResultGate(rec)
	started := make(chan struct{})
	done := gate.runDone(func() {
		close(started)
		gate.wait()
	})
	<-started

	// The test ends here without gate.release, as it does after a fatal in open.
	rec.runCleanups()

	select {
	case <-done:
	default:
		t.Fatal("the result worker is still blocked after the cleanup of the gate")
	}
	if len(rec.errors) != 0 {
		t.Fatalf("cleanup reported %v, want no error", rec.errors)
	}
}

// The gate release is idempotent: a test that released the gate already can
// run the cleanup without a second close.
func TestResultGateReleaseIsIdempotent(t *testing.T) {
	t.Parallel()

	rec := &recordingT{}
	gate := newResultGate(rec)
	done := gate.runDone(gate.wait)
	gate.release()
	gate.release()
	<-done
	rec.runCleanups()
	if len(rec.errors) != 0 {
		t.Fatalf("cleanup reported %v, want no error", rec.errors)
	}
}

// A worker that stays blocked after the release is reported instead of hanging
// the cleanup.
func TestResultGateCleanupReportsStuckWorker(t *testing.T) {
	t.Parallel()

	rec := &recordingT{}
	gate := newResultGate(rec)
	gate.joinTimeout = 50 * time.Millisecond
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	gate.run(func() { <-stuck })

	rec.runCleanups()
	if len(rec.errors) != 1 {
		t.Fatalf("cleanup reported %v, want one error about the stuck worker", rec.errors)
	}
}
