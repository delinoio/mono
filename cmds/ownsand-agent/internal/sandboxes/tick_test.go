// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestTTLExpiry(t *testing.T) {
	t.Parallel()
	e, ends := newTickEndEnv(t)
	idle := e.create(10*time.Minute, time.Hour).GetSandboxId()
	maxed := e.create(10*time.Minute, 20*time.Minute).GetSandboxId()
	busy := e.create(10*time.Minute, time.Hour).GetSandboxId()
	paused := e.create(10*time.Minute, time.Hour).GetSandboxId()
	if _, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: paused}); err != nil {
		t.Fatal(err)
	}
	e.ex.mu.Lock()
	e.ex.running[busy] = true
	e.ex.running[maxed] = true
	e.ex.mu.Unlock()
	e.clk.Advance(11 * time.Minute)
	// Count the claims during the Tick call. A state read afterwards cannot
	// tell which tick scheduled a teardown, because the worker runs later.
	if scheduled := ends.tick(e, idle, false); scheduled != 1 {
		t.Fatalf("first Tick scheduled %d ends, want 1 (the idle sandbox)", scheduled)
	}
	waitState(t, e.m, idle, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, idle); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("idle reason %v", r)
	}
	for _, id := range []string{busy, paused, maxed} {
		if s, _ := e.m.State(id); s == ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
			t.Fatalf("sandbox %s ended early", id)
		}
	}
	e.clk.Advance(10 * time.Minute)
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, maxed, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, maxed); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("max reason %v", r)
	}
	// The paused sandbox's idle clock does not run; max TTL still applies.
	if s, _ := e.m.State(paused); s != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("paused state %v", s)
	}
	e.clk.Advance(time.Hour)
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, paused, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	// A running exec does not hold the sandbox past its max TTL.
	waitState(t, e.m, busy, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, busy); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("busy reason %v", r)
	}
}

func TestTTLExpiryCancelsRunningCreate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rt.block = make(chan struct{})
	e.rt.createStarted = make(chan struct{})
	e.rt.onCreate = func(vmruntime.Spec) { t.Error("the runtime started a VM after TTL expiry") }
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type createResult struct {
		entry *ownsandv1.SandboxStateEntry
		err   error
	}
	done := make(chan createResult, 1)
	go func() {
		entry, err := e.m.Create(ctx, cmd)
		done <- createResult{entry: entry, err: err}
	}()
	select {
	case <-e.rt.createStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("create did not reach the runtime")
	}
	e.clk.Advance(2 * time.Hour)
	e.m.Tick(ctx, false)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	result := <-done
	// Tick owns the end, so Create replies ABORTED with the saved CREATING entry.
	requireExpiryAborted(t, result.entry, result.err)
	if result.entry.GetSandboxId() != id {
		t.Fatalf("create returned entry %v, want sandbox %s", result.entry, id)
	}
	if e.rt.hasFiles(id) {
		t.Fatal("runtime files remain after the TTL end")
	}
	if reason := endReason(e.m, id); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("end reason %v, want MAX_TTL_EXPIRED", reason)
	}
}

// tickEndObserver counts both Tick dispatch logs. Tick emits these logs
// synchronously after claiming an end and before starting the end worker.
type tickEndObserver struct {
	slog.Handler
	scheduled atomic.Int64
}

func (o *tickEndObserver) Handle(_ context.Context, record slog.Record) error {
	switch record.Message {
	case "sandbox TTL expired", "retrying sandbox cleanup":
		o.scheduled.Add(1)
	}
	return nil
}

func newTickEndEnv(t *testing.T) (*env, *tickEndObserver) {
	t.Helper()
	observer := &tickEndObserver{Handler: slog.NewTextHandler(io.Discard, nil)}
	return newEnvWithLogger(t, slog.New(observer)), observer
}

