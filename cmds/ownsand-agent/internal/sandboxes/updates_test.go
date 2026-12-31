// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestAcksDropEndedRecords(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	ctx := context.Background()
	del, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id})
	if err != nil {
		t.Fatal(err)
	}
	path := e.st.Path(store.SandboxesDir, id+".json")
	// A stale acknowledgement keeps the record.
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: &ownsandv1.SandboxRevision{Epoch: e.m.Epoch(), Counter: del.GetRevision().GetCounter() - 1}})
	if _, ok := e.m.State(id); !ok {
		t.Fatal("record dropped by a stale ack")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("record file after a stale ack: %v", err)
	}
	count := e.out.count()
	e.m.Tick(ctx, true)
	if e.out.count() != count+1 || !proto.Equal(e.out.lastEntry(id), del) {
		t.Fatal("stale ack suppressed the current revision's resend")
	}
	report := e.m.StateReport(1, nil)
	if len(report.GetSandboxes()) != 1 || report.GetStateEpoch() != e.m.Epoch() {
		t.Fatalf("report %v", report)
	}
	e.m.AckStateReport(&ownsandv1.StateReportAck{ReportSequence: 1, Sandboxes: []*ownsandv1.SandboxUpdateAck{{SandboxId: id, Revision: del.GetRevision()}}})
	if _, ok := e.m.State(id); ok {
		t.Fatal("ended record kept after the acknowledgement")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("ended record file should be absent: %v", err)
	}
}

// blockRecordRemoval moves the saved file aside and blocks its path with a
// nonempty directory. The fault also works when the tests run as root.
func blockRecordRemoval(t *testing.T, st *store.Store, id string) func() {
	t.Helper()
	path := st.Path(store.SandboxesDir, id+".json")
	saved := filepath.Join(t.TempDir(), "record.json")
	if err := os.Rename(path, saved); err != nil {
		t.Fatal(err)
	}
	blockRecord(t, st, id)
	return func() {
		unblockRecord(t, st, id)
		if err := os.Rename(saved, path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAcksDropEndedRecordsRetryRemoval(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		ackReport bool
		missing   bool
	}{
		{name: "update ack"},
		{name: "full report ack", ackReport: true},
		{name: "file already missing at retry", missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t)
			id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
			end, err := e.m.Delete(ctx, &ownsandv1.DeleteSandboxCommand{SandboxId: id})
			if err != nil {
				t.Fatal(err)
			}
			e.m.StateReport(1, nil)
			restore := blockRecordRemoval(t, e.st, id)
			if tc.ackReport {
				e.m.AckStateReport(&ownsandv1.StateReportAck{ReportSequence: 1})
			} else {
				e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: end.GetRevision()})
			}

			count := e.out.count()
			e.m.Tick(ctx, true)
			if e.out.count() != count || len(e.m.Entries()) != 0 || len(e.m.StateReport(2, nil).GetSandboxes()) != 0 {
				t.Fatal("acknowledged terminal record remains visible while removal is pending")
			}
			if _, ok := e.m.recordRemovals[id]; !ok {
				t.Fatal("a second removal error lost the retry")
			}

			restore()
			path := e.st.Path(store.SandboxesDir, id+".json")
			if tc.missing {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			e.m.Tick(ctx, false)
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("terminal record should be absent after the retry: %v", err)
			}
			if _, ok := e.m.recordRemovals[id]; ok {
				t.Fatal("completed removal is still pending")
			}
			e.restart()
			if len(e.m.StateReport(1, nil).GetSandboxes()) != 0 {
				t.Fatal("removed terminal record returned after restart")
			}
		})
	}
}

