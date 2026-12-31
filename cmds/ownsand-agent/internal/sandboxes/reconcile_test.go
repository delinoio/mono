// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestRestartReconcile(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	lost := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	expired := e.create(5*time.Minute, 2*time.Hour).GetSandboxId()
	epoch := e.m.Epoch()
	// The agent restarts: every VM ended with the agent process.
	e.rt = newFakeRuntime(t)
	e.clk.Advance(10 * time.Minute)
	e.restart()
	if e.m.Epoch() != epoch {
		t.Fatal("epoch changed without a lost state directory")
	}
	if s, _ := e.m.State(lost); s != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || endReason(e.m, lost) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("lost sandbox %v %v", s, endReason(e.m, lost))
	}
	// A passed TTL wins over LOST_ON_DEVICE.
	if s, _ := e.m.State(expired); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || endReason(e.m, expired) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("expired sandbox %v %v", s, endReason(e.m, expired))
	}
	// A lost state directory gets a new epoch.
	os.Remove(e.st.Path(store.AgentFile))
	e.restart()
	if e.m.Epoch() == epoch {
		t.Fatal("epoch kept after the state was lost")
	}
}

// TestRestartFailsWhenRuntimeInventoryFails checks that a failed VM inventory
// fails the startup reconciliation before any delete or record transition,
// and that the error wraps the runtime error.
func TestRestartFailsWhenRuntimeInventoryFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	live := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	loadRecord := func() Record {
		t.Helper()
		var record Record
		if err := e.st.LoadSandboxes(func(data []byte) error {
			var decoded Record
			if err := json.Unmarshal(data, &decoded); err != nil {
				return err
			}
			if decoded.SandboxID == live {
				record = decoded
			}
			return nil
		}); err != nil {
			t.Fatalf("load sandbox records: %v", err)
		}
		if record.SandboxID == "" {
			t.Fatalf("persisted sandbox %s is missing", live)
		}
		return record
	}
	before := loadRecord()
	if before.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("persisted state before restart = %v, want RUNNING", before.State)
	}

	// The VM survives the restart, but the runtime can only return a
	// partial inventory.
	cause := errors.New("enumeration denied")
	rt := newFakeRuntime(t)
	rt.vms[live] = &fakeVM{id: live, exited: make(chan struct{})}
	rt.files[live] = true
	rt.runningErr = cause
	ctx := context.Background()
	if ids, err := rt.Running(ctx); !slices.Equal(ids, []string{live}) || !errors.Is(err, cause) {
		t.Fatalf("Running = %v, %v, want [%s] and %v", ids, err, live, cause)
	}

	e.rt = rt
	e.m.Close()
	_, err := New(ctx, Options{Store: e.st, Runtime: rt, Now: e.clk.Now, FreeDisk: func() (int64, error) { return 1 << 50, nil }})
	if !errors.Is(err, cause) {
		t.Fatalf("New = %v, want an error that wraps %v", err, cause)
	}
	if calls, hasVM, hasFiles := rt.deleteCalls, rt.vms[live] != nil, rt.hasFiles(live); calls != 0 || !hasVM || !hasFiles {
		t.Fatalf("after failed inventory: delete calls = %d, VM present = %t, files present = %t, want 0, true, true", calls, hasVM, hasFiles)
	}
	afterFailure := loadRecord()
	if afterFailure.State != before.State || afterFailure.EndReason != before.EndReason || afterFailure.Revision != before.Revision {
		t.Fatalf("persisted record after failed inventory = (%v, %v, revision %d), want (%v, %v, revision %d)",
			afterFailure.State, afterFailure.EndReason, afterFailure.Revision, before.State, before.EndReason, before.Revision)
	}

	rt.runningErr = nil
	e.restart()
	if calls, hasVM, hasFiles := rt.deleteCalls, rt.vms[live] != nil, rt.hasFiles(live); calls != 1 || hasVM || hasFiles {
		t.Fatalf("after retry: delete calls = %d, VM present = %t, files present = %t, want 1, false, false", calls, hasVM, hasFiles)
	}
	afterRetry := loadRecord()
	if afterRetry.State != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || afterRetry.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE || afterRetry.Revision <= before.Revision {
		t.Fatalf("persisted record after retry = (%v, %v, revision %d), want (FAILED, LOST_ON_DEVICE, revision > %d)",
			afterRetry.State, afterRetry.EndReason, afterRetry.Revision, before.Revision)
	}
}