func (o *tickEndObserver) tick(e *env, id string, resend bool) int64 {
	e.t.Helper()
	e.m.mu.Lock()
	sb := e.m.sandboxes[id]
	e.m.mu.Unlock()

	// Observe dispatch while the command lock prevents the worker from
	// entering runtime Delete.
	sb.cmdMu.Lock()
	defer sb.cmdMu.Unlock()
	callsBefore := e.rt.deleteCallCount()
	scheduledBefore := o.scheduled.Load()
	e.m.Tick(e.t.Context(), resend)
	if calls := e.rt.deleteCallCount(); calls != callsBefore {
		e.t.Fatalf("runtime Delete calls with the worker blocked = %d, want %d", calls, callsBefore)
	}
	return o.scheduled.Load() - scheduledBefore
}

// TestTTLEndRetriesAfterStopFailure checks that a failed stop during TTL
// termination leaves the sandbox in DELETING and that a later Tick completes
// the end exactly once.
func TestTTLEndRetriesAfterStopFailure(t *testing.T) {
	t.Parallel()
	e, ends := newTickEndEnv(t)
	id := e.create(10*time.Minute, time.Hour).GetSandboxId()
	e.rt.mu.Lock()
	e.rt.deleteFails = 1
	e.rt.deleteCalls = 0
	e.rt.mu.Unlock()
	e.clk.Advance(11 * time.Minute)
	e.m.Tick(context.Background(), false)
	waitFor(t, func() bool {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		return e.rt.deleteCalls == 1
	})
	// The failed attempt must clear the ending flag so Tick can select the
	// sandbox again. It stays DELETING until the retry.
	waitFor(t, func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return !e.m.sandboxes[id].ending
	})
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state after failed stop %v, want DELETING", s)
	}
	e.ex.mu.Lock()
	_, ended := e.ex.ended[id]
	e.ex.mu.Unlock()
	if ended {
		t.Fatal("exec tracker notified before the VM stopped")
	}
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("end reason %v", r)
	}
	e.rt.mu.Lock()
	calls := e.rt.deleteCalls
	e.rt.mu.Unlock()
	if calls != 2 {
		t.Fatalf("runtime Delete calls %d, want 2", calls)
	}
	e.ex.mu.Lock()
	r := e.ex.ended[id]
	e.ex.mu.Unlock()
	if r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("exec tracker end reason %v", r)
	}
	if scheduled := ends.tick(e, id, false); scheduled != 0 {
		t.Fatalf("Tick scheduled %d ends after TTL deletion, want 0", scheduled)
	}
	if calls := e.rt.deleteCallCount(); calls != 2 {
		t.Fatalf("runtime Delete calls after terminal %d, want 2", calls)
	}
}

// TestMaxTTLReasonSurvivesRetryOfPausedSandbox checks that a retry after a
// failed stop keeps MAX_TTL_EXPIRED for a paused sandbox. The record in
// DELETING keeps the selected TTL reason even if the idle deadline from
// before the pause has also passed.
func TestMaxTTLReasonSurvivesRetryOfPausedSandbox(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(10*time.Minute, time.Hour).GetSandboxId()
	if en, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("pause: %v %v", en, err)
	}
	e.rt.mu.Lock()
	e.rt.deleteFails = 1
	e.rt.deleteCalls = 0
	e.rt.mu.Unlock()
	// Only the maximum deadline passed; the idle deadline is stale.
	e.clk.Advance(2 * time.Hour)
	e.m.Tick(context.Background(), false)
	waitFor(t, func() bool {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		return e.rt.deleteCalls == 1
	})
	waitFor(t, func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return !e.m.sandboxes[id].ending
	})
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state after failed stop %v, want DELETING", s)
	}
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("end reason after retry %v, want MAX_TTL_EXPIRED", r)
	}
	e.ex.mu.Lock()
	r := e.ex.ended[id]
	e.ex.mu.Unlock()
	if r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("exec tracker end reason %v, want MAX_TTL_EXPIRED", r)
	}
}

// failCallerDelete pauses the sandbox when pause is set, makes the next
// runtime Delete fail and runs a caller delete. It returns when the failed
// attempt left the record in DELETING with the ending flag cleared.
func (e *env) failCallerDelete(id string, pause bool) {
	e.t.Helper()
	if pause {
		if en, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
			e.t.Fatalf("pause: %v %v", en, err)
		}
	}
	e.rt.mu.Lock()
	e.rt.deleteFails = 1
	e.rt.mu.Unlock()
	if _, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err == nil {
		e.t.Fatal("delete succeeded although the runtime Delete failed")
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		e.t.Fatalf("state after failed delete %v, want DELETING", s)
	}
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED {
		// A non-terminal entry carries no end reason on the wire.
		e.t.Fatalf("entry end reason %v while DELETING", r)
	}
	waitFor(e.t, func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return !e.m.sandboxes[id].ending
	})
}

