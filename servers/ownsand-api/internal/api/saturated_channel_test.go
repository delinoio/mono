// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// saturationQueueFullWait is the shortened queue-full wait of these tests.
const saturationQueueFullWait = 300 * time.Millisecond

// saturationConfirmations is the number of consecutive timed-out fill sends
// that saturate requires before it reports a full queue.
const saturationConfirmations = 4

// committedStateQueueFullWait is the queue-full wait of the tests that cancel
// their request themselves. It is far longer than the tests, so a command
// send on the saturated channel waits for room that never comes until the
// test cancels the request, and the channel never closes on its own.
const committedStateQueueFullWait = 30 * time.Second

// rpcTimeout bounds the wait for a canceled RPC to return.
const rpcTimeout = 10 * time.Second

// failRPCAfterCommit calls rpc in a goroutine with a cancellable context,
// waits until committed reports the state that the request commits before it
// blocks on the saturated channel, then cancels the request and returns the
// RPC error. The wait for the committed state polls through the caller's
// own clients, so it does not depend on the request context or on how fast
// the request authorizes and writes. The channel must be saturated, and its
// queue-full wait must be longer than the test (committedStateQueueFullWait),
// so the send is still waiting for room when the cancellation arrives. The
// cancellation is also registered for cleanup.
func failRPCAfterCommit(t *testing.T, what string, rpc func(ctx context.Context) error, committed func() bool) error {
	t.Helper()
	rpcCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	rpcDone := make(chan error, 1)
	go func() { rpcDone <- rpc(rpcCtx) }()
	testenv.Eventually(t, what+" committed", committed)
	cancel()
	var err error
	select {
	case err = <-rpcDone:
	case <-time.After(rpcTimeout):
		t.Fatalf("%s did not return after its request was canceled", what)
	}
	if err == nil {
		t.Fatalf("%s on a saturated channel succeeded", what)
	}
	return err
}

// exportFailsAfterClaim calls ExportSnapshot on a saturated channel, waits
// until the handler dispatches the export command, then cancels the request,
// so the command send fails before enqueue and the handler reaches its
// send-failure compensation.
func exportFailsAfterClaim(t *testing.T, env *testenv.Env, c *testenv.Clients, orgID, snapshotID string) {
	t.Helper()
	exportErrorAfterClaim(t, env, c, orgID, snapshotID, func(ctx context.Context) error {
		_, err := c.Snapshot.ExportSnapshot(ctx, connect.NewRequest(&ownsandv1.ExportSnapshotRequest{OrganizationId: orgID, SnapshotId: snapshotID}))
		return err
	})
}

// exportErrorAfterClaim runs export on a saturated channel and cancels its
// request only after the handler entered the dispatch phase of the new
// attempt: the claim is visible as EXPORTING and the handler logged
// export_started for the snapshot, which it does only after the claim
// transaction committed and before the command send. A cancellation any
// earlier could hit the claim transaction instead, which takes the
// claim-commit recovery path (exportClaimCommitFailed) and not the
// send-failure path that the callers assert. The snapshot may have earlier
// attempts, so the wait is for one more export_started record than the
// logs held when the request started.
func exportErrorAfterClaim(t *testing.T, env *testenv.Env, c *testenv.Clients, orgID, snapshotID string, export func(context.Context) error) error {
	t.Helper()
	startedBefore := len(snapshotExportLogs(env, snapshotID, "export_started"))
	return failRPCAfterCommit(t, "ExportSnapshot", export, func() bool {
		return snapshotExportState(t, c, orgID, snapshotID) == ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING &&
			len(snapshotExportLogs(env, snapshotID, "export_started")) > startedBefore
	})
}

// saturationSetupTimeout bounds the setup of saturate. The setup fails with
// a diagnostic at this bound when the writer never stalls in the transport,
// instead of waiting until the package timeout.
const saturationSetupTimeout = 60 * time.Second

// saturate stops the agent from reading its channel and fills the transport
// and the outbound queue of its channel, so that the next Send waits for
// room that never comes. The fill uses a caller deadline that is shorter
// than the queue-full wait, so it does not close the channel itself.
//
// It returns only when the server writer is blocked in the transport behind a
// full queue (see fillUntilWriterStalled), not merely when sends timed out.
func saturate(t *testing.T, env *testenv.Env, agent *testenv.FakeAgent) {
	t.Helper()
	// The acknowledgement is the last envelope that the agent reads. The
	// stall is armed by the read loop itself when it receives that
	// acknowledgement, so it does not depend on whether the loop is already
	// blocked in a receive when the stall is requested (it can still be
	// processing an earlier configuration or state acknowledgement).
	agent.StallReadsAfter(func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 900 })
	agent.Heartbeat(900)
	agent.WaitFor("last heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 900 })
	conn := env.App.Service.Hub.Get(agent.Device.ID)
	if conn == nil {
		t.Fatal("the device has no channel")
	}
	if err := fillUntilWriterStalled(conn, agent, saturationSetupTimeout); err != nil {
		t.Fatal(err)
	}
}

