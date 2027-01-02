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
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestRestartRecoversFailedCreateWithoutCleanupMarker(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, creating, restore := failCreateSave(t, e, func(id string) func() {
		return blockCleanupMarkerSave(t, e.st, id)
	})
	defer restore()
	if got := persistedRecord(t, e.st, id); got != creating {
		t.Fatalf("record changed after marker save failed: %v", got)
	}
	e.rt = newFakeRuntime(t)
	e.rt.files[id] = true
	e.restart()
	if e.rt.hasFiles(id) || endReason(e.m, id) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatal("startup did not clean up the VM through the saved live record")
	}
}

func TestFailedCreateMarkerClearFailureFencesReplacement(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := retainedFailedCreate(t, e, true)
	marker := e.st.Path(store.SandboxesDir, id+".cleanup")
	restore := breakFile(t, marker)
	// A nonempty directory makes os.Remove fail on all supported platforms.
	blocker := e.st.Path(store.SandboxesDir, id+".cleanup", "blocker")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.tickAndWait()
	if e.rt.hasFiles(id) || e.pendingCleanups() != 1 {
		t.Fatal("runtime cleanup should succeed but the marker must stay pending")
	}
	cmd := e.createCmd(1, time.Hour, time.Hour)
	cmd.SandboxId = id
	requireCleanupCreateFence(t, e, cmd)

	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	restore()
	// The restored marker is a regular file again, so the retry has a marker to remove.
	if info, err := os.Lstat(marker); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("restored marker = %v, %v; want a regular file", info, err)
	}
	e.tickAndWait()
	if got := e.rt.deleteCallCount(); got != 2 || e.pendingCleanups() != 0 {
		t.Fatalf("after retry: Delete calls = %d, pending = %d", got, e.pendingCleanups())
	}
	// Releasing the pending ID is not enough: the retry must also remove the marker file.
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker after retry: Lstat error = %v, want not exist", err)
	}
	e.rt.createErr = nil
	if entry, err := e.m.Create(t.Context(), cmd); err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("replacement after confirmed cleanup = %v, %v", entry, err)
	}
}

func TestRestartRetriesUnownedSurvivorOnTick(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, time.Hour)
	id := cmd.GetSandboxId()
	e.rt.retainFailedCreate(id)
	e.rt.deleteFails = 1
	e.restart()
	requireCleanupCreateFence(t, e, cmd)
	e.tickAndWait()
	e.tickAndWait()
	if e.rt.hasFiles(id) || e.pendingCleanups() != 0 || e.rt.deleteCallCount() != 2 {
		t.Fatal("tick should delete the survivor once and clear the pending ID")
	}
}

func TestRestartRemovalWaitsForAcknowledgedSurvivor(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		cmd := e.createCmd(1, time.Hour, time.Hour)
		id := cmd.GetSandboxId()
		rec := Record{SandboxID: id, State: ownsandv1.SandboxState_SANDBOX_STATE_FAILED, Revision: 1}
		if err := e.st.SaveSandbox(id, rec); err != nil {
			t.Fatal(err)
		}
		e.rt.retainFailedCreate(id)
		e.rt.deleteFails = 2
		e.restart()
		e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: rec.Entry(e.m.Epoch()).GetRevision()})
		if _, found := e.m.State(id); found {
			t.Fatal("terminal acknowledgement kept the sandbox record")
		}
		requireCleanupCreateFence(t, e, cmd)
		keep := e.st.Path(store.ImagesDir, "sentinel")
		if err := os.WriteFile(keep, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := e.m.RemoveAll(t.Context()); err == nil {
			t.Fatal("removal succeeded after a failed runtime Delete")
		}
		started, block := make(chan struct{}), make(chan struct{})
		e.rt.deleteStarted, e.rt.deleteBlock = started, block
		release := sync.OnceFunc(func() { close(block) })
		defer release()
		e.m.Tick(t.Context(), false)
		<-started
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- e.m.RemoveAll(ctx) }()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("removal returned during the in-flight Delete: %v", err)
		default:
		}
		if e.rt.deleteCallCount() != 3 {
			t.Fatal("removal started an overlapping Delete")
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("removal = %v, want canceled", err)
		}
		if _, err := os.Stat(keep); err != nil || !e.rt.hasFiles(id) || e.pendingCleanups() != 1 {
			t.Fatalf("canceled removal lost local data or pending cleanup: %v", err)
		}
		release()
		e.m.bg.Wait()
		if err := e.removeAllAndWipe(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(keep); !os.IsNotExist(err) || e.rt.hasFiles(id) || e.pendingCleanups() != 0 || e.rt.deleteCallCount() != 3 {
			t.Fatalf("removal retry did not reuse cleanup and wipe local data: %v", err)
		}
	})
}

