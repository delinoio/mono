// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// exportedSnapshot creates a snapshot of a new sandbox, exports it and waits until
// it is EXPORTED.
func exportedSnapshot(t *testing.T, org *testenv.Org) string {
	t.Helper()
	ctx := context.Background()
	c := org.OwnerClient
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, c, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	snapID := plainSnapshot(t, org, sandboxID)
	if _, err := c.Snapshot.ExportSnapshot(ctx, connect.NewRequest(&ownsandv1.ExportSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID})); err != nil {
		t.Fatal(err)
	}
	testenv.Eventually(t, "snapshot exported", func() bool {
		s, err := c.Snapshot.GetSnapshot(ctx, connect.NewRequest(&ownsandv1.GetSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID}))
		return err == nil && s.Msg.GetSnapshot().GetExportState() == ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED
	})
	return snapID
}

// plainSnapshot creates a snapshot of sandboxID and waits until it is READY.
func plainSnapshot(t *testing.T, org *testenv.Org, sandboxID string) string {
	t.Helper()
	ctx := context.Background()
	c := org.OwnerClient
	snap, err := c.Snapshot.CreateSnapshot(ctx, connect.NewRequest(&ownsandv1.CreateSnapshotRequest{OrganizationId: org.ID, SandboxId: sandboxID}))
	if err != nil {
		t.Fatal(err)
	}
	snapID := snap.Msg.GetSnapshot().GetSnapshotId()
	testenv.Eventually(t, "snapshot ready", func() bool {
		s, err := c.Snapshot.GetSnapshot(ctx, connect.NewRequest(&ownsandv1.GetSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID}))
		return err == nil && s.Msg.GetSnapshot().GetState() == ownsandv1.SnapshotState_SNAPSHOT_STATE_READY
	})
	return snapID
}

func readySnapshotEntry(id string) *ownsandv1.SnapshotStateEntry {
	return &ownsandv1.SnapshotStateEntry{SnapshotId: id, State: ownsandv1.SnapshotState_SNAPSHOT_STATE_READY,
		GuestOs: ownsandv1.GuestOs_GUEST_OS_LINUX, HasMemoryState: true, SizeBytes: 3 << 20}
}

