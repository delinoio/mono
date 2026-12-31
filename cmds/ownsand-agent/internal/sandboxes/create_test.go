// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestCreateFirstRecordFailureRollsBack(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	blockRecord(t, e.st, id)
	_, err := e.m.Create(context.Background(), cmd)
	requireInternal(t, err)
	if e.rt.startCount() != 0 {
		t.Fatal("a VM started although the record was not saved")
	}
	if _, ok := e.m.State(id); ok {
		t.Fatal("unrecorded sandbox is still known")
	}
	if len(e.m.Entries()) != 0 || len(e.m.StateReport(1, nil).GetSandboxes()) != 0 || e.m.Busy() {
		t.Fatal("unrecorded sandbox is still reported or busy")
	}
	// The rolled-back sandbox does not count against the limits: three more
	// one-vCPU sandboxes and the retry below fill the four-vCPU device.
	for range 3 {
		if _, err := e.m.Create(context.Background(), e.createCmd(1, time.Hour, time.Hour)); err != nil {
			t.Fatalf("create after rollback: %v", err)
		}
	}
	// A retry of the same command after the store recovers creates one VM.
	unblockRecord(t, e.st, id)
	entry, err := e.m.Create(context.Background(), cmd)
	if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("retry %v %v", entry, err)
	}
	if e.rt.startCount() != 4 {
		t.Fatalf("starts %d, want 4", e.rt.startCount())
	}
}

func TestCreateRunningRecordFailureStillWatchesVM(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.runningBackoff = time.Millisecond
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	// The first save works; the running save fails.
	e.rt.onCreate = func(vmruntime.Spec) { blockRecord(t, e.st, id) }
	_, err := e.m.Create(context.Background(), cmd)
	requireInternal(t, err)
	if e.rt.startCount() != 1 {
		t.Fatalf("starts %d, want 1", e.rt.startCount())
	}
	if _, ok := e.m.State(id); !ok {
		t.Fatal("sandbox with a running VM is not tracked")
	}
	// Once the store works again, the VM exit ends the record.
	unblockRecord(t, e.st, id)
	e.stopVM(id)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	if endReason(e.m, id) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatal("lost VM reason")
	}
}

// TestCreateRecoversFromOneRevisionFailure checks that one failed revision
// write after the VM started does not fail the create: the next attempt
// publishes RUNNING, with the one VM that already runs.
func TestCreateRecoversFromOneRevisionFailure(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.runningBackoff = time.Millisecond
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	var restore func()
	e.rt.onCreate = func(vmruntime.Spec) { restore = failRevisions(t, e.st) }
	attempts := 0
	e.m.onRunningCommitFailed = func(attempt int, willRetry bool) {
		attempts++
		if !willRetry {
			t.Error("the first failure did not schedule a retry")
		}
		if state, _ := e.m.State(id); state != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
			t.Errorf("a revision failure changed the record to %v", state)
		}
		restore()
	}
	entry, err := e.m.Create(context.Background(), cmd)
	if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("create %v %v", entry, err)
	}
	if attempts != 1 || e.rt.startCount() != 1 {
		t.Fatalf("failed attempts %d, VM starts %d, want 1 and 1", attempts, e.rt.startCount())
	}
	if got := persistedState(t, e.st, id); got != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("saved record state %v, want RUNNING", got)
	}
	requireStates(t, e.out.states(id), []ownsandv1.SandboxState{ownsandv1.SandboxState_SANDBOX_STATE_CREATING, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING})
	if ids, _ := e.rt.Running(context.Background()); len(ids) != 1 {
		t.Fatalf("running VMs %v, want one", ids)
	}
}

func TestCreateRejectsVMExitBeforeRunningRecordRetry(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.runningBackoff = time.Millisecond
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	var restore func()
	e.rt.onCreate = func(vmruntime.Spec) { restore = failRevisions(t, e.st) }
	attempts := 0
	e.m.onRunningCommitFailed = func(attempt int, willRetry bool) {
		attempts++
		if attempt != 1 || !willRetry {
			t.Fatalf("attempt %d willRetry %v, want the first failure with a retry", attempt, willRetry)
		}
		e.stopVM(id)
		restore()
	}

	entry, err := e.m.Create(t.Context(), cmd)
	requireInternal(t, err)
	rec := persistedRecord(t, e.st, id)
	if rec.State != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || rec.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("saved state = %v, reason = %v, want FAILED / CREATE_FAILED", rec.State, rec.EndReason)
	}
	if !proto.Equal(rec.Entry(e.m.Epoch()), entry) {
		t.Fatalf("saved entry = %v, want create result %v", rec.Entry(e.m.Epoch()), entry)
	}
	if attempts != 1 || e.rt.startCount() != 1 {
		t.Fatalf("failed attempts %d, VM starts %d, want 1 and 1", attempts, e.rt.startCount())
	}
	if e.rt.hasFiles(id) {
		t.Fatal("VM files remain after failed-create cleanup")
	}
	requireStates(t, e.out.states(id), []ownsandv1.SandboxState{
		ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
		ownsandv1.SandboxState_SANDBOX_STATE_DELETING,
		ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
	})
}

