// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestSurvivingVMIsStoppedAtStart(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.restart() // same runtime: the VM survived
	if ids, _ := e.rt.Running(context.Background()); len(ids) != 0 {
		t.Fatal("surviving VM not stopped")
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_FAILED {
		t.Fatalf("state %v", s)
	}
}

func TestLostVM(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.stopVM(id)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	if endReason(e.m, id) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatal("lost VM reason")
	}
}

// loseVMWithFailedEnd stops the VM of the sandbox as a lost VM while the next
// runtime Delete fails, and returns when the failed end left the record in
// DELETING with the ending flag cleared and the runtime Delete was called once.
func (e *env) loseVMWithFailedEnd(id string) {
	e.t.Helper()
	// Look the VM up before the runtime lock: a missing VM fails the test
	// without holding the lock or changing the delete counters. The counters
	// and the VM exit stay in one critical section, so the exit watcher cannot
	// observe the exit with stale counters.
	vm := e.vm(id)
	e.rt.mu.Lock()
	e.rt.deleteFails = 1
	e.rt.deleteCalls = 0
	vm.stop()
	e.rt.mu.Unlock()
	waitFor(e.t, func() bool {
		e.rt.mu.Lock()
		calls := e.rt.deleteCalls
		e.rt.mu.Unlock()
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return calls == 1 && !e.m.sandboxes[id].ending
	})
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		e.t.Fatalf("state after the failed end %v, want DELETING", s)
	}
	e.m.mu.Lock()
	reason := e.m.sandboxes[id].rec.EndReason
	e.m.mu.Unlock()
	if reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		e.t.Fatalf("recorded end reason %v, want LOST_ON_DEVICE", reason)
	}
}

// TestRestartEndsLostVMAsFailedAfterFailedEnd checks that a lost VM whose end
// failed (the record stays in DELETING with LOST_ON_DEVICE) ends FAILED with
// LOST_ON_DEVICE at the next start, not DELETED.
func TestRestartEndsLostVMAsFailedAfterFailedEnd(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.loseVMWithFailedEnd(id)
	// The exited VM is not in the inventory, like a runtime that skips a VM
	// with a closed exit channel, but its handle and files stay for Delete.
	// Startup therefore reaches it through the saved record and not through
	// the survivor loop.
	ids, err := e.rt.Running(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, listed := range ids {
		if listed == id {
			t.Fatalf("inventory %v lists the exited VM %s", ids, id)
		}
	}
	if !e.rt.hasFiles(id) {
		t.Fatal("runtime files removed although the first Delete failed")
	}
	e.restart()
	if calls := e.rt.deleteCallCount(); calls != 2 {
		t.Fatalf("runtime Delete calls %d, want 2 (the failed end and the startup retry)", calls)
	}
	if e.rt.hasFiles(id) {
		t.Fatal("runtime files kept after the startup Delete")
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || endReason(e.m, id) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("state after restart %v %v, want FAILED LOST_ON_DEVICE", s, endReason(e.m, id))
	}
}

// TestTickRetriesFailedEndOfLostVM checks that a running agent ends a lost VM
// whose first end failed as FAILED/LOST_ON_DEVICE at a later Tick, without a
// passed deadline, and notifies the exec tracker exactly once.
func TestTickRetriesFailedEndOfLostVM(t *testing.T) {
	t.Parallel()
	e, ends := newTickEndEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.loseVMWithFailedEnd(id)
	if n := e.ex.endedCalls(id); n != 0 {
		t.Fatalf("exec tracker notified %d times before the VM was stopped", n)
	}
	if scheduled := ends.tick(e, id, false); scheduled != 1 {
		t.Fatalf("Tick scheduled %d lost VM retries, want 1", scheduled)
	}
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("end reason %v, want LOST_ON_DEVICE", r)
	}
	// Further Ticks leave the terminal record alone, including during a resend.
	for _, resend := range []bool{false, true} {
		if scheduled := ends.tick(e, id, resend); scheduled != 0 {
			t.Fatalf("Tick with resend=%t scheduled %d ends after lost VM cleanup, want 0", resend, scheduled)
		}
	}
	if n := e.ex.endedCalls(id); n != 1 {
		t.Fatalf("exec tracker notified %d times, want 1", n)
	}
	e.rt.mu.Lock()
	calls := e.rt.deleteCalls
	e.rt.mu.Unlock()
	if calls != 2 {
		t.Fatalf("runtime Delete calls %d, want 2", calls)
	}
}

// TestFailedEndOfLostVMKeepsDeadlineWinning checks that a passed TTL deadline
// wins over the recorded LOST_ON_DEVICE of a failed end, at a Tick and at a
// restart.
func TestFailedEndOfLostVMKeepsDeadlineWinning(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		e := newEnv(t)
		id := e.create(5*time.Minute, 2*time.Hour).GetSandboxId()
		e.loseVMWithFailedEnd(id)
		e.clk.Advance(10 * time.Minute)
		if restart {
			e.restart()
		} else {
			e.m.Tick(context.Background(), false)
		}
		waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
		if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
			t.Fatalf("restart=%v: end reason %v, want IDLE_TTL_EXPIRED", restart, r)
		}
	}
}