// copyDevices returns the device IDs of the snapshot_copies rows of a snapshot.
func copyDevices(t *testing.T, env *testenv.Env, snapID string) []string {
	t.Helper()
	rows, err := env.DB.Pool.Query(context.Background(), "SELECT device_id::text FROM snapshot_copies WHERE snapshot_id = $1 ORDER BY device_id", snapID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

// stateReportLogs returns the recovered_copies field of every agent_state_report
// log line of deviceID, oldest first.
func stateReportLogs(t *testing.T, env *testenv.Env, deviceID string) []int {
	t.Helper()
	out, err := parseStateReportLogs(env.Logs.String(), deviceID)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// parseStateReportLogs returns the recovered_copies field of every log record of
// deviceID whose msg is agent_state_report, oldest first. A record counts only
// when its decoded msg field equals agent_state_report, so the event name in
// another field or in a different message does not match. A matching record
// without recovered_copies is an error.
func parseStateReportLogs(logs string, deviceID string) ([]int, error) {
	var out []int
	for _, line := range bytes.Split([]byte(logs), []byte("\n")) {
		var rec struct {
			Msg             string `json:"msg"`
			DeviceID        string `json:"device_id"`
			RecoveredCopies *int   `json:"recovered_copies"`
		}
		if err := json.Unmarshal(line, &rec); err != nil || rec.Msg != "agent_state_report" || rec.DeviceID != deviceID {
			continue
		}
		if rec.RecoveredCopies == nil {
			return nil, fmt.Errorf("agent_state_report without recovered_copies: %s", line)
		}
		out = append(out, *rec.RecoveredCopies)
	}
	return out, nil
}

// waitForStartupReportLog waits for the device's startup report log and returns
// the count of reports already logged. The channel becomes live before the
// startup report is logged, so channel readiness alone cannot establish the
// baseline for an explicit report.
func waitForStartupReportLog(t *testing.T, env *testenv.Env, deviceID string) int {
	t.Helper()
	testenv.Eventually(t, "startup state report applied", func() bool { return len(stateReportLogs(t, env, deviceID)) > 0 })
	return len(stateReportLogs(t, env, deviceID))
}

// reportAndWait sends a state report of agent and returns its recovered copy
// count once the server logs the report.
func reportAndWait(t *testing.T, env *testenv.Env, agent *testenv.FakeAgent) int {
	t.Helper()
	before := waitForStartupReportLog(t, env, agent.Device.ID)
	agent.SendStateReport()
	testenv.Eventually(t, "explicit state report applied", func() bool { return len(stateReportLogs(t, env, agent.Device.ID)) > before })
	logs := stateReportLogs(t, env, agent.Device.ID)
	return logs[before]
}

func hasImportCommand(agent *testenv.FakeAgent, snapID string) bool {
	for _, c := range agent.Commands() {
		if c.GetImportSnapshot().GetSnapshot().GetSnapshotId() == snapID {
			return true
		}
	}
	return false
}

// TestStateReportRecoversImportedSnapshotCopy checks that a state report
// that lists a READY copy of an exported snapshot without a snapshot_copies
// row creates the row once, so a targeted create uses the copy without an
// import and DeleteSnapshot reaches the device.
func TestStateReportRecoversImportedSnapshotCopy(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	_, agent1 := setupAgent(t, env, org, nil)
	snapID := exportedSnapshot(t, org)
	dev2, agent2 := setupAgent(t, env, org, nil)
	c := org.OwnerClient

	// The import result was lost: the device holds the copy, the server has
	// no row.
	if got := copyDevices(t, env, snapID); len(got) != 0 {
		t.Fatalf("copy rows before the report = %v", got)
	}
	agent2.AddSnapshot(readySnapshotEntry(snapID))
	if n := reportAndWait(t, env, agent2); n != 1 {
		t.Fatalf("recovered_copies = %d, want 1", n)
	}
	if got := copyDevices(t, env, snapID); len(got) != 1 || got[0] != dev2.ID {
		t.Fatalf("copy rows after the report = %v, want [%s]", got, dev2.ID)
	}
	// Repeating the report leaves one row and recovers nothing.
	if n := reportAndWait(t, env, agent2); n != 0 {
		t.Fatalf("recovered_copies of the repeated report = %d, want 0", n)
	}
	if got := copyDevices(t, env, snapID); len(got) != 1 {
		t.Fatalf("copy rows after the repeated report = %v", got)
	}

	// A create that targets the device uses the copy and sends no import.
	req := createReq(org.ID)
	req.Source = &ownsandv1.SandboxSource{Source: &ownsandv1.SandboxSource_SnapshotId{SnapshotId: snapID}}
	devID := dev2.ID
	req.Placement = &ownsandv1.Placement{DeviceId: &devID}
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req)); err != nil {
		t.Fatalf("targeted create: %v", err)
	}
	agent2.WaitFor("create from snapshot", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetCreateSandbox().GetSnapshotId() == snapID
	})
	if hasImportCommand(agent2, snapID) {
		t.Fatal("the targeted create imported a snapshot that the device already holds")
	}

	// DeleteSnapshot reaches the connected device that holds the recovered copy.
	if _, err := c.Snapshot.DeleteSnapshot(ctx, connect.NewRequest(&ownsandv1.DeleteSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID})); err != nil {
		t.Fatal(err)
	}
	agent2.WaitFor("delete snapshot command", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetDeleteSnapshot().GetSnapshotId() == snapID
	})
	agent2.Eventually("local copy deleted", func() bool { return !agent2.HasSnapshot(snapID) })
	agent1.WaitFor("delete snapshot command of the original", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetDeleteSnapshot().GetSnapshotId() == snapID
	})
}

// TestStateReportOmittedCopyLosesRow checks that a tracked copy that a
// report omits still loses its row.
func TestStateReportOmittedCopyLosesRow(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	_, _ = setupAgent(t, env, org, nil)
	snapID := exportedSnapshot(t, org)
	dev2, agent2 := setupAgent(t, env, org, nil)
	agent2.AddSnapshot(readySnapshotEntry(snapID))
	reportAndWait(t, env, agent2)
	if got := copyDevices(t, env, snapID); len(got) != 1 || got[0] != dev2.ID {
		t.Fatalf("copy rows = %v", got)
	}
	agent2.ForgetSnapshot(snapID)
	if n := reportAndWait(t, env, agent2); n != 0 {
		t.Fatalf("recovered_copies = %d", n)
	}
	if got := copyDevices(t, env, snapID); len(got) != 0 {
		t.Fatalf("copy rows after the omitting report = %v", got)
	}
}