// fillUntilWriterStalled fills the channel of a stalled agent and returns nil
// only after it observed that the server writer cannot take an envelope from
// the full outbound queue: the writer was inside one transport write for
// the whole of saturationConfirmations consecutive fill sends that all
// timed out, and the agent, which does not read, withholds the flow-control
// credit that the write waits for. It returns an error when that state is not
// reached within bound.
//
// A timed-out send alone does not prove the stall. The writer goroutine can
// be descheduled while the queue is full and take one envelope later, so the
// send of the test would then succeed. A write that is in flight cannot
// finish before the transport grants credit, and the writer takes no envelope
// while it is in that write. The write is identified by its call number, so a
// writer that finished one write and started the next in between does not
// count. A timeout while no write is in flight proves nothing and does not
// count either: the writer is then before its next write, however long the
// scheduler delays it.
func fillUntilWriterStalled(conn *hub.Conn, agent *testenv.FakeAgent, bound time.Duration) error {
	// Large envelopes fill the HTTP/2 flow-control window of the stalled
	// stream, then the 256 envelope queue. The payload is random because
	// Connect compresses the messages and a repeated byte would shrink to
	// almost nothing.
	payload := make([]byte, 32<<10)
	if _, err := rand.Read(payload); err != nil {
		return err
	}
	big := &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Configuration{Configuration: &ownsandv1.AgentConfiguration{
		StunUrls: []string{hex.EncodeToString(payload)},
	}}}
	deadline := time.Now().Add(bound)
	accepted, timeouts := 0, 0
	// stalledWrite is the write that was in flight when the current run of
	// timed-out sends began.
	var stalledWrite uint64
	for {
		if !time.Now().Before(deadline) {
			return fmt.Errorf("the writer of the channel did not stall in the transport within %s (accepted fill sends: %d, consecutive confirmed timeouts: %d, write in flight: %d)",
				bound, accepted, timeouts, agent.WriteInFlight())
		}
		if timeouts == 0 {
			stalledWrite = agent.WriteInFlight()
		}
		ctx, cancel := context.WithTimeout(context.Background(), saturationQueueFullWait/4)
		err := conn.Send(ctx, big)
		cancel()
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			if stalledWrite == 0 {
				continue
			}
			if timeouts++; timeouts >= saturationConfirmations {
				if agent.WriteInFlight() == stalledWrite {
					return nil
				}
				// The write that the run began with ended, so the writer was
				// not stalled throughout. Start a new run.
				timeouts = 0
			}
		case err != nil:
			return fmt.Errorf("fill send %d: %w", accepted, err)
		default:
			accepted++
			timeouts = 0
			if accepted > 2000 {
				return errors.New("the stalled channel never filled")
			}
		}
	}
}

// TestSaturatedChannelHeartbeatClosesChannel checks that a heartbeat on a
// channel whose agent stopped reading does not block the channel handler
// for ever: the channel closes with the queue-full cause, the device goes
// OFFLINE and its sandboxes show UNREACHABLE.
func TestSaturatedChannelHeartbeatClosesChannel(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	env.App.Service.Hub.QueueFullWait = saturationQueueFullWait
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	created, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	conn := env.App.Service.Hub.Get(dev.ID)

	saturate(t, env, agent)
	// The agent still sends; its heartbeat needs an acknowledgement that
	// cannot be queued.
	agent.Heartbeat(901)

	select {
	case <-conn.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the saturated channel stayed open")
	}
	if cause := context.Cause(conn.Context()); !errors.Is(cause, hub.ErrQueueFull) {
		t.Fatalf("close cause = %v, want ErrQueueFull", cause)
	}
	testenv.Eventually(t, "device offline", func() bool {
		d, err := org.OwnerClient.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: dev.ID}))
		return err == nil && d.Msg.GetDevice().GetState() == ownsandv1.DeviceState_DEVICE_STATE_OFFLINE
	})
	if sb := getSandbox(t, org.OwnerClient, org.ID, id); sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE {
		t.Fatalf("sandbox on the offline device = %v", sb.GetState())
	}
	if logs := env.Logs.String(); !strings.Contains(logs, "agent_channel_disconnected") || !strings.Contains(logs, "outbound queue stayed full") {
		t.Fatalf("no disconnect record with the queue-full cause in the logs")
	}
}

