// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestCreateDeleteLifecycle(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	entry := e.create(time.Hour, 2*time.Hour)
	id := entry.GetSandboxId()
	if entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || entry.GetIdleDeadline() == nil || entry.GetRevision().GetEpoch() != e.m.Epoch() {
		t.Fatalf("entry %v", entry)
	}
	// A repeated create returns the current state.
	again, err := e.m.Create(context.Background(), &ownsandv1.CreateSandboxCommand{SandboxId: id, Source: entry2src(), Resources: &ownsandv1.Resources{VcpuCount: 1, MemoryMib: 1, DiskGib: 1}, NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE, GuestOs: ownsandv1.GuestOs_GUEST_OS_LINUX, IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(time.Hour), MaxDeadline: timestamppb.Now(), Limits: limits})
	if err != nil || again.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("repeated create %v %v", again, err)
	}
	del, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
	if err != nil || del.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || del.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("delete %v %v", del, err)
	}
	if stored := persistedRecord(t, e.st, id); !proto.Equal(stored.Entry(e.m.Epoch()), del) {
		t.Fatalf("persisted record = %+v, want entry %v", stored, del)
	}
	want := []ownsandv1.SandboxState{
		ownsandv1.SandboxState_SANDBOX_STATE_CREATING, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
		ownsandv1.SandboxState_SANDBOX_STATE_DELETING, ownsandv1.SandboxState_SANDBOX_STATE_DELETED,
	}
	requireStates(t, e.out.states(id), want)
	if e.ex.ended[id] != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatal("execs not ended with the sandbox")
	}
	if ids, _ := e.rt.Running(context.Background()); len(ids) != 0 {
		t.Fatal("VM still runs")
	}
	// Delete is idempotent.
	if again, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id}); err != nil || again.GetRevision().GetCounter() != del.GetRevision().GetCounter() {
		t.Fatalf("repeated delete %v %v", again, err)
	}
	// Revisions increase.
	var last uint64
	for _, en := range e.out.entries {
		if en.GetRevision().GetCounter() <= last {
			t.Fatal("revision did not increase")
		}
		last = en.GetRevision().GetCounter()
	}
}

func TestDeleteKeepsSavedRevisionIfRecordSaveFailsBeforeStop(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	running := e.create(time.Hour, 2*time.Hour)
	id := running.GetSandboxId()
	cmd := &ownsandv1.DeleteSandboxCommand{SandboxId: id}
	restore := breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
	n := e.out.count()

	entry, err := e.m.Delete(ctx, cmd)
	if entry != nil || err == nil || !strings.Contains(err.Error(), "sandboxes: save record:") {
		t.Fatalf("delete = %v, %v, want a record save error without an entry", entry, err)
	}
	agent, err := e.st.LoadAgent()
	if err != nil || agent.RevisionCounter <= running.GetRevision().GetCounter() {
		t.Fatalf("agent state = %v, %v, want a persisted counter beyond the running revision", agent, err)
	}
	e.rt.mu.Lock()
	deleteCalls := e.rt.deleteCalls
	e.rt.mu.Unlock()
	if ids, err := e.rt.Running(ctx); err != nil || !slices.Equal(ids, []string{id}) || deleteCalls != 0 {
		t.Fatalf("running VMs = %v, %v, runtime delete calls = %d, want the VM and no delete calls", ids, err, deleteCalls)
	}
	if got := e.out.count(); got != n {
		t.Fatalf("updates after failed delete = %d, want %d", got, n)
	}
	if got := e.m.StateEntry(id); !proto.Equal(got, running) {
		t.Fatalf("state after failed delete = %v, want %v", got, running)
	}
	if report := e.m.StateReport(1, nil); len(report.GetSandboxes()) != 1 || !proto.Equal(report.GetSandboxes()[0], running) {
		t.Fatalf("report after failed delete = %v, want only %v", report.GetSandboxes(), running)
	}
	e.m.Tick(ctx, true)
	if got := e.out.lastEntry(id); e.out.count() != n+1 || !proto.Equal(got, running) {
		t.Fatalf("resend after failed delete = %v, want one resend of %v", got, running)
	}

	restore()
	if saved := persistedRecord(t, e.st, id); !proto.Equal(saved.Entry(e.m.Epoch()), running) {
		t.Fatalf("persisted record after failed delete = %+v, want entry %v", saved, running)
	}
	entry, err = e.m.Delete(ctx, cmd)
	if err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED ||
		entry.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER ||
		entry.GetRevision().GetCounter() <= agent.RevisionCounter {
		t.Fatalf("delete after recovery = %v, %v, want a newer DELETED entry with caller reason", entry, err)
	}
	if saved := persistedRecord(t, e.st, id); !proto.Equal(saved.Entry(e.m.Epoch()), entry) {
		t.Fatalf("persisted record after retry = %+v, want entry %v", saved, entry)
	}
	requireStates(t, e.out.states(id), []ownsandv1.SandboxState{
		ownsandv1.SandboxState_SANDBOX_STATE_CREATING, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
		ownsandv1.SandboxState_SANDBOX_STATE_DELETING, ownsandv1.SandboxState_SANDBOX_STATE_DELETED,
	})
}