// TestStateReportOmissionRemovesOnlyTheOmittedDeviceCopy checks that the
// removal of an omitted copy is scoped to both the reporting device and the
// omitted snapshot: a report of dev2 that lists B only removes the
// dev2/A row, and keeps the dev2/B row of the same device and the other/A
// row of the same snapshot on another device.
func TestStateReportOmissionRemovesOnlyTheOmittedDeviceCopy(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	_, _ = setupAgent(t, env, org, nil)
	snapA := exportedSnapshot(t, org)
	snapB := exportedSnapshot(t, org)
	dev2, agent2 := setupAgent(t, env, org, nil)
	other, agentOther := setupAgent(t, env, org, nil)

	agent2.AddSnapshot(readySnapshotEntry(snapA))
	agent2.AddSnapshot(readySnapshotEntry(snapB))
	if n := reportAndWait(t, env, agent2); n != 2 {
		t.Fatalf("recovered_copies of dev2 = %d, want 2", n)
	}
	agentOther.AddSnapshot(readySnapshotEntry(snapA))
	if n := reportAndWait(t, env, agentOther); n != 1 {
		t.Fatalf("recovered_copies of the other device = %d, want 1", n)
	}
	wantA := []string{dev2.ID, other.ID}
	sort.Strings(wantA)
	if got := copyDevices(t, env, snapA); !slices.Equal(got, wantA) {
		t.Fatalf("copy rows of A before the omitting report = %v, want %v", got, wantA)
	}
	if got := copyDevices(t, env, snapB); !slices.Equal(got, []string{dev2.ID}) {
		t.Fatalf("copy rows of B before the omitting report = %v, want [%s]", got, dev2.ID)
	}

	// dev2 no longer lists A and still lists B.
	agent2.ForgetSnapshot(snapA)
	if n := reportAndWait(t, env, agent2); n != 0 {
		t.Fatalf("recovered_copies of the omitting report = %d, want 0", n)
	}
	if got := copyDevices(t, env, snapA); !slices.Equal(got, []string{other.ID}) {
		t.Fatalf("copy rows of A after the omitting report = %v, want [%s]", got, other.ID)
	}
	if got := copyDevices(t, env, snapB); !slices.Equal(got, []string{dev2.ID}) {
		t.Fatalf("copy rows of B after the omitting report = %v, want [%s]", got, dev2.ID)
	}
}

// TestStateReportCreatesNoCopyRow checks the cases in which a listed copy
// is not recovered: a snapshot of another organization, a removed device,
// a host with another operating system, a host with another architecture,
// and a snapshot that is not exported.
func TestStateReportCreatesNoCopyRow(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	// The original device holds a running sandbox for each of the subtests that
	// exports its own snapshot, so it needs more capacity than the default.
	_, _ = setupAgent(t, env, org, &ownsandv1.DeviceLimits{VcpuCount: 16, MemoryMib: 32768, DiskGib: 400, VcpuOvercommitPercent: 100})
	snapID := exportedSnapshot(t, org)

	t.Run("foreign organization", func(t *testing.T) {
		other := env.NewOrg("bob")
		_, foreign := setupAgent(t, env, other, nil)
		foreign.AddSnapshot(readySnapshotEntry(snapID))
		if n := reportAndWait(t, env, foreign); n != 0 {
			t.Fatalf("recovered_copies = %d", n)
		}
		if got := copyDevices(t, env, snapID); len(got) != 0 {
			t.Fatalf("copy rows = %v", got)
		}
	})

	// Each case differs from the exported snapshot's device (Linux/amd64) in
	// one field only, so dropping either the host OS or the architecture
	// comparison makes exactly one case recover a copy. Every case exports its
	// own snapshot, so a copy that a regression recovers in one case cannot
	// fail the other cases or the later subtests.
	for _, tc := range []struct {
		name   string
		hostOS ownsandv1.HostOs
		arch   ownsandv1.Arch
	}{
		{"incompatible host OS", ownsandv1.HostOs_HOST_OS_MACOS, ownsandv1.Arch_ARCH_AMD64},
		{"incompatible architecture", ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_ARM64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The device and the agent report setup failures on this subtest.
			dev := env.EnrollDeviceT(t, org.ID, org.OwnerClient, tc.hostOS, tc.arch)
			other := env.NewFakeAgentT(t, dev)
			other.HostOS, other.Arch = tc.hostOS, tc.arch
			exported := exportedSnapshot(t, org)
			other.AddSnapshot(readySnapshotEntry(exported))
			other.Connect()
			if n := reportAndWait(t, env, other); n != 0 {
				t.Fatalf("recovered_copies = %d", n)
			}
			if got := copyDevices(t, env, exported); len(got) != 0 {
				t.Fatalf("copy rows = %v", got)
			}
		})
	}

	t.Run("removed device", func(t *testing.T) {
		dev, removed := setupAgent(t, env, org, nil)
		if _, err := env.DB.Pool.Exec(ctx, "UPDATE devices SET state = $2 WHERE device_id = $1", dev.ID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED)); err != nil {
			t.Fatal(err)
		}
		removed.AddSnapshot(readySnapshotEntry(snapID))
		// The report of a removed device is a no-op: the server logs it as
		// removed, closes the channel without an acknowledgement and writes no
		// agent_state_report line, so wait for the removal line instead.
		removed.SendStateReport()
		testenv.Eventually(t, "state report of the removed device ignored", func() bool {
			for _, line := range bytes.Split([]byte(env.Logs.String()), []byte("\n")) {
				if bytes.Contains(line, []byte(`"agent_state_report_device_removed"`)) && bytes.Contains(line, []byte(dev.ID)) {
					return true
				}
			}
			return false
		})
		if got := copyDevices(t, env, snapID); len(got) != 0 {
			t.Fatalf("copy rows = %v", got)
		}
	})

	t.Run("not exported", func(t *testing.T) {
		created, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
		if err != nil {
			t.Fatal(err)
		}
		sandboxID := created.Msg.GetSandbox().GetSandboxId()
		waitState(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		local := plainSnapshot(t, org, sandboxID)
		_, other := setupAgent(t, env, org, nil)
		other.AddSnapshot(readySnapshotEntry(local))
		if n := reportAndWait(t, env, other); n != 0 {
			t.Fatalf("recovered_copies = %d", n)
		}
		if got := copyDevices(t, env, local); len(got) != 0 {
			t.Fatalf("copy rows = %v", got)
		}
	})
}

