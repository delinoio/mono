// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestFailedPauseAndResumeKeepTheRecordedState checks that the manager records
// PAUSED or RUNNING only when the runtime reports success, for example when a
// runtime refuses a pause or a resume because the helper of the sandbox exited.
func TestFailedPauseAndResumeKeepTheRecordedState(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	var ce *CommandError

	e.rt.pauseErr = errors.New("injected pause failure")
	if _, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("failed pause = %v; want an internal error", err)
	}
	if got := e.m.StateReport(1, nil).GetSandboxes()[0].GetState(); got != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("state after the failed pause = %v; want RUNNING", got)
	}

	e.rt.pauseErr = nil
	if _, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil {
		t.Fatal(err)
	}
	e.rt.resumeErr = errors.New("injected resume failure")
	if _, err := e.m.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: id}); !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("failed resume = %v; want an internal error", err)
	}
	if got := e.m.StateReport(2, nil).GetSandboxes()[0].GetState(); got != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("state after the failed resume = %v; want PAUSED", got)
	}
}

// TestPauseDoesNotPublishPausedWhenTheVMExitsDuringPause checks that a runtime
// that reports a successful pause for a VM that exited meanwhile does not make
// the manager publish PAUSED. The exit watcher waits for the command lock that
// Pause holds, so the manager must check the exit itself.
func TestPauseDoesNotPublishPausedWhenTheVMExitsDuringPause(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	e.rt.beforePauseResume = func() {
		e.stopVM(id)
	}
	var ce *CommandError
	_, err := e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id})
	if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("pause of a VM that exited = %v; want an internal error", err)
	}
	// The exit watcher ends the sandbox after Pause releases the command lock.
	// Wait for that end, then check every update, not only the latest state:
	// a transient PAUSED publication must not escape.
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	e.m.bg.Wait()
	for i, update := range e.out.entriesOf(id) {
		if update.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
			t.Fatalf("update %d of a VM that exited during pause = %v; want no PAUSED update", i, update)
		}
	}
}

func TestPauseResumeRetriesAnUnconfirmedRuntimeMove(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"pause", "resume"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			pause := func() (*ownsandv1.SandboxStateEntry, error) {
				return e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: id})
			}
			resume := func() (*ownsandv1.SandboxStateEntry, error) {
				return e.m.Resume(t.Context(), &ownsandv1.ResumeSandboxCommand{SandboxId: id})
			}
			move, correct, fault := pause, resume, &e.rt.pauseErr
			if name == "resume" {
				if _, err := pause(); err != nil {
					t.Fatal(err)
				}
				move, correct, fault = resume, pause, &e.rt.resumeErr
			}

			before := e.m.StateEntry(id)
			updates := e.out.count()
			// Simulate a change that took effect before communication failed.
			e.rt.mu.Lock()
			e.rt.paused[id] = name == "pause"
			e.rt.mu.Unlock()
			*fault = fmt.Errorf("injected lost reply: %w", vmruntime.ErrStateUncertain)
			entry, err := move()
			var ce *CommandError
			if entry != nil || !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
				t.Fatalf("unconfirmed move = %v, %v, want no entry and UNAVAILABLE", entry, err)
			}
			if got := e.m.StateEntry(id); !proto.Equal(got, before) || e.out.count() != updates {
				t.Fatalf("unconfirmed move changed or published the old record: %v, want %v", got, before)
			}
			if entry, known := e.m.PauseResumeFenceEntry(id); entry != nil || !known {
				t.Fatalf("unconfirmed fence = %v, known=%v, want no state", entry, known)
			}
			snapID, _ := uuidv7.NewString()
			snap, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SandboxId: id, SnapshotId: snapID})
			if snap != nil || !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE || e.rt.snapshotCallCount() != 0 {
				t.Fatalf("snapshot during uncertainty = %v, %v, want UNAVAILABLE before capture", snap, err)
			}

			*fault = nil
			_, pauses, resumes := e.rt.vmState(id)
			entry, err = correct()
			if err != nil || entry.GetState() != before.GetState() || entry.GetRevision().GetCounter() <= before.GetRevision().GetCounter() {
				t.Fatalf("corrective command = %v, %v, want the original state with a new revision", entry, err)
			}
			paused, gotPauses, gotResumes := e.rt.vmState(id)
			if paused != (name == "resume") || gotPauses+gotResumes != pauses+resumes+1 {
				t.Fatalf("corrective command did not settle the runtime: paused=%v, pause calls=%d, resume calls=%d", paused, gotPauses, gotResumes)
			}
			if fenced, known := e.m.PauseResumeFenceEntry(id); !known || !proto.Equal(fenced, entry) {
				t.Fatalf("fence after correction = %v, known=%v, want %v", fenced, known, entry)
			}
			if got := e.out.lastEntry(id); !proto.Equal(got, entry) {
				t.Fatalf("published entry = %v, want %v", got, entry)
			}
		})
	}
}

