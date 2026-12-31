// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// retainFailedCreate models a runtime whose Create failed and whose stop
// failed: it keeps the VM handle and the files of the sandbox for a later
// stop.
func (r *fakeRuntime) retainFailedCreate(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.vms[id] = &fakeVM{id: id, exited: make(chan struct{})}
	r.files[id] = true
}

func (r *fakeRuntime) deleteCallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.deleteCalls
}

func (e *env) pendingCleanups() int {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	return len(e.m.cleanupPending)
}

// tickAndWait runs a Tick and waits for the background work that it started.
func (e *env) tickAndWait() {
	e.t.Helper()
	e.m.Tick(context.Background(), false)
	e.m.bg.Wait()
}

// TestFailedCreateRetriesStopUntilItSucceeds checks that a failed create
// whose VM stop failed stays eligible for clean-up: Tick retries the runtime
// Delete, the retained VM handle and files stay until a Delete succeeds, and
// no further Delete follows the success.
func TestFailedCreateRetriesStopUntilItSucceeds(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	e.rt.createErr = errors.New("injected create failure")
	e.rt.deleteFails = 2
	e.rt.retainFailedCreate(id)

	entry, err := e.m.Create(context.Background(), cmd)
	if err == nil {
		t.Fatal("create succeeded although the runtime failed")
	}
	if entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || entry.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("entry %v/%v, want FAILED/CREATE_FAILED", entry.GetState(), entry.GetEndReason())
	}
	for _, state := range e.out.states(id) {
		if state == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Fatal("RUNNING reported after the runtime rejected startup")
		}
	}
	if got := e.pendingCleanups(); got != 1 {
		t.Fatalf("pending clean-ups after the failed create = %d, want 1", got)
	}
	if calls := e.rt.deleteCallCount(); calls != 0 {
		t.Fatalf("Create itself called the runtime Delete %d times, want 0", calls)
	}

	for attempt := 1; attempt <= 2; attempt++ {
		e.tickAndWait()
		if calls := e.rt.deleteCallCount(); calls != attempt {
			t.Fatalf("runtime Delete calls after tick %d = %d, want %d", attempt, calls, attempt)
		}
		if !e.rt.hasFiles(id) || len(e.rt.vms) != 1 {
			t.Fatalf("retained VM released by failing Delete %d", attempt)
		}
		if got := e.pendingCleanups(); got != 1 {
			t.Fatalf("pending clean-ups after failing tick %d = %d, want 1", attempt, got)
		}
	}

	e.tickAndWait()
	if calls := e.rt.deleteCallCount(); calls != 3 {
		t.Fatalf("runtime Delete calls after the successful tick = %d, want 3", calls)
	}
	if e.rt.hasFiles(id) {
		t.Fatal("files retained after a successful Delete")
	}
	if running, _ := e.rt.Running(context.Background()); len(running) != 0 {
		t.Fatalf("VM handles retained after a successful Delete: %v", running)
	}
	if got := e.pendingCleanups(); got != 0 {
		t.Fatalf("pending clean-ups after success = %d, want 0", got)
	}
	e.tickAndWait()
	if calls := e.rt.deleteCallCount(); calls != 3 {
		t.Fatalf("runtime Delete calls after a completed clean-up = %d, want 3", calls)
	}
}

func TestBusyUntilAllFailedCreateCleanupCompletes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rt.createErr = errors.New("injected create failure")
	e.rt.deleteFails = 1
	for _, retainVM := range []bool{true, false} {
		cmd := e.createCmd(1, time.Hour, time.Hour)
		id := cmd.GetSandboxId()
		if retainVM {
			e.rt.retainFailedCreate(id)
		}
		entry, err := e.m.Create(t.Context(), cmd)
		if err == nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED {
			t.Fatalf("Create = (%v, %v), want a failed create", entry, err)
		}
		e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: entry.GetRevision()})
		if entry := e.m.StateEntry(id); entry != nil {
			t.Fatalf("terminal acknowledgement kept the record: %v", entry)
		}
	}
	if !e.m.Busy() {
		t.Fatal("idle with two acknowledged failed creates awaiting cleanup")
	}
	e.tickAndWait()
	if pending := e.pendingCleanups(); pending != 1 || !e.m.Busy() {
		t.Fatalf("after one Delete succeeded: pending = %d, busy = %t, want (1, true)", pending, e.m.Busy())
	}
	e.tickAndWait()
	if pending := e.pendingCleanups(); pending != 0 || e.m.Busy() {
		t.Fatalf("after the last Delete succeeded: pending = %d, busy = %t, want (0, false)", pending, e.m.Busy())
	}
	if calls := e.rt.deleteCallCount(); calls != 3 {
		t.Fatalf("runtime Delete calls = %d, want 3 including idempotent confirmation", calls)
	}
}