func TestAcksDropEndedRecordsPreserveReplacementMarker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newEnv(t)
	cmd := e.createCmd(1, time.Hour, 2*time.Hour)
	id := cmd.GetSandboxId()
	if _, err := e.m.Create(ctx, cmd); err != nil {
		t.Fatal(err)
	}
	deleteCmd := &ownsandv1.DeleteSandboxCommand{SandboxId: id}
	end, err := e.m.Delete(ctx, deleteCmd)
	if err != nil {
		t.Fatal(err)
	}
	e.m.StateReport(1, nil)
	restore := blockRecordRemoval(t, e.st, id)
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: end.GetRevision()})

	_, err = e.m.Delete(ctx, deleteCmd)
	requireInternal(t, err)
	if _, ok := e.m.recordRemovals[id]; !ok {
		t.Fatal("a failed replacement save canceled the removal")
	}
	restore()
	marker, err := e.m.Delete(ctx, deleteCmd)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := e.m.recordRemovals[id]; ok {
		t.Fatal("the saved replacement marker did not cancel the removal")
	}
	e.m.AckStateReport(&ownsandv1.StateReportAck{ReportSequence: 1})
	count := e.out.count()
	e.m.Tick(ctx, true)
	if e.out.count() != count+1 || !proto.Equal(e.out.lastEntry(id), marker) {
		t.Fatal("old full-report acknowledgement suppressed the replacement revision")
	}
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: marker.GetRevision()})
	e.m.Tick(ctx, false)
	e.restart()
	var createErr *CommandError
	if _, err := e.m.Create(ctx, cmd); !errors.As(err, &createErr) || createErr.Code != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("late create should be rejected by the saved delete marker: %v", err)
	}
}

func TestResendAndIdleReports(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const idleTTL = 10 * time.Minute
	created := e.create(idleTTL, 2*time.Hour)
	id := created.GetSandboxId()
	n := e.out.count()
	e.m.Tick(context.Background(), true)
	if e.out.count() != n+1 {
		t.Fatalf("resend: %d entries, want %d", e.out.count(), n+1)
	}
	resent := e.out.lastEntry(id)
	if !proto.Equal(resent, created) {
		t.Fatalf("resent update %v, want %v", resent, created)
	}
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: resent.GetRevision()})
	n = e.out.count()

	e.clk.Advance(10 * time.Second)
	e.m.Touch(id)
	wantDeadline := e.clk.Now().Add(idleTTL)
	e.m.Tick(context.Background(), true)
	if e.out.count() != n+1 {
		t.Fatalf("moved idle deadline: %d entries, want %d", e.out.count(), n+1)
	}
	got := e.out.lastEntry(id)
	if got.GetRevision().GetCounter() <= resent.GetRevision().GetCounter() {
		t.Fatalf("revision %d, want newer than %d", got.GetRevision().GetCounter(), resent.GetRevision().GetCounter())
	}
	if !got.GetIdleDeadline().AsTime().Equal(wantDeadline) {
		t.Fatalf("idle deadline %v, want %v", got.GetIdleDeadline().AsTime(), wantDeadline)
	}

	e.clk.Advance(10 * time.Second)
	e.m.Touch(id)
	wantDeadline = e.clk.Now().Add(idleTTL)
	e.m.Tick(context.Background(), false)
	if e.out.count() != n+1 {
		t.Fatal("idle deadline reported twice within a minute")
	}
	e.clk.Advance(50 * time.Second)
	e.m.Tick(context.Background(), false)
	if e.out.count() != n+2 {
		t.Fatalf("idle deadline at the one-minute boundary: %d entries, want %d", e.out.count(), n+2)
	}
	if deadline := e.out.lastEntry(id).GetIdleDeadline().AsTime(); !deadline.Equal(wantDeadline) {
		t.Fatalf("idle deadline %v, want %v", deadline, wantDeadline)
	}
}

// count returns the number of entries sent so far.
func (o *outbox) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.entries)
}

// lastEntry returns the newest outbox entry of the sandbox.
func (o *outbox) lastEntry(id string) *ownsandv1.SandboxStateEntry {
	o.mu.Lock()
	defer o.mu.Unlock()
	for i := len(o.entries) - 1; i >= 0; i-- {
		if o.entries[i].GetSandboxId() == id {
			return o.entries[i]
		}
	}
	return nil
}

// requireTerminalResend checks that every resend Tick sends the unacknowledged
// terminal entry of the sandbox again, with the given state and end reason.
func requireTerminalResend(t *testing.T, e *env, id string, state ownsandv1.SandboxState, reason ownsandv1.SandboxEndReason) {
	t.Helper()
	// The record turns terminal before the end sends its update.
	waitFor(t, func() bool { return e.out.lastEntry(id).GetState() == state })
	for i := 0; i < 3; i++ {
		n := e.out.count()
		e.m.Tick(context.Background(), true)
		if e.out.count() != n+1 {
			t.Fatalf("resend %d: %d entries, want %d", i, e.out.count(), n+1)
		}
		got := e.out.lastEntry(id)
		if got.GetState() != state || got.GetEndReason() != reason {
			t.Fatalf("resend %d: state %v end reason %v, want %v %v", i, got.GetState(), got.GetEndReason(), state, reason)
		}
	}
}