func TestDeleteRetriesTerminalRecordSaveAfterRuntimeStops(t *testing.T) {
	t.Parallel()
	const timeout = 5 * time.Second
	ctx := context.Background()
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	cmd := &ownsandv1.DeleteSandboxCommand{SandboxId: id}
	started, block := make(chan struct{}), make(chan struct{})
	e.rt.mu.Lock()
	e.rt.deleteStarted, e.rt.deleteBlock = started, block
	e.rt.mu.Unlock()
	release := sync.OnceFunc(func() { close(block) })
	var entry *ownsandv1.SandboxStateEntry
	var deleteErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		entry, deleteErr = e.m.Delete(ctx, cmd)
	}()
	t.Cleanup(func() {
		release()
		select {
		case <-done:
		case <-time.After(timeout):
			t.Error("delete did not finish during cleanup")
		}
	})
	select {
	case <-started:
	case <-done:
		t.Fatalf("delete finished before runtime cleanup: %v, %v", entry, deleteErr)
	case <-time.After(timeout):
		t.Fatal("timed out waiting for runtime cleanup")
	}
	deleting := persistedRecord(t, e.st, id)
	if deleting.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETING || deleting.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("record before runtime cleanup = %+v, want DELETING with caller reason", deleting)
	}
	restore := breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
	release()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatal("timed out waiting for delete")
	}
	// A second runtime Delete would now return normally and count as a call.
	e.rt.mu.Lock()
	e.rt.deleteBlock = nil
	e.rt.mu.Unlock()

	checkFailedDelete := func(seq uint64, entry *ownsandv1.SandboxStateEntry, err error) {
		t.Helper()
		if entry != nil || err == nil || !strings.Contains(err.Error(), "sandboxes: save record:") {
			t.Fatalf("delete %d = %v, %v, want a record save error without an entry", seq, entry, err)
		}
		want := deleting.Entry(e.m.Epoch())
		if report := e.m.StateReport(seq, nil); len(report.GetSandboxes()) != 1 || !proto.Equal(report.GetSandboxes()[0], want) {
			t.Fatalf("state report after delete %d = %v, want only %v", seq, report.GetSandboxes(), want)
		}
		if got := e.out.lastEntry(id); !proto.Equal(got, want) {
			t.Fatalf("update after delete %d = %v, want %v", seq, got, want)
		}
		n := e.out.count()
		e.m.Tick(ctx, true)
		if got := e.out.lastEntry(id); e.out.count() != n+1 || !proto.Equal(got, want) {
			t.Fatalf("resend after delete %d = %v, want one resend of %v", seq, got, want)
		}
		// The stopped runtime makes Tick retry the failing save; wait for it.
		e.m.bg.Wait()
		if got := e.out.lastEntry(id); e.out.count() != n+1 || !proto.Equal(got, want) {
			t.Fatalf("failed save retry after delete %d published %v, want only %v", seq, got, want)
		}
	}
	checkFailedDelete(1, entry, deleteErr)
	// Once the runtime stopped, even a delete with a different reason must
	// complete the outcome already recorded in DELETING.
	cmd.EndReason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
	entry, deleteErr = e.m.Delete(ctx, cmd)
	checkFailedDelete(2, entry, deleteErr)
	restore()
	if stored := persistedRecord(t, e.st, id); stored.EndReason != deleting.EndReason || !proto.Equal(stored.Entry(e.m.Epoch()), deleting.Entry(e.m.Epoch())) {
		t.Fatalf("record after failed saves = %+v, want %+v", stored, deleting)
	}

	// Both TTLs are far away, so only the stopped runtime makes Tick retry the
	// terminal record save without another Delete.
	e.m.Tick(ctx, false)
	e.m.bg.Wait()
	entry = e.out.lastEntry(id)
	if entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || entry.GetEndReason() != deleting.EndReason ||
		entry.GetRevision().GetCounter() <= deleting.Revision {
		t.Fatalf("tick after recovery = %v, want a newer DELETED entry with %v", entry, deleting.EndReason)
	}
	if stored := persistedRecord(t, e.st, id); !proto.Equal(stored.Entry(e.m.Epoch()), entry) {
		t.Fatalf("persisted record = %+v, want entry %v", stored, entry)
	}
	if update := e.out.lastEntry(id); !proto.Equal(update, entry) {
		t.Fatalf("terminal update = %v, want %v", update, entry)
	}
	if again, err := e.m.Delete(ctx, cmd); err != nil || !proto.Equal(again, entry) {
		t.Fatalf("idempotent delete = %v, %v, want %v", again, err, entry)
	}
	e.rt.mu.Lock()
	calls := e.rt.deleteCalls
	e.rt.mu.Unlock()
	if ended := e.ex.endedCalls(id); calls != 1 || ended != 1 {
		t.Fatalf("runtime delete calls = %d, exec end notifications = %d, want one each", calls, ended)
	}
}