// TestCallerDeleteRetryKeepsReasonWhenIdleDeadlinePassed checks that a Tick
// retry of a failed caller delete of a paused sandbox ends it as
// DELETED_BY_CALLER. The idle deadline from before the pause still makes the
// retry due.
func TestCallerDeleteRetryKeepsReasonWhenIdleDeadlinePassed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(10*time.Minute, 24*time.Hour).GetSandboxId()
	e.failCallerDelete(id, true)
	// Only the stale idle deadline passed; the maximum deadline did not.
	e.clk.Advance(time.Hour)
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("end reason after retry %v, want DELETED_BY_CALLER", r)
	}
	e.ex.mu.Lock()
	r, ended := e.ex.ended[id]
	e.ex.mu.Unlock()
	if !ended || r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("exec tracker end reason %v (notified %v), want DELETED_BY_CALLER", r, ended)
	}
}

// TestCallerDeleteRetryKeepsReasonWhenMaxDeadlinePassed checks that the
// recorded caller reason also wins over MAX_TTL_EXPIRED on a Tick retry.
func TestCallerDeleteRetryKeepsReasonWhenMaxDeadlinePassed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(10*time.Minute, time.Hour).GetSandboxId()
	e.failCallerDelete(id, true)
	e.clk.Advance(2 * time.Hour)
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("end reason after retry %v, want DELETED_BY_CALLER", r)
	}
}

// TestCallerDeleteRetryWaitsForDeadline checks that Tick waits for a TTL
// deadline to retry a failed caller delete while its VM is still running.
func TestCallerDeleteRetryWaitsForDeadline(t *testing.T) {
	t.Parallel()
	e, ends := newTickEndEnv(t)
	id := e.create(time.Hour, 24*time.Hour).GetSandboxId()
	e.failCallerDelete(id, false)
	if scheduled := ends.tick(e, id, false); scheduled != 0 {
		t.Fatalf("Tick scheduled %d ends before a deadline passed, want 0", scheduled)
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state %v, want DELETING", s)
	}

	// A due retry is visible even while the worker waits for the command lock.
	e.clk.Advance(time.Hour)
	if scheduled := ends.tick(e, id, false); scheduled != 1 {
		t.Fatalf("Tick scheduled %d ends once the deadline passed, want 1", scheduled)
	}
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
}

// TestRestartKeepsCallerReasonOfDeletingSandbox checks that an agent start
// finishes a caller delete that failed before the restart with
// DELETED_BY_CALLER, also when the idle deadline or both deadlines passed
// while the agent was stopped.
func TestRestartKeepsCallerReasonOfDeletingSandbox(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		pause bool
		wait  time.Duration
	}{
		{"idle deadline passed", true, time.Hour},
		{"both deadlines passed", true, 48 * time.Hour},
		{"no deadline passed", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id := e.create(10*time.Minute, 24*time.Hour).GetSandboxId()
			e.failCallerDelete(id, tc.pause)
			// The agent restarts; the VM ended with the agent process.
			e.rt = newFakeRuntime(t)
			e.clk.Advance(tc.wait)
			e.restart()
			if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
				t.Fatalf("state after restart %v, want DELETED", s)
			}
			if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
				t.Fatalf("end reason after restart %v, want DELETED_BY_CALLER", r)
			}
		})
	}
}

