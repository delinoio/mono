// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// requireReportedEntry checks that every entry that the manager can show to
// the control plane for the sandbox is the last published entry.
func requireReportedEntry(t *testing.T, e *env, id string, want *ownsandv1.SandboxStateEntry, when string) {
	t.Helper()
	check := func(source string, got *ownsandv1.SandboxStateEntry) {
		t.Helper()
		if got.GetState() != want.GetState() || got.GetRevision().GetCounter() != want.GetRevision().GetCounter() ||
			!got.GetIdleDeadline().AsTime().Equal(want.GetIdleDeadline().AsTime()) {
			t.Errorf("%s: %s = %v, want the last published entry %v", when, source, got, want)
		}
	}
	report := e.m.StateReport(1, nil)
	if len(report.GetSandboxes()) != 1 {
		t.Fatalf("%s: state report holds %d sandboxes, want 1", when, len(report.GetSandboxes()))
	}
	check("state report", report.GetSandboxes()[0])
	check("state entry", e.m.StateEntry(id))
	fence, ok := e.m.PauseResumeFenceEntry(id)
	if !ok {
		t.Fatalf("%s: pause or resume fence does not know the sandbox", when)
	}
	check("pause or resume fence", fence)
	entries := e.m.Entries()
	if len(entries) != 1 {
		t.Fatalf("%s: Entries holds %d sandboxes, want 1", when, len(entries))
	}
	check("entries", entries[0])
}

