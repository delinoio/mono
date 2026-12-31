// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// outboxLen returns the number of sandbox updates sent so far.
func (o *outbox) outboxLen() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.entries)
}

// TestPauseResumeRechecksMaxTTLAfterSave checks that the maximum TTL takes
// precedence over a pause or resume when the deadline passes while the new
// record is saved. The within-TTL case is the control.
func TestPauseResumeRechecksMaxTTLAfterSave(t *testing.T) {
	t.Parallel()
	for _, pause := range []bool{true, false} {
		for _, tc := range []struct {
			name       string
			duringSave time.Duration
			onTime     bool
		}{
			{name: "deadline passes during the save", duringSave: 11 * time.Minute},
			{name: "save completes within the deadline", duringSave: time.Minute, onTime: true},
		} {
			name := "resume"
			if pause {
				name = "pause"
			}
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				ctx := context.Background()
				e := newEnv(t)
				id := e.create(15*time.Minute, 30*time.Minute).GetSandboxId()
				if !pause {
					if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil {
						t.Fatal(err)
					}
				}
				// A pause starts while the idle deadline (15 minutes) is still
				// ahead. A resume of a paused sandbox renews the idle deadline
				// to a time after the maximum deadline (30 minutes).
				start, duringSave := 10*time.Minute, tc.duringSave
				if !pause {
					start = 20 * time.Minute
				} else if !tc.onTime {
					duringSave = 21 * time.Minute
				}
				e.clk.Advance(start)
				sentBefore := e.out.outboxLen()
				e.m.afterPauseResumeSave = func() { e.clk.Advance(duringSave) }

				var entry *ownsandv1.SandboxStateEntry
				var err error
				wantState := ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
				if pause {
					entry, err = e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id})
				} else {
					wantState = ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
					entry, err = e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id})
				}
				if tc.onTime {
					if err != nil || entry.GetState() != wantState {
						t.Fatalf("on-time command = %v, %v; want %v", entry, err, wantState)
					}
					if sent := e.out.outboxLen(); sent != sentBefore+1 {
						t.Fatalf("outbox holds %d updates, want %d", sent, sentBefore+1)
					}
					if last := e.out.lastEntry(id); last.GetState() != wantState || last.GetRevision().GetCounter() != entry.GetRevision().GetCounter() {
						t.Fatalf("last update %v, want %v", last, entry)
					}
					return
				}

				var commandErr *CommandError
				if !errors.As(err, &commandErr) || commandErr.Code != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || entry != nil {
					t.Fatalf("command = %v, %v; want ABORTED without an entry", entry, err)
				}
				if sent := e.out.outboxLen(); sent != sentBefore {
					t.Fatalf("outbox gained %d updates after the maximum deadline", sent-sentBefore)
				}
				// The normal TTL path ends the sandbox on the next tick.
				e.m.Tick(ctx, false)
				waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
				if reason := endReason(e.m, id); reason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
					t.Fatalf("end reason %v, want MAX_TTL_EXPIRED", reason)
				}
				stored := loadStoredSandbox(t, e, id)
				if stored.State != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || stored.EndReason != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
					t.Fatalf("stored record state %v end reason %v, want DELETED MAX_TTL_EXPIRED", stored.State, stored.EndReason)
				}
				// The manager saves the terminal record before it sends the
				// update of the same revision, and the state turns DELETED
				// between the two. Wait for the update instead of reading
				// the outbox at once.
				waitFor(t, func() bool { return e.out.lastEntry(id).GetRevision().GetCounter() == stored.Revision })
			})
		}
	}
}