// TestCreateFailsWhenVMExitsDuringRunningSave closes the VM exit signal while
// a successful RUNNING save completes. The exit watcher waits for the create
// command lock, so only the create can account for the exit. It must report a
// failure, never queue RUNNING, and run the create-failure lifecycle with
// consistent record revisions.
func TestCreateFailsWhenVMExitsDuringRunningSave(t *testing.T) {
	t.Parallel()
	const (
		creating = ownsandv1.SandboxState_SANDBOX_STATE_CREATING
		deleting = ownsandv1.SandboxState_SANDBOX_STATE_DELETING
		failed   = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
	)
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	var savedRevision uint64
	e.m.afterRunningSave = func() {
		e.m.afterRunningSave = nil
		// The hook runs under m.mu right after the RUNNING save succeeded.
		savedRevision = persistedRecord(t, e.st, id).Revision
		e.stopVM(id)
	}

	entry, err := e.m.Create(t.Context(), cmd)
	requireInternal(t, err)
	if savedRevision == 0 {
		t.Fatal("the running save hook did not run")
	}
	rec := persistedRecord(t, e.st, id)
	if rec.State != failed || rec.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("saved state = %v, reason = %v, want FAILED / CREATE_FAILED", rec.State, rec.EndReason)
	}
	if !proto.Equal(rec.Entry(e.m.Epoch()), entry) {
		t.Fatalf("saved entry = %v, want create result %v", rec.Entry(e.m.Epoch()), entry)
	}
	if got := entry.GetRevision().GetCounter(); got <= savedRevision {
		t.Fatalf("failed revision %d, want above the unpublished RUNNING revision %d", got, savedRevision)
	}
	if e.rt.hasFiles(id) {
		t.Fatal("VM files remain after failed-create cleanup")
	}
	if ids, _ := e.rt.Running(t.Context()); len(ids) != 0 {
		t.Fatalf("running VMs %v, want none", ids)
	}
	requireStates(t, e.out.states(id), []ownsandv1.SandboxState{creating, deleting, failed})
}

// TestCreateRestoresPublishedRecordWhenExitedVMEndFails fails the first end
// commit after a VM exit during the RUNNING save. The unpublished RUNNING
// record must not stay on disk: the durable record must equal the published
// CREATING record, and a later Tick must still end the sandbox.
func TestCreateRestoresPublishedRecordWhenExitedVMEndFails(t *testing.T) {
	t.Parallel()
	const creating = ownsandv1.SandboxState_SANDBOX_STATE_CREATING
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	var restore func()
	var savedRevision uint64
	e.m.afterRunningSave = func() {
		e.m.afterRunningSave = nil
		savedRevision = persistedRecord(t, e.st, id).Revision
		e.stopVM(id)
		// The next revision write, the first end commit, fails.
		restore = failRevisions(t, e.st)
	}

	entry, err := e.m.Create(t.Context(), cmd)
	requireInternal(t, err)
	if entry != nil || restore == nil {
		t.Fatalf("create entry = %v (hook ran %v), want none after a failed end", entry, restore != nil)
	}
	published := e.out.states(id)
	requireStates(t, published, []ownsandv1.SandboxState{creating})
	rec := persistedRecord(t, e.st, id)
	if rec.State != creating || rec.Revision >= savedRevision {
		t.Fatalf("saved record = state %v revision %d, want the published CREATING record below revision %d", rec.State, rec.Revision, savedRevision)
	}

	restore()
	// The clock does not advance, so no TTL can end the sandbox.
	e.tickAndWait()
	if got := persistedState(t, e.st, id); got != ownsandv1.SandboxState_SANDBOX_STATE_FAILED {
		t.Fatalf("saved state after retry = %v, want FAILED", got)
	}
	if e.rt.hasFiles(id) {
		t.Fatal("VM files remain after the retried end")
	}
}