// TestResendTerminalUpdateAfterDelete checks that Tick resends the
// unacknowledged terminal update of a deleted sandbox until the control plane
// acknowledges it, and then stops.
func TestResendTerminalUpdateAfterDelete(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	del, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
	if err != nil {
		t.Fatal(err)
	}
	requireTerminalResend(t, e, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER)
	// The acknowledgement drops the record, so nothing is resent.
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: del.GetRevision()})
	n := e.out.count()
	e.m.Tick(context.Background(), true)
	if e.out.count() != n {
		t.Fatal("acknowledged terminal update resent")
	}
}

func TestResendTerminalUpdateAfterTTL(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	e.clk.Advance(11 * time.Minute)
	e.m.Tick(context.Background(), false)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	requireTerminalResend(t, e, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED)
}

func TestResendTerminalUpdateAfterLostVM(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(time.Hour, 2*time.Hour).GetSandboxId()
	e.stopVM(id)
	waitState(t, e.m, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	requireTerminalResend(t, e, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE)
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: e.out.lastEntry(id).GetRevision()})
	n := e.out.count()
	e.m.Tick(context.Background(), true)
	if e.out.count() != n {
		t.Fatal("acknowledged lost-VM update resent")
	}
}

// TestResendSkipsSandboxWhoseEndIsRunning checks that Tick sends no terminal
// update for a sandbox whose VM stop has not returned, and starts no second
// end for it.
func TestResendSkipsSandboxWhoseEndIsRunning(t *testing.T) {
	t.Parallel()
	const waitTimeout = 5 * time.Second

	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	e.rt.mu.Lock()
	e.rt.deleteStarted = make(chan struct{})
	e.rt.deleteBlock = make(chan struct{})
	started, block := e.rt.deleteStarted, e.rt.deleteBlock
	e.rt.mu.Unlock()
	release := sync.OnceFunc(func() { close(block) })
	done := make(chan struct{})
	// Release and join the delete worker before the manager and store clean up.
	t.Cleanup(func() {
		release()
		select {
		case <-done:
		case <-time.After(waitTimeout):
			t.Error("timed out waiting for sandbox Delete during cleanup")
		}
	})

	// Closing done publishes deleteErr and lets cleanup observe completion too.
	var deleteErr error
	go func() {
		_, deleteErr = e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
		close(done)
	}()
	select {
	case <-started:
	case <-done:
		t.Fatalf("sandbox Delete returned before runtime entry: %v", deleteErr)
	case <-time.After(waitTimeout):
		t.Fatal("timed out waiting for sandbox Delete to enter the runtime")
	}
	n := e.out.count()
	e.clk.Advance(11 * time.Minute)
	e.m.Tick(context.Background(), true)
	if e.out.count() != n {
		t.Fatalf("Tick sent %d entries while the end was running", e.out.count()-n)
	}
	if s, _ := e.m.State(id); s != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("state %v, want DELETING", s)
	}
	e.rt.mu.Lock()
	calls := e.rt.deleteCalls
	e.rt.mu.Unlock()
	if calls != 1 {
		t.Fatalf("%d runtime Delete calls while the end was running, want 1", calls)
	}
	release()
	select {
	case <-done:
		if deleteErr != nil {
			t.Fatal(deleteErr)
		}
	case <-time.After(waitTimeout):
		t.Fatal("timed out waiting for sandbox Delete to finish after releasing the runtime")
	}
	requireTerminalResend(t, e, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER)
}