// vmState reports the pause and call counters of the fake runtime for a sandbox.
func (r *fakeRuntime) vmState(id string) (paused bool, pauseCalls, resumeCalls int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.paused[id], r.pauseCalls, r.resumeCalls
}

// breakFile replaces the file at path with a directory so that the atomic
// write of that file fails, and returns the function that restores the bytes.
func breakFile(t *testing.T, path string) (restore func()) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestPauseAndResumeUndoTheRuntimeWhenTheRevisionSaveFails checks that a pause
// or a resume that the runtime accepted is undone when the revision counter
// cannot be persisted, so that the VM keeps matching the unchanged record.
func TestPauseAndResumeUndoTheRuntimeWhenTheRevisionSaveFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	agentPath := filepath.Join(e.st.Dir(), store.AgentFile)
	pauseCmd := &ownsandv1.PauseSandboxCommand{SandboxId: id}
	resumeCmd := &ownsandv1.ResumeSandboxCommand{SandboxId: id}
	check := func(step string, en *ownsandv1.SandboxStateEntry, err error, wantErr bool, state ownsandv1.SandboxState, paused bool, pauseCalls, resumeCalls int) {
		t.Helper()
		if wantErr {
			if err == nil || !strings.Contains(err.Error(), "sandboxes: persist revision:") || en != nil {
				t.Fatalf("%s: entry %v, error %v; want a nil entry and a persist-revision error", step, en, err)
			}
		} else if err != nil || en.GetState() != state {
			t.Fatalf("%s: entry %v, error %v; want state %v", step, en, err, state)
		}
		if got, _ := e.m.State(id); got != state {
			t.Fatalf("%s: record state = %v; want %v", step, got, state)
		}
		gotPaused, gotPause, gotResume := e.rt.vmState(id)
		if gotPaused != paused || gotPause != pauseCalls || gotResume != resumeCalls {
			t.Fatalf("%s: paused=%v pause calls=%d resume calls=%d; want %v %d %d", step, gotPaused, gotPause, gotResume, paused, pauseCalls, resumeCalls)
		}
	}

	restore := breakFile(t, agentPath)
	en, err := e.m.Pause(ctx, pauseCmd)
	check("pause with a failing revision save", en, err, true, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, false, 1, 1)
	restore()
	en, err = e.m.Pause(ctx, pauseCmd)
	check("pause after the store recovered", en, err, false, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, true, 2, 1)

	restore = breakFile(t, agentPath)
	en, err = e.m.Resume(ctx, resumeCmd)
	check("resume with a failing revision save", en, err, true, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, true, 3, 2)
	restore()
	en, err = e.m.Resume(ctx, resumeCmd)
	check("resume after the store recovered", en, err, false, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, false, 3, 3)
}

// TestPauseResumeRollbackIsBoundedAndKeepsStateUncertain checks the rollback
// that follows a failed revision save: the runtime gets a bounded context, so
// a native wait can end within the rollback budget, and a rollback that ends
// at that deadline is joined with the save error and leaves the VM state
// uncertain, never confirmed.
func TestPauseResumeRollbackIsBoundedAndKeepsStateUncertain(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"pause_rollback", "resume_rollback"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			ctx := t.Context()
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			original := func() (*ownsandv1.SandboxStateEntry, error) {
				return e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id})
			}
			undoFault := &e.rt.resumeErr
			if name == "resume_rollback" {
				if _, err := original(); err != nil {
					t.Fatal(err)
				}
				original = func() (*ownsandv1.SandboxStateEntry, error) {
					return e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id})
				}
				undoFault = &e.rt.pauseErr
			}
			*undoFault = context.DeadlineExceeded
			restore := breakFile(t, filepath.Join(e.st.Dir(), store.AgentFile))
			before := time.Now()
			entry, err := original()
			restore()
			if entry != nil || err == nil || !strings.Contains(err.Error(), "sandboxes: persist revision:") || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("original command = %v, %v; want the revision error joined with the rollback deadline error", entry, err)
			}
			e.rt.mu.Lock()
			deadline, hasDeadline := e.rt.lastMoveDeadline, e.rt.lastMoveHasDeadline
			e.rt.mu.Unlock()
			if !hasDeadline || !deadline.After(before) || deadline.After(before.Add(time.Minute)) {
				t.Fatalf("rollback context deadline = %v (set: %v), want a bound within one minute of %v", deadline, hasDeadline, before)
			}
			e.m.mu.Lock()
			uncertain := e.m.sandboxes[id].runtimeStateUncertain
			e.m.mu.Unlock()
			if !uncertain {
				t.Fatal("sandbox is not marked runtime-state-uncertain after the rollback ended at its deadline")
			}
		})
	}
}