func TestFailedEndOfPausedLostVMIgnoresIdleDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		elapsed   time.Duration
		wantState ownsandv1.SandboxState
		wantEnd   ownsandv1.SandboxEndReason
	}{
		{"idle passed", 10 * time.Minute, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE},
		{"max passed", 2 * time.Hour, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED},
	} {
		for _, retry := range []string{"tick", "restart"} {
			t.Run(tc.name+"/"+retry, func(t *testing.T) {
				ctx := context.Background()
				e := newEnv(t)
				id := e.create(5*time.Minute, time.Hour).GetSandboxId()
				if entry, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
					t.Fatalf("pause: %v %v", entry, err)
				}
				e.loseVMWithFailedEnd(id)
				if n := e.ex.endedCalls(id); n != 0 {
					t.Fatalf("exec tracker notified %d times before cleanup succeeded", n)
				}
				e.clk.Advance(tc.elapsed)
				if retry == "restart" {
					e.restart()
				} else {
					e.m.Tick(ctx, false)
				}
				waitState(t, e.m, id, tc.wantState)
				if reason := endReason(e.m, id); reason != tc.wantEnd {
					t.Fatalf("end reason %v, want %v", reason, tc.wantEnd)
				}
				if retry == "tick" {
					e.m.Tick(ctx, true)
					e.ex.mu.Lock()
					reason, calls := e.ex.ended[id], e.ex.calls[id]
					e.ex.mu.Unlock()
					if reason != tc.wantEnd || calls != 1 {
						t.Fatalf("exec tracker notified %d times with %v, want 1 with %v", calls, reason, tc.wantEnd)
					}
				}
			})
		}
	}
}

func TestRestartLegacyFailedEndOfPausedLostVM(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	id := e.create(5*time.Minute, time.Hour).GetSandboxId()
	if entry, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("pause: %v %v", entry, err)
	}
	e.loseVMWithFailedEnd(id)
	data, err := os.ReadFile(e.st.Path(store.SandboxesDir, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]json.RawMessage
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	delete(record, "paused_at_end")
	if err := e.st.SaveSandbox(id, record); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(10 * time.Minute)
	e.restart()
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if reason := endReason(e.m, id); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("legacy end reason %v, want IDLE_TTL_EXPIRED", reason)
	}
}

// TestRestartEndsFailedCallerDeleteAsDeleted checks that a DELETING record
// with a caller or TTL reason still ends DELETED with that reason at a start.
func TestRestartEndsFailedCallerDeleteAsDeleted(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	caller := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.failCallerDelete(caller, false)
	ttl := e.create(10*time.Minute, time.Hour).GetSandboxId()
	e.rt.mu.Lock()
	e.rt.deleteFails = 1
	e.rt.mu.Unlock()
	e.clk.Advance(11 * time.Minute)
	e.m.Tick(context.Background(), false)
	waitFor(t, func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		sb := e.m.sandboxes[ttl]
		return !sb.ending && sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_DELETING
	})
	e.restart()
	if s, _ := e.m.State(caller); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || endReason(e.m, caller) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("caller delete %v %v", s, endReason(e.m, caller))
	}
	if s, _ := e.m.State(ttl); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || endReason(e.m, ttl) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("ttl end %v %v", s, endReason(e.m, ttl))
	}
}

// TestExitedVMKeepsExpiredIdleDeadline checks that neither a Tick nor the exec
// end renews the idle deadline of a VM that signaled its exit while the exec
// bookkeeping still reports a running exec and the exit watcher has not claimed
// the teardown.
func TestExitedVMKeepsExpiredIdleDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		touch bool
	}{
		{name: "tick"},
		{name: "exec end", touch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			e.ex.mu.Lock()
			e.ex.running[id] = true
			e.ex.mu.Unlock()
			admitted, release := make(chan struct{}), make(chan struct{})
			e.m.afterExitWatcherAdmitted = func() {
				close(admitted)
				<-release
			}
			// Runs before the manager Close of the environment cleanup.
			t.Cleanup(func() { close(release) })
			e.clk.Advance(11 * time.Minute)
			e.stopVM(id)
			<-admitted
			if tc.touch {
				e.m.Touch(id)
			}
			e.m.Tick(context.Background(), false)
			waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
			if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
				t.Fatalf("end reason %v, want IDLE_TTL_EXPIRED", r)
			}
		})
	}
}