// The lock holder and the observer use dedicated connections, so the pool
// only serves the two waiting RPCs.
const copyRecoveryRaceMinPoolConns = 2

const reportSnapshotLock = "SELECT snapshot_id::text, organization_id::text, state, export_state,%FROM snapshots%ORDER BY snapshot_id FOR UPDATE"

// waitLockWaiters observes lock waits on a dedicated, bounded connection, so
// a saturated application pool cannot starve the observation.
func waitLockWaiters(t *testing.T, env *testenv.Env, want int) {
	t.Helper()
	waitForDatabaseLockWaiters(t, env, want)
}

// TestStateReportCopyRecoveryCommitOrder holds the snapshot row lock from a
// test transaction and queues a state report and a snapshot deletion behind
// it in both orders.
func TestStateReportCopyRecoveryCommitOrder(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*testenv.Env, *testenv.Org, *testenv.FakeAgent, string, pgx.Tx, int) {
		t.Helper()
		env := testenv.New(t)
		requireRacePoolCapacity(t, env.DB.Pool, copyRecoveryRaceMinPoolConns)
		org := env.NewOrg("alice")
		_, _ = setupAgent(t, env, org, nil)
		snapID := exportedSnapshot(t, org)
		_, agent2 := setupAgent(t, env, org, nil)
		agent2.AddSnapshot(readySnapshotEntry(snapID))
		before := waitForStartupReportLog(t, env, agent2.Device.ID)
		tx := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM snapshots WHERE snapshot_id = $1 FOR UPDATE", snapID)
		return env, org, agent2, snapID, tx, before
	}
	deleteSnapshot := func(t *testing.T, org *testenv.Org, snapID string) (<-chan error, context.CancelFunc) {
		t.Helper()
		return startCancelableFixtureLockWorker(t, "DeleteSnapshot", func(ctx context.Context) error {
			_, err := org.OwnerClient.Snapshot.DeleteSnapshot(ctx, connect.NewRequest(&ownsandv1.DeleteSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID}))
			return err
		})
	}

	t.Run("report commits first", func(t *testing.T) {
		env, org, agent2, snapID, tx, before := setup(t)
		holderPID := tx.Conn().PgConn().PID()
		agent2.SendStateReport()
		reportPID := waitForBlockedFixtureQuery(t, env, reportSnapshotLock, holderPID)
		done, cancelDelete := deleteSnapshot(t, org, snapID)
		waitForBlockedFixtureQuery(t, env, snapshotDeletionLock, reportPID)
		finishFixtureLock(t, "commit", tx.Commit)
		if err := awaitFixtureLockWorker(t, done, cancelDelete, "the snapshot deletion after the lock was released"); err != nil {
			t.Fatalf("delete snapshot: %v", err)
		}
		testenv.Eventually(t, "state report applied", func() bool { return len(stateReportLogs(t, env, agent2.Device.ID)) > before })
		if got := stateReportLogs(t, env, agent2.Device.ID)[before]; got != 1 {
			t.Fatalf("recovered_copies = %d, want 1", got)
		}
		// The deletion read the recovered row and recorded an event for the device.
		agent2.WaitFor("delete snapshot command", func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetCommand().GetDeleteSnapshot().GetSnapshotId() == snapID
		})
		agent2.Eventually("local copy deleted", func() bool { return !agent2.HasSnapshot(snapID) })
		if got := copyDevices(t, env, snapID); len(got) != 0 {
			t.Fatalf("copy rows after the deletion = %v", got)
		}
	})

	t.Run("deletion commits first", func(t *testing.T) {
		env, org, agent2, snapID, tx, before := setup(t)
		holderPID := tx.Conn().PgConn().PID()
		done, cancelDelete := deleteSnapshot(t, org, snapID)
		deletionPID := waitForBlockedFixtureQuery(t, env, snapshotDeletionLock, holderPID)
		agent2.SendStateReport()
		waitForBlockedFixtureQuery(t, env, reportSnapshotLock, deletionPID)
		finishFixtureLock(t, "commit", tx.Commit)
		if err := awaitFixtureLockWorker(t, done, cancelDelete, "the snapshot deletion after the lock was released"); err != nil {
			t.Fatalf("delete snapshot: %v", err)
		}
		testenv.Eventually(t, "state report applied", func() bool { return len(stateReportLogs(t, env, agent2.Device.ID)) > before })
		if got := stateReportLogs(t, env, agent2.Device.ID)[before]; got != 0 {
			t.Fatalf("recovered_copies = %d, want 0", got)
		}
		// The report finds no record: it creates no row and schedules the
		// stale-copy clean-up.
		agent2.WaitFor("delete snapshot command", func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetCommand().GetDeleteSnapshot().GetSnapshotId() == snapID
		})
		agent2.Eventually("local copy deleted", func() bool { return !agent2.HasSnapshot(snapID) })
		if got := copyDevices(t, env, snapID); len(got) != 0 {
			t.Fatalf("copy rows = %v", got)
		}
	})
}