// TestCreatePublishesRunningWhenVMLivesDuringRunningSave keeps the normal
// path: a live VM publishes the saved revision.
func TestCreatePublishesRunningWhenVMLivesDuringRunningSave(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	ran := false
	e.m.afterRunningSave = func() { e.m.afterRunningSave = nil; ran = true }

	entry, err := e.m.Create(t.Context(), cmd)
	if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || !ran {
		t.Fatalf("create = %v, %v (hook ran %v), want RUNNING", entry, err, ran)
	}
	rec := persistedRecord(t, e.st, id)
	if rec.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || rec.Revision != entry.GetRevision().GetCounter() {
		t.Fatalf("saved record = %v, want RUNNING at the reply revision of %v", rec, entry)
	}
	requireStates(t, e.out.states(id), []ownsandv1.SandboxState{ownsandv1.SandboxState_SANDBOX_STATE_CREATING, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING})
}

// cancellationWakeUpBound bounds how long a fixture waits for a cancelled
// context to wake a retry wait. It is far below the package timeout and far
// above the time a working wake-up needs.
const cancellationWakeUpBound = 30 * time.Second

func TestCreateStopsRetryingRunningRecordAfterCancellation(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.runningBackoff = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	var restore func()
	e.rt.onCreate = func(vmruntime.Spec) { restore = failRevisions(t, e.st) }
	failures := 0
	e.m.onRunningCommitFailed = func(attempt int, willRetry bool) {
		failures++
		if attempt != 1 || !willRetry {
			t.Errorf("attempt %d willRetry = %t, want 1 and true", attempt, willRetry)
		}
		restore()
		cancel()
	}

	// The retry wait is one hour long, so a wait that ignores the cancelled
	// context would block Create until the package timeout. Run Create in a
	// goroutine and bound the wait so a missing wake-up fails this fixture
	// with a focused message instead.
	type createResult struct {
		entry *ownsandv1.SandboxStateEntry
		err   error
	}
	created := make(chan createResult, 1)
	go func() {
		entry, err := e.m.Create(ctx, cmd)
		created <- createResult{entry, err}
	}()
	var entry *ownsandv1.SandboxStateEntry
	select {
	case res := <-created:
		entry = res.entry
		requireInternal(t, res.err)
	case <-time.After(cancellationWakeUpBound):
		t.Fatalf("Create did not return within %s of cancelling the context: the running-record retry wait ignored the cancellation", cancellationWakeUpBound)
	}
	rec := persistedRecord(t, e.st, id)
	if rec.State != ownsandv1.SandboxState_SANDBOX_STATE_FAILED ||
		rec.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED ||
		!proto.Equal(rec.Entry(e.m.Epoch()), entry) {
		t.Fatalf("saved record = %v / %v, result = %v, want a matching FAILED / CREATE_FAILED entry", rec.State, rec.EndReason, entry)
	}
	requireStates(t, e.out.states(id), []ownsandv1.SandboxState{
		ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
		ownsandv1.SandboxState_SANDBOX_STATE_DELETING,
		ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
	})
	if failures != 1 || e.rt.startCount() != 1 || e.rt.deleteCalls != 1 {
		t.Fatalf("failed attempts %d, VM starts %d, deletes %d, want 1 each", failures, e.rt.startCount(), e.rt.deleteCalls)
	}
	if ids, err := e.rt.Running(context.Background()); err != nil || len(ids) != 0 || e.rt.hasFiles(id) {
		t.Fatalf("running VMs %v, error %v, files remain %t", ids, err, e.rt.hasFiles(id))
	}
}