func requireCleanupCreateFence(t *testing.T, e *env, cmd *ownsandv1.CreateSandboxCommand) {
	t.Helper()
	starts := e.rt.startCount()
	_, err := e.m.Create(t.Context(), cmd)
	var commandErr *CommandError
	if !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION || e.rt.startCount() != starts {
		t.Fatalf("create while cleanup is pending = %v, starts = %d (was %d)", err, e.rt.startCount(), starts)
	}
}

func blockCleanupMarkerSave(t *testing.T, st *store.Store, id string) func() {
	t.Helper()
	path := st.Path(store.SandboxesDir, id+".cleanup")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRestartPreservesPendingFailedCreateReason(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		retry  bool
		state  ownsandv1.SandboxState
		reason ownsandv1.SandboxEndReason
	}{
		{name: "startup cleanup", state: ownsandv1.SandboxState_SANDBOX_STATE_FAILED, reason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED},
		{name: "retry cleanup", retry: true, state: ownsandv1.SandboxState_SANDBOX_STATE_FAILED, reason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED},
		{name: "expired create", state: ownsandv1.SandboxState_SANDBOX_STATE_DELETED, reason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED},
		{name: "persisted caller delete", state: ownsandv1.SandboxState_SANDBOX_STATE_DELETED, reason: ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id, before, restore := failCreateSave(t, e, func(string) func() { return failRevisions(t, e.st) })
			restore()
			switch tc.reason {
			case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED:
				e.clk.Advance(2 * time.Hour)
			case ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER:
				e.rt.deleteFails = 1
				_, err := e.m.Delete(t.Context(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
				requireInternal(t, err)
				before = persistedRecord(t, e.st, id)
				if before.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETING || before.EndReason != tc.reason {
					t.Fatalf("record before restart = %+v, want DELETING/%v", before, tc.reason)
				}
			}
			checkMarker := func(want bool) {
				t.Helper()
				ids, err := e.st.LoadSandboxCleanups()
				if err != nil || slices.Contains(ids, id) != want {
					t.Fatalf("cleanup markers = %v, %v, want %s present = %t", ids, err, id, want)
				}
			}
			checkMarker(true)

			// A VM that ended with the old agent can still leave files behind.
			e.rt.mu.Lock()
			delete(e.rt.vms, id)
			if tc.retry {
				e.rt.deleteFails = 2
			}
			e.rt.mu.Unlock()
			e.restart()

			if tc.retry {
				if got := persistedRecord(t, e.st, id); got != before {
					t.Fatalf("record after failed startup cleanup = %+v, want %+v", got, before)
				}
				checkMarker(true)
				e.tickAndWait()
				checkMarker(true)
				if !e.rt.hasFiles(id) {
					t.Fatal("first tick unexpectedly removed runtime files")
				}
			}
			got := persistedRecord(t, e.st, id)
			if got.State != tc.state || got.EndReason != tc.reason || got.Revision != before.Revision+1 {
				t.Fatalf("terminal record = %+v, want %v/%v at revision %d", got, tc.state, tc.reason, before.Revision+1)
			}
			report := e.m.StateReport(1, nil).GetSandboxes()
			if len(report) != 1 || !proto.Equal(report[0], got.Entry(e.m.Epoch())) {
				t.Fatalf("state report = %v, want saved record %v", report, got.Entry(e.m.Epoch()))
			}
			if tc.retry {
				if update := e.out.lastEntry(id); !proto.Equal(update, report[0]) {
					t.Fatalf("tick update = %v, want saved record %v", update, report[0])
				}
				e.tickAndWait()
			}
			checkMarker(false)
			if e.rt.hasFiles(id) || e.pendingCleanups() != 0 {
				t.Fatal("successful cleanup left runtime files or a pending cleanup")
			}
		})
	}
}

func TestTickRetriesCallerDeleteOfRetainedFailedCreate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		advance  time.Duration
		failSave bool
	}{
		{name: "before deadlines"},
		{name: "past maximum deadline", advance: 3 * time.Hour},
		{name: "retry terminal save", failSave: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id, creating, restore := failCreateSave(t, e, func(string) func() { return failRevisions(t, e.st) })
			restore()
			restartWithFailedStartupDelete(e, id, 1)
			if got := persistedRecord(t, e.st, id); got != creating || e.pendingCleanups() != 1 {
				t.Fatalf("after restart = %+v, want retained CREATING record with pending cleanup", got)
			}

			// The caller takes over cleanup before Tick can commit CREATE_FAILED.
			e.failCallerDelete(id, false)
			const reason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER
			if got := persistedRecord(t, e.st, id); got.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETING || got.EndReason != reason {
				t.Fatalf("after failed caller delete = %+v, want DELETING with %v", got, reason)
			}
			var restoreEnd func()
			if tc.failSave {
				// Fail the terminal revision only after the retry saved DELETING.
				e.rt.onDelete = func(string) { restoreEnd = failRevisions(t, e.st) }
			}
			e.clk.Advance(tc.advance)
			e.tickAndWait()
			if got := e.rt.deleteCallCount(); got != 3 {
				t.Fatalf("runtime Delete calls = %d, want 3 (startup, caller and tick)", got)
			}
			if tc.failSave {
				e.requireState(id, ownsandv1.SandboxState_SANDBOX_STATE_DELETING)
				if n := e.ex.endedCalls(id); n != 1 {
					t.Fatalf("exec tracker notified %d times before save retry, want 1", n)
				}
				e.rt.onDelete = nil
				restoreEnd()
				e.tickAndWait()
				if got := e.rt.deleteCallCount(); got != 3 {
					t.Fatalf("runtime Delete calls after terminal save retry = %d, want 3", got)
				}
			}
			got := persistedRecord(t, e.st, id)
			if got.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || got.EndReason != reason {
				t.Fatalf("terminal record = %+v, want DELETED with %v", got, reason)
			}
			if update := e.out.lastEntry(id); !proto.Equal(update, got.Entry(e.m.Epoch())) {
				t.Fatalf("tick update = %v, want saved record %v", update, got.Entry(e.m.Epoch()))
			}
			if n := e.ex.endedCalls(id); n != 1 {
				t.Fatalf("exec tracker notified %d times, want 1", n)
			}
			if e.rt.hasFiles(id) || e.pendingCleanups() != 0 {
				t.Fatal("successful delete left runtime files or a pending cleanup")
			}
		})
	}
}