func TestDeleteBeforeCreateRejectsCreate(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	del, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: cmd.GetSandboxId()})
	if err != nil || del.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("delete %v %v", del, err)
	}
	if _, err := e.m.Create(context.Background(), cmd); err == nil {
		t.Fatal("create after delete accepted")
	}
	if ids, _ := e.rt.Running(context.Background()); len(ids) != 0 {
		t.Fatal("VM created after delete")
	}
}

// TestDeleteMarkerIsNotReportedUntilItIsSaved checks that a delete of an
// unknown sandbox whose marker cannot be saved fails, leaves no in-memory
// marker, and that a retry saves the marker so that it survives a restart and
// a delayed create is still rejected. The marker file is blocked in one case
// and the revision counter in the other.
func TestDeleteMarkerIsNotReportedUntilItIsSaved(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		fault func(t *testing.T, e *env, id string) (restore func())
	}{
		{"record save fails", func(t *testing.T, e *env, id string) func() {
			blockRecord(t, e.st, id)
			return func() { unblockRecord(t, e.st, id) }
		}},
		{"revision save fails", func(t *testing.T, e *env, id string) func() {
			return failRevisions(t, e.st)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			cmd := e.createCmd(1, time.Hour, time.Hour)
			id := cmd.GetSandboxId()
			del := &ownsandv1.DeleteSandboxCommand{SandboxId: id}
			restore := tc.fault(t, e, id)
			for attempt := 1; attempt <= 2; attempt++ {
				en, err := e.m.Delete(ctx, del)
				requireInternal(t, err)
				if en != nil {
					t.Fatalf("delete attempt %d returned entry %v with its error", attempt, en)
				}
				if _, ok := e.m.State(id); ok {
					t.Fatalf("delete attempt %d left an unsaved marker in memory", attempt)
				}
				if got := e.out.states(id); len(got) != 0 {
					t.Fatalf("delete attempt %d sent updates %v for an unsaved marker", attempt, got)
				}
			}
			restore()
			en, err := e.m.Delete(ctx, del)
			if err != nil || en.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
				t.Fatalf("delete after the store recovered = %v, %v", en, err)
			}
			if got := persistedState(t, e.st, id); got != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
				t.Fatalf("persisted state = %v; want DELETED", got)
			}
			e.restart()
			if _, err := e.m.Create(ctx, cmd); err == nil {
				t.Fatal("create after the restart accepted; the delete marker was lost")
			}
			if e.rt.startCount() != 0 {
				t.Fatal("VM created after the delete")
			}
		})
	}
}