func TestRemovalOwnsTeardownAfterRunningRecordSaveFails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		attempts int
	}{
		{name: "wake a waiting retry", attempts: DefaultRunningAttempts},
		{name: "refuse fallback teardown", attempts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				e.m.runningAttempts = tc.attempts
				e.m.runningBackoff = time.Hour
				e.rt.block = make(chan struct{})
				e.rt.createStarted = make(chan struct{})
				e.rt.deleteFails = 1
				failed := make(chan bool, tc.attempts)
				resumeFailure := make(chan struct{})
				resume := sync.OnceFunc(func() { close(resumeFailure) })
				e.m.onRunningCommitFailed = func(_ int, willRetry bool) {
					failed <- willRetry
					<-resumeFailure
				}

				ctx, cancel := context.WithCancel(t.Context())
				var workers sync.WaitGroup
				defer func() {
					cancel()
					resume()
					workers.Wait()
				}()
				cmd := e.createCmd(1, time.Hour, time.Hour)
				id := cmd.GetSandboxId()
				type result struct {
					entry *ownsandv1.SandboxStateEntry
					err   error
				}
				created := make(chan result, 1)
				workers.Go(func() {
					entry, err := e.m.Create(ctx, cmd)
					created <- result{entry, err}
				})
				<-e.rt.createStarted
				path := e.st.Path(store.SandboxesDir, id+".json")
				original, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				blockRecord(t, e.st, id)
				close(e.rt.block)
				if willRetry := <-failed; willRetry != (tc.attempts > 1) {
					t.Fatalf("willRetry = %v with %d attempts", willRetry, tc.attempts)
				}
				if tc.attempts > 1 {
					resume()
					synctest.Wait() // Create is now in the retry wait.
				}

				// Hold removal after closing admission so the create must
				// leave teardown to removal even before removal cancels
				// runtime starts or acquires the sandbox command lock.
				finishImport, err := e.m.BeginSnapshotImport()
				if err != nil {
					t.Fatal(err)
				}
				defer finishImport()
				removed := make(chan error, 1)
				workers.Go(func() { removed <- e.removeAllAndWipe(ctx) })
				synctest.Wait()
				unblockRecord(t, e.st, id)
				if err := os.WriteFile(path, original, 0o600); err != nil {
					t.Fatal(err)
				}
				resume()
				synctest.Wait()
				select {
				case res := <-created:
					var ce *CommandError
					if !errors.As(res.err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED ||
						res.entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
						t.Fatalf("create returned %v, %v, want CREATING and ABORTED", res.entry, res.err)
					}
				default:
					t.Fatal("create did not return when removal started")
				}
				if tc.attempts == 1 {
					// An unexpected VM exit during removal must leave
					// runtime cleanup with removal too.
					e.stopVM(id)
					synctest.Wait()
				}
				if calls := e.rt.deleteCallCount(); calls != 0 {
					t.Fatalf("runtime Delete calls before removal drained imports = %d, want 0", calls)
				}
				if state := persistedState(t, e.st, id); state != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
					t.Fatalf("persisted state = %v, want CREATING", state)
				}

				finishImport()
				if err := <-removed; err == nil {
					t.Fatal("removal succeeded despite the delete failure")
				}
				if err := e.removeAllAndWipe(ctx); err != nil {
					t.Fatalf("removal retry failed: %v", err)
				}
				if calls := e.rt.deleteCallCount(); calls != 2 {
					t.Fatalf("runtime Delete calls = %d, want 2", calls)
				}
				if entries := e.m.Entries(); len(entries) != 0 || e.rt.hasFiles(id) {
					t.Errorf("sandbox kept after removal: %v", entries)
				}
				requireStates(t, e.out.states(id), []ownsandv1.SandboxState{ownsandv1.SandboxState_SANDBOX_STATE_CREATING})
			})
		})
	}
}

func TestCreateRecoversFromOneRecordSaveFailure(t *testing.T) {
	t.Parallel()
	t.Run("unacknowledged", func(t *testing.T) {
		testCreateRunningRecordSaveFailures(t, 1, false)
	})
	t.Run("acknowledged", func(t *testing.T) {
		testCreateRunningRecordSaveFailures(t, 1, true)
	})
}

func TestCreateStopsVMWhenRunningRecordCannotBePublishedAfterSaveFailures(t *testing.T) {
	t.Parallel()
	testCreateRunningRecordSaveFailures(t, DefaultRunningAttempts, false)
}

