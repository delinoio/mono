// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// loadStoredSandbox reads the persisted record of a sandbox.
func loadStoredSandbox(t *testing.T, e *env, id string) Record {
	t.Helper()
	var record Record
	found := false
	if err := e.st.LoadSandboxes(func(data []byte) error {
		var decoded Record
		if err := json.Unmarshal(data, &decoded); err != nil {
			return err
		}
		if decoded.SandboxID == id {
			record, found = decoded, true
		}
		return nil
	}); err != nil {
		t.Fatalf("load sandbox records: %v", err)
	}
	if !found {
		t.Fatalf("persisted sandbox %s is missing", id)
	}
	return record
}

// TestSnapshotPauseRechecksMaxTTLAfterSave checks the precedence of the
// maximum TTL over a pending snapshot pause when the deadline passes while
// the pause record is saved. The within-TTL case is the control.
func TestSnapshotPauseRechecksMaxTTLAfterSave(t *testing.T) {
	for _, tc := range []struct {
		name         string
		duringSave   time.Duration
		wantPaused   bool
		wantEndState ownsandv1.SandboxState
	}{
		{name: "deadline passes during the save", duringSave: 26 * time.Minute, wantPaused: false, wantEndState: ownsandv1.SandboxState_SANDBOX_STATE_DELETED},
		{name: "pause completes within the deadline", duringSave: time.Minute, wantPaused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			id := e.create(10*time.Minute, 30*time.Minute).GetSandboxId()
			snapID, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}
			// The idle deadline is still in the future when the pause starts.
			e.clk.Advance(5 * time.Minute)
			e.rt.mu.Lock()
			e.rt.snapshotErr = errors.New("resume after snapshot: rejected")
			e.rt.snapshotSourceState = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
			e.rt.paused[id] = true
			e.rt.mu.Unlock()
			e.m.afterSnapshotPauseSave = func() { e.clk.Advance(tc.duringSave) }

			entry, err := e.m.CreateSnapshot(context.Background(), &ownsandv1.CreateSnapshotCommand{SnapshotId: snapID, SandboxId: id})
			requireSnapshotFailedClean(t, e, snapID, entry, err)

			if tc.wantPaused {
				if got := e.sandboxState(id); got != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
					t.Fatalf("source state %v, want PAUSED", got)
				}
				if last := e.out.lastEntry(id); last.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
					t.Fatalf("last update %v, want PAUSED", last)
				}
				return
			}
			for _, state := range e.out.states(id) {
				if state == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
					t.Fatalf("outbox history %v holds a PAUSED update after the maximum deadline", e.out.states(id))
				}
			}
			// The normal TTL path ends the sandbox on the next tick.
			e.m.Tick(context.Background(), false)
			waitState(t, e.m, id, tc.wantEndState)
			if reason := endReason(e.m, id); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
				t.Fatalf("end reason %v, want MAX_TTL_EXPIRED", reason)
			}
			for _, state := range e.out.states(id) {
				if state == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
					t.Fatalf("outbox history %v holds a PAUSED update after the end", e.out.states(id))
				}
			}
			// The persisted record converged to the terminal outcome.
			stored := loadStoredSandbox(t, e, id)
			if stored.State != tc.wantEndState || stored.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
				t.Fatalf("stored record state %v end reason %v, want %v MAX_TTL_EXPIRED", stored.State, stored.EndReason, tc.wantEndState)
			}
			if last := e.out.lastEntry(id); last.GetRevision().GetCounter() != stored.Revision {
				t.Fatalf("last update revision %v, stored revision %v", last.GetRevision(), stored.Revision)
			}
		})
	}
}