func TestDeleteCancelsRunningCreate(t *testing.T) {
	t.Parallel()
	const timeout = 5 * time.Second
	e := newEnv(t)
	e.rt.block = make(chan struct{})
	e.rt.createStarted = make(chan struct{})
	cmd := e.createCmd(1, time.Hour, time.Hour)

	type result struct {
		entry *ownsandv1.SandboxStateEntry
		err   error
	}
	createResult, deleteResult := make(chan result, 1), make(chan result, 1)
	createDone := make(chan struct{})
	var deleteDone chan struct{}
	ctx, cancel := context.WithCancel(context.Background())
	// Keep the runtime gate held. Cancel only after the test finishes its
	// assertions so cleanup cannot satisfy a missing Delete cancellation.
	t.Cleanup(func() {
		cancel()
		join, stop := context.WithTimeout(context.Background(), timeout)
		defer stop()
		for _, worker := range []struct {
			name string
			done <-chan struct{}
		}{{"create", createDone}, {"delete", deleteDone}} {
			if worker.done == nil {
				continue
			}
			select {
			case <-worker.done:
			case <-join.Done():
				t.Errorf("cleanup timed out waiting for the %s worker", worker.name)
			}
		}
	})

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	go func() {
		defer close(createDone)
		entry, err := e.m.Create(ctx, cmd)
		createResult <- result{entry, err}
	}()
	select {
	case <-e.rt.createStarted:
	case res := <-createResult:
		t.Fatalf("create returned before runtime entry with entry %v and error %v", res.entry, res.err)
	case <-deadline.C:
		t.Fatalf("timed out after %s waiting for create to enter the runtime", timeout)
	}

	deleteDone = make(chan struct{})
	go func() {
		defer close(deleteDone)
		entry, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: cmd.GetSandboxId()})
		deleteResult <- result{entry, err}
	}()
	select {
	case res := <-deleteResult:
		if res.err != nil || res.entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
			t.Fatalf("delete returned entry %v and error %v, want DELETED", res.entry, res.err)
		}
	case <-deadline.C:
		t.Fatalf("timed out after %s waiting for delete to finish while runtime create is blocked", timeout)
	}

	select {
	case res := <-createResult:
		var ce *CommandError
		if !errors.As(res.err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
			t.Fatalf("create returned entry %v and error %v, want ABORTED", res.entry, res.err)
		}
	case <-deadline.C:
		t.Fatalf("timed out after %s waiting for create to return after delete", timeout)
	}
}