// TestRestartDeletesSurvivorFromInventory checks that a successful inventory
// that lists a VM unknown to the records still stops it.
func TestRestartDeletesSurvivorFromInventory(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	survivor := "0197a000-0000-7000-8000-000000000001"
	e.rt.files[survivor] = true
	e.rt.vms[survivor] = &fakeVM{id: survivor, exited: make(chan struct{})}
	// A VM with an open exit channel is alive, so the inventory lists it.
	if ids, err := e.rt.Running(context.Background()); err != nil || len(ids) != 1 || ids[0] != survivor {
		t.Fatalf("inventory of a live VM = %v, %v, want [%s]", ids, err, survivor)
	}
	e.restart()
	if e.rt.hasFiles(survivor) || e.rt.deleteCalls == 0 {
		t.Fatalf("the surviving VM was not deleted (delete calls %d)", e.rt.deleteCalls)
	}
}

// TestRestartRemovesRuntimeFilesOfLostSandboxes checks that a restart removes
// the runtime files of every live record whose VM is gone, before the record
// ends, for a lost VM and for a passed TTL.
func TestRestartRemovesRuntimeFilesOfLostSandboxes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	lost := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	expired := e.create(5*time.Minute, 2*time.Hour).GetSandboxId()
	// The agent restarts: the VMs ended with the agent process, and their
	// files stay on the device.
	e.rt = newFakeRuntime(t)
	e.rt.files[lost] = true
	e.rt.files[expired] = true
	e.clk.Advance(10 * time.Minute)
	e.restart()
	if e.rt.hasFiles(lost) || e.rt.hasFiles(expired) {
		t.Fatal("runtime files of a lost sandbox kept")
	}
	if s, _ := e.m.State(lost); s != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || endReason(e.m, lost) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("lost sandbox %v %v", s, endReason(e.m, lost))
	}
	if s, _ := e.m.State(expired); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || endReason(e.m, expired) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("expired sandbox %v %v", s, endReason(e.m, expired))
	}
	// The terminal records are dropped after the acknowledgement.
	var acks []*ownsandv1.SandboxUpdateAck
	for _, entry := range e.m.Entries() {
		acks = append(acks, &ownsandv1.SandboxUpdateAck{SandboxId: entry.GetSandboxId(), Revision: entry.GetRevision()})
	}
	e.m.AckStateReport(&ownsandv1.StateReportAck{ReportSequence: 1, Sandboxes: acks})
	for _, id := range []string{lost, expired} {
		if _, ok := e.m.State(id); ok {
			t.Fatalf("terminal record of %s kept after the acknowledgement", id)
		}
	}
}

// TestRestartClassifiesWithTimeAfterCleanup checks that startup
// reconciliation reads the clock for each record after its own cleanup. Two
// records have the same 15-minute idle TTL, and every Delete moves the clock
// by 10 minutes. Whichever record the startup cleans first ends at 10
// minutes, before its TTL, so it ends FAILED / LOST_ON_DEVICE. The record that
// is cleaned second ends at 20 minutes, after its TTL, so it ends DELETED /
// IDLE_TTL_EXPIRED. A clock sample that is cached across records (before the
// loop or after the first Delete) ends both records with the same reason. The
// cleanup order follows map iteration, so the test reads it from the Delete
// calls.
func TestRestartClassifiesWithTimeAfterCleanup(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	first := e.create(15*time.Minute, 2*time.Hour).GetSandboxId()
	second := e.create(15*time.Minute, 2*time.Hour).GetSandboxId()
	// The agent restarts: the VMs ended with the agent process. No time has
	// passed yet, so no TTL has passed when reconcile starts.
	e.rt = newFakeRuntime(t)
	e.rt.files[first] = true
	e.rt.files[second] = true
	var (
		mu    sync.Mutex
		order []string
	)
	e.rt.onDelete = func(id string) {
		mu.Lock()
		order = append(order, id)
		mu.Unlock()
		e.clk.Advance(10 * time.Minute)
	}
	e.restart()
	mu.Lock()
	cleaned := append([]string(nil), order...)
	mu.Unlock()
	if len(cleaned) != 2 || cleaned[0] == cleaned[1] {
		t.Fatalf("startup deleted %v, want each of the two sandboxes once", cleaned)
	}
	reported := map[string]*ownsandv1.SandboxStateEntry{}
	for _, entry := range e.m.StateReport(1, nil).GetSandboxes() {
		reported[entry.GetSandboxId()] = entry
	}
	for i, id := range cleaned {
		wantState, wantReason := ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
		if i == 1 {
			wantState, wantReason = ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED
		}
		if s, _ := e.m.State(id); s != wantState || endReason(e.m, id) != wantReason {
			t.Fatalf("sandbox cleaned #%d: state %v / %v, want %v / %v", i+1, s, endReason(e.m, id), wantState, wantReason)
		}
		if rec := persistedRecord(t, e.st, id); rec.State != wantState || rec.EndReason != wantReason {
			t.Fatalf("sandbox cleaned #%d: saved record %v / %v, want %v / %v", i+1, rec.State, rec.EndReason, wantState, wantReason)
		}
		entry := reported[id]
		if entry == nil || entry.GetState() != wantState || entry.GetEndReason() != wantReason {
			t.Fatalf("sandbox cleaned #%d: state report entry %v, want %v / %v", i+1, entry, wantState, wantReason)
		}
	}
}