func testCreateRunningRecordSaveFailures(t *testing.T, failures int, acked bool) {
	t.Helper()
	e := newEnv(t)
	e.m.runningBackoff = time.Millisecond
	ctx := context.Background()
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	var creating *ownsandv1.SandboxStateEntry
	e.rt.onCreate = func(vmruntime.Spec) {
		rec := persistedRecord(t, e.st, id)
		creating = rec.Entry(e.m.Epoch())
		if acked {
			e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: creating.GetRevision()})
		}
		blockRecord(t, e.st, id)
	}
	attempts := 0
	e.m.onRunningCommitFailed = func(attempt int, willRetry bool) {
		attempts++
		if attempt != attempts || willRetry != (attempt < DefaultRunningAttempts) {
			t.Errorf("attempt %d willRetry %v after %d failures", attempt, willRetry, attempts)
		}
		if state, _ := e.m.State(id); state != creating.GetState() {
			t.Errorf("state = %v, want CREATING", state)
		}
		report := e.m.StateReport(uint64(attempt), nil).GetSandboxes()
		if len(report) != 1 || !proto.Equal(report[0], creating) {
			t.Errorf("report = %v, want the original CREATING entry %v", report, creating)
		}
		e.m.mu.Lock()
		gotAcked := e.m.sandboxes[id].rec.Acked
		e.m.mu.Unlock()
		if gotAcked != acked {
			t.Errorf("Acked = %t, want %t", gotAcked, acked)
		}
		wantUpdates := 1
		if !acked {
			wantUpdates += attempts - 1
		}
		if got := len(e.out.entries); got != wantUpdates {
			t.Errorf("updates before resend = %d, want %d", got, wantUpdates)
		}
		e.m.Tick(ctx, true)
		if !acked {
			wantUpdates++
		}
		if got := len(e.out.entries); got != wantUpdates {
			t.Errorf("updates after resend = %d, want %d", got, wantUpdates)
		}
		for _, update := range e.out.entries {
			if !proto.Equal(update, creating) {
				t.Errorf("update = %v, want the original CREATING entry %v", update, creating)
			}
		}
		called := false
		if e.m.WithRunning(id, func() { called = true }) || called {
			t.Error("WithRunning admitted a sandbox whose RUNNING save failed")
		}
		if attempt == failures {
			unblockRecord(t, e.st, id)
		}
	}
	entry, err := e.m.Create(ctx, cmd)
	if attempts != failures || e.rt.startCount() != 1 {
		t.Fatalf("failed attempts %d, VM starts %d, want %d and 1", attempts, e.rt.startCount(), failures)
	}
	rec := persistedRecord(t, e.st, id)
	if !proto.Equal(rec.Entry(e.m.Epoch()), entry) {
		t.Fatalf("saved entry = %v, want create result %v", rec.Entry(e.m.Epoch()), entry)
	}
	if failures == DefaultRunningAttempts {
		requireInternal(t, err)
		if rec.State != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || rec.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
			t.Fatalf("saved record state = %v, reason = %v, want FAILED / CREATE_FAILED", rec.State, rec.EndReason)
		}
		if ids, _ := e.rt.Running(ctx); len(ids) != 0 || e.rt.hasFiles(id) {
			t.Fatalf("VM %v or its files remain", ids)
		}
		requireStates(t, e.out.states(id), []ownsandv1.SandboxState{
			ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
			ownsandv1.SandboxState_SANDBOX_STATE_DELETING,
			ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
		})
		return
	}
	if err != nil || rec.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || rec.Revision <= creating.GetRevision().GetCounter() || rec.Acked {
		t.Fatalf("create result = %v, saved Acked = %t, error = %v, want an unacknowledged RUNNING entry with a new revision", entry, rec.Acked, err)
	}
	if last := e.out.entries[len(e.out.entries)-1]; !proto.Equal(last, entry) {
		t.Fatalf("last update = %v, want saved RUNNING entry %v", last, entry)
	}
	called := false
	if !e.m.WithRunning(id, func() { called = true }) || !called {
		t.Fatal("WithRunning refused the sandbox after its RUNNING save succeeded")
	}
}

// TestCreateStopsVMWhenRunningRecordCannotBePublished checks that a create
// whose RUNNING record fails every attempt does not report success with a VM
// that nobody tracks: it ends the sandbox as CREATE_FAILED and stops the VM.
func TestCreateStopsVMWhenRunningRecordCannotBePublished(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.runningBackoff = time.Millisecond
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	var restore func()
	e.rt.onCreate = func(vmruntime.Spec) { restore = failRevisions(t, e.st) }
	attempts := 0
	e.m.onRunningCommitFailed = func(attempt int, willRetry bool) {
		attempts++
		if attempt != attempts || willRetry != (attempt < DefaultRunningAttempts) {
			t.Errorf("attempt %d willRetry %v after %d failures", attempt, willRetry, attempts)
		}
		if !willRetry {
			// The store works again for the teardown.
			restore()
		}
	}
	entry, err := e.m.Create(context.Background(), cmd)
	requireInternal(t, err)
	if attempts != DefaultRunningAttempts {
		t.Fatalf("failed attempts %d, want %d", attempts, DefaultRunningAttempts)
	}
	if entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || entry.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("entry %v", entry)
	}
	if ids, _ := e.rt.Running(context.Background()); len(ids) != 0 || e.rt.hasFiles(id) {
		t.Fatalf("VM %v or its files remain", ids)
	}
	if got := persistedState(t, e.st, id); got != ownsandv1.SandboxState_SANDBOX_STATE_FAILED {
		t.Fatalf("saved record state %v, want FAILED", got)
	}
	if e.ex.ended[id] != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatal("execs not ended with the sandbox")
	}
	for _, state := range e.out.states(id) {
		if state == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
			t.Fatal("RUNNING reported for a sandbox that did not publish it")
		}
	}
	if e.rt.startCount() != 1 {
		t.Fatalf("VM starts %d, want 1", e.rt.startCount())
	}
}