// failCreateSave lets the runtime fail after the initial CREATING save,
// while the store cannot commit the subsequent failed-create transition.
//
// It waits for each step by event, with no wall-clock limit. Both the wait for
// the runtime create and the wait for the failed create cover fsynced record
// and marker saves, and a Windows runner can stall such a save for longer than
// any fixed limit that a test could choose. A hang ends at the go test timeout
// with the goroutine dump, and a create that returns early fails at once.
func failCreateSave(t *testing.T, e *env, fault func(string) func()) (string, Record, func()) {
	t.Helper()
	cmd := e.createCmd(1, time.Hour, 2*time.Hour)
	id := cmd.GetSandboxId()
	e.rt.createErr = errors.New("injected create failure")
	e.rt.retainFailedCreate(id)
	started, release := make(chan struct{}), make(chan struct{})
	e.rt.createStarted, e.rt.block = started, release
	type result struct {
		entry *ownsandv1.SandboxStateEntry
		err   error
	}
	done := make(chan result, 1)
	go func() {
		entry, err := e.m.Create(t.Context(), cmd)
		done <- result{entry: entry, err: err}
	}()
	select {
	case <-started:
	case got := <-done:
		t.Fatalf("create returned before the runtime started: %v, %v", got.entry, got.err)
	}
	creating := persistedRecord(t, e.st, id)
	restore := fault(id)
	close(release)
	got := <-done
	requireInternal(t, got.err)
	if got.entry != nil {
		t.Fatalf("failed save returned an entry: %v", got.entry)
	}
	return id, creating, restore
}

func TestFailedCreateRetriesTerminalSaveBeforeCleanup(t *testing.T) {
	t.Parallel()
	for _, fault := range []string{"cleanup-marker", "revision", "record"} {
		t.Run(fault, func(t *testing.T) {
			e := newEnv(t)
			id, creating, restore := failCreateSave(t, e, func(id string) func() {
				switch fault {
				case "cleanup-marker":
					return blockCleanupMarkerSave(t, e.st, id)
				case "revision":
					return failRevisions(t, e.st)
				default:
					return breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
				}
			})

			for attempt := range 3 {
				if attempt > 0 {
					e.m.Tick(t.Context(), true)
					e.m.bg.Wait()
				}
				current := e.m.StateReport(1, nil).GetSandboxes()[0]
				if current.GetState() != creating.State || current.GetRevision().GetCounter() != creating.Revision {
					t.Fatalf("state report during storage fault = %v, want saved CREATING revision %d", current, creating.Revision)
				}
				if states := e.out.states(id); !slices.Equal(states, []ownsandv1.SandboxState{creating.State}) {
					t.Fatalf("published states during storage fault = %v, want only CREATING", states)
				}
				if fault != "record" && persistedRecord(t, e.st, id) != creating {
					t.Fatal("failed storage write changed the saved CREATING record")
				}
			}
			if calls := e.rt.deleteCallCount(); calls != 0 || e.pendingCleanups() != 1 {
				t.Fatalf("during storage fault: Delete calls = %d, pending = %d, want 0 and 1", calls, e.pendingCleanups())
			}

			restore()
			e.rt.deleteFails = 1
			e.tickAndWait()
			failed := persistedRecord(t, e.st, id)
			if failed.State != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || failed.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED || failed.Revision <= creating.Revision {
				t.Fatalf("saved record after recovery = %+v, want a new FAILED/CREATE_FAILED revision", failed)
			}
			update := e.out.entries[len(e.out.entries)-1]
			if !proto.Equal(update, failed.Entry(e.m.Epoch())) {
				t.Fatalf("published update = %v, want saved record %v", update, failed.Entry(e.m.Epoch()))
			}
			if calls := e.rt.deleteCallCount(); calls != 1 || !e.rt.hasFiles(id) {
				t.Fatalf("after first cleanup: Delete calls = %d, files present = %t, want 1 and true", calls, e.rt.hasFiles(id))
			}
			e.tickAndWait()
			e.tickAndWait()
			running, _ := e.rt.Running(t.Context())
			if calls := e.rt.deleteCallCount(); calls != 2 || len(running) != 0 || e.rt.hasFiles(id) || e.pendingCleanups() != 0 {
				t.Fatalf("after cleanup: Delete calls = %d, running = %v, files present = %t, pending = %d", calls, running, e.rt.hasFiles(id), e.pendingCleanups())
			}
		})
	}
}