// TestRestartKeepsRecordLiveWhenFileRemovalFails checks that a failed Delete
// at start leaves the record live and persisted, so the next start retries,
// and that the terminal state is reported only after the files are gone.
func TestRestartKeepsRecordLiveWhenFileRemovalFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.rt = newFakeRuntime(t)
	e.rt.files[id] = true
	e.rt.deleteFails = 1
	e.restart()
	if !e.rt.hasFiles(id) {
		t.Fatal("files removed although Delete failed")
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("state after failed Delete %v, want RUNNING", s)
	}
	// The record file still holds the live state.
	e.restart()
	if e.rt.hasFiles(id) {
		t.Fatal("files kept after the retry")
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || endReason(e.m, id) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("state after retry %v %v", s, endReason(e.m, id))
	}
}

// TestRestartPendingCleanupRejectsVMOperations checks that a live record kept
// for a cleanup retry has no VM, so pause, resume and snapshot are rejected
// instead of passing a nil VM to the runtime.
func TestRestartPendingCleanupRejectsVMOperations(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	running := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	paused := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: paused}); err != nil {
		t.Fatal(err)
	}
	e.rt = newFakeRuntime(t)
	e.rt.files[running], e.rt.files[paused] = true, true
	e.rt.deleteFails = 2
	e.restart()

	checkFailedPrecondition := func(operation string, err error) {
		t.Helper()
		const want = ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION
		var commandErr *CommandError
		if !errors.As(err, &commandErr) || commandErr == nil {
			t.Errorf("%s during pending restart cleanup: got %T (%v), want *CommandError with code %v", operation, err, err, want)
		} else if commandErr.Code != want {
			t.Errorf("%s during pending restart cleanup: got code %v, want %v", operation, commandErr.Code, want)
		}
	}

	_, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: running})
	checkFailedPrecondition("pause", err)
	_, err = e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: paused})
	checkFailedPrecondition("resume", err)
	for _, id := range []string{running, paused} {
		snapshotID, err := uuidv7.NewString()
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.m.CreateSnapshot(ctx, &ownsandv1.CreateSnapshotCommand{SnapshotId: snapshotID, SandboxId: id})
		checkFailedPrecondition("snapshot of "+id, err)
	}
	if s, _ := e.m.State(running); s != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("state %v, want RUNNING", s)
	}
	if s, _ := e.m.State(paused); s != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("state %v, want PAUSED", s)
	}
}