// TestSaturatedChannelEndsStalledWrite checks that a channel whose agent
// keeps its HTTP/2 stream open but stops reading does not keep the handler,
// the writer and the full outbound queue until the agent disconnects: after
// the writer drain timeout the handler aborts the blocked transport write
// and returns. The server sets no write timeout, so only that abort ends
// the write; the agent stays stalled and connected throughout.
func TestSaturatedChannelEndsStalledWrite(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	env.App.Service.Hub.QueueFullWait = saturationQueueFullWait
	env.App.Service.Timing.WriterDrainTimeout = saturationQueueFullWait
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	conn := env.App.Service.Hub.Get(dev.ID)

	saturate(t, env, agent)
	agent.Heartbeat(901)

	select {
	case <-conn.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the saturated channel stayed open")
	}
	testenv.Eventually(t, "the blocked writer ended", func() bool {
		logs := env.Logs.String()
		return strings.Contains(logs, "agent_channel_writer_stalled") && strings.Contains(logs, "agent_channel_writer_ended")
	})
	if logs := env.Logs.String(); strings.Contains(logs, "agent_channel_writer_abort_failed") {
		t.Fatalf("the abort of the blocked write failed:\n%s", logs)
	}
}

// TestSaturatedChannelDoesNotBlockOtherDevices checks that a control event
// for a device whose agent stopped reading does not hold back the event of
// a healthy device, and that the saturated channel closes.
func TestSaturatedChannelDoesNotBlockOtherDevices(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	env.App.Service.Hub.QueueFullWait = saturationQueueFullWait
	ctx := context.Background()
	org := env.NewOrg("alice")
	stalledDev, stalled := setupAgent(t, env, org, nil)
	healthyDev, healthy := setupAgent(t, env, org, nil)
	conn := env.App.Service.Hub.Get(stalledDev.ID)

	saturate(t, env, stalled)
	update := func(deviceID string, vcpu int32) {
		t.Helper()
		if _, err := org.OwnerClient.Device.ReplaceDeviceLimits(ctx, connect.NewRequest(&ownsandv1.ReplaceDeviceLimitsRequest{
			OrganizationId: org.ID, DeviceId: deviceID,
			Limits: &ownsandv1.DeviceLimitsInput{VcpuCount: i32(vcpu), MemoryMib: i64(8192), DiskGib: i64(100), VcpuOvercommitPercent: i32(100)},
		})); err != nil {
			t.Fatal(err)
		}
	}
	// The event of the stalled device comes first on the single event
	// worker; the event of the healthy device follows.
	start := time.Now()
	update(stalledDev.ID, 5)
	update(healthyDev.ID, 6)
	healthy.WaitFor("configuration of the healthy device", func(e *ownsandv1.AgentEnvelope) bool { return e.GetConfiguration().GetLimits().GetVcpuCount() == 6 })
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("the healthy device waited %v for the stalled stream", elapsed)
	}

	select {
	case <-conn.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the saturated channel stayed open")
	}
	if cause := context.Cause(conn.Context()); !errors.Is(cause, hub.ErrQueueFull) {
		t.Fatalf("close cause = %v, want ErrQueueFull", cause)
	}
	testenv.Eventually(t, "stalled device offline", func() bool {
		d, err := org.OwnerClient.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: stalledDev.ID}))
		return err == nil && d.Msg.GetDevice().GetState() == ownsandv1.DeviceState_DEVICE_STATE_OFFLINE
	})
	// The healthy device stays online and keeps its acknowledgements.
	healthy.Heartbeat(2)
	healthy.WaitFor("heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 2 })
	d, err := org.OwnerClient.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: healthyDev.ID}))
	if err != nil {
		t.Fatal(err)
	}
	if state := d.Msg.GetDevice().GetState(); state != ownsandv1.DeviceState_DEVICE_STATE_ONLINE {
		t.Fatalf("healthy device = %v", state)
	}
}

// assertImportCreateFailed checks that the sandbox ended FAILED with
// CREATE_FAILED and that the device allocation no longer counts it.
func assertImportCreateFailed(t *testing.T, org *testenv.Org, sandboxID, deviceID string) {
	t.Helper()
	sb := waitState(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	if sb.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("end reason = %v", sb.GetEndReason())
	}
	d, err := org.OwnerClient.Device.GetDevice(context.Background(), connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: deviceID}))
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Msg.GetDevice().GetAllocation().GetVcpuTotalCount(); got != 0 {
		t.Fatalf("reservation not released: %v", d.Msg.GetDevice().GetAllocation())
	}
}