func TestPauseResumeAfterFailedRollback(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"pause_rollback", "resume_rollback"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			ctx := t.Context()
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			pause := func() (*ownsandv1.SandboxStateEntry, error) {
				return e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id})
			}
			resume := func() (*ownsandv1.SandboxStateEntry, error) {
				return e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id})
			}
			original, retry, undoFault := pause, resume, &e.rt.resumeErr
			wantPaused := name == "resume_rollback"
			if wantPaused {
				if _, err := pause(); err != nil {
					t.Fatal(err)
				}
				original, retry, undoFault = resume, pause, &e.rt.pauseErr
			}
			before := e.m.StateEntry(id)
			restore := breakFile(t, filepath.Join(e.st.Dir(), store.AgentFile))
			undoErr := errors.New("injected undo failure")
			*undoFault = undoErr
			entry, err := original()
			restore()
			if entry != nil || err == nil || !strings.Contains(err.Error(), "sandboxes: persist revision:") || !errors.Is(err, undoErr) {
				t.Fatalf("original command = %v, %v; want both the revision and undo errors", entry, err)
			}
			if entry = e.m.StateEntry(id); !proto.Equal(entry, before) {
				t.Fatalf("record after the failed rollback = %v, want %v", entry, before)
			}
			if paused, _, _ := e.rt.vmState(id); paused == wantPaused {
				t.Fatalf("runtime still matches the record: paused=%v", paused)
			}
			if entry, known := e.m.PauseResumeFenceEntry(id); !known || entry != nil {
				t.Fatalf("fence after the failed rollback = %v, known=%v; want completion without state", entry, known)
			}
			if entry, err = retry(); entry != nil || err == nil {
				t.Fatalf("retry with the runtime fault = %v, %v; want an error without state", entry, err)
			}
			*undoFault = nil
			entry, err = retry()
			if err != nil || entry.GetState() != before.GetState() || entry.GetRevision().GetCounter() <= before.GetRevision().GetCounter() {
				t.Fatalf("retry after clearing the faults = %v, %v; want the original state with a new revision", entry, err)
			}
			if paused, _, _ := e.rt.vmState(id); paused != wantPaused {
				t.Fatalf("runtime paused=%v, want %v", paused, wantPaused)
			}
			if fenced, known := e.m.PauseResumeFenceEntry(id); !known || !proto.Equal(fenced, entry) {
				t.Fatalf("fence after recovery = %v, known=%v; want %v", fenced, known, entry)
			}
		})
	}
}

func TestPauseDoesNotUndoWhenOnlyTheRecordSaveFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	created := e.create(10*time.Minute, 2*time.Hour)
	id := created.GetSandboxId()
	cmd := &ownsandv1.PauseSandboxCommand{SandboxId: id}
	restore := breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
	if en, err := e.m.Pause(ctx, cmd); en != nil || err == nil || !strings.Contains(err.Error(), "sandboxes: save record:") {
		t.Fatalf("pause = %v, %v; want a nil entry and a save error", en, err)
	}
	e.m.Tick(ctx, true)
	paused := e.out.entries[len(e.out.entries)-1]
	if paused.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || paused.GetRevision().GetCounter() != created.GetRevision().GetCounter()+1 {
		t.Fatalf("resend = %v; want PAUSED with the next revision", paused)
	}
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: paused.GetRevision()})
	if en, err := e.m.Pause(ctx, cmd); en != nil || err == nil || !strings.Contains(err.Error(), "sandboxes: save record:") {
		t.Fatalf("second pause = %v, %v; want a nil entry and a save error", en, err)
	}

	restore()
	e.m.Tick(ctx, false)
	saved := persistedRecord(t, e.st, id)
	if saved.State != paused.GetState() || saved.Revision != paused.GetRevision().GetCounter() || !saved.Acked {
		t.Fatalf("record after recovery = %+v; want the acknowledged PAUSED revision %d", saved, paused.GetRevision().GetCounter())
	}
	if paused, pauseCalls, resumeCalls := e.rt.vmState(id); !paused || pauseCalls != 1 || resumeCalls != 0 {
		t.Fatalf("paused=%v pause calls=%d resume calls=%d; want true 1 0", paused, pauseCalls, resumeCalls)
	}

	e.rt = newFakeRuntime(t)
	e.clk.Advance(11 * time.Minute)
	e.restart()
	record := persistedRecord(t, e.st, id)
	if record.State != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || record.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("after idle deadline: %v %v; want FAILED with LOST_ON_DEVICE", record.State, record.EndReason)
	}
	if err := e.st.SaveSandbox(id, &saved); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(2 * time.Hour)
	e.restart()
	record = persistedRecord(t, e.st, id)
	if record.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || record.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("after max deadline: %v %v; want DELETED with MAX_TTL_EXPIRED", record.State, record.EndReason)
	}
}