// TestIdleReportRetriesAfterRevisionWriteFailure checks that a failed revision
// write keeps the idle-deadline report pending: a later tick publishes the
// current deadline with a newer revision after storage recovers, without
// another activity event, and a successful report still follows the throttle.
func TestIdleReportRetriesAfterRevisionWriteFailure(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const idleTTL = 10 * time.Minute
	id := e.create(idleTTL, 2*time.Hour).GetSandboxId()
	acked := e.out.lastEntry(id)
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: acked.GetRevision()})
	n := e.out.count()

	e.clk.Advance(30 * time.Second)
	e.m.Touch(id)
	wantDeadline := e.clk.Now().Add(idleTTL)

	// A directory in place of agent.json makes the revision write fail: the
	// store cannot read the file that holds the revision counter. The fault
	// does not depend on directory permissions, which neither block file
	// creation on Windows nor apply to root, and the sandbox record directory
	// stays writable, so only the revision persistence fails.
	agentFile := e.st.Path(store.AgentFile)
	savedAgentFile := agentFile + ".saved"
	if err := os.Rename(agentFile, savedAgentFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(agentFile, 0o700); err != nil {
		t.Fatal(err)
	}
	// restoreAgentFile puts agent.json back; it is idempotent so that the
	// cleanup also covers a failed assertion before the explicit restore.
	restoreAgentFile := func() {
		if _, err := os.Stat(savedAgentFile); err != nil {
			return
		}
		if err := os.Remove(agentFile); err != nil {
			t.Error(err)
			return
		}
		if err := os.Rename(savedAgentFile, agentFile); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(restoreAgentFile)
	e.m.Tick(context.Background(), false)
	if e.out.count() != n {
		t.Fatal("idle deadline reported although the revision write failed")
	}
	restoreAgentFile()

	// Storage recovered; no new Touch. The next tick retries.
	e.m.Tick(context.Background(), false)
	if e.out.count() != n+1 {
		t.Fatalf("idle deadline not retried after recovery: %d entries, want %d", e.out.count(), n+1)
	}
	got := e.out.lastEntry(id)
	if got.GetRevision().GetCounter() <= acked.GetRevision().GetCounter() {
		t.Fatalf("revision %d, want newer than %d", got.GetRevision().GetCounter(), acked.GetRevision().GetCounter())
	}
	if !got.GetIdleDeadline().AsTime().Equal(wantDeadline) {
		t.Fatalf("idle deadline %v, want %v", got.GetIdleDeadline().AsTime(), wantDeadline)
	}

	// The successful report starts the one-minute throttle.
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: got.GetRevision()})
	e.clk.Advance(10 * time.Second)
	e.m.Touch(id)
	wantDeadline = e.clk.Now().Add(idleTTL)
	e.m.Tick(context.Background(), false)
	if e.out.count() != n+1 {
		t.Fatal("idle deadline reported again within a minute of a successful report")
	}
	e.clk.Advance(50 * time.Second)
	e.m.Tick(context.Background(), false)
	if e.out.count() != n+2 {
		t.Fatalf("idle deadline at the one-minute boundary: %d entries, want %d", e.out.count(), n+2)
	}
	if deadline := e.out.lastEntry(id).GetIdleDeadline().AsTime(); !deadline.Equal(wantDeadline) {
		t.Fatalf("idle deadline %v, want %v", deadline, wantDeadline)
	}
}