// TestImportSendDeadlineFailsCreate checks that an import command that a
// saturated, still connected channel cannot take before the import deadline
// fails the create and releases its capacity.
func TestImportSendDeadlineFailsCreate(t *testing.T) {
	t.Parallel()
	timing := api.Timing{HeartbeatTimeout: 45 * time.Second, CommandWait: time.Second, EventPoll: 50 * time.Millisecond, OfflineSweep: time.Hour, CleanupPoll: time.Hour, ImportWait: 400 * time.Millisecond}
	env := testenv.New(t, func(o *app.Options) { o.Timing = &timing })
	env.App.Service.Hub.QueueFullWait = 30 * time.Second
	org := env.NewOrg("alice")
	snapID, devB, agentB := importFixture(t, env, org)
	saturate(t, env, agentB)
	created, err := org.OwnerClient.Sandbox.CreateSandbox(context.Background(), connect.NewRequest(importCreateReq(org.ID, snapID, devB.ID)))
	if err != nil {
		t.Fatal(err)
	}
	assertImportCreateFailed(t, org, created.Msg.GetSandbox().GetSandboxId(), devB.ID)
	if conn := env.App.Service.Hub.Get(devB.ID); conn == nil || conn.Context().Err() != nil {
		t.Fatal("the channel must stay connected")
	}
}

// TestImportCreateSendDeadlineFailsCreate checks the same for the create
// command that follows a successful import: the import result arrives, the
// channel is already saturated, and the create send is still waiting for room
// when the import deadline expires. The test expires the deadline itself,
// only after it observed that wait, so it does not depend on how long the
// saturation takes.
func TestImportCreateSendDeadlineFailsCreate(t *testing.T) {
	t.Parallel()
	// ImportWait is far longer than the test: the import flow context is
	// replaced below and only the test expires it.
	timing := api.Timing{HeartbeatTimeout: 45 * time.Second, CommandWait: time.Second, EventPoll: 50 * time.Millisecond, OfflineSweep: time.Hour, CleanupPoll: time.Hour, ImportWait: time.Hour}
	env := testenv.New(t, func(o *app.Options) { o.Timing = &timing })
	env.App.Service.Hub.QueueFullWait = 30 * time.Second
	var sandboxID atomic.Value
	expiry := env.App.Service.UseManualImportExpiryForTest(func() string {
		id, _ := sandboxID.Load().(string)
		return id
	})
	org := env.NewOrg("alice")
	snapID, devB, agentB := importFixture(t, env, org)
	var importCmdID atomic.Value
	agentB.SetOnCommand(func(fa *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if cmd.GetImportSnapshot() != nil {
			importCmdID.Store(cmd.GetCommandId())
			return nil // the test answers once the channel is saturated
		}
		return fa.DefaultAnswer(cmd)
	})
	created, err := org.OwnerClient.Sandbox.CreateSandbox(context.Background(), connect.NewRequest(importCreateReq(org.ID, snapID, devB.ID)))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	sandboxID.Store(id)
	testenv.Eventually(t, "import command received", func() bool { return importCmdID.Load() != nil })
	saturate(t, env, agentB)
	agentB.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: &ownsandv1.AgentCommandResult{
		CommandId: importCmdID.Load().(string), Result: &ownsandv1.AgentCommandResult_ImportSnapshot{ImportSnapshot: &ownsandv1.ImportSnapshotResult{}},
	}}})
	// The import succeeded and the create send waits for room in the full
	// queue. Only now does the import deadline expire.
	select {
	case <-expiry.CreateSendWaiting():
	case <-time.After(rpcTimeout):
		t.Fatal("the create send did not wait on the full queue")
	}
	if sb := getSandbox(t, org.OwnerClient, org.ID, id); sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
		t.Fatalf("sandbox before the deadline = %v, want CREATING", sb.GetState())
	}
	expiry.Expire()
	assertImportCreateFailed(t, org, id, devB.ID)
	// The create send itself reported the deadline for this sandbox, not the
	// wait of the import result.
	testenv.Eventually(t, "create send failure logged", func() bool {
		return logHasSendFailure(env.Logs.String(), id)
	})
	testenv.Eventually(t, "import timeout logged", func() bool {
		return logHasEvent(env.Logs.String(), "import_timeout_create_failed", id)
	})
	if logHasEvent(env.Logs.String(), "create_send_failed", id) {
		t.Fatal("an expired import flow must not be logged as a create send failure")
	}
	if conn := env.App.Service.Hub.Get(devB.ID); conn == nil || conn.Context().Err() != nil {
		t.Fatal("the channel must stay connected")
	}
}