// TestCallerDeleteEndsFailedTTLEnd checks that a caller delete after a failed
// TTL end records DELETED_BY_CALLER, and that a failed TTL end keeps its TTL
// reason when Tick retries it (see TestTTLEndRetriesAfterStopFailure and
// TestMaxTTLReasonSurvivesRetryOfPausedSandbox for the Tick retry).
func TestCallerDeleteEndsFailedTTLEnd(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(10*time.Minute, time.Hour).GetSandboxId()
	e.rt.mu.Lock()
	e.rt.deleteFails = 1
	e.rt.deleteCalls = 0
	e.rt.mu.Unlock()
	e.clk.Advance(11 * time.Minute)
	e.m.Tick(context.Background(), false)
	waitFor(t, func() bool {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		return e.rt.deleteCalls == 1
	})
	waitFor(t, func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return !e.m.sandboxes[id].ending
	})
	if _, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil {
		t.Fatalf("caller delete after a failed TTL end: %v", err)
	}
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("end reason %v, want DELETED_BY_CALLER", r)
	}
	e.ex.mu.Lock()
	r := e.ex.ended[id]
	e.ex.mu.Unlock()
	if r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("exec tracker end reason %v, want DELETED_BY_CALLER", r)
	}
}

// TestCloseWaitsForTTLEnds checks that Close returns only after every TTL end
// that Tick started has written its record, whichever end finishes first, and
// that a Tick after Close starts no end. Each sandbox has its own delete gate,
// so a Close that waits for only one end cannot pass.
func TestCloseWaitsForTTLEnds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		releaseFirst int // index of the sandbox whose delete finishes first
	}{
		{name: "first sandbox finishes first", releaseFirst: 0},
		{name: "second sandbox finishes first", releaseFirst: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				first := e.create(time.Minute, time.Hour).GetSandboxId()
				second := e.create(time.Minute, time.Hour).GetSandboxId()
				third := e.create(3*time.Minute, time.Hour).GetSandboxId()
				ids := []string{first, second}
				gates := []*deleteGate{e.rt.gateDelete(first), e.rt.gateDelete(second)}
				defer func() {
					for _, g := range gates {
						g.release()
					}
					// Let the VM watchers exit even if an assertion fails.
					e.rt.mu.Lock()
					for _, vm := range e.rt.vms {
						vm.stop()
					}
					e.rt.mu.Unlock()
				}()

				e.clk.Advance(2 * time.Minute)
				e.m.Tick(t.Context(), false)
				synctest.Wait()
				for i, g := range gates {
					select {
					case <-g.reached:
					default:
						t.Fatalf("Delete of sandbox %s never reached its gate", ids[i])
					}
				}
				if calls := e.rt.deleteCallCount(); calls != 2 {
					t.Fatalf("Delete calls while the gates are closed = %d, want 2", calls)
				}

				closeDone := make(chan struct{})
				go func() {
					e.m.Close()
					close(closeDone)
				}()
				synctest.Wait()
				select {
				case <-closeDone:
					t.Fatal("Close returned while both TTL deletes were blocked")
				default:
				}

				done, pending := tc.releaseFirst, 1-tc.releaseFirst
				gates[done].release()
				synctest.Wait()
				if state, _ := e.m.State(ids[done]); state != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
					t.Errorf("released sandbox %s state = %v, want DELETED", ids[done], state)
				}
				if state, _ := e.m.State(ids[pending]); state != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
					t.Errorf("gated sandbox %s state = %v, want DELETING", ids[pending], state)
				}
				select {
				case <-closeDone:
					t.Fatalf("Close returned while the delete of sandbox %s was still blocked", ids[pending])
				default:
				}

				gates[pending].release()
				synctest.Wait()
				select {
				case <-closeDone:
				default:
					t.Fatal("Close did not return after the last delete gate opened")
				}
				for _, id := range ids {
					if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
						t.Errorf("sandbox %s state after Close = %v, want DELETED", id, state)
					}
				}

				e.clk.Advance(2 * time.Minute)
				e.m.Tick(t.Context(), false)
				synctest.Wait()
				e.m.mu.Lock()
				sb := e.m.sandboxes[third]
				ending := sb != nil && sb.ending
				e.m.mu.Unlock()
				if ending {
					t.Error("Tick after Close marked the due sandbox as ending")
				}
				if state, _ := e.m.State(third); state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
					t.Errorf("due sandbox state after post-close Tick = %v, want RUNNING", state)
				}
				if calls := e.rt.deleteCallCount(); calls != 2 {
					t.Errorf("Delete calls after post-close Tick = %d, want 2", calls)
				}
			})
		})
	}
}