// TestFailedCreateRetriesTerminalSaveAfterRuntimeStops checks a failed create
// whose RUNNING save failed: the DELETING save and the runtime Delete work, and
// only the terminal save fails. The saved DELETING record stays visible, and
// one Tick after the store recovers commits FAILED without a TTL deadline,
// without another runtime Delete or another exec-end notification.
func TestFailedCreateRetriesTerminalSaveAfterRuntimeStops(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.runningAttempts = 1
	cmd := e.createCmd(1, time.Hour, 2*time.Hour)
	id := cmd.GetSandboxId()
	var restoreRunning, restoreEnd func()
	// The RUNNING save is the first save after the runtime create, and it
	// is the only one that fails before the end starts.
	e.rt.onCreate = func(vmruntime.Spec) { restoreRunning = breakFile(t, e.st.Path(store.SandboxesDir, id+".json")) }
	e.m.onRunningCommitFailed = func(int, bool) { restoreRunning() }
	started, block := make(chan struct{}), make(chan struct{})
	e.rt.deleteStarted, e.rt.deleteBlock = started, block
	type result struct {
		entry *ownsandv1.SandboxStateEntry
		err   error
	}
	done := make(chan result, 1)
	go func() {
		entry, err := e.m.Create(t.Context(), cmd)
		done <- result{entry: entry, err: err}
	}()
	select {
	case <-started:
	case got := <-done:
		t.Fatalf("create returned before the runtime Delete: %v, %v", got.entry, got.err)
	}
	deleting := persistedRecord(t, e.st, id)
	if deleting.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETING || deleting.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("record before the runtime Delete = %+v, want DELETING with CREATE_FAILED", deleting)
	}
	// The terminal save is the first save after the runtime Delete.
	restoreEnd = breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
	close(block)
	got := <-done
	requireInternal(t, got.err)
	if got.entry != nil {
		t.Fatalf("failed terminal save returned an entry: %v", got.entry)
	}
	want := deleting.Entry(e.m.Epoch())
	if report := e.m.StateReport(1, nil); len(report.GetSandboxes()) != 1 || !proto.Equal(report.GetSandboxes()[0], want) {
		t.Fatalf("state report after the failed terminal save = %v, want only %v", report.GetSandboxes(), want)
	}
	if last := e.out.lastEntry(id); !proto.Equal(last, want) {
		t.Fatalf("update after the failed terminal save = %v, want %v", last, want)
	}

	// The deadlines are far away, so only the stopped runtime makes Tick
	// retry. While the store fails, the retry publishes nothing new.
	e.tickAndWait()
	if last := e.out.lastEntry(id); !proto.Equal(last, want) {
		t.Fatalf("update after a failed retry = %v, want %v", last, want)
	}
	restoreEnd()
	e.tickAndWait()
	failed := e.out.lastEntry(id)
	if failed.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED ||
		failed.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED ||
		failed.GetRevision().GetCounter() <= deleting.Revision {
		t.Fatalf("tick after recovery = %v, want a newer FAILED entry with CREATE_FAILED", failed)
	}
	if stored := persistedRecord(t, e.st, id); !proto.Equal(stored.Entry(e.m.Epoch()), failed) {
		t.Fatalf("persisted record = %+v, want entry %v", stored, failed)
	}
	if calls, ends := e.rt.deleteCallCount(), e.ex.endedCalls(id); calls != 1 || ends != 1 {
		t.Fatalf("runtime Delete calls = %d, exec-end notifications = %d, want 1 and 1", calls, ends)
	}
}