func TestResumeRecordSaveCanRecover(t *testing.T) {
	t.Parallel()
	for _, viaAck := range []bool{false, true} {
		name := "repeated command"
		if viaAck {
			name = "acknowledgement"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			pause := &ownsandv1.PauseSandboxCommand{SandboxId: id}
			resume := &ownsandv1.ResumeSandboxCommand{SandboxId: id}
			paused, err := e.m.Pause(ctx, pause)
			if err != nil {
				t.Fatal(err)
			}
			e.clk.Advance(time.Minute)
			wantIdle := e.clk.Now().Add(10 * time.Minute)
			path := e.st.Path(store.SandboxesDir, id+".json")
			restore := breakFile(t, path)
			if en, err := e.m.Resume(ctx, resume); en != nil || err == nil || !strings.Contains(err.Error(), "sandboxes: save record:") {
				t.Fatalf("resume = %v, %v; want a nil entry and a save error", en, err)
			}
			running := e.m.StateEntry(id)
			if running.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || running.GetRevision().GetCounter() != paused.GetRevision().GetCounter()+1 {
				t.Fatalf("current record = %v; want RUNNING with the next revision", running)
			}
			restore()
			if viaAck {
				e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: running.GetRevision()})
			} else if en, err := e.m.Resume(ctx, resume); err != nil || !proto.Equal(en, running) {
				t.Fatalf("repeated resume = %v, %v; want %v", en, err, running)
			}
			saved := persistedRecord(t, e.st, id)
			if saved.State != running.GetState() || saved.Revision != running.GetRevision().GetCounter() || saved.Acked != viaAck || !saved.IdleDeadline.Equal(wantIdle) {
				t.Fatalf("record after recovery = %+v; want RUNNING revision %d, acked=%t and idle deadline %v", saved, running.GetRevision().GetCounter(), viaAck, wantIdle)
			}

			// A later same-target command has no pending write.
			restore = breakFile(t, path)
			defer restore()
			if en, err := e.m.Resume(ctx, resume); err != nil || !proto.Equal(en, running) {
				t.Fatalf("resume after the record was saved = %v, %v; want %v", en, err, running)
			}
			if paused, pauseCalls, resumeCalls := e.rt.vmState(id); paused || pauseCalls != 1 || resumeCalls != 1 {
				t.Fatalf("paused=%v pause calls=%d resume calls=%d; want false 1 1", paused, pauseCalls, resumeCalls)
			}
		})
	}
}

func TestPauseRecordSaveYieldsToNewerTransition(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	path := e.st.Path(store.SandboxesDir, id+".json")
	restore := breakFile(t, path)
	if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err == nil {
		t.Fatal("pause succeeded with the record path blocked")
	}
	paused := e.m.StateEntry(id)
	if _, err := e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id}); err == nil {
		t.Fatal("resume succeeded with the record path blocked")
	}
	running := e.m.StateEntry(id)
	restore()
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: paused.GetRevision()})
	e.m.Tick(ctx, false)
	saved := persistedRecord(t, e.st, id)
	if saved.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || saved.Revision != running.GetRevision().GetCounter() || saved.Acked {
		t.Fatalf("record after recovery = %+v; want unacknowledged RUNNING revision %d", saved, running.GetRevision().GetCounter())
	}

	restore = breakFile(t, path)
	if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err == nil {
		t.Fatal("pause succeeded with the record path blocked")
	}
	restore()
	deleted, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id})
	if err != nil || deleted.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("delete = %v, %v; want DELETED", deleted, err)
	}
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: deleted.GetRevision()})
	e.m.Tick(ctx, false)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat after terminal acknowledgement and tick = %v; want no record", err)
	}
}