func TestEqualDeadlinesGiveMaxTTL(t *testing.T) {
	t.Parallel()
	now := time.Now()
	r := Record{State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, IdleDeadline: now, MaxDeadline: now}
	if got := r.ttlReason(now); got != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("equal deadlines: %v", got)
	}
	r.IdleDeadline = now.Add(-time.Second)
	if got := r.ttlReason(now); got != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("earlier idle: %v", got)
	}
	if got := r.ttlReason(now.Add(-2 * time.Second)); got != 0 {
		t.Fatalf("no deadline passed: %v", got)
	}
}

func TestEndReasonAtKeepsRecordedReasonOfDeletingRecord(t *testing.T) {
	t.Parallel()
	now := time.Now()
	deleting := func(reason ownsandv1.SandboxEndReason, idle, max time.Time) Record {
		return Record{State: ownsandv1.SandboxState_SANDBOX_STATE_DELETING, EndReason: reason, IdleDeadline: idle, MaxDeadline: max}
	}
	const (
		caller = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER
		idle   = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED
		maxTTL = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
		none   = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED
	)
	past, future := now.Add(-time.Minute), now.Add(time.Hour)
	for _, tc := range []struct {
		name string
		rec  Record
		want ownsandv1.SandboxEndReason
	}{
		{"caller, idle passed", deleting(caller, past, future), caller},
		{"caller, max passed", deleting(caller, future, past), caller},
		{"caller, both passed", deleting(caller, past, past), caller},
		{"caller, none passed", deleting(caller, future, future), none},
		{"idle TTL, max passed", deleting(idle, future, past), idle},
		{"max TTL, idle passed", deleting(maxTTL, past, future), maxTTL},
		{"running, idle passed", Record{State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, IdleDeadline: past, MaxDeadline: future}, idle},
	} {
		if got := tc.rec.endReasonAt(now); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestTouchFileAfterIdleDeadline checks that a file operation that arrives
// after the idle deadline elapsed does not renew it, while one before the
// deadline does, and that a running exec or Touch (exec start/end) still renews.
func TestTouchFileAfterIdleDeadline(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("late file operation does not renew", func(t *testing.T) {
		e := newEnv(t)
		id := e.create(time.Hour, 4*time.Hour).GetSandboxId()
		e.clk.Advance(time.Hour + time.Second)
		e.m.TouchFile(id)
		e.m.Tick(ctx, false)
		e.m.bg.Wait()
		if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_DELETED ||
			endReason(e.m, id) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
			t.Errorf("state = %v, reason = %v, want DELETED/IDLE_TTL_EXPIRED", state, endReason(e.m, id))
		}
	})
	t.Run("file operation before the deadline renews", func(t *testing.T) {
		e := newEnv(t)
		id := e.create(time.Hour, 4*time.Hour).GetSandboxId()
		e.clk.Advance(59 * time.Minute)
		e.m.TouchFile(id)
		e.clk.Advance(2 * time.Minute)
		e.m.Tick(ctx, false)
		e.m.bg.Wait()
		if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Errorf("state = %v, want RUNNING", state)
		}
	})
	t.Run("running exec keeps the sandbox active", func(t *testing.T) {
		e := newEnv(t)
		id := e.create(time.Hour, 4*time.Hour).GetSandboxId()
		e.ex.running[id] = true
		e.clk.Advance(time.Hour + time.Second)
		e.m.TouchFile(id)
		e.m.Tick(ctx, false)
		e.m.bg.Wait()
		if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Errorf("state = %v, want RUNNING", state)
		}
	})
	t.Run("Touch still renews an elapsed deadline", func(t *testing.T) {
		e := newEnv(t)
		id := e.create(time.Hour, 4*time.Hour).GetSandboxId()
		e.clk.Advance(time.Hour + time.Second)
		e.m.Touch(id)
		e.m.Tick(ctx, false)
		e.m.bg.Wait()
		if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Errorf("state = %v, want RUNNING", state)
		}
	})
}