// TestMaxTTLAbortedPauseResumeStaysOutOfReports checks that a pause or resume
// whose saved record loses to the maximum TTL is never reported. The
// saved revision stays unpublished: a state report on reconnect shows the last
// published entry and no resend carries the saved revision until the end
// commits DELETING with a newer revision, including when the first teardown
// write fails.
func TestMaxTTLAbortedPauseResumeStaysOutOfReports(t *testing.T) {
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
			// A pause starts while the idle deadline (15 minutes) is ahead. A
			// resume renews the idle deadline of a paused sandbox to a time
			// after the maximum deadline (30 minutes), so it has to lose to
			// the maximum TTL too, and the pause is not idle-expired.
			start, duringSave := 10*time.Minute, 21*time.Minute
			if !pause {
				if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil {
					t.Fatal(err)
				}
				start, duringSave = 20*time.Minute, 11*time.Minute
			}
			e.clk.Advance(start)
			published := e.m.StateEntry(id)
			if sent := e.out.lastEntry(id); sent.GetRevision().GetCounter() != published.GetRevision().GetCounter() {
				t.Fatalf("last sent update %v, want the current entry %v", sent, published)
			}
			sentBefore := e.out.count()
			e.m.afterPauseResumeSave = func() { e.clk.Advance(duringSave) }
			var err error
			if pause {
				_, err = e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id})
			} else {
				_, err = e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id})
			}
			e.m.afterPauseResumeSave = nil
			if err == nil {
				t.Fatal("command succeeded although the maximum deadline passed during the save")
			}
			stored := loadStoredSandbox(t, e, id)
			if stored.Revision <= published.GetRevision().GetCounter() {
				t.Fatalf("stored revision %d does not exceed the published revision %d: the test did not save the unpublished record", stored.Revision, published.GetRevision().GetCounter())
			}
			if e.out.count() != sentBefore {
				t.Fatalf("outbox gained %d updates for the aborted command", e.out.count()-sentBefore)
			}
			// A reconnect right after the abort.
			requireReportedEntry(t, e, id, published, "after the abort")

			// The first teardown cannot write its revision. The resend must
			// still show the published entry and not the saved one.
			restore := breakFile(t, e.st.Path(store.AgentFile))
			e.tickAndWait()
			if e.out.count() != sentBefore {
				t.Fatalf("failed teardown sent %d updates", e.out.count()-sentBefore)
			}
			requireReportedEntry(t, e, id, published, "after the failed first teardown write")
			// A tick without resend waits for the failed end retry without
			// sending an update.
			e.tickAndWait()
			if e.out.count() != sentBefore {
				t.Fatalf("tick without resend sent %d updates", e.out.count()-sentBefore)
			}
			// A tick with resend keeps the last published entry visible
			// while the end retry cannot commit DELETING.
			e.m.Tick(ctx, true)
			e.m.bg.Wait()
			if e.out.count() != sentBefore+1 {
				t.Fatalf("resend after failed teardown sent %d updates, want 1", e.out.count()-sentBefore)
			}
			if resent := e.out.lastEntry(id); !proto.Equal(resent, published) {
				t.Fatalf("resend after failed teardown = %v, want the last published entry %v", resent, published)
			}
			for _, sent := range e.out.entriesOf(id) {
				if sent.GetRevision().GetCounter() == stored.Revision {
					t.Fatalf("resend published the unpublished revision %d: %v", stored.Revision, sent)
				}
			}
			requireReportedEntry(t, e, id, published, "after the resend")

			restore()
			e.tickAndWait()
			waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
			if reason := endReason(e.m, id); reason != maxReason {
				t.Fatalf("end reason %v, want MAX_TTL_EXPIRED", reason)
			}
			all := e.out.entriesOf(id)
			for _, sent := range all {
				if sent.GetRevision().GetCounter() == stored.Revision {
					t.Fatalf("update published the unpublished revision %d: %v", stored.Revision, sent)
				}
			}
			if !slices.ContainsFunc(all, func(sent *ownsandv1.SandboxStateEntry) bool { return proto.Equal(sent, published) }) {
				t.Fatalf("updates %v do not include the last published entry %v", all, published)
			}
			updates := all[len(all)-2:]
			if updates[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETING || updates[1].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED ||
				updates[1].GetEndReason() != maxReason {
				t.Fatalf("last updates %v, want DELETING then DELETED with MAX_TTL_EXPIRED", updates)
			}
			if updates[0].GetRevision().GetCounter() <= stored.Revision || updates[1].GetRevision().GetCounter() <= updates[0].GetRevision().GetCounter() {
				t.Fatalf("revisions %d and %d are not monotonic after the unpublished revision %d",
					updates[0].GetRevision().GetCounter(), updates[1].GetRevision().GetCounter(), stored.Revision)
			}
			requireTerminalState := e.m.StateReport(2, nil).GetSandboxes()
			if len(requireTerminalState) != 1 || requireTerminalState[0].GetRevision().GetCounter() != updates[1].GetRevision().GetCounter() ||
				requireTerminalState[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
				t.Fatalf("state report after the end = %v, want the DELETED entry %v", requireTerminalState, updates[1])
			}
		})
	}
}

// TestTickResendsRetryAndOrdinaryLiveSandboxes checks that a live sandbox
// whose end is due through the retry-before-deadline branch and an ordinary
// unacknowledged live sandbox keep their existing resend entries.
func TestTickResendsRetryAndOrdinaryLiveSandboxes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	retry := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	ordinary := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	retryEntry := e.m.StateEntry(retry)
	ordinaryEntry := e.m.StateEntry(ordinary)
	e.m.mu.Lock()
	e.m.sandboxes[retry].vmExitPending = true
	e.m.mu.Unlock()

	e.m.Tick(context.Background(), true)
	e.m.bg.Wait()
	foundRetry := false
	for _, sent := range e.out.entriesOf(retry) {
		if proto.Equal(sent, retryEntry) {
			foundRetry = true
			break
		}
	}
	if !foundRetry {
		t.Fatalf("updates %v do not include the retry resend %v", e.out.entriesOf(retry), retryEntry)
	}
	if got := e.out.lastEntry(ordinary); !proto.Equal(got, ordinaryEntry) {
		t.Fatalf("ordinary resend = %v, want %v", got, ordinaryEntry)
	}
}
