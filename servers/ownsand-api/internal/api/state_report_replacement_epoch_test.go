// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// laterEpoch returns an epoch that sorts above every epoch that the fixture
// device announced, which stands for the stored epoch of an agent whose clock
// stepped backward before it created its replacement epoch.
func laterEpoch(t *testing.T) string {
	t.Helper()
	return epochAt(t, time.Now().Add(48*time.Hour).UnixMilli())
}

func deviceAllocatedVCPUs(t *testing.T, f *stateReportLockFixture) int64 {
	t.Helper()
	dev, err := f.org.OwnerClient.Device.GetDevice(context.Background(), connect.NewRequest(&ownsandv1.GetDeviceRequest{
		OrganizationId: f.org.ID, DeviceId: f.dev.ID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	return dev.Msg.GetDevice().GetAllocation().GetVcpuTotalCount()
}

// storeSandboxRevision makes the stored revision of the fixture sandbox look
// like one that an earlier agent run wrote under epoch.
func storeSandboxRevision(t *testing.T, f *stateReportLockFixture, epoch string, counter int64) {
	t.Helper()
	if _, err := f.env.DB.Pool.Exec(context.Background(),
		"UPDATE sandboxes SET revision_epoch = $2, revision_counter = $3 WHERE sandbox_id = $1", f.sandboxID, epoch, counter); err != nil {
		t.Fatal(err)
	}
}

func endedEntry(f *stateReportLockFixture, state ownsandv1.SandboxState, reason ownsandv1.SandboxEndReason, epoch string, counter uint64) *ownsandv1.SandboxStateEntry {
	entry := f.agent.Sandbox(f.sandboxID)
	entry.State = state
	entry.EndReason = reason
	entry.Revision = &ownsandv1.SandboxRevision{Epoch: epoch, Counter: counter}
	return entry
}

// TestStateReportReplacementEpochBelowStoredEndsSandbox covers an agent that
// lost agent.json, kept its sandbox records and, after a backward clock step,
// announced a replacement epoch that sorts below the stored one. Its report of
// an ended sandbox must end the sandbox with the reported reason and release
// the reservation on the same report.
func TestStateReportReplacementEpochBelowStoredEndsSandbox(t *testing.T) {
	t.Parallel()
	f := newStateReportLockFixture(t)
	ctx := context.Background()
	stored := laterEpoch(t)
	storeSandboxRevision(t, f, stored, 7)
	if stored <= f.dev.Epoch {
		t.Fatalf("test epochs do not exercise the backward step: stored %s, replacement %s", stored, f.dev.Epoch)
	}
	if got := deviceAllocatedVCPUs(t, f); got == 0 {
		t.Fatal("the running sandbox reserves no vCPUs before the report")
	}

	entry := endedEntry(f, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED, f.dev.Epoch, 3)
	report := &ownsandv1.StateReport{StateEpoch: f.dev.Epoch, Sandboxes: []*ownsandv1.SandboxStateEntry{entry}}
	if removed, err := f.env.App.Service.ReconcileStateReportForTest(ctx, f.dev.ID, report); err != nil || removed {
		t.Fatalf("report: removed=%v err=%v", removed, err)
	}

	got := readSandboxRecord(t, f.env, f.sandboxID)
	if got.state != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || got.endReason != int16(ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED) {
		t.Fatalf("stored sandbox = %v/%d, want DELETED/IDLE_TTL_EXPIRED", got.state, got.endReason)
	}
	if got.epoch != f.dev.Epoch || got.counter != 3 {
		t.Fatalf("stored revision = %s/%d, want %s/3", got.epoch, got.counter, f.dev.Epoch)
	}
	if allocated := deviceAllocatedVCPUs(t, f); allocated != 0 {
		t.Fatalf("allocated vCPUs after the end report = %d, want 0", allocated)
	}
}

// TestStateReportReplacementEpochBelowStoredAppliesLiveState checks that a
// replacement epoch below the stored one also takes the live state of a
// retained sandbox, and that the next revision of that epoch orders by counter.
func TestStateReportReplacementEpochBelowStoredAppliesLiveState(t *testing.T) {
	t.Parallel()
	f := newStateReportLockFixture(t)
	ctx := context.Background()
	storeSandboxRevision(t, f, laterEpoch(t), 7)
	send := func(state ownsandv1.SandboxState, counter uint64) {
		t.Helper()
		report := &ownsandv1.StateReport{StateEpoch: f.dev.Epoch, Sandboxes: []*ownsandv1.SandboxStateEntry{endedEntry(f, state, 0, f.dev.Epoch, counter)}}
		if _, err := f.env.App.Service.ReconcileStateReportForTest(ctx, f.dev.ID, report); err != nil {
			t.Fatal(err)
		}
	}
	send(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 2)
	if got := readSandboxRecord(t, f.env, f.sandboxID); got.state != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || got.epoch != f.dev.Epoch || got.counter != 2 {
		t.Fatalf("after the replacement epoch: %v %s/%d, want PAUSED %s/2", got.state, got.epoch, got.counter, f.dev.Epoch)
	}
	// A replay with a lower counter of the same epoch is stale.
	send(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, 1)
	if got := readSandboxRecord(t, f.env, f.sandboxID); got.state != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED || got.counter != 2 {
		t.Fatalf("a stale counter changed the record to %v/%d, want PAUSED/2", got.state, got.counter)
	}
}

// TestStateReportStaleEpochBelowStoredStaysIgnored checks that only the epoch
// that the agent announced supersedes a higher stored epoch: a report entry of
// any other lower epoch, and a lower counter of the stored epoch, stay stale.
func TestStateReportStaleEpochBelowStoredStaysIgnored(t *testing.T) {
	t.Parallel()
	f := newStateReportLockFixture(t)
	ctx := context.Background()
	stored := laterEpoch(t)
	storeSandboxRevision(t, f, stored, 7)
	staleEpoch := epochAt(t, time.Now().Add(24*time.Hour).UnixMilli())
	if !(f.dev.Epoch < staleEpoch && staleEpoch < stored) {
		t.Fatalf("test epochs are not ordered: %s %s %s", f.dev.Epoch, staleEpoch, stored)
	}
	for name, entry := range map[string]*ownsandv1.SandboxStateEntry{
		"older epoch":          endedEntry(f, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED, staleEpoch, 99),
		"lower stored counter": endedEntry(f, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED, stored, 3),
	} {
		report := &ownsandv1.StateReport{StateEpoch: f.dev.Epoch, Sandboxes: []*ownsandv1.SandboxStateEntry{entry}}
		if _, err := f.env.App.Service.ReconcileStateReportForTest(ctx, f.dev.ID, report); err != nil {
			t.Fatal(err)
		}
		got := readSandboxRecord(t, f.env, f.sandboxID)
		if got.state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || got.epoch != stored || got.counter != 7 {
			t.Fatalf("%s changed the record to %v %s/%d, want RUNNING %s/7", name, got.state, got.epoch, got.counter, stored)
		}
	}
	if allocated := deviceAllocatedVCPUs(t, f); allocated == 0 {
		t.Fatal("a stale report released the reservation")
	}
}

// TestStateReportReplacementEpochKeepsEndedSandbox checks that a sandbox that
// already ended keeps its state and end reason when a later report of the
// replacement epoch lists it live.
func TestStateReportReplacementEpochKeepsEndedSandbox(t *testing.T) {
	t.Parallel()
	f := newStateReportLockFixture(t)
	ctx := context.Background()
	storeSandboxRevision(t, f, laterEpoch(t), 7)
	ended := &ownsandv1.StateReport{StateEpoch: f.dev.Epoch, Sandboxes: []*ownsandv1.SandboxStateEntry{
		endedEntry(f, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_RESTORE_FAILED, f.dev.Epoch, 1),
	}}
	if _, err := f.env.App.Service.ReconcileStateReportForTest(ctx, f.dev.ID, ended); err != nil {
		t.Fatal(err)
	}
	live := &ownsandv1.StateReport{StateEpoch: f.dev.Epoch, Sandboxes: []*ownsandv1.SandboxStateEntry{
		endedEntry(f, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, 0, f.dev.Epoch, 9),
	}}
	if _, err := f.env.App.Service.ReconcileStateReportForTest(ctx, f.dev.ID, live); err != nil {
		t.Fatal(err)
	}
	got := readSandboxRecord(t, f.env, f.sandboxID)
	if got.state != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || got.endReason != int16(ownsandv1.SandboxEndReason_SANDBOX_END_REASON_RESTORE_FAILED) {
		t.Fatalf("ended sandbox = %v/%d, want FAILED/RESTORE_FAILED", got.state, got.endReason)
	}
}

// TestSandboxUpdateReplacementEpochBelowStoredEndsSandbox covers the same
// recovery for an incremental update on the live channel: the agent
// authenticated with the replacement epoch, so its update of the ended sandbox
// applies without another reconnect, and a stale replay of the old epoch does
// not.
func TestSandboxUpdateReplacementEpochBelowStoredEndsSandbox(t *testing.T) {
	t.Parallel()
	f := newStateReportLockFixture(t)
	stored := laterEpoch(t)
	storeSandboxRevision(t, f, stored, 7)

	stale := endedEntry(f, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED, stored, 3)
	f.agent.SendUpdate(stale)
	f.agent.Heartbeat(1)
	f.agent.WaitFor("heartbeat acknowledgement", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 1 })
	if got := readSandboxRecord(t, f.env, f.sandboxID); got.state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || got.epoch != stored {
		t.Fatalf("a stale update changed the record to %v %s", got.state, got.epoch)
	}

	f.agent.SendUpdate(f.agent.SetSandbox(f.sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED))
	testenv.Eventually(t, "the ended sandbox", func() bool {
		return readSandboxRecord(t, f.env, f.sandboxID).state == ownsandv1.SandboxState_SANDBOX_STATE_DELETED
	})
	got := readSandboxRecord(t, f.env, f.sandboxID)
	if got.endReason != int16(ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED) || got.epoch != f.dev.Epoch {
		t.Fatalf("stored sandbox = reason %d epoch %s, want IDLE_TTL_EXPIRED under %s", got.endReason, got.epoch, f.dev.Epoch)
	}
	testenv.Eventually(t, "the released reservation", func() bool { return deviceAllocatedVCPUs(t, f) == 0 })
}
