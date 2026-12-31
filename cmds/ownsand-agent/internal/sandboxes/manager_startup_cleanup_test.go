// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// restartWithFailedStartupDelete restarts the manager on a runtime that lost
// every VM and fails the next failures Delete calls, and returns the saved
// revision of the live record that the failed startup cleanup left behind.
func restartWithFailedStartupDelete(e *env, id string, failures int) uint64 {
	e.t.Helper()
	e.rt = newFakeRuntime(e.t)
	e.rt.files[id] = true
	e.rt.deleteFails = failures
	e.restart()
	if s, _ := e.m.State(id); s == ownsandv1.SandboxState_SANDBOX_STATE_FAILED || s == ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		e.t.Fatalf("state after the failed startup Delete %v, want a live state", s)
	}
	return persistedRecord(e.t, e.st, id).Revision
}

// TestTickRetriesFailedStartupCleanupBeforeDeadline checks that a record
// whose startup runtime Delete failed ends at the next Tick, without a
// restart and before any TTL deadline, with a newer revision and the reason
// of the lost VM.
func TestTickRetriesFailedStartupCleanupBeforeDeadline(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	before := restartWithFailedStartupDelete(e, id, 1)
	// The record has no VM: new work is rejected until the end.
	if _, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); err == nil {
		t.Fatal("pause succeeded for a record without a VM")
	}
	e.tickAndWait()
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("end reason %v, want LOST_ON_DEVICE", r)
	}
	if e.rt.hasFiles(id) {
		t.Fatal("runtime files kept after the retry")
	}
	rec := persistedRecord(t, e.st, id)
	if rec.State != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || rec.Revision <= before {
		t.Fatalf("saved record %v at revision %d, want FAILED after revision %d", rec.State, rec.Revision, before)
	}
	if got := e.rt.deleteCallCount(); got != 2 {
		t.Fatalf("runtime Delete calls = %d, want 2 (startup and one retry)", got)
	}
	// Later ticks leave the terminal record alone.
	e.tickAndWait()
	if got := e.rt.deleteCallCount(); got != 2 {
		t.Fatalf("runtime Delete calls after the terminal record = %d, want 2", got)
	}
}

// TestTickKeepsFailedStartupCleanupRecoverable checks that a retry whose
// cleanup fails again keeps the record live and fenced, and that a later
// Tick completes it.
func TestTickKeepsFailedStartupCleanupRecoverable(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	restartWithFailedStartupDelete(e, id, 2)
	e.tickAndWait()
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state after the failed retry %v, want DELETING", s)
	}
	if _, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); err == nil {
		t.Fatal("pause succeeded for a record whose cleanup is pending")
	}
	e.tickAndWait()
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("end reason %v, want LOST_ON_DEVICE", r)
	}
	if got := e.rt.deleteCallCount(); got != 3 {
		t.Fatalf("runtime Delete calls = %d, want 3", got)
	}
}

// TestTickRetriesOnlyTerminalSaveAfterStartupCleanup checks that a failed
// terminal save after a successful retry Delete is retried on a later Tick
// without a second runtime Delete.
func TestTickRetriesOnlyTerminalSaveAfterStartupCleanup(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	restartWithFailedStartupDelete(e, id, 1)
	var restore func()
	var deletes atomic.Int32
	e.rt.onDelete = func(string) {
		// The retry Delete is the second call. The record is DELETING by
		// then, so breaking its file fails only the terminal save.
		if deletes.Add(1) == 1 {
			restore = breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
		}
	}
	e.tickAndWait()
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state after the failed terminal save %v, want DELETING", s)
	}
	if got := e.rt.deleteCallCount(); got != 2 {
		t.Fatalf("runtime Delete calls = %d, want 2", got)
	}
	restore()
	e.tickAndWait()
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	if got := e.rt.deleteCallCount(); got != 2 {
		t.Fatalf("runtime Delete calls after the terminal save retry = %d, want 2", got)
	}
	if n := e.ex.endedCalls(id); n != 1 {
		t.Fatalf("exec tracker notified %d times, want 1", n)
	}
}

// TestTickStartupCleanupRetryKeepsDeadlinePrecedence checks that a passed
// TTL still decides the end reason of a retried startup cleanup.
func TestTickStartupCleanupRetryKeepsDeadlinePrecedence(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(5*time.Minute, 2*time.Hour).GetSandboxId()
	restartWithFailedStartupDelete(e, id, 1)
	e.clk.Advance(10 * time.Minute)
	e.tickAndWait()
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("end reason %v, want IDLE_TTL_EXPIRED", r)
	}
}

// TestTickRetriesFailedStartupCleanupOfRecordedEnd checks that a DELETING
// record whose startup Delete failed ends at the next Tick with its
// recorded reason.
func TestTickRetriesFailedStartupCleanupOfRecordedEnd(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.failCallerDelete(id, false)
	restartWithFailedStartupDelete(e, id, 1)
	e.tickAndWait()
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if r := endReason(e.m, id); r != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("end reason %v, want DELETED_BY_CALLER", r)
	}
}