func TestPauseResumeYieldsToClaimedMaxTTL(t *testing.T) {
	t.Parallel()
	const maxTTL = 2 * time.Hour
	for _, name := range []string{"pause", "resume"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			id := e.create(maxTTL, maxTTL).GetSandboxId()
			pause := func() (*ownsandv1.SandboxStateEntry, error) {
				return e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: id})
			}
			move := pause
			if name == "resume" {
				if entry, err := pause(); err != nil || entry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
					t.Fatalf("initial pause = %v, %v, want PAUSED", entry, err)
				}
				move = func() (*ownsandv1.SandboxStateEntry, error) {
					return e.m.Resume(t.Context(), &ownsandv1.ResumeSandboxCommand{SandboxId: id})
				}
			}
			updatesBefore := e.out.count()
			before := e.m.StateEntry(id).GetRevision().GetCounter()
			entered, released, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(released) })
			e.rt.beforePauseResume = sync.OnceFunc(func() {
				close(entered)
				<-released
			})
			t.Cleanup(func() {
				release()
				<-done
			})
			var entry *ownsandv1.SandboxStateEntry
			var err error
			e.clk.Advance(maxTTL - time.Second)
			go func() {
				defer close(done)
				entry, err = move()
			}()
			select {
			case <-entered:
			case <-time.After(waitStateTimeout):
				t.Fatal("command did not reach the runtime")
			}
			e.clk.Advance(time.Second)
			e.m.Tick(t.Context(), false)
			release()
			<-done
			var commandErr *CommandError
			if entry != nil || !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
				t.Errorf("command after TTL claim = %v, %v, want no entry and ABORTED", entry, err)
			}

			waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
			e.m.Close() // Wait for the expiry worker to send the terminal update.
			e.out.mu.Lock()
			defer e.out.mu.Unlock()
			updates := e.out.entries[updatesBefore:]
			if len(updates) != 2 {
				t.Fatalf("updates after TTL claim = %v, want only DELETING and DELETED", updates)
			}
			for i, want := range []ownsandv1.SandboxState{
				ownsandv1.SandboxState_SANDBOX_STATE_DELETING,
				ownsandv1.SandboxState_SANDBOX_STATE_DELETED,
			} {
				got := updates[i]
				revision := before + uint64(i) + 1
				if got.GetState() != want || got.GetRevision().GetCounter() != revision {
					t.Errorf("update after TTL claim = %v, want revision %d with %v", got, revision, want)
				}
			}
			if reason := updates[1].GetEndReason(); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
				t.Errorf("terminal update reason = %v, want MAX_TTL_EXPIRED", reason)
			}
		})
	}
}

func TestPauseRecordSaveYieldsToMaxTTL(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	created := e.create(10*time.Minute, 2*time.Hour)
	id := created.GetSandboxId()
	cmd := &ownsandv1.PauseSandboxCommand{SandboxId: id}
	restore := breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
	if _, err := e.m.Pause(ctx, cmd); err == nil {
		t.Fatal("pause succeeded with the record path blocked")
	}
	paused := e.m.StateEntry(id)
	restore()

	e.clk.Advance(2 * time.Hour)
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: paused.GetRevision()})
	var commandErr *CommandError
	if _, err := e.m.Pause(ctx, cmd); !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
		t.Fatalf("repeated pause after expiration = %v; want ABORTED", err)
	}

	// Tick claims the end, but it cannot save the teardown record until it
	// gets the command lock. The expired PAUSED record must not be saved.
	sb, _ := e.m.get(id)
	saved := func() Record {
		sb.cmdMu.Lock()
		defer sb.cmdMu.Unlock()
		e.m.Tick(ctx, false)
		return persistedRecord(t, e.st, id)
	}()
	if saved.State != created.GetState() || saved.Revision != created.GetRevision().GetCounter() {
		t.Fatalf("record before expiration teardown = %+v; want the original RUNNING revision", saved)
	}
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if reason := endReason(e.m, id); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		t.Fatalf("expiration reason = %v; want MAX_TTL_EXPIRED", reason)
	}
}