// snapshotReportOutcome is the result of a state report transaction.
type snapshotReportOutcome struct {
	removed bool
	err     error
}

// reconcileAsync applies a state report of deviceID that lists snapID as a
// READY copy, without an agent channel, so the test controls when the
// transaction runs.
func reconcileAsync(t *testing.T, env *testenv.Env, deviceID, snapID string) <-chan snapshotReportOutcome {
	t.Helper()
	epoch, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	report := &ownsandv1.StateReport{StateEpoch: epoch, Snapshots: []*ownsandv1.SnapshotStateEntry{readySnapshotEntry(snapID)}}
	return startFixtureLockWorker(t, "state report", func(ctx context.Context) snapshotReportOutcome {
		removed, err := env.App.Service.ReconcileStateReportForTest(ctx, deviceID, report)
		return snapshotReportOutcome{removed: removed, err: err}
	})
}

func waitSnapshotReport(t *testing.T, done <-chan snapshotReportOutcome) snapshotReportOutcome {
	t.Helper()
	select {
	case out := <-done:
		requireNoDeadlock(t, "state report", out.err)
		if out.err != nil {
			t.Fatalf("state report transaction failed: %v", out.err)
		}
		return out
	case <-time.After(15 * time.Second):
		t.Fatal("the state report transaction did not finish")
		return snapshotReportOutcome{}
	}
}