func TestFailedCreateRetryPreservesEndOwner(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		reason ownsandv1.SandboxEndReason
	}{
		{name: "caller", reason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER},
		{name: "TTL", reason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED},
		{name: "removal", reason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DEVICE_REMOVED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id, _, restore := failCreateSave(t, e, func(string) func() { return failRevisions(t, e.st) })
			restore()
			started, block := make(chan struct{}), make(chan struct{})
			e.rt.deleteStarted, e.rt.deleteBlock = started, block
			release := sync.OnceFunc(func() { close(block) })
			defer release()
			done := make(chan error, 1)
			switch tc.name {
			case "caller":
				go func() {
					_, err := e.m.Delete(t.Context(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
					done <- err
				}()
			case "TTL":
				e.clk.Advance(2 * time.Hour)
				e.m.Tick(t.Context(), false)
			case "removal":
				go func() { done <- e.m.RemoveAll(t.Context()) }()
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("end did not start runtime cleanup")
			}
			e.m.Tick(t.Context(), false)
			if calls := e.rt.deleteCallCount(); calls != 1 {
				t.Fatalf("overlapping Delete calls = %d, want 1", calls)
			}
			release()
			if tc.name != "TTL" {
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
				case <-ctx.Done():
					t.Fatal("end did not finish")
				}
			}
			e.tickAndWait()
			if slices.Contains(e.out.states(id), ownsandv1.SandboxState_SANDBOX_STATE_FAILED) {
				t.Fatal("failed-create retry replaced the end")
			}
			if tc.name == "removal" {
				if _, ok := e.m.State(id); ok {
					t.Fatal("device removal kept the sandbox")
				}
			} else if rec := persistedRecord(t, e.st, id); rec.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || rec.EndReason != tc.reason {
				t.Fatalf("saved end = %v/%v, want DELETED/%v", rec.State, rec.EndReason, tc.reason)
			}
			if e.ex.ended[id] != tc.reason || e.rt.deleteCallCount() != 1 {
				t.Fatalf("exec end reason = %v, Delete calls = %d, want %v and 1", e.ex.ended[id], e.rt.deleteCallCount(), tc.reason)
			}
		})
	}
}

func retainedFailedCreate(t *testing.T, e *env, ack bool) string {
	t.Helper()
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	e.rt.createErr = errors.New("injected create failure")
	e.rt.retainFailedCreate(id)

	entry, err := e.m.Create(t.Context(), cmd)
	if err == nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED {
		t.Fatalf("failed create: %v, %v", entry, err)
	}
	if ack {
		e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: entry.GetRevision()})
		if _, ok := e.m.State(id); ok {
			t.Fatal("terminal acknowledgement kept the record")
		}
	}
	if got := e.pendingCleanups(); got != 1 {
		t.Fatalf("pending cleanups = %d, want 1", got)
	}
	if err := os.Mkdir(e.st.Path(store.VMsDir, id), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.st.Path(store.ImagesDir, "keep-until-wipe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return id
}

func checkFailedCreateFiles(t *testing.T, e *env, id string, present bool) {
	t.Helper()
	for _, path := range []string{e.st.Path(store.VMsDir, id), e.st.Path(store.ImagesDir, "keep-until-wipe")} {
		_, err := os.Stat(path)
		if (present && err != nil) || (!present && !errors.Is(err, os.ErrNotExist)) {
			t.Errorf("stat %s: %v, want file presence %t", path, err, present)
		}
	}
}

func TestRemoveAllRetriesAcknowledgedFailedCreate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := retainedFailedCreate(t, e, true)
	e.rt.deleteFails = 1

	if err := e.removeAllAndWipe(t.Context()); err == nil {
		t.Fatal("RemoveAll succeeded despite the failed VM deletion")
	}
	if calls := e.rt.deleteCallCount(); calls != 1 {
		t.Errorf("Delete calls after failure = %d, want 1", calls)
	}
	running, _ := e.rt.Running(t.Context())
	if len(running) != 1 || running[0] != id || e.pendingCleanups() != 1 {
		t.Errorf("running VMs = %v, pending cleanups = %d, want retained VM and cleanup", running, e.pendingCleanups())
	}
	checkFailedCreateFiles(t, e, id, true)

	for range 2 {
		if err := e.removeAllAndWipe(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	e.tickAndWait()
	if calls := e.rt.deleteCallCount(); calls != 2 || e.pendingCleanups() != 0 {
		t.Errorf("Delete calls = %d, pending cleanups = %d, want 2 calls and no pending cleanups", calls, e.pendingCleanups())
	}
	if running, _ := e.rt.Running(t.Context()); len(running) != 0 {
		t.Errorf("VMs still running after removal: %v", running)
	}
	checkFailedCreateFiles(t, e, id, false)
}

func TestRemoveAllWaitsForFailedCreateCleanup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		acknowledged   bool
		removalOwns    bool
		cancelRemoval  bool
		deleteFailures int
	}{
		{name: "background-acknowledged", acknowledged: true},
		{name: "background-unacknowledged"},
		{name: "background-fails", acknowledged: true, deleteFailures: 1},
		{name: "background-cancel-wait", acknowledged: true, cancelRemoval: true},
		{name: "removal-cancel-wait", acknowledged: true, removalOwns: true, cancelRemoval: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				id := retainedFailedCreate(t, e, tc.acknowledged)
				started, block := make(chan struct{}), make(chan struct{})
				e.rt.deleteStarted, e.rt.deleteBlock = started, block
				e.rt.deleteFails = tc.deleteFailures
				release := sync.OnceFunc(func() { close(block) })
				defer release()

				if !tc.removalOwns {
					e.m.Tick(t.Context(), false)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				removed := make(chan error, 1)
				go func() { removed <- e.m.RemoveAll(ctx) }()
				synctest.Wait()
				select {
				case <-started:
				default:
					t.Fatal("runtime deletion did not start")
				}
				e.m.Tick(t.Context(), false)
				synctest.Wait()

				select {
				case err := <-removed:
					t.Fatalf("removal did not wait for the blocked deletion: %v", err)
				default:
				}
				if calls := e.rt.deleteCallCount(); calls != 1 {
					t.Errorf("Delete calls while cleanup is blocked = %d, want 1", calls)
				}
				checkFailedCreateFiles(t, e, id, true)

				if tc.cancelRemoval {
					cancel()
					synctest.Wait()
					select {
					case err := <-removed:
						if !errors.Is(err, context.Canceled) {
							t.Errorf("removal error = %v, want canceled", err)
						}
					default:
						t.Fatal("removal did not return when its context ended")
					}
					checkFailedCreateFiles(t, e, id, true)
					if e.pendingCleanups() != 1 {
						t.Error("canceled removal dropped pending cleanup")
					}
				}
				release()
				if !tc.cancelRemoval {
					if err := <-removed; (err != nil) != (tc.deleteFailures != 0) {
						t.Fatalf("removal returned %v, injected failures = %d", err, tc.deleteFailures)
					}
				}
				e.m.bg.Wait()

				if tc.deleteFailures != 0 {
					checkFailedCreateFiles(t, e, id, true)
					if e.pendingCleanups() != 1 {
						t.Error("failed background Delete dropped pending cleanup")
					}
				}
				if err := e.removeAllAndWipe(t.Context()); err != nil {
					t.Fatal(err)
				}
				if calls := e.rt.deleteCallCount(); calls != 1+tc.deleteFailures {
					t.Errorf("Delete calls after cleanup = %d, want %d", calls, 1+tc.deleteFailures)
				}
				checkFailedCreateFiles(t, e, id, false)
			})
		})
	}
}

