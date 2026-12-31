// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestSnapshotPauseReleasesRestoreRecoveryDisk(t *testing.T) {
	t.Parallel()
	for _, persistOnTick := range []bool{false, true} {
		name := "snapshot saves source pause"
		if persistOnTick {
			name = "tick saves source pause"
		}
		t.Run(name, func(t *testing.T) {
			e, rt := newSavingEnv(t)
			first := e.create(time.Hour, 2*time.Hour).GetSandboxId()
			second := e.create(time.Hour, 2*time.Hour).GetSandboxId()
			leaveRestoreUndoPending(t, e, rt, first)
			need := e.m.memoryBytes(persistedRecord(t, e.st, first).MemoryMiB)
			e.freeDisk = &atomic.Int64{}
			e.freeDisk.Store(need)

			repairRecord := breakFile(t, e.st.Path(store.SandboxesDir, first+".json"))
			if _, err := e.resumeCmd(first); err == nil {
				t.Fatal("the live resume succeeded without saving the record")
			}
			if state := e.sandboxState(first); state != stateRunning {
				t.Fatalf("state after the live resume = %v, want RUNNING", state)
			}
			if !persistOnTick {
				repairRecord()
			}

			rt.mu.Lock()
			rt.snapshotErr = errors.New("resume after snapshot failed")
			rt.snapshotSourceState = statePaused
			rt.paused[first] = true
			rt.mu.Unlock()
			snapID, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}
			entry, err := e.m.CreateSnapshot(t.Context(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: first})
			requireSnapshotFailedClean(t, e, snapID, entry, err)
			rt.onSave = nil
			if persistOnTick {
				if state := e.sandboxState(first); state != stateRunning {
					t.Fatalf("source state before pause record retry = %v, want RUNNING", state)
				}
				_, err := e.pauseCmd(second)
				requireCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED)
				repairRecord()
			}
			e.m.Tick(t.Context(), false)
			if record := persistedRecord(t, e.st, first); record.State != statePaused || record.MemoryStateSaved {
				t.Fatalf("saved source record = %v, want PAUSED without saved memory", record)
			}
			e.mustPause(second)
		})
	}
}

// TestSnapshotPauseLostToVMExitKeepsEndReasonAcrossRestart checks that the
// tentative PAUSED record of a snapshot pause does not survive on disk when
// the source VM exits while that record is saved. The paused record suspends
// the idle deadline, so after a failed termination save and a restart the end
// reason would turn from IDLE_TTL_EXPIRED into LOST_ON_DEVICE. The control
// case lets the pause complete: a real paused source keeps the suspended idle
// deadline.
func TestSnapshotPauseLostToVMExitKeepsEndReasonAcrossRestart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		exits     bool
		wantState ownsandv1.SandboxState
		want      ownsandv1.SandboxEndReason
	}{
		{"VM exits during the pause save", true, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED},
		{"pause completes", false, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			snapID, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}
			e.rt.mu.Lock()
			e.rt.snapshotErr = errors.New("resume after snapshot: rejected")
			e.rt.snapshotSourceState = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
			e.rt.paused[id] = true
			e.rt.mu.Unlock()
			vm := e.vm(id)
			// The idle deadline passes while the pause record is saved; the
			// maximum deadline stays live.
			e.m.afterSnapshotPauseSave = func() {
				e.clk.Advance(11 * time.Minute)
				if tc.exits {
					vm.stop()
				}
			}
			// The exit watcher goroutine sets this outside e.m.mu, so the value
			// itself must order the write before the reads of the test.
			var restoreRecord atomic.Pointer[func()]
			if tc.exits {
				// The exit watcher fails to save its DELETING record, like an
				// agent that cannot persist the termination before it restarts.
				e.m.beforeEndCommit = func() {
					restore := breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
					restoreRecord.Store(&restore)
				}
			}

			entry, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
			// The snapshot still reports its original failure.
			requireSnapshotFailedClean(t, e, snapID, entry, err)

			if tc.exits {
				waitFor(t, func() bool {
					e.m.mu.Lock()
					defer e.m.mu.Unlock()
					return restoreRecord.Load() != nil && !e.m.sandboxes[id].ending
				})
				(*restoreRecord.Load())()
				if stored := loadStoredSandbox(t, e, id); stored.State != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
					t.Fatalf("stored record state %v after the failed end, want RUNNING", stored.State)
				}
			}
			for _, state := range e.out.states(id) {
				if tc.exits && state == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
					t.Fatalf("outbox history %v holds a PAUSED update for an exited source", e.out.states(id))
				}
			}
			if !tc.exits {
				if got := e.sandboxState(id); got != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
					t.Fatalf("source state %v, want PAUSED", got)
				}
			}

			e.restart()
			if s, _ := e.m.State(id); s != tc.wantState {
				t.Fatalf("state after restart %v, want %v", s, tc.wantState)
			}
			if reason := endReason(e.m, id); reason != tc.want {
				t.Fatalf("end reason after restart %v, want %v", reason, tc.want)
			}
		})
	}
}