// TestImportCreateAdmissionDeadlineFailsCreate checks that the own deadline of
// the create admission after a successful import, which passes while the
// import flow context is still live, is handled as an unsent create with its
// own diagnostic and not as an import timeout.
func TestImportCreateAdmissionDeadlineFailsCreate(t *testing.T) {
	t.Parallel()
	timing := api.Timing{HeartbeatTimeout: 45 * time.Second, CommandWait: time.Second, EventPoll: 50 * time.Millisecond, OfflineSweep: time.Hour, CleanupPoll: time.Hour, ImportWait: time.Hour, CreateFailTimeout: 2 * time.Second}
	env := testenv.New(t, func(o *app.Options) { o.Timing = &timing })
	org := env.NewOrg("alice")
	snapID, devB, agentB := importFixture(t, env, org)
	var importCmdID atomic.Value
	agentB.SetOnCommand(func(fa *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if cmd.GetImportSnapshot() != nil {
			importCmdID.Store(cmd.GetCommandId())
			return nil // the test answers once the sandbox row is locked
		}
		return fa.DefaultAnswer(cmd)
	})
	created, err := org.OwnerClient.Sandbox.CreateSandbox(context.Background(), connect.NewRequest(importCreateReq(org.ID, snapID, devB.ID)))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	testenv.Eventually(t, "import command received", func() bool { return importCmdID.Load() != nil })

	// Hold the row lock on a dedicated connection, so that the admission of
	// the create command waits until its own deadline
	// (Timing.CreateFailTimeout) passes while the application pool stays
	// available to it.
	tx := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM sandboxes WHERE sandbox_id = $1 FOR UPDATE", id)
	agentB.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: &ownsandv1.AgentCommandResult{
		CommandId: importCmdID.Load().(string), Result: &ownsandv1.AgentCommandResult_ImportSnapshot{ImportSnapshot: &ownsandv1.ImportSnapshotResult{}},
	}}})
	testenv.Eventually(t, "create admission deadline logged", func() bool {
		return logHasSendFailure(env.Logs.String(), id)
	})
	// The guarded transition proceeds once the lock is gone.
	finishFixtureLock(t, "roll back", tx.Rollback)
	assertImportCreateFailed(t, org, id, devB.ID)
	testenv.Eventually(t, "create send failure logged", func() bool {
		return logHasEvent(env.Logs.String(), "create_send_failed", id)
	})
	if logHasEvent(env.Logs.String(), "import_timeout_create_failed", id) || logHasEvent(env.Logs.String(), "import_timeout_fail_create_failed", id) {
		t.Fatal("a create admission deadline must not be logged as an import timeout")
	}
}

// fixtureLogRecord holds the top-level fields of one JSON log record of the
// test environment that the fixture predicates compare.
type fixtureLogRecord struct {
	Msg       string `json:"msg"`
	SandboxID string `json:"sandbox_id"`
	Error     string `json:"error"`
}

// decodeFixtureLogs decodes every complete JSON record of logs. A line that
// is not a complete JSON object, such as a record that is still being written
// when the buffer is read, is skipped.
func decodeFixtureLogs(logs string) []fixtureLogRecord {
	var records []fixtureLogRecord
	for _, line := range strings.Split(logs, "\n") {
		var record fixtureLogRecord
		if json.Unmarshal([]byte(line), &record) == nil {
			records = append(records, record)
		}
	}
	return records
}

// logHasEvent reports whether one log record has the event as its message
// and the sandbox as its sandbox_id.
func logHasEvent(logs, event, sandboxID string) bool {
	for _, record := range decodeFixtureLogs(logs) {
		if record.Msg == event && record.SandboxID == sandboxID {
			return true
		}
	}
	return false
}

// pgxTimeoutDeadlineError is the error text of a context deadline that pgx
// reports for a database call: pgconn wraps the context error with a
// "timeout" prefix. The create admission path logs this form because its
// database call, not the send itself, hits the deadline.
var pgxTimeoutDeadlineError = "timeout: " + context.DeadlineExceeded.Error()

// logHasSendFailure reports whether one log record has agent_command_send_failed
// as its message, the sandbox as its sandbox_id and the context deadline as its
// error: exactly the text of context.DeadlineExceeded, or the same deadline
// as pgx reports it.
func logHasSendFailure(logs, sandboxID string) bool {
	for _, record := range decodeFixtureLogs(logs) {
		if record.Msg == "agent_command_send_failed" && record.SandboxID == sandboxID &&
			(record.Error == context.DeadlineExceeded.Error() || record.Error == pgxTimeoutDeadlineError) {
			return true
		}
	}
	return false
}