// TestSuccessfulCreateSchedulesNoCleanup checks that a successful create adds
// no clean-up and that Tick makes no runtime Delete for a running sandbox.
func TestSuccessfulCreateSchedulesNoCleanup(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(time.Hour, time.Hour).GetSandboxId()
	if got := e.pendingCleanups(); got != 0 {
		t.Fatalf("pending clean-ups after a successful create = %d, want 0", got)
	}
	e.tickAndWait()
	if calls := e.rt.deleteCallCount(); calls != 0 {
		t.Fatalf("Tick called the runtime Delete %d times for sandbox %s, want 0", calls, id)
	}
}

// TestFailedCreateCleanupWaitsForLiveRecord checks that the retry leaves the
// sandbox alone while a live record with the same ID exists: that record owns
// the VM and its own end calls the runtime Delete.
func TestFailedCreateCleanupWaitsForLiveRecord(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(time.Hour, time.Hour).GetSandboxId()
	e.m.mu.Lock()
	e.m.cleanupPending[id] = cleanupFromInventory
	e.m.mu.Unlock()
	e.tickAndWait()
	if calls := e.rt.deleteCallCount(); calls != 0 {
		t.Fatalf("clean-up retry stopped the live sandbox: %d runtime Delete calls", calls)
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("sandbox state %v, want RUNNING", s)
	}
}

// TestFailedCreateCleanupStopsAfterClose checks that no retry starts after
// Close.
func TestFailedCreateCleanupStopsAfterClose(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	e.rt.createErr = errors.New("injected create failure")
	e.rt.deleteFails = 1
	e.rt.retainFailedCreate(cmd.GetSandboxId())
	if _, err := e.m.Create(context.Background(), cmd); err == nil {
		t.Fatal("create succeeded although the runtime failed")
	}
	e.m.Close()
	e.tickAndWait()
	if calls := e.rt.deleteCallCount(); calls != 0 {
		t.Fatalf("Tick retried the clean-up after Close: %d runtime Delete calls", calls)
	}
}