func TestWithRunningRejectsRestartPendingCleanup(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	entry := e.create(time.Hour, 2*time.Hour)
	id, deadline := entry.GetSandboxId(), entry.GetIdleDeadline().AsTime()
	e.rt = newFakeRuntime(t)
	e.rt.files[id] = true
	e.rt.deleteFails = 1
	e.restart()

	if state, ok := e.m.State(id); !ok || state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("retained state = %v, present = %v, want RUNNING", state, ok)
	}
	if e.m.WithRunning(id, func() { t.Error("called WithRunning callback without a VM") }) {
		t.Error("WithRunning admitted a sandbox without a VM")
	}

	e.clk.Advance(30 * time.Minute)
	e.m.Touch(id)
	sb := e.m.sandboxes[id]
	if !sb.rec.IdleDeadline.Equal(deadline) || sb.idleDirty {
		t.Errorf("Touch left deadline = %v, dirty = %v, want %v and clean", sb.rec.IdleDeadline, sb.idleDirty, deadline)
	}

	e.ex.running[id] = true
	e.clk.Advance(30*time.Minute + time.Second)
	e.m.Tick(context.Background(), false)
	e.m.bg.Wait()
	if !sb.rec.IdleDeadline.Equal(deadline) || sb.idleDirty {
		t.Errorf("Tick left deadline = %v, dirty = %v, want %v and clean", sb.rec.IdleDeadline, sb.idleDirty, deadline)
	}
	if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_DELETED ||
		endReason(e.m, id) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Errorf("state after Tick = %v, reason = %v, want DELETED/IDLE_TTL_EXPIRED", state, endReason(e.m, id))
	}
	if calls := e.rt.deleteCallCount(); calls != 2 || e.rt.hasFiles(id) {
		t.Errorf("Delete calls = %d, files remain = %v, want two calls and no files", calls, e.rt.hasFiles(id))
	}
}

// TestBusyWhileVMStopIsPendingOrFailed checks that a DELETING sandbox keeps
// the agent busy while its VM stop is running and after the stop failed,
// because the VM may still be live, and stops counting once a retry confirmed
// the stop.
func TestBusyWhileVMStopIsPendingOrFailed(t *testing.T) {
	t.Parallel()
	const timeout = 5 * time.Second
	e := newEnv(t)
	ctx := context.Background()
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	e.rt.mu.Lock()
	e.rt.deleteStarted = make(chan struct{})
	e.rt.deleteBlock = make(chan struct{})
	e.rt.deleteFails = 1
	started, block := e.rt.deleteStarted, e.rt.deleteBlock
	e.rt.mu.Unlock()
	release := sync.OnceFunc(func() { close(block) })
	var entry *ownsandv1.SandboxStateEntry
	var deleteErr error
	done := make(chan struct{})
	t.Cleanup(func() {
		release()
		select {
		case <-done:
		case <-time.After(timeout):
			t.Error("delete did not finish during cleanup")
		}
	})
	go func() {
		defer close(done)
		entry, deleteErr = e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id})
	}()
	select {
	case <-started:
	case <-done:
		t.Fatalf("delete finished before the VM stop started: %v, %v", entry, deleteErr)
	case <-time.After(timeout):
		t.Fatal("timed out waiting for the VM stop to start")
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state %v, want DELETING", s)
	}
	if !e.m.Busy() {
		t.Fatal("not busy while the VM stop is pending")
	}
	// The injected failure ends the pending stop without confirming it.
	release()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatal("timed out waiting for delete after releasing the VM stop")
	}
	requireInternal(t, deleteErr)
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state after failed stop %v, want DELETING", s)
	}
	if !e.m.Busy() {
		t.Fatal("not busy after the VM stop failed")
	}
	// The retry confirms the stop and ends the record.
	e.rt.mu.Lock()
	e.rt.deleteBlock = nil
	e.rt.mu.Unlock()
	if _, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil {
		t.Fatal(err)
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("state after retry %v, want DELETED", s)
	}
	if e.m.Busy() {
		t.Fatal("busy after the VM stop was confirmed")
	}
}

// TestBusyUntilRestartCleanupConfirmsStop checks that a DELETING record from
// before a restart keeps the agent busy while the runtime cannot confirm the
// stop, and that a later start whose cleanup works ends it.
func TestBusyUntilRestartCleanupConfirmsStop(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	e.rt.mu.Lock()
	e.rt.deleteFails = 1
	e.rt.mu.Unlock()
	if _, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err == nil {
		t.Fatal("delete succeeded despite the injected stop failure")
	}
	e.rt = newFakeRuntime(t)
	e.rt.files[id] = true
	e.rt.deleteFails = 1
	e.restart()
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state %v, want DELETING while the cleanup fails", s)
	}
	if !e.m.Busy() {
		t.Fatal("not busy while the restart cleanup cannot confirm the stop")
	}
	e.restart()
	if s, _ := e.m.State(id); !(s == ownsandv1.SandboxState_SANDBOX_STATE_DELETED || s == ownsandv1.SandboxState_SANDBOX_STATE_FAILED) {
		t.Fatalf("state %v, want a terminal state", s)
	}
	if e.m.Busy() {
		t.Fatal("busy after the restart cleanup confirmed the stop")
	}
}
