// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

const recoveryAsyncBound = 10 * time.Second

// blockedRecovery sets up a sandbox whose runtime state is uncertain (a failed
// pause whose record write and undo both failed, so the VM is paused while the
// record says RUNNING) and holds the recovery that the next Tick admits inside
// the runtime Resume until release is called.
type blockedRecovery struct {
	id      string
	started chan struct{}
	release func()
	calls   *atomic.Int32
}

func holdRecovery(t *testing.T, e *env, idleTTL time.Duration) blockedRecovery {
	t.Helper()
	id := e.create(idleTTL, 2*time.Hour).GetSandboxId()
	restore := breakFile(t, filepath.Join(e.st.Dir(), store.AgentFile))
	e.rt.resumeErr = errors.New("injected undo failure")
	if _, err := e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); err == nil {
		t.Fatal("pause unexpectedly succeeded")
	}
	restore()
	e.rt.resumeErr = nil

	b := blockedRecovery{id: id, started: make(chan struct{}), calls: &atomic.Int32{}}
	gate := make(chan struct{})
	var once atomic.Bool
	b.release = func() {
		if once.CompareAndSwap(false, true) {
			close(gate)
		}
	}
	// The hook runs outside the fake's lock. Release at cleanup so that the
	// cleanup Close of the manager cannot hang on a recovery that a failed
	// assertion left blocked.
	t.Cleanup(b.release)
	e.rt.beforePauseResume = func() {
		if b.calls.Add(1) == 1 {
			close(b.started)
		}
		<-gate
	}
	return b
}

// tickWithin fails the test when Tick does not return in time, like a
// housekeeping scan that waits on a blocked recovery.
func (e *env) tickWithin(resend bool) {
	e.t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.m.Tick(context.Background(), resend)
	}()
	select {
	case <-done:
	case <-time.After(recoveryAsyncBound):
		e.t.Fatal("Tick did not return while a runtime state recovery is blocked")
	}
}

func (b blockedRecovery) waitStarted(t *testing.T) {
	t.Helper()
	select {
	case <-b.started:
	case <-time.After(recoveryAsyncBound):
		t.Fatal("the runtime state recovery did not start")
	}
}

func (e *env) stateUncertain(id string) bool {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	return e.m.sandboxes[id].runtimeStateUncertain
}

// TestBlockedRecoveryDoesNotDelayAnotherSandboxExpiry checks that a recovery
// that waits on the runtime for sandbox A does not stop a later scan from
// claiming the due TTL of sandbox B, that A has at most one recovery in flight
// and keeps its command lock, and that the recovery finishes once released.
func TestBlockedRecoveryDoesNotDelayAnotherSandboxExpiry(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := holdRecovery(t, e, 10*time.Minute)
	bID := e.create(time.Minute, 2*time.Hour).GetSandboxId()
	sbA, ok := e.m.get(a.id)
	if !ok {
		t.Fatal("sandbox A is unknown")
	}

	_, _, resumesBefore := e.rt.vmState(a.id)
	e.tickWithin(false)
	a.waitStarted(t)

	// Sandbox B becomes due while the recovery of A still waits.
	e.clk.Advance(2 * time.Minute)
	e.tickWithin(false)
	waitState(t, e.m, bID, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if state, _ := e.m.State(bID); state != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("sandbox B state = %v, want DELETED", state)
	}

	// Further scans start no second recovery of A, and the command lock of A
	// stays held by the recovery.
	for range 3 {
		e.tickWithin(true)
	}
	if n := a.calls.Load(); n != 1 {
		t.Fatalf("runtime moves for A while its recovery is blocked = %d, want 1", n)
	}
	if !e.stateUncertain(a.id) {
		t.Fatal("A left the uncertain state before its recovery finished")
	}
	if sbA.cmdMu.TryLock() {
		sbA.cmdMu.Unlock()
		t.Fatal("the command lock of A is free while its recovery runs")
	}

	a.release()
	waitFor(t, func() bool { return !e.stateUncertain(a.id) })
	if paused, _, resumes := e.rt.vmState(a.id); paused || resumes != resumesBefore+1 {
		t.Fatalf("A VM paused=%v after %d resumes, want one recovery resume after %d that matches the RUNNING record", paused, resumes, resumesBefore)
	}
	e.tickAndWait()
	if n := a.calls.Load(); n != 1 {
		t.Fatalf("runtime moves for A after the recovery = %d, want 1", n)
	}
}

// TestCloseDrainsAdmittedRecovery checks that Close waits for a recovery that
// a scan admitted, like it waits for the TTL ends.
func TestCloseDrainsAdmittedRecovery(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := holdRecovery(t, e, 10*time.Minute)
	e.tickWithin(false)
	a.waitStarted(t)

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		e.m.Close()
	}()
	select {
	case <-closed:
		t.Fatal("Close returned while an admitted recovery was blocked")
	case <-time.After(200 * time.Millisecond):
	}
	a.release()
	select {
	case <-closed:
	case <-time.After(recoveryAsyncBound):
		t.Fatal("Close did not return after the recovery finished")
	}
}

// TestRemoveAllDrainsAdmittedRecovery checks that device removal waits on the
// command lock that an admitted recovery holds, so the recovery never moves a
// VM that removal already deleted.
func TestRemoveAllDrainsAdmittedRecovery(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a := holdRecovery(t, e, 10*time.Minute)
	e.tickWithin(false)
	a.waitStarted(t)

	removed := make(chan error, 1)
	go func() { removed <- e.m.RemoveAll(context.Background()) }()
	select {
	case err := <-removed:
		t.Fatalf("RemoveAll returned %v while an admitted recovery was blocked", err)
	case <-time.After(200 * time.Millisecond):
	}
	a.release()
	select {
	case err := <-removed:
		if err != nil {
			t.Fatalf("RemoveAll = %v", err)
		}
	case <-time.After(recoveryAsyncBound):
		t.Fatal("RemoveAll did not return after the recovery finished")
	}
	if n := a.calls.Load(); n != 1 {
		t.Fatalf("runtime moves = %d, want only the admitted recovery", n)
	}
}