func TestRestartReusesSuccessfulDeleteForFailedCreateMarker(t *testing.T) {
	t.Parallel()
	for _, live := range []bool{false, true} {
		name := "terminal"
		if live {
			name = "live"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			var id string
			if live {
				id = e.create(time.Hour, time.Hour).GetSandboxId()
				if err := e.st.SaveSandboxCleanup(id, allocationOf(&e.m.sandboxes[id].rec)); err != nil {
					t.Fatal(err)
				}
			} else {
				id = retainedFailedCreate(t, e, false)
			}
			e.restart()
			if e.rt.hasFiles(id) || e.rt.deleteCallCount() != 1 || e.pendingCleanups() != 0 {
				t.Fatalf("startup made %d Deletes and left %d cleanup entries", e.rt.deleteCallCount(), e.pendingCleanups())
			}
			if ids, err := e.st.LoadSandboxCleanups(); err != nil || len(ids) != 0 {
				t.Fatalf("markers after cleanup = %v, %v", ids, err)
			}
			if err := e.m.RemoveAll(t.Context()); err != nil {
				t.Fatal(err)
			}
			if e.rt.deleteCallCount() != 1 {
				t.Fatal("removal repeated the confirmed runtime Delete")
			}
		})
	}
}

// TestRestartReusesSuccessfulDeleteWithoutMarkerForRemoval covers a live
// record that has no cleanup marker. A successful startup Delete is
// remembered in memory, so removal before the terminal acknowledgement does
// not call the runtime a second time. A failed startup Delete is not
// remembered, so removal retries it.
func TestRestartReusesSuccessfulDeleteWithoutMarkerForRemoval(t *testing.T) {
	t.Parallel()
	t.Run("confirmed startup delete is reused", func(t *testing.T) {
		e := newEnv(t)
		id := e.create(time.Hour, time.Hour).GetSandboxId()
		e.restart()
		if e.rt.hasFiles(id) || e.rt.deleteCallCount() != 1 || e.pendingCleanups() != 0 {
			t.Fatalf("startup made %d Deletes and left %d cleanup entries", e.rt.deleteCallCount(), e.pendingCleanups())
		}
		if endReason(e.m, id) != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
			t.Fatal("startup did not end the live record")
		}
		// A second Delete would fail and defer the removal.
		e.rt.deleteFails = 1
		if err := e.m.RemoveAll(t.Context()); err != nil {
			t.Fatalf("removal before acknowledgement = %v", err)
		}
		if got := e.rt.deleteCallCount(); got != 1 {
			t.Fatalf("removal repeated the confirmed runtime Delete: %d calls", got)
		}
	})
	t.Run("failed startup delete is retried", func(t *testing.T) {
		e := newEnv(t)
		id := e.create(time.Hour, time.Hour).GetSandboxId()
		// The fake runtime lists the VM as running, so startup deletes it
		// twice: once as a survivor and once as the live record.
		e.rt.deleteFails = 2
		e.restart()
		if !e.rt.hasFiles(id) || e.rt.deleteCallCount() != 2 {
			t.Fatalf("startup Deletes should have failed: %d calls", e.rt.deleteCallCount())
		}
		if err := e.m.RemoveAll(t.Context()); err != nil {
			t.Fatalf("removal retry = %v", err)
		}
		if e.rt.hasFiles(id) || e.rt.deleteCallCount() != 3 {
			t.Fatalf("removal did not retry the failed Delete: %d calls", e.rt.deleteCallCount())
		}
	})
}