// TestRemoveAllRetriesFailedDeletion checks that a device removal whose
// runtime deletion fails keeps the failed sandbox tracked, with its record
// and files, and returns the error; the retry deletes it again and wipes the
// local data, and a further call after the complete clean-up does nothing.
func TestRemoveAllRetriesFailedDeletion(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	failed := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	other := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.rt.deleteFails = 1
	if err := e.removeAllAndWipe(ctx); err == nil {
		t.Fatal("RemoveAll returned nil although a runtime Delete failed")
	}
	if e.rt.deleteCalls != 2 {
		t.Fatalf("Delete calls after the first attempt = %d, want 2", e.rt.deleteCalls)
	}
	// Exactly one sandbox is still tracked and still has its record and files.
	tracked := e.m.Entries()
	if len(tracked) != 1 {
		t.Fatalf("tracked sandboxes after a failed deletion = %d, want 1", len(tracked))
	}
	left := tracked[0].GetSandboxId()
	if left != failed && left != other {
		t.Fatalf("unexpected tracked sandbox %q", left)
	}
	if !e.rt.hasFiles(left) {
		t.Fatal("runtime files of the failed sandbox were removed")
	}
	if _, err := os.Stat(e.st.Path(store.SandboxesDir, left+".json")); err != nil {
		t.Fatalf("record of the failed sandbox was wiped: %v", err)
	}

	if err := e.removeAllAndWipe(ctx); err != nil {
		t.Fatalf("retry returned %v", err)
	}
	if e.rt.deleteCalls != 3 {
		t.Fatalf("Delete calls after the retry = %d, want 3 (only the failed sandbox again)", e.rt.deleteCalls)
	}
	if len(e.m.Entries()) != 0 || e.rt.hasFiles(left) {
		t.Fatalf("sandbox kept after the retry: %v", e.m.Entries())
	}
	if _, err := os.Stat(e.st.Path(store.SandboxesDir, left+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("record kept after the complete clean-up: %v", err)
	}

	if err := e.removeAllAndWipe(ctx); err != nil {
		t.Fatalf("RemoveAll after a complete clean-up returned %v", err)
	}
	if e.rt.deleteCalls != 3 {
		t.Fatalf("Delete calls after a complete clean-up = %d, want 3", e.rt.deleteCalls)
	}
}

// TestRemoveAllDropsCompletedDeletionsBeforeRestart checks that a device
// removal in which one runtime deletion succeeds and another fails removes
// the completed sandbox's record at once, keeps the failed one, and that an
// agent restart then neither deletes nor reports the completed sandbox again.
func TestRemoveAllDropsCompletedDeletionsBeforeRestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	a := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	b := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.rt.deleteFails = 1
	if err := e.removeAllAndWipe(ctx); err == nil {
		t.Fatal("RemoveAll returned nil although a runtime Delete failed")
	}
	if e.rt.deleteCalls != 2 {
		t.Fatalf("Delete calls after the first attempt = %d, want 2", e.rt.deleteCalls)
	}
	var kept, done string
	for _, id := range []string{a, b} {
		if _, err := os.Stat(e.st.Path(store.SandboxesDir, id+".json")); err == nil {
			kept = id
		} else if errors.Is(err, os.ErrNotExist) {
			done = id
		} else {
			t.Fatal(err)
		}
	}
	if kept == "" || done == "" {
		t.Fatalf("records after a partial removal: kept %q, completed %q; want one of each", kept, done)
	}

	e.restart()
	// The restart reconciles only the failed sandbox: its VM outlived the
	// agent, so reconcile deletes it once. The completed sandbox has no
	// record and gets no further Delete.
	if e.rt.deleteCalls != 3 {
		t.Fatalf("Delete calls after the restart = %d, want 3 (one for the remaining sandbox only)", e.rt.deleteCalls)
	}
	if _, ok := e.m.State(done); ok {
		t.Fatal("completed sandbox is tracked again after the restart")
	}
	if s, _ := e.m.State(kept); s != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || endReason(e.m, kept) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("remaining sandbox state after the restart %v %v, want FAILED / LOST_ON_DEVICE", s, endReason(e.m, kept))
	}

	if err := e.removeAllAndWipe(ctx); err != nil {
		t.Fatalf("retry returned %v", err)
	}
	if e.rt.hasFiles(kept) || e.rt.hasFiles(done) {
		t.Fatal("runtime files left after the complete removal")
	}
}

func TestRemoveAllCancelsCreateAndRetriesFailedDeletion(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rt.block = make(chan struct{})
	e.rt.deleteFails = 1
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	created := make(chan error, 1)
	go func() {
		_, err := e.m.Create(t.Context(), cmd)
		created <- err
	}()
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_CREATING)

	removed := make(chan error, 1)
	go func() { removed <- e.removeAllAndWipe(t.Context()) }()
	select {
	case err := <-created:
		if err == nil {
			t.Fatal("canceled create succeeded")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("removal did not cancel the create")
	}
	select {
	case err := <-removed:
		if err == nil {
			t.Fatal("removal succeeded despite the delete failure")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("removal did not return")
	}
	if entries := e.m.Entries(); len(entries) != 1 || entries[0].GetSandboxId() != id {
		t.Fatalf("sandboxes after the delete failure: %v, want %s", entries, id)
	}
	record := e.st.Path(store.SandboxesDir, id+".json")
	if _, err := os.Stat(record); err != nil {
		t.Fatalf("sandbox record after the delete failure: %v", err)
	}

	// A regression must return from Create even if it bypasses the fence.
	close(e.rt.block)
	requireCreateRefused := func() {
		t.Helper()
		_, err := e.m.Create(t.Context(), e.createCmd(1, time.Hour, time.Hour))
		var ce *CommandError
		if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
			t.Fatalf("fresh create after removal: %v, want FAILED_PRECONDITION", err)
		}
	}
	requireCreateRefused()
	if err := e.removeAllAndWipe(t.Context()); err != nil {
		t.Fatalf("removal retry failed: %v", err)
	}
	requireCreateRefused()
	if entries := e.m.Entries(); len(entries) != 0 {
		t.Errorf("sandboxes after the retry: %v", entries)
	}
	if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("sandbox record after the retry: %v, want absent", err)
	}
	if calls := e.rt.deleteCallCount(); calls != 2 {
		t.Errorf("runtime Delete calls = %d, want 2", calls)
	}
}