// loseVMWithFailedSave stops the VM of the sandbox as a lost VM, lets the
// runtime Delete succeed and fails the following save of the terminal record.
// It returns when the failed end left the record in DELETING with the ending
// flag cleared. restore makes the record file writable again.
func (e *env) loseVMWithFailedSave(id string) (restore func()) {
	e.t.Helper()
	started, block := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(block) })
	// Runs before the manager Close of the environment cleanup.
	e.t.Cleanup(release)
	vm := e.vm(id)
	e.rt.mu.Lock()
	e.rt.deleteStarted, e.rt.deleteBlock = started, block
	e.rt.deleteCalls = 0
	vm.stop()
	e.rt.mu.Unlock()
	select {
	case <-started:
	case <-time.After(waitStateTimeout):
		e.t.Fatal("timed out waiting for the runtime Delete of the lost VM")
	}
	// DELETING is saved before the runtime Delete, so only the terminal save
	// fails.
	restore = breakFile(e.t, e.st.Path(store.SandboxesDir, id+".json"))
	release()
	waitFor(e.t, func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		sb := e.m.sandboxes[id]
		return !sb.ending && sb.stopped
	})
	e.rt.mu.Lock()
	e.rt.deleteBlock = nil
	e.rt.mu.Unlock()
	return restore
}

// TestFailedSaveOfLostVMEndRecordsPassedDeadline checks a lost VM whose stop
// succeeded and whose terminal save failed. A later retry of the save records
// the TTL end reason of a deadline that passed meanwhile and LOST_ON_DEVICE
// otherwise, without a second runtime Delete or exec notification.
func TestFailedSaveOfLostVMEndRecordsPassedDeadline(t *testing.T) {
	t.Parallel()
	const (
		failed  = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
		deleted = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
		lost    = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
		idleTTL = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED
		maxTTL  = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
	)
	for _, tc := range []struct {
		name      string
		idle, max time.Duration
		pause     bool
		elapsed   time.Duration
		wantState ownsandv1.SandboxState
		wantEnd   ownsandv1.SandboxEndReason
	}{
		{name: "no deadline passed", idle: 5 * time.Minute, max: time.Hour, wantState: failed, wantEnd: lost},
		{name: "idle passed", idle: 5 * time.Minute, max: time.Hour, elapsed: 10 * time.Minute, wantState: deleted, wantEnd: idleTTL},
		{name: "max passed", idle: time.Hour, max: time.Hour, elapsed: 2 * time.Hour, wantState: deleted, wantEnd: maxTTL},
		{name: "paused idle passed", idle: 5 * time.Minute, max: time.Hour, pause: true, elapsed: 10 * time.Minute, wantState: failed, wantEnd: lost},
		{name: "paused max passed", idle: 5 * time.Minute, max: time.Hour, pause: true, elapsed: 2 * time.Hour, wantState: deleted, wantEnd: maxTTL},
	} {
		for _, retry := range []string{"tick", "delete"} {
			t.Run(tc.name+"/"+retry, func(t *testing.T) {
				ctx := context.Background()
				e := newEnv(t)
				id := e.create(tc.idle, tc.max).GetSandboxId()
				if tc.pause {
					if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil {
						t.Fatalf("pause: %v", err)
					}
				}
				restore := e.loseVMWithFailedSave(id)
				e.clk.Advance(tc.elapsed)

				// A retry whose save fails again keeps the saved record.
				e.m.Tick(ctx, false)
				e.m.bg.Wait()
				entry := e.m.StateEntry(id)
				e.m.mu.Lock()
				reason := e.m.sandboxes[id].rec.EndReason
				e.m.mu.Unlock()
				if entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETING || reason != lost {
					t.Fatalf("after a failed retry: %v %v, want DELETING LOST_ON_DEVICE", entry.GetState(), reason)
				}
				restore()

				if retry == "delete" {
					got, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id})
					if err != nil || got.GetState() != tc.wantState || got.GetEndReason() != tc.wantEnd {
						t.Fatalf("delete = %v, %v, want %v %v", got, err, tc.wantState, tc.wantEnd)
					}
				} else {
					e.m.Tick(ctx, false)
					e.m.bg.Wait()
				}

				entry = e.m.StateEntry(id)
				if entry.GetState() != tc.wantState || entry.GetEndReason() != tc.wantEnd {
					t.Fatalf("state %v %v, want %v %v", entry.GetState(), entry.GetEndReason(), tc.wantState, tc.wantEnd)
				}
				if got := e.out.lastEntry(id); !proto.Equal(got, entry) {
					t.Fatalf("reported entry %v, want %v", got, entry)
				}
				if saved := persistedRecord(t, e.st, id); !proto.Equal(saved.Entry(e.m.Epoch()), entry) {
					t.Fatalf("persisted record %+v, want entry %v", saved, entry)
				}
				if calls := e.rt.deleteCallCount(); calls != 1 {
					t.Fatalf("runtime Delete calls %d, want 1", calls)
				}
				if n := e.ex.endedCalls(id); n != 1 {
					t.Fatalf("exec tracker notified %d times, want 1", n)
				}
			})
		}
	}
}