// TestStateReportCopyRecoveryWithOrganizationDeletion starts a state report
// of device B that lists a copy of a snapshot exported from device A and
// an organization deletion together. The report locks the snapshot of
// device A, and the deletion removes device A (and so locks its exported
// snapshots) before it removes device B. If the report held the device row
// of B while it waited for that snapshot, the deletion would wait for B and
// the two transactions would deadlock. The test holds the device row of B
// so that the report and the deletion queue behind it, releases it, and
// expects both to finish without a deadlock.
func TestStateReportCopyRecoveryWithOrganizationDeletion(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	// The state report and the organization deletion wait together.
	requireRacePoolCapacity(t, env.DB.Pool, copyRecoveryRaceMinPoolConns)
	org := env.NewOrg("alice")
	_, _ = setupAgent(t, env, org, nil)
	snapID := exportedSnapshot(t, org)
	devB, _ := setupAgent(t, env, org, nil)

	holder := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", devB.ID)
	reported := reconcileAsync(t, env, devB.ID, snapID)
	reportPID := waitForBlockedFixtureQuery(t, env, reportDeviceLock, holder.Conn().PgConn().PID())
	deleteDone := startFixtureLockWorker(t, "DeleteOrganization", func(ctx context.Context) error {
		return deleteOrganizationWithContext(ctx, org)
	})
	waitForBlockedFixtureQuery(t, env, organizationUpdateLock, reportPID)
	finishFixtureLock(t, "roll back", holder.Rollback)

	waitSnapshotReport(t, reported)
	select {
	case err := <-deleteDone:
		requireNoDeadlock(t, "organization deletion", err)
		if err != nil {
			t.Fatalf("organization deletion: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the organization deletion did not finish")
	}
	logs := env.Logs.String()
	if strings.Contains(logs, "40P01") || strings.Contains(strings.ToLower(logs), "deadlock detected") {
		t.Fatalf("the server logged a deadlock:\n%s", logs)
	}
}

// deviceStateRow is the device columns that a state report of a device
// writes, so a test can prove that a report wrote nothing.
type deviceStateRow struct {
	state        int16
	stateEpoch   string
	lastSeenTime *time.Time
}

// readDeviceStateRow reads the state, state epoch and last seen time of a
// device row. A missing row or a failed read fails the test, so a deleted
// device cannot pass for an unchanged one.
func readDeviceStateRow(t *testing.T, env *testenv.Env, deviceID string) deviceStateRow {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	var row deviceStateRow
	if err := env.DB.Pool.QueryRow(ctx, "SELECT state, state_epoch, last_seen_time FROM devices WHERE device_id = $1", deviceID).
		Scan(&row.state, &row.stateEpoch, &row.lastSeenTime); err != nil {
		t.Fatalf("read the device row of %s: %v", deviceID, err)
	}
	return row
}

// requireDeviceStateRowEqual fails when a field of the device row differs.
func requireDeviceStateRowEqual(t *testing.T, got, want deviceStateRow) {
	t.Helper()
	if got.state != want.state {
		t.Fatalf("device state = %d, want %d", got.state, want.state)
	}
	if got.stateEpoch != want.stateEpoch {
		t.Fatalf("device state_epoch = %q, want %q", got.stateEpoch, want.stateEpoch)
	}
	if (got.lastSeenTime == nil) != (want.lastSeenTime == nil) || (got.lastSeenTime != nil && !got.lastSeenTime.Equal(*want.lastSeenTime)) {
		t.Fatalf("device last_seen_time = %v, want %v", got.lastSeenTime, want.lastSeenTime)
	}
}

// TestStateReportAfterOrganizationDeletionCommits holds the organization lock
// like a deletion, so that a state report that lists a copy waits for it
// before it takes any device or snapshot lock. After the deletion commits,
// the report finds no organization and changes nothing, like a report of a
// removed device. The device row of the report survives the organization
// deletion, so the test also checks that the report leaves its state, state
// epoch and last seen time as they were.
func TestStateReportAfterOrganizationDeletionCommits(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	_, _ = setupAgent(t, env, org, nil)
	snapID := exportedSnapshot(t, org)
	devB, _ := setupAgent(t, env, org, nil)

	deviceBefore := readDeviceStateRow(t, env, devB.ID)
	holder := holdFixtureLock(t, env.DB.Pool, organizationUpdateLock, org.ID)
	reported := reconcileAsync(t, env, devB.ID, snapID)
	// The report waits for the organization lock, before any device lock.
	waitForBlockedFixtureQuery(t, env, organizationShareLock, holder.Conn().PgConn().PID())

	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	if _, err := holder.Exec(ctx, "DELETE FROM organizations WHERE organization_id = $1", org.ID); err != nil {
		t.Fatal(err)
	}
	finishFixtureLock(t, "commit", holder.Commit)
	if out := waitSnapshotReport(t, reported); !out.removed {
		t.Fatal("the report that waited for the organization deletion was applied")
	}
	if got := copyDevices(t, env, snapID); len(got) != 0 {
		t.Fatalf("copy rows after the deletion = %v", got)
	}
	requireDeviceStateRowEqual(t, readDeviceStateRow(t, env, devB.ID), deviceBefore)
}
