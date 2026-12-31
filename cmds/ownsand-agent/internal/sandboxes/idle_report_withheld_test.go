// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// onCollectedIdleReport runs during once, after Tick collected the pending idle
// report of the sandbox and before it publishes the report. It fails the test
// when the returned check runs and Tick did not collect such a report.
func onCollectedIdleReport(t *testing.T, e *env, id string, during func()) (requireRan func()) {
	t.Helper()
	ran := false
	e.m.beforeIdleReports = func(reports []idleReport) {
		e.m.beforeIdleReports = nil
		if !slices.ContainsFunc(reports, func(r idleReport) bool { return r.sb.rec.SandboxID == id }) {
			t.Fatalf("Tick did not collect an idle report for sandbox %q", id)
		}
		ran = true
		during()
	}
	return func() {
		t.Helper()
		if !ran {
			t.Fatal("Tick did not run the hook before publishing idle reports")
		}
	}
}

// TestCollectedIdleReportKeepsMaxTTLAbortedPauseResumeUnpublished checks that
// an idle report that Tick collected before a pause or resume cannot publish
// the record of that command when the maximum TTL passes while it is saved.
func TestCollectedIdleReportKeepsMaxTTLAbortedPauseResumeUnpublished(t *testing.T) {
	t.Parallel()
	const maxReason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
	for _, pause := range []bool{true, false} {
		name := "resume"
		if pause {
			name = "pause"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t)
			id := e.create(15*time.Minute, 30*time.Minute).GetSandboxId()
			e.clk.Advance(10 * time.Minute)
			// The activity leaves an idle report pending.
			e.m.Touch(id)
			duringSave := 21 * time.Minute
			if !pause {
				// The report stays pending while the sandbox is paused.
				if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil {
					t.Fatal(err)
				}
				e.clk.Advance(10 * time.Minute)
				duringSave = 11 * time.Minute
			}
			published := e.m.StateEntry(id)
			sentBefore := e.out.count()

			requireRan := onCollectedIdleReport(t, e, id, func() {
				e.m.afterPauseResumeSave = func() { e.clk.Advance(duringSave) }
				var err error
				if pause {
					_, err = e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id})
				} else {
					_, err = e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id})
				}
				e.m.afterPauseResumeSave = nil
				requireErrCode(t, err, ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "command across the maximum deadline")
			})
			e.m.Tick(ctx, false)
			requireRan()

			stored := loadStoredSandbox(t, e, id)
			if stored.Revision <= published.GetRevision().GetCounter() {
				t.Fatalf("stored revision %d does not exceed the published revision %d: the test did not save the unpublished record", stored.Revision, published.GetRevision().GetCounter())
			}
			if e.out.count() != sentBefore {
				t.Fatalf("outbox gained updates %v after the aborted command", e.out.entriesOf(id))
			}
			requireReportedEntry(t, e, id, published, "after the idle report")

			// A teardown that cannot write its revision leaves the saved record
			// unpublished, also for the resend.
			restore := breakFile(t, e.st.Path(store.AgentFile))
			e.m.Tick(ctx, true)
			e.m.bg.Wait()
			for _, sent := range e.out.entriesOf(id) {
				if sent.GetRevision().GetCounter() >= stored.Revision {
					t.Fatalf("resend published the unpublished record: %v", sent)
				}
			}
			requireReportedEntry(t, e, id, published, "after the failed first teardown write")
			sentBefore = e.out.count()

			restore()
			e.tickAndWait()
			waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
			updates := e.out.entriesOf(id)
			updates = updates[len(updates)-(e.out.count()-sentBefore):]
			if len(updates) != 2 ||
				updates[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETING ||
				updates[1].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED ||
				updates[1].GetEndReason() != maxReason {
				t.Fatalf("updates of the end %v, want DELETING then DELETED with MAX_TTL_EXPIRED", updates)
			}
			if updates[0].GetRevision().GetCounter() <= stored.Revision || updates[1].GetRevision().GetCounter() <= updates[0].GetRevision().GetCounter() {
				t.Fatalf("revisions %d and %d are not monotonic after the unpublished revision %d",
					updates[0].GetRevision().GetCounter(), updates[1].GetRevision().GetCounter(), stored.Revision)
			}
		})
	}
}

// TestCollectedIdleReportRetriesWithoutWithheldRecord checks that, with the
// same setup and no pause or resume, the collected report is published with a
// new revision and is retried after a failed revision save.
func TestCollectedIdleReportRetriesWithoutWithheldRecord(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	id := e.create(15*time.Minute, 30*time.Minute).GetSandboxId()
	e.clk.Advance(10 * time.Minute)
	e.m.Touch(id)
	published := e.m.StateEntry(id)
	sentBefore := e.out.count()

	var restore func()
	requireRan := onCollectedIdleReport(t, e, id, func() {
		restore = breakFile(t, e.st.Path(store.AgentFile))
	})
	e.m.Tick(ctx, false)
	requireRan()
	if e.out.count() != sentBefore {
		t.Fatalf("outbox gained updates %v without a saved revision", e.out.entriesOf(id))
	}

	restore()
	e.m.Tick(ctx, false)
	if e.out.count() != sentBefore+1 {
		t.Fatalf("outbox gained %d updates on the retry, want 1", e.out.count()-sentBefore)
	}
	sent := e.out.lastEntry(id)
	if sent.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING ||
		sent.GetRevision().GetCounter() <= published.GetRevision().GetCounter() ||
		!sent.GetIdleDeadline().AsTime().Equal(published.GetIdleDeadline().AsTime()) {
		t.Fatalf("idle report %v, want the moved idle deadline of %v with a newer revision", sent, published)
	}
}
