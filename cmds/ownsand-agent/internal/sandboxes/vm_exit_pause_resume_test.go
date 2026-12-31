// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// runPauseResume runs a pause, or a resume when pause is false.
func runPauseResume(e *env, id string, pause bool) (*ownsandv1.SandboxStateEntry, error) {
	if pause {
		return e.m.Pause(context.Background(), &ownsandv1.PauseSandboxCommand{SandboxId: id})
	}
	return e.m.Resume(context.Background(), &ownsandv1.ResumeSandboxCommand{SandboxId: id})
}

// requireRejectedByVMExit checks the result of a pause or resume whose VM
// exited, and that the exit watcher then ends the sandbox from the state
// before the command. published is the entry from before the command and sent
// the number of updates at that time.
func requireRejectedByVMExit(t *testing.T, e *env, id string, published *ownsandv1.SandboxStateEntry, sent int,
	entry *ownsandv1.SandboxStateEntry, err error, wantState ownsandv1.SandboxState, wantReason ownsandv1.SandboxEndReason,
) {
	t.Helper()
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || entry != nil {
		t.Fatalf("command on an exited VM = %v, %v; want ABORTED without an entry", entry, err)
	}
	waitState(t, e.m, id, wantState)
	e.m.bg.Wait()
	if reason := endReason(e.m, id); reason != wantReason {
		t.Fatalf("end reason %v, want %v", reason, wantReason)
	}
	updates := e.out.entriesOf(id)[sent:]
	requireEntryStates(t, updates, []ownsandv1.SandboxState{ownsandv1.SandboxState_SANDBOX_STATE_DELETING, wantState})
	for _, update := range updates {
		if !update.GetIdleDeadline().AsTime().Equal(published.GetIdleDeadline().AsTime()) {
			t.Fatalf("update %v changed the idle deadline of %v", update, published)
		}
	}
}

// TestPauseResumeRejectsAVMExitDuringTheSave checks that a pause or resume
// whose VM exits while the new record is saved publishes nothing, keeps the
// previous record in reports and on disk, and lets the exit watcher record the
// end with deadline precedence.
func TestPauseResumeRejectsAVMExitDuringTheSave(t *testing.T) {
	t.Parallel()
	const (
		failed  = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
		deleted = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
		lost    = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
		idle    = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED
		maximum = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
	)
	for _, tc := range []struct {
		name       string
		pause      bool
		idleTTL    time.Duration
		duringSave time.Duration
		wantState  ownsandv1.SandboxState
		wantReason ownsandv1.SandboxEndReason
	}{
		{"pause", true, 10 * time.Minute, 0, failed, lost},
		{"pause after the idle deadline", true, 10 * time.Minute, 11 * time.Minute, deleted, idle},
		// Equal deadlines end with the maximum TTL.
		{"pause after the maximum deadline", true, time.Hour, time.Hour, deleted, maximum},
		{"resume", false, 10 * time.Minute, 0, failed, lost},
		// The idle deadline does not apply to the paused record.
		{"resume after the idle deadline", false, 10 * time.Minute, 11 * time.Minute, failed, lost},
		{"resume after the maximum deadline", false, 10 * time.Minute, time.Hour, deleted, maximum},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id := e.create(tc.idleTTL, time.Hour).GetSandboxId()
			if !tc.pause {
				if _, err := runPauseResume(e, id, true); err != nil {
					t.Fatal(err)
				}
			}
			published, sent := e.m.StateEntry(id), len(e.out.entriesOf(id))
			before := loadStoredSandbox(t, e, id)
			vm := e.vm(id)
			e.m.afterPauseResumeSave = func() {
				e.clk.Advance(tc.duringSave)
				vm.stop()
			}
			// The exit watcher has the command lock here and did not change
			// the record yet, so this is what the command left behind.
			e.m.beforeEndCommit = func() {
				requireReportedEntry(t, e, id, published, "before the teardown")
				stored := loadStoredSandbox(t, e, id)
				if stored.State != before.State || stored.Revision != before.Revision || !stored.IdleDeadline.Equal(before.IdleDeadline) {
					t.Errorf("stored record %v revision %d idle deadline %v before the teardown; want %v revision %d idle deadline %v",
						stored.State, stored.Revision, stored.IdleDeadline, before.State, before.Revision, before.IdleDeadline)
				}
			}

			entry, err := runPauseResume(e, id, tc.pause)
			requireRejectedByVMExit(t, e, id, published, sent, entry, err, tc.wantState, tc.wantReason)
		})
	}
}

// TestPauseResumeRejectsAVMExitDuringAFailedSave checks that a failed record
// save does not leave the state of an exited VM visible.
func TestPauseResumeRejectsAVMExitDuringAFailedSave(t *testing.T) {
	t.Parallel()
	for _, pause := range []bool{true, false} {
		name := "resume"
		if pause {
			name = "pause"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			id := e.create(10*time.Minute, time.Hour).GetSandboxId()
			if !pause {
				if _, err := runPauseResume(e, id, true); err != nil {
					t.Fatal(err)
				}
			}
			published, sent := e.m.StateEntry(id), len(e.out.entriesOf(id))
			vm := e.vm(id)
			var restoreRecord func()
			e.rt.beforePauseResume = func() {
				restoreRecord = breakFile(t, e.st.Path(store.SandboxesDir, id+".json"))
			}
			e.m.afterPauseResumeSave = func() { vm.stop() }
			e.m.beforeEndCommit = func() {
				requireReportedEntry(t, e, id, published, "before the teardown")
				restoreRecord()
			}

			entry, err := runPauseResume(e, id, pause)
			requireRejectedByVMExit(t, e, id, published, sent, entry, err,
				ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE)
		})
	}
}

// TestResumeRejectsAVMExitDuringTheClockSync checks that a VM that exits while
// the guest clock is set does not become RUNNING.
func TestResumeRejectsAVMExitDuringTheClockSync(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var stop func()
	e.rt.guestDial = func(context.Context) (net.Conn, error) {
		if stop != nil {
			stop()
		}
		return nil, errors.New("guest is gone")
	}
	id := e.create(10*time.Minute, time.Hour).GetSandboxId()
	if _, err := runPauseResume(e, id, true); err != nil {
		t.Fatal(err)
	}
	published, sent := e.m.StateEntry(id), len(e.out.entriesOf(id))
	stop = e.vm(id).stop

	entry, err := runPauseResume(e, id, false)
	requireRejectedByVMExit(t, e, id, published, sent, entry, err,
		ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE)
}