// TestIdleReportRetriesAfterRecordSaveFailure checks that an idle report whose
// record save fails leaves the previous revision, idle deadline and
// acknowledgement state visible, and that a later tick publishes the current
// deadline with a newer revision.
func TestIdleReportRetriesAfterRecordSaveFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		acked bool
	}{
		{name: "acknowledged", acked: true},
		{name: "unacknowledged", acked: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			const idleTTL = 10 * time.Minute
			id := e.create(idleTTL, 2*time.Hour).GetSandboxId()
			previous := e.out.lastEntry(id)
			if tc.acked {
				e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: previous.GetRevision()})
			}
			n := e.out.count()

			e.clk.Advance(30 * time.Second)
			e.m.Touch(id)
			wantDeadline := e.clk.Now().Add(idleTTL)

			// A directory in place of the record file makes the record save
			// fail, while the revision counter in agent.json still persists.
			recordFile := e.st.Path(store.SandboxesDir, id+".json")
			if err := os.Remove(recordFile); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(recordFile, 0o700); err != nil {
				t.Fatal(err)
			}
			checkPrevious := func(name string, got *ownsandv1.SandboxStateEntry) {
				t.Helper()
				if got.GetRevision().GetCounter() != previous.GetRevision().GetCounter() || got.GetState() != previous.GetState() ||
					!got.GetIdleDeadline().AsTime().Equal(previous.GetIdleDeadline().AsTime()) {
					t.Errorf("%s: revision %d, state %v, idle deadline %v; want %d, %v, %v", name,
						got.GetRevision().GetCounter(), got.GetState(), got.GetIdleDeadline().AsTime(),
						previous.GetRevision().GetCounter(), previous.GetState(), previous.GetIdleDeadline().AsTime())
				}
			}
			// Two failed attempts: a retry keeps the same record visible.
			e.m.Tick(context.Background(), false)
			e.m.Tick(context.Background(), false)
			if e.out.count() != n {
				t.Fatalf("idle deadline reported although the record save failed: %v", e.out.lastEntry(id))
			}
			e.m.Tick(context.Background(), true)
			wantResent := 0
			if !tc.acked {
				wantResent = 1
				checkPrevious("resend", e.out.lastEntry(id))
			}
			if got := e.out.count() - n; got != wantResent {
				t.Fatalf("resend sent %d entries, want %d", got, wantResent)
			}
			checkPrevious("state entry", e.m.StateEntry(id))
			report := e.m.StateReport(1, nil)
			if len(report.GetSandboxes()) != 1 {
				t.Fatalf("state report %v", report)
			}
			checkPrevious("state report", report.GetSandboxes()[0])
			if t.Failed() {
				return
			}
			n = e.out.count()

			// Storage recovered; no new Touch. The next tick retries once.
			if err := os.Remove(recordFile); err != nil {
				t.Fatal(err)
			}
			e.m.Tick(context.Background(), false)
			if e.out.count() != n+1 {
				t.Fatalf("idle deadline not retried after recovery: %d entries, want %d", e.out.count(), n+1)
			}
			got := e.out.lastEntry(id)
			if got.GetRevision().GetCounter() <= previous.GetRevision().GetCounter() || !got.GetIdleDeadline().AsTime().Equal(wantDeadline) {
				t.Fatalf("retried report: revision %d, idle deadline %v; want newer than %d, %v",
					got.GetRevision().GetCounter(), got.GetIdleDeadline().AsTime(), previous.GetRevision().GetCounter(), wantDeadline)
			}
			data, err := os.ReadFile(recordFile)
			if err != nil {
				t.Fatal(err)
			}
			var saved Record
			if err := json.Unmarshal(data, &saved); err != nil {
				t.Fatal(err)
			}
			if saved.Revision != got.GetRevision().GetCounter() || !saved.IdleDeadline.Equal(wantDeadline) {
				t.Fatalf("saved record: revision %d, idle deadline %v", saved.Revision, saved.IdleDeadline)
			}
			if entry := e.m.StateEntry(id); entry.GetRevision().GetCounter() != saved.Revision {
				t.Fatalf("state entry after recovery: revision %d, want %d", entry.GetRevision().GetCounter(), saved.Revision)
			}
		})
	}
}

// TestIdleReportSkipsAcknowledgedTerminalRecord checks that an idle report
// that Tick collected cannot publish a revision or recreate the record file of
// a sandbox that ended and was acknowledged before the report ran.
func TestIdleReportSkipsAcknowledgedTerminalRecord(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: e.out.lastEntry(id).GetRevision()})
	e.m.Touch(id)

	var updatesAfterAck int
	e.m.beforeIdleReports = func(reports []idleReport) {
		e.m.beforeIdleReports = nil
		if !slices.ContainsFunc(reports, func(report idleReport) bool {
			return report.sb.rec.SandboxID == id
		}) {
			t.Fatalf("Tick did not collect an idle report for sandbox %q", id)
		}
		del, err := e.m.Delete(context.Background(), &ownsandv1.DeleteSandboxCommand{SandboxId: id})
		if err != nil {
			t.Fatal(err)
		}
		e.m.AckSandboxUpdate(&ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: del.GetRevision()})
		updatesAfterAck = e.out.count()
	}
	e.m.Tick(context.Background(), false)

	if e.m.beforeIdleReports != nil {
		t.Fatal("Tick did not run the hook before publishing idle reports")
	}
	if got := e.out.count(); got != updatesAfterAck {
		t.Fatalf("outbox has %d updates after Tick, want %d", got, updatesAfterAck)
	}
	if _, ok := e.m.State(id); ok {
		t.Fatal("acknowledged terminal record kept")
	}
	if _, err := os.Stat(e.st.Path(store.SandboxesDir, id+".json")); !os.IsNotExist(err) {
		t.Fatalf("record file recreated by a stale idle report: %v", err)
	}
	if got := e.out.lastEntry(id); got.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("last update state %v, want DELETED", got.GetState())
	}
	e.restart()
	if _, ok := e.m.State(id); ok {
		t.Fatal("restarted manager loaded the dropped record")
	}
}
