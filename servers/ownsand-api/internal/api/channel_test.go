// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// setupAgent enrolls a Linux device with limits and connects a fake agent.
// It reports every setup failure, and registers the agent cleanup, on t, so a
// subtest that calls it with its own handle fails alone and does not abort the
// parent test or skip its sibling subtests.
func setupAgent(t *testing.T, env *testenv.Env, org *testenv.Org, limits *ownsandv1.DeviceLimits) (*testenv.Device, *testenv.FakeAgent) {
	t.Helper()
	dev := env.EnrollDeviceT(t, org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	if limits == nil {
		limits = &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 100}
	}
	if _, err := org.OwnerClient.Device.UpdateDeviceLimits(context.Background(), connect.NewRequest(&ownsandv1.UpdateDeviceLimitsRequest{
		OrganizationId: org.ID, DeviceId: dev.ID, Limits: limits,
	})); err != nil {
		t.Fatal(err)
	}
	agent := env.NewFakeAgentT(t, dev)
	agent.Connect()
	return dev, agent
}

// TestHeartbeatStoresUpdateState checks that a heartbeat stores the update
// state and starts and clears pending_idle_since.
func TestHeartbeatStoresUpdateState(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	pendingSince := func(ctx context.Context) (int16, bool, error) {
		var state int16
		var since *time.Time
		err := env.DB.Pool.QueryRow(ctx, "SELECT update_state, pending_idle_since FROM devices WHERE device_id = $1", dev.ID).Scan(&state, &since)
		return state, since != nil, err
	}
	send := func(seq uint64, st ownsandv1.AgentUpdateState) {
		agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: seq, UpdateState: st, UpdateTargetVersion: "1.2.3"}}})
		agent.WaitFor("heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == seq })
	}
	send(1, ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE)
	eventuallyChannel(t, "pending idle stored", func(ctx context.Context) (bool, error) {
		state, since, err := pendingSince(ctx)
		return state == int16(ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE) && since, err
	})
	send(2, ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE)
	eventuallyChannel(t, "pending idle cleared", func(ctx context.Context) (bool, error) {
		state, since, err := pendingSince(ctx)
		return state == int16(ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE) && !since, err
	})
}

func createReq(orgID string) *ownsandv1.CreateSandboxRequest {
	key, _ := uuidv7.NewString()
	return &ownsandv1.CreateSandboxRequest{
		OrganizationId: orgID, IdempotencyKey: key,
		Source:    &ownsandv1.SandboxSource{Source: &ownsandv1.SandboxSource_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX}},
		Resources: &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 1024, DiskGib: 10},
		IdleTtl:   durationpb.New(time.Hour), MaxTtl: durationpb.New(2 * time.Hour),
		Labels: map[string]string{"purpose": "test"},
	}
}

func getSandbox(t *testing.T, c *testenv.Clients, orgID, id string) *ownsandv1.Sandbox {
	t.Helper()
	sb, err := readSandbox(context.Background(), c.Sandbox, orgID, id)
	if err != nil {
		t.Fatal(err)
	}
	return sb
}

func waitState(t *testing.T, c *testenv.Clients, orgID, id string, want ownsandv1.SandboxState) *ownsandv1.Sandbox {
	t.Helper()
	sb, err := pollSandboxState(t.Context(), channelPollTimeout, c.Sandbox, orgID, id, want)
	if err != nil {
		t.Fatalf("waiting for sandbox state %s: %v", want, err)
	}
	return sb
}

func TestSandboxLifecycleOverTheAgentChannel(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)

	cfg := agent.WaitFor("configuration", func(e *ownsandv1.AgentEnvelope) bool { return e.GetConfiguration() != nil }).GetConfiguration()
	if cfg.GetLimits().GetVcpuCount() != 4 || len(cfg.GetStunUrls()) != 1 {
		t.Fatalf("configuration = %v", cfg)
	}
	agent.Heartbeat(7)
	agent.WaitFor("heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 7 })
	agent.WaitFor("state report ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateAck().GetStateReport() != nil })

	key := env.Clients(org.APIKey)
	created, err := key.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	sb := created.Msg.GetSandbox()
	if sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_CREATING || sb.GetDeviceId() != dev.ID || sb.GetGuestOs() != ownsandv1.GuestOs_GUEST_OS_LINUX {
		t.Fatalf("created = %v", sb)
	}
	cmd := agent.WaitFor("create command", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetCreateSandbox() != nil }).GetCommand().GetCreateSandbox()
	if cmd.GetLimits().GetVcpuCount() != 4 || cmd.GetIdleTtl().AsDuration() != time.Hour || cmd.GetMaxDeadline() == nil {
		t.Fatalf("create command = %v", cmd)
	}
	sb = waitState(t, key, org.ID, sb.GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if sb.GetRestorePath() != ownsandv1.SandboxRestorePath_SANDBOX_RESTORE_PATH_BASE_IMAGE || sb.GetLabels()["purpose"] != "test" {
		t.Fatalf("running = %v", sb)
	}

	paused, err := key.Sandbox.PauseSandbox(ctx, connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: org.ID, SandboxId: sb.GetSandboxId()}))
	if err != nil || paused.Msg.GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("pause: %v %v", paused, err)
	}
	// Pausing a paused sandbox succeeds without a change; resuming works.
	if _, err := key.Sandbox.PauseSandbox(ctx, connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: org.ID, SandboxId: sb.GetSandboxId()})); err != nil {
		t.Fatal(err)
	}
	resumed, err := key.Sandbox.ResumeSandbox(ctx, connect.NewRequest(&ownsandv1.ResumeSandboxRequest{OrganizationId: org.ID, SandboxId: sb.GetSandboxId()}))
	if err != nil || resumed.Msg.GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("resume: %v %v", resumed, err)
	}
	// Device allocation counts the running sandbox.
	d, err := org.OwnerClient.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: dev.ID}))
	if err != nil {
		t.Fatalf("get device: %v", err)
	}
	if d.Msg.GetDevice().GetAllocation().GetVcpuCount() != 2 || d.Msg.GetDevice().GetState() != ownsandv1.DeviceState_DEVICE_STATE_ONLINE {
		t.Fatalf("device = %v", d.Msg.GetDevice())
	}

	deleted, err := key.Sandbox.DeleteSandbox(ctx, connect.NewRequest(&ownsandv1.DeleteSandboxRequest{OrganizationId: org.ID, SandboxId: sb.GetSandboxId()}))
	if err != nil || deleted.Msg.GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED ||
		deleted.Msg.GetSandbox().GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("delete: %v %v", deleted, err)
	}
	// Deleting a deleted sandbox succeeds without change.
	if _, err := key.Sandbox.DeleteSandbox(ctx, connect.NewRequest(&ownsandv1.DeleteSandboxRequest{OrganizationId: org.ID, SandboxId: sb.GetSandboxId()})); err != nil {
		t.Fatal(err)
	}
	// Ended sandboxes are listed only on request.
	list, err := key.Sandbox.ListSandboxes(ctx, connect.NewRequest(&ownsandv1.ListSandboxesRequest{OrganizationId: org.ID}))
	if err != nil {
		t.Fatalf("ListSandboxes without ended sandboxes: %v", err)
	}
	ended, err := key.Sandbox.ListSandboxes(ctx, connect.NewRequest(&ownsandv1.ListSandboxesRequest{OrganizationId: org.ID, IncludeEnded: true}))
	if err != nil {
		t.Fatalf("ListSandboxes with ended sandboxes: %v", err)
	}
	if len(list.Msg.GetSandboxes()) != 0 || len(ended.Msg.GetSandboxes()) != 1 {
		t.Fatalf("list = %d, with ended = %d", len(list.Msg.GetSandboxes()), len(ended.Msg.GetSandboxes()))
	}
	var created_, deleted_ int
	_ = env.DB.Pool.QueryRow(ctx, "SELECT count(*) FILTER (WHERE action = 17), count(*) FILTER (WHERE action = 18) FROM audit_events WHERE target_id = $1", sb.GetSandboxId()).Scan(&created_, &deleted_)
	if created_ != 1 || deleted_ != 1 {
		t.Fatalf("audit created = %d, deleted = %d", created_, deleted_)
	}
	// Another organization's API key sees nothing.
	other := env.NewOrg("mallory")
	if _, err := env.Clients(other.APIKey).Sandbox.GetSandbox(ctx, connect.NewRequest(&ownsandv1.GetSandboxRequest{OrganizationId: org.ID, SandboxId: sb.GetSandboxId()})); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("cross organization: %v", err)
	}
}

func TestCreateIdempotency(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, nil)
	c := org.OwnerClient
	req := createReq(org.ID)
	first, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	// Even with the device offline, a retry returns the original sandbox.
	agent.Close()
	testenv.Eventually(t, "device offline", func() bool { return env.App.Service.Hub.Get(agent.Device.ID) == nil })
	again, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
	if err != nil || again.Msg.GetSandbox().GetSandboxId() != first.Msg.GetSandbox().GetSandboxId() {
		t.Fatalf("retry: %v %v", again, err)
	}
	changed := createReq(org.ID)
	changed.IdempotencyKey = req.IdempotencyKey
	changed.Resources.VcpuCount = 1
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(changed)); testenv.Code(err) != connect.CodeAlreadyExists {
		t.Fatalf("other parameters: %v", err)
	}
	// A new key on the offline device fails with unavailable.
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID))); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("offline device: %v", err)
	}
	bad := createReq(org.ID)
	bad.MaxTtl = durationpb.New(8 * 24 * time.Hour)
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(bad)); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("ttl over 7 days: %v", err)
	}
	bad = createReq(org.ID)
	bad.IdleTtl = nil
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(bad)); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("missing idle ttl: %v", err)
	}
}

func TestOfflineDeleteAndReconciliation(t *testing.T) {
	t.Parallel()
	timing := api.Timing{HeartbeatTimeout: 45 * time.Second, CommandWait: 300 * time.Millisecond, EventPoll: 50 * time.Millisecond, OfflineSweep: 100 * time.Millisecond, CleanupPoll: time.Hour, ImportWait: time.Second}
	env := testenv.New(t, func(o *app.Options) { o.Timing = &timing })
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	c := org.OwnerClient
	a, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatalf("CreateSandbox for sandbox A: %v", err)
	}
	b, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatalf("CreateSandbox for sandbox B: %v", err)
	}
	idA, idB := a.Msg.GetSandbox().GetSandboxId(), b.Msg.GetSandbox().GetSandboxId()
	waitState(t, c, org.ID, idA, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	waitState(t, c, org.ID, idB, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)

	agent.Close()
	sb := waitState(t, c, org.ID, idA, ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE)
	if sb.GetLastKnownState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("last known = %v", sb.GetLastKnownState())
	}
	// Commands for an offline device fail at once; a delete is recorded.
	if _, err := c.Sandbox.PauseSandbox(ctx, connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: org.ID, SandboxId: idA})); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("pause offline: %v", err)
	}
	del, err := c.Sandbox.DeleteSandbox(ctx, connect.NewRequest(&ownsandv1.DeleteSandboxRequest{OrganizationId: org.ID, SandboxId: idA}))
	if err != nil || del.Msg.GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE || del.Msg.GetSandbox().GetLastKnownState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("offline delete: %v %v", del, err)
	}

	retry, err := callDeleteSandbox(ctx, env.User(org.Member), org.ID, idA)
	if err != nil || retry.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE ||
		retry.GetLastKnownState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETING {
		t.Fatalf("offline delete retry: %v %v", retry, err)
	}
	waitForDeleteEvents(t, env, idA, 2)

	// The agent lost sandbox B while offline (for example a host reboot) and
	// still runs A: on reconnect, B fails with LOST_ON_DEVICE and A gets the
	// pending delete.
	agent.ForgetSandbox(idB)
	agent2 := env.NewFakeAgent(dev)
	agent2.OnCommand = func(fa *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		return fa.DefaultAnswer(cmd)
	}
	// Carry the records of the first agent process.
	agent2.SetSandbox(idA, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, 0)
	agent2.Connect()
	sb = waitState(t, c, org.ID, idA, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if sb.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER {
		t.Fatalf("A end reason = %v", sb.GetEndReason())
	}
	if got := len(deleteCommands(agent2, idA)); got != 1 {
		t.Fatalf("delete commands on reconnect after the offline retry = %d, want 1", got)
	}
	sb = getSandbox(t, c, org.ID, idB)
	if sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || sb.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE {
		t.Fatalf("B = %v", sb)
	}
	var audits int
	_ = env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE action = 18 AND target_id = $1 AND actor_kind = 4", idB).Scan(&audits)
	if audits != 1 {
		t.Fatalf("system audit events for B = %d", audits)
	}
	if n := env.App.Service.WatcherCount(); n != 0 {
		t.Fatalf("watchers after the offline delete = %d", n)
	}
}

// TestOfflineDeleteLeavesNoWatchers checks that DeleteSandbox on an offline
// device, which waits through at least one poll, leaves no sandbox watch
// registration behind and keeps the pending delete.
func TestOfflineDeleteLeavesNoWatchers(t *testing.T) {
	t.Parallel()
	timing := api.Timing{HeartbeatTimeout: 45 * time.Second, CommandWait: 1500 * time.Millisecond, EventPoll: 50 * time.Millisecond, OfflineSweep: 100 * time.Millisecond, CleanupPoll: time.Hour, ImportWait: time.Second}
	env := testenv.New(t, func(o *app.Options) { o.Timing = &timing })
	ctx := context.Background()
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, nil)
	c := org.OwnerClient
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatalf("CreateSandbox: %v", err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, c, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	agent.Close()
	waitState(t, c, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE)
	// Count the nonterminal reads of each wait context. The first read happens
	// on entry; a second read requires the fallback poll (or a notification,
	// which this fixture never sends) to wake the waiter. Without the poll
	// wake-up the waiter would read once and wait for the deadline.
	var readsMu sync.Mutex
	readsByWait := map[context.Context]int{}
	env.App.Service.SetAfterSandboxWaitReadForTest(func(waitCtx context.Context, sandboxID string) {
		if sandboxID != id {
			return
		}
		readsMu.Lock()
		readsByWait[waitCtx]++
		readsMu.Unlock()
	})
	t.Cleanup(func() { env.App.Service.SetAfterSandboxWaitReadForTest(nil) })
	for i := 0; i < 3; i++ {
		readsMu.Lock()
		clear(readsByWait)
		readsMu.Unlock()
		start := time.Now()
		del, err := c.Sandbox.DeleteSandbox(ctx, connect.NewRequest(&ownsandv1.DeleteSandboxRequest{OrganizationId: org.ID, SandboxId: id}))
		if err != nil || del.Msg.GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE {
			t.Fatalf("delete %d: %v %v", i, del, err)
		}
		readsMu.Lock()
		waits := len(readsByWait)
		minReads := -1
		for _, n := range readsByWait {
			if minReads < 0 || n < minReads {
				minReads = n
			}
		}
		readsMu.Unlock()
		if waits != 1 || minReads < 2 {
			t.Fatalf("delete %d: %d wait contexts, fewest reads %d; want one wait with at least 2 reads (initial and poll)", i, waits, minReads)
		}
		if time.Since(start) < time.Second {
			t.Fatalf("delete %d returned before a poll: %v", i, time.Since(start))
		}
		if n := env.App.Service.WatcherCount(); n != 0 {
			t.Fatalf("watchers after delete %d = %d", i, n)
		}
	}
	var pending bool
	if err := env.DB.Pool.QueryRow(ctx, "SELECT delete_pending FROM sandboxes WHERE sandbox_id = $1", id).Scan(&pending); err != nil || !pending {
		t.Fatalf("delete_pending = %v, %v", pending, err)
	}
}

// TestWaitSandboxCancelledWaiterLeavesOtherWaiter checks that cancelling one
// waiter unregisters it and that a terminal update still wakes the other.
func TestWaitSandboxCancelledWaiterLeavesOtherWaiter(t *testing.T) {
	t.Parallel()
	timing := api.Timing{HeartbeatTimeout: 45 * time.Second, CommandWait: 20 * time.Second, EventPoll: 50 * time.Millisecond, OfflineSweep: time.Hour, CleanupPoll: time.Hour, ImportWait: time.Second}
	env := testenv.New(t, func(o *app.Options) { o.Timing = &timing })
	ctx := t.Context()
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, nil)
	c := org.OwnerClient
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, c, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	// The agent never answers the delete, so both calls wait.
	agent.SetOnCommand(func(fa *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if cmd.GetDeleteSandbox() != nil {
			return nil
		}
		return fa.DefaultAnswer(cmd)
	})
	req := func() *connect.Request[ownsandv1.DeleteSandboxRequest] {
		return connect.NewRequest(&ownsandv1.DeleteSandboxRequest{OrganizationId: org.ID, SandboxId: id})
	}
	// The poll ticker starts after the RPC starts. Once the waiter has read a
	// nonterminal state, a terminal response within one poll period of the RPC
	// start requires a notification. Retry slow setup before sending any update
	// so the notification still has time to arrive before the test deadline.
	const (
		pollPeriod = time.Second            // fixed in Service.waitSandbox
		sendBudget = 300 * time.Millisecond // latest start of the update, after the call started
		attempts   = 20
	)
	type result struct {
		resp    *connect.Response[ownsandv1.DeleteSandboxResponse]
		err     error
		elapsed time.Duration
	}
	// Count each wait context once, including across retries. Refresh reads
	// from either call cannot stand in for the first read of a new caller.
	reads := make(chan struct{}, 2)
	var observed sync.Map
	env.App.Service.SetAfterSandboxWaitReadForTest(func(waitCtx context.Context, sandboxID string) {
		if sandboxID != id {
			return
		}
		if _, seen := observed.LoadOrStore(waitCtx, struct{}{}); !seen {
			reads <- struct{}{}
		}
	})
	t.Cleanup(func() { env.App.Service.SetAfterSandboxWaitReadForTest(nil) })
	awaitRead := func(attemptCtx context.Context) {
		t.Helper()
		select {
		case <-reads:
		case <-attemptCtx.Done():
			t.Fatal("delete waiter did not read a nonterminal state")
		}
	}
	for attempt := 1; attempt <= attempts; attempt++ {
		attemptCtx, stop := context.WithTimeout(ctx, 10*time.Second)
		t.Cleanup(stop)
		cancelCtx, cancel := context.WithCancel(attemptCtx)
		t.Cleanup(cancel)
		firstDone := make(chan error, 1)
		go func() { _, err := c.Sandbox.DeleteSandbox(cancelCtx, req()); firstDone <- err }()
		// Observe the first call before starting the survivor.
		awaitRead(attemptCtx)
		secondCtx, cancelSecond := context.WithCancel(attemptCtx)
		t.Cleanup(cancelSecond)
		secondDone := make(chan result, 1)
		t0 := time.Now()
		go func() {
			r, err := c.Sandbox.DeleteSandbox(secondCtx, req())
			secondDone <- result{r, err, time.Since(t0)}
		}()
		// Only the survivor can produce the next first-read signal.
		awaitRead(attemptCtx)
		testenv.Eventually(t, "two watchers", func() bool { return env.App.Service.WatcherCount() == 2 })
		cancel()
		select {
		case err := <-firstDone:
			if connect.CodeOf(err) != connect.CodeCanceled {
				t.Fatalf("cancelled delete = %v, want canceled", err)
			}
		case <-attemptCtx.Done():
			t.Fatal("first delete did not return on cancellation")
		}
		testenv.Eventually(t, "one watcher", func() bool { return env.App.Service.WatcherCount() == 1 })
		if since := time.Since(t0); since > sendBudget {
			t.Logf("attempt %d: fixture needed %v before the update, over %v; repeating", attempt, since, sendBudget)
			cancelSecond()
			select {
			case r := <-secondDone:
				if r.err == nil {
					t.Fatal("abandoned delete succeeded without an update")
				}
			case <-attemptCtx.Done():
				t.Fatal("abandoned delete did not return on cancellation")
			}
			stop()
			testenv.Eventually(t, "no watchers", func() bool { return env.App.Service.WatcherCount() == 0 })
			continue
		}
		deleted := agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER)
		agent.SendUpdate(deleted)
		select {
		case r := <-secondDone:
			if r.err != nil || r.resp.Msg.GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
				t.Fatalf("second delete: %v %v", r.resp, r.err)
			}
			if r.elapsed >= pollPeriod {
				t.Fatalf("second delete returned after %v, not before the first poll at %v after it started: it was not woken by the change notification", r.elapsed, pollPeriod)
			}
		case <-time.After(time.Until(t0.Add(pollPeriod))):
			t.Fatal("second delete did not return by notification before the first possible poll")
		}
		cancelSecond()
		stop()
		testenv.Eventually(t, "no watchers", func() bool { return env.App.Service.WatcherCount() == 0 })
		return
	}
	t.Fatalf("the fixture never reached the update within %v of the second call in %d attempts", sendBudget, attempts)
}

func TestRevisionRuleAndAbsorbingStates(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, nil)
	c := org.OwnerClient
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatalf("CreateSandbox: %v", err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, c, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	current := agent.Sandbox(id)

	// A stale update is acknowledged without being applied.
	stale := agent.Sandbox(id)
	stale.State = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
	stale.Revision.Counter = current.GetRevision().GetCounter() - 1
	agent.SendUpdate(stale)
	agent.WaitFor("stale ack", func(e *ownsandv1.AgentEnvelope) bool {
		a := e.GetStateAck().GetSandboxUpdate()
		return a.GetSandboxId() == id && a.GetRevision().GetCounter() == stale.GetRevision().GetCounter()
	})
	if st := getSandbox(t, c, org.ID, id).GetState(); st != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("stale update applied: %v", st)
	}
	// The agent ends the sandbox at its idle TTL.
	agent.SendUpdate(agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED))
	sb := waitState(t, c, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	if sb.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("end reason = %v", sb.GetEndReason())
	}
	// DELETED is absorbing: a later report of a live VM keeps the state and
	// gets a delete command.
	agent.SendUpdate(agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, 0))
	agent.WaitFor("delete of a live VM", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetDeleteSandbox().GetSandboxId() == id
	})
	if sb := getSandbox(t, c, org.ID, id); sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || sb.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED {
		t.Fatalf("absorbing state changed: %v", sb)
	}
}

func TestCreateRejectedByAgent(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, nil)
	agent.SetOnCommand(func(fa *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if cmd.GetCreateSandbox() != nil {
			return &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "no disk"}}
		}
		return fa.DefaultAnswer(cmd)
	})
	c := org.OwnerClient
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	sb := waitState(t, c, org.ID, created.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	if sb.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("end reason = %v", sb.GetEndReason())
	}
	d, err := c.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: agent.Device.ID}))
	if err != nil {
		t.Fatalf("get device: %v", err)
	}
	if d.Msg.GetDevice().GetAllocation().GetVcpuCount() != 0 {
		t.Fatalf("reservation not released: %v", d.Msg.GetDevice().GetAllocation())
	}
}

func TestHeartbeatTimeoutDuringDeviceRowWait(t *testing.T) {
	t.Parallel()
	const heartbeatTimeout = 2 * time.Second
	env := testenv.New(t, func(o *app.Options) { o.Timing.HeartbeatTimeout = heartbeatTimeout })
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	channelHub := env.App.Service.Hub
	conn := channelHub.Live(dev.ID)
	if conn == nil {
		t.Fatal("the reconciled channel is not live")
	}

	release := holdDeviceLock(t, env, dev.ID)
	agent.Heartbeat(1)
	agent.WaitFor("heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetHeartbeatAck().GetSequence() == 1
	})
	waitForLockWaiter(t, env, "UPDATE devices SET last_seen_time", "RETURNING state")
	t.Log("received the heartbeat acknowledgement and observed its PostgreSQL row-lock wait")

	select {
	case <-conn.Done():
	case <-time.After(2 * heartbeatTimeout):
		t.Fatal("the channel stayed open past the heartbeat deadline while its update waited for the device row lock")
	}
	if cause := context.Cause(conn.Context()); cause == nil || cause.Error() != "no heartbeat for the heartbeat timeout" {
		t.Fatalf("channel close cause = %v, want heartbeat timeout", cause)
	}
	if channelHub.Live(dev.ID) != nil {
		t.Fatal("the expired channel is still live")
	}
	t.Log("the channel closed with the heartbeat timeout cause and left live routing while the row was still locked")
	// The cleanup still needs the row lock. The peer has neither closed the
	// stream nor sent another envelope.
	waitForLockWaiter(t, env, "FROM devices WHERE device_id", "FOR UPDATE")
	if state := deviceState(t, org, dev.ID); state != ownsandv1.DeviceState_DEVICE_STATE_ONLINE {
		t.Fatalf("device state while the row is locked = %v, want ONLINE", state)
	}

	release()
	waitDeviceOffline(t, org, dev.ID)
	select {
	case <-agent.Closed():
	case <-time.After(5 * time.Second):
		t.Fatal("the agent stream stayed open after cleanup")
	}
	t.Log("the device reached OFFLINE and the stream ended after the row lock was released")
}

func TestHeartbeatTimeoutAndReplacement(t *testing.T) {
	t.Parallel()
	const heartbeatTimeout = 2 * time.Second
	env := testenv.New(t, func(o *app.Options) { o.Timing.HeartbeatTimeout = heartbeatTimeout })
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	old := env.App.Service.Hub.Live(dev.ID)

	agent2 := env.NewFakeAgent(dev)
	agent2.Connect()
	current := env.App.Service.Hub.Live(dev.ID)
	if old == nil || current == nil || current == old {
		t.Fatal("both channels did not register in order")
	}
	agent2.Heartbeat(1)
	agent2.WaitFor("first heartbeat ack on the replacement", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetHeartbeatAck().GetSequence() == 1
	})
	agent2.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{
		Heartbeat: &ownsandv1.Heartbeat{
			Sequence:            2,
			UpdateState:         ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE,
			UpdateTargetVersion: "1.2.3",
		},
	}})
	agent2.WaitFor("second heartbeat ack on the replacement", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetHeartbeatAck().GetSequence() == 2
	})

	select {
	case <-agent.Closed():
	case <-time.After(5 * time.Second):
		t.Fatal("the replaced channel stayed open")
	}
	if cause := context.Cause(old.Context()); cause == nil || cause.Error() != "replaced by a newer agent channel" {
		t.Fatalf("old channel close cause = %v, want replacement", cause)
	}

	select {
	case <-current.Done():
	case <-time.After(2 * heartbeatTimeout):
		t.Fatal("the replacement did not time out")
	}
	if cause := context.Cause(current.Context()); cause == nil || cause.Error() != "no heartbeat for the heartbeat timeout" {
		t.Fatalf("replacement close cause = %v, want heartbeat timeout", cause)
	}
	// Storage can be observed after the replacement has timed out.
	eventuallyChannel(t, "the second heartbeat state is stored", func(ctx context.Context) (bool, error) {
		var target string
		err := env.DB.Pool.QueryRow(ctx, "SELECT update_target_version FROM devices WHERE device_id = $1", dev.ID).Scan(&target)
		return target == "1.2.3", err
	})
	waitDeviceOffline(t, org, dev.ID)
}

// TestOfflineWriteOfClosedChannelSkipsReplacement checks the per-device fence:
// a channel that closed as the current channel, whose clean-up is paused
// after its removal from the hub, must not take the device offline once a
// replacement channel registered and applied its state report. The last
// channel's close still marks the device offline.
func TestOfflineWriteOfClosedChannelSkipsReplacement(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev, agentA := setupAgent(t, env, org, nil)
	c := org.OwnerClient
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, c, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	deviceState := func() ownsandv1.DeviceState {
		d, err := c.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: dev.ID}))
		if err != nil {
			t.Fatal(err)
		}
		return d.Msg.GetDevice().GetState()
	}

	// Pause the clean-up of channel A after the hub removed it as the
	// current channel and before its offline write.
	connA := env.App.Service.Hub.Get(dev.ID)
	if connA == nil {
		t.Fatal("no current channel")
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	env.App.Service.Hub.OnClose(func(closed *hub.Conn) {
		if closed == connA {
			close(entered)
			<-release
		}
	})
	released := false
	releaseOnce := func() {
		if !released {
			released = true
			close(release)
		}
	}
	defer releaseOnce()
	agentA.Close()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the close of channel A did not reach its listeners")
	}

	// Replacement B connects and its state report is applied while A's
	// offline write is still pending.
	agentB := env.NewFakeAgent(dev)
	agentB.SetSandbox(sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED)
	agentB.Connect()
	agentB.WaitFor("state report ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateAck().GetStateReport() != nil })
	if st := deviceState(); st != ownsandv1.DeviceState_DEVICE_STATE_ONLINE {
		t.Fatalf("device before the release = %v", st)
	}

	// Let A's clean-up run to its end.
	releaseOnce()
	// The fence must skip the write. A database error in markOffline logs
	// device_offline_update_failed and also leaves the device ONLINE, so
	// only a device_offline_skipped record for this device proves that the
	// replacement channel was seen.
	testenv.Eventually(t, "the clean-up of channel A skipped its offline write", func() bool {
		for _, rec := range deviceOfflineLogs(t, env, dev.ID) {
			switch rec.Msg {
			case "device_offline", "device_offline_update_failed":
				t.Fatalf("the clean-up of channel A logged %s for the device: %s", rec.Msg, rec.Line)
			case "device_offline_skipped":
				if rec.Reason != "a newer agent channel is registered" {
					t.Fatalf("device_offline_skipped reason = %q", rec.Reason)
				}
				return true
			}
		}
		return false
	})
	if st := deviceState(); st != ownsandv1.DeviceState_DEVICE_STATE_ONLINE {
		t.Fatalf("device after the clean-up of A = %v", st)
	}
	if sb := getSandbox(t, c, org.ID, sandboxID); sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("sandbox after the clean-up of A = %v", sb.GetState())
	}
	agentB.Heartbeat(42)
	agentB.WaitFor("heartbeat ack on B", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 42 })

	// The close of the last channel still marks the device offline.
	agentB.Close()
	waitDeviceOffline(t, org, dev.ID)
	sb := waitState(t, c, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE)
	if sb.GetLastKnownState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("last known state = %v", sb.GetLastKnownState())
	}
}

// offlineLog is one device_offline* record of the server log.
type offlineLog struct {
	Msg    string `json:"msg"`
	Reason string `json:"reason"`
	Line   string `json:"-"`
}

// deviceOfflineLogs returns the device_offline, device_offline_skipped and
// device_offline_update_failed records that carry deviceID. The log buffer
// is shared by the whole server, so the records are matched by device_id.
func deviceOfflineLogs(t *testing.T, env *testenv.Env, deviceID string) []offlineLog {
	t.Helper()
	var out []offlineLog
	for _, line := range strings.Split(env.Logs.String(), "\n") {
		if !strings.Contains(line, `"device_offline`) {
			continue
		}
		var rec struct {
			offlineLog
			DeviceID string `json:"device_id"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil || rec.DeviceID != deviceID {
			continue
		}
		switch rec.Msg {
		case "device_offline", "device_offline_skipped", "device_offline_update_failed":
			rec.offlineLog.Line = line
			out = append(out, rec.offlineLog)
		}
	}
	return out
}

func TestConcurrentReservation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	setupAgent(t, env, org, &ownsandv1.DeviceLimits{VcpuCount: 2, MemoryMib: 1024, DiskGib: 10, VcpuOvercommitPercent: 100})
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[connect.Code]int{}
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
			mu.Lock()
			codes[testenv.Code(err)]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if codes[0] != 1 || codes[connect.CodeUnavailable] != 5 {
		t.Fatalf("codes = %v", codes)
	}
	// A request over the device limits themselves is failed_precondition.
	big := createReq(org.ID)
	big.Resources.VcpuCount = 3
	if _, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(big)); testenv.Code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("over the limit: %v", err)
	}
}

func TestConfigurationPushAndAgentUpdates(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.1.0', 1, 1, true, false), ('1.0.0', 1, 1, false, false)"); err != nil {
		t.Fatal(err)
	}
	dev, agent := setupAgent(t, env, org, nil)
	up := agent.WaitFor("update command", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetUpdateAgent() != nil }).GetCommand().GetUpdateAgent()
	if up.GetTargetVersion() != "1.1.0" || up.GetRevocationRecovery() {
		t.Fatalf("update = %v", up)
	}
	if _, err := org.OwnerClient.Device.UpdateDeviceLimits(ctx, connect.NewRequest(&ownsandv1.UpdateDeviceLimitsRequest{OrganizationId: org.ID, DeviceId: dev.ID,
		Limits: &ownsandv1.DeviceLimits{VcpuCount: 6, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 200}})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("new configuration", func(e *ownsandv1.AgentEnvelope) bool { return e.GetConfiguration().GetLimits().GetVcpuCount() == 6 })

	// HOLD stops updates, but a revoked running version forces the default
	// target as a revocation recovery.
	if _, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{OrganizationId: org.ID, Mode: ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN, PinnedVersion: "1.0.0"})); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Pool.Exec(ctx, "UPDATE agent_releases SET revoked = true WHERE version = '1.0.0'"); err != nil {
		t.Fatal(err)
	}
	if _, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{OrganizationId: org.ID, Mode: ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("recovery update", func(e *ownsandv1.AgentEnvelope) bool {
		u := e.GetCommand().GetUpdateAgent()
		return u.GetRevocationRecovery() && u.GetTargetVersion() == "1.1.0"
	})
	// The revoked version makes the device ineligible (transient).
	if _, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID))); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("create on a revoked agent: %v", err)
	}
}

func TestAgentRetriesInitialUpdatePolicyOnHeartbeat(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := t.Context()
	org := env.NewOrg("alice")
	if _, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{
		OrganizationId: org.ID, Mode: ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD,
	})); err != nil {
		t.Fatal(err)
	}

	// Fail policy reads without interrupting authentication, reconciliation,
	// or heartbeats. Renaming the column back restores the committed HOLD
	// without writing a new policy event.
	renamePolicyColumn := func(from, to string) {
		t.Helper()
		if _, err := env.DB.Pool.Exec(ctx, "ALTER TABLE agent_version_policies RENAME COLUMN "+from+" TO "+to); err != nil {
			t.Fatal(err)
		}
	}
	policyReadFailures := func(envelope string) int {
		count := 0
		for line := range strings.SplitSeq(env.Logs.String(), "\n") {
			if strings.Contains(line, "agent_envelope_failed") && strings.Contains(line, envelope) && strings.Contains(line, "SQLSTATE 42703") {
				count++
			}
		}
		return count
	}
	renamePolicyColumn("updated_by_id", "unavailable_updated_by_id")
	dev, agent := setupAgent(t, env, org, nil)
	channel := env.App.Service.Hub.Live(dev.ID)
	testenv.Eventually(t, "both startup policy reads failed", func() bool {
		return policyReadFailures("_CapabilityReport") == 1 && policyReadFailures("_StateReport") == 1
	})
	t.Log("capability and initial state report policy reads failed after HOLD committed")

	heartbeat := func(seq uint64) {
		t.Helper()
		agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{
			Heartbeat: &ownsandv1.Heartbeat{
				Sequence: seq, UpdateState: ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE, UpdateTargetVersion: "1.1.0",
			},
		}})
		agent.WaitFor("heartbeat acknowledgement", func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetHeartbeatAck().GetSequence() == seq
		})
	}
	heartbeat(1)
	testenv.Eventually(t, "retry also failed while the column was unavailable", func() bool {
		return policyReadFailures("_Heartbeat") == 1
	})
	renamePolicyColumn("unavailable_updated_by_id", "updated_by_id")
	heartbeat(2)
	agent.WaitFor("withdrawal on the original stream", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetWithdrawAgentUpdate() != nil
	})

	renamePolicyColumn("updated_by_id", "unavailable_updated_by_id")
	heartbeat(3)
	// The next acknowledgement follows all work for heartbeat 3.
	heartbeat(4)
	if failures := policyReadFailures("_Heartbeat"); failures != 1 {
		t.Fatalf("failed heartbeat policy reads = %d, want 1 before recovery", failures)
	}
	withdrawals := 0
	for _, command := range agent.Commands() {
		if command.GetWithdrawAgentUpdate() != nil {
			withdrawals++
		}
	}
	if withdrawals != 1 || env.App.Service.Hub.Live(dev.ID) != channel {
		t.Fatalf("withdrawals = %d, original channel still live = %t", withdrawals, env.App.Service.Hub.Live(dev.ID) == channel)
	}
	t.Log("heartbeat 2 delivered one HOLD withdrawal on the original reconciled HTTP/2 stream; later heartbeats stopped retrying")
}

// TestHoldWithdrawsQueuedAgentUpdate checks the withdrawal of a queued update
// under HOLD: a live change to HOLD sends one withdrawal and no target, a
// change back to FOLLOW_DEFAULT sends the target again, and a replacement
// channel under HOLD receives one withdrawal for the earlier offer. A revoked
// running version still gets the revocation recovery instead of a withdrawal,
// and an older agent that answers UNIMPLEMENTED only produces a log line.
func TestHoldWithdrawsQueuedAgentUpdate(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test reads the stacks of every goroutine in the
	// process, so goroutines of a parallel test would change its result.
	const (
		follow = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_FOLLOW_DEFAULT
		hold   = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD
	)
	setPolicy := func(t *testing.T, org *testenv.Org, mode ownsandv1.AgentVersionPolicyMode) {
		t.Helper()
		if _, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(context.Background(), connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{OrganizationId: org.ID, Mode: mode})); err != nil {
			t.Fatal(err)
		}
	}
	isWithdraw := func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetWithdrawAgentUpdate() != nil }
	// settle waits until the lease holder evaluated every earlier policy
	// event: it processes control events in order, so the configuration that a
	// later limits change pushes shows that the earlier policy events ran. A
	// heartbeat then shows that the channel handled its earlier envelopes.
	var settleN int32
	settle := func(t *testing.T, org *testenv.Org, dev *testenv.Device, agent *testenv.FakeAgent) {
		settleN++
		if _, err := org.OwnerClient.Device.UpdateDeviceLimits(context.Background(), connect.NewRequest(&ownsandv1.UpdateDeviceLimitsRequest{OrganizationId: org.ID, DeviceId: dev.ID,
			Limits: &ownsandv1.DeviceLimits{VcpuCount: 10 + settleN, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 200}})); err != nil {
			t.Fatal(err)
		}
		agent.WaitFor("new configuration", func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetConfiguration().GetLimits().GetVcpuCount() == 10+settleN
		})
		agent.Heartbeat(uint64(settleN))
		agent.WaitFor("heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == uint64(settleN) })
	}
	count := func(agent *testenv.FakeAgent) (updates, withdrawals int) {
		for _, c := range agent.Commands() {
			if c.GetUpdateAgent() != nil {
				updates++
			}
			if c.GetWithdrawAgentUpdate() != nil {
				withdrawals++
			}
		}
		return
	}

	t.Run("hold withdraws and follow default resends the target", func(t *testing.T) {
		env := testenv.New(t)
		ctx := context.Background()
		org := env.NewOrg("alice")
		if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.1.0', 1, 1, true, false), ('1.0.0', 1, 1, false, false)"); err != nil {
			t.Fatal(err)
		}
		dev, agent := setupAgent(t, env, org, nil)
		agent.WaitFor("update command", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetUpdateAgent() != nil })

		setPolicy(t, org, hold)
		agent.WaitFor("withdrawal", isWithdraw)
		// A repeated evaluation under HOLD sends no second withdrawal.
		setPolicy(t, org, hold)
		settle(t, org, dev, agent)
		if u, w := count(agent); u != 1 || w != 1 {
			t.Fatalf("under HOLD: %d updates, %d withdrawals, want 1 and 1", u, w)
		}

		setPolicy(t, org, follow)
		agent.Eventually("the target again", func() bool { u, _ := count(agent); return u == 2 })
		var last *ownsandv1.UpdateAgentCommand
		for _, c := range agent.Commands() {
			if c.GetUpdateAgent() != nil {
				last = c.GetUpdateAgent()
			}
		}
		if last.GetTargetVersion() != "1.1.0" || last.GetRevocationRecovery() {
			t.Fatalf("resent update = %v", last)
		}

		setPolicy(t, org, hold)
		agent.Eventually("a second withdrawal", func() bool { _, w := count(agent); return w == 2 })
		// The send log must hold exactly one record for the second
		// withdrawal's own command ID. The first withdrawal's record or a
		// command result record must not satisfy this check.
		var secondID string
		for _, c := range agent.Commands() {
			if c.GetWithdrawAgentUpdate() != nil {
				secondID = c.GetCommandId()
			}
		}
		if secondID == "" {
			t.Fatalf("the second withdrawal has no command ID")
		}
		agent.Eventually("the second withdrawal in the command send logs", func() bool {
			sent := 0
			for _, line := range strings.Split(env.Logs.String(), "\n") {
				var rec struct {
					Msg       string `json:"msg"`
					CommandID string `json:"command_id"`
					Command   string `json:"command"`
				}
				if json.Unmarshal([]byte(line), &rec) != nil {
					continue
				}
				if rec.Msg == "agent_command_sent" && rec.CommandID == secondID && rec.Command == "withdraw_agent_update" {
					sent++
				}
			}
			return sent == 1
		})
	})

	t.Run("each entry into hold sends one withdrawal without a target in between", func(t *testing.T) {
		env := testenv.New(t)
		ctx := context.Background()
		org := env.NewOrg("alice")
		// The default equals the running version, so FOLLOW_DEFAULT sends no
		// command between the two HOLD periods.
		if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.0.0', 1, 1, true, false)"); err != nil {
			t.Fatal(err)
		}
		dev, agent := setupAgent(t, env, org, nil)
		settle(t, org, dev, agent)

		setPolicy(t, org, hold)
		agent.Eventually("the first withdrawal", func() bool { _, w := count(agent); return w == 1 })
		setPolicy(t, org, follow)
		settle(t, org, dev, agent)
		if u, w := count(agent); u != 0 || w != 1 {
			t.Fatalf("after FOLLOW_DEFAULT: %d updates, %d withdrawals, want 0 and 1", u, w)
		}

		setPolicy(t, org, hold)
		agent.Eventually("the second withdrawal", func() bool { _, w := count(agent); return w == 2 })
		// A repeated evaluation inside the second HOLD period adds none.
		setPolicy(t, org, hold)
		settle(t, org, dev, agent)
		if u, w := count(agent); u != 0 || w != 2 {
			t.Fatalf("after the second HOLD: %d updates, %d withdrawals, want 0 and 2", u, w)
		}
	})

	t.Run("a reconnect under hold sends one withdrawal", func(t *testing.T) {
		env := testenv.New(t)
		ctx := context.Background()
		org := env.NewOrg("alice")
		if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.1.0', 1, 1, true, false), ('1.0.0', 1, 1, false, false)"); err != nil {
			t.Fatal(err)
		}
		setPolicy(t, org, follow)
		dev, agent := setupAgent(t, env, org, nil)
		update := agent.WaitFor("update command on the original channel", func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetCommand().GetUpdateAgent() != nil
		}).GetCommand().GetUpdateAgent()
		if update.GetTargetVersion() != "1.1.0" || update.GetRevocationRecovery() {
			t.Fatalf("original channel received %v, want an ordinary update to 1.1.0", update)
		}
		agent.Close()
		testenv.Eventually(t, "original channel removed from the hub", func() bool { return env.App.Service.Hub.Get(dev.ID) == nil })
		if u, w := count(agent); u != 1 || w != 0 {
			t.Fatalf("original channel: %d updates, %d withdrawals, want 1 and 0", u, w)
		}

		// Process the HOLD event while the device is offline so the initial
		// withdrawal has to come from reconciling the replacement channel.
		setPolicy(t, org, hold)
		holdEvent, err := events.LatestID(ctx, env.DB.Pool)
		if err != nil {
			t.Fatal(err)
		}
		testenv.Eventually(t, "HOLD event processed while the device is offline", func() bool {
			cursor, ok := env.App.Control.ProcessedCursor()
			return ok && cursor >= holdEvent
		})

		replacement := env.NewFakeAgent(dev)
		replacement.Connect()
		replacement.WaitFor("withdrawal on the replacement channel", isWithdraw)

		// Reevaluate HOLD through both the policy event and a new state report.
		setPolicy(t, org, hold)
		replacement.SendStateReport()
		settle(t, org, dev, replacement)
		if u, w := count(replacement); u != 0 || w != 1 {
			t.Fatalf("replacement channel: %d updates, %d withdrawals, want 0 and 1", u, w)
		}
	})

	t.Run("a revoked running version recovers instead of withdrawing", func(t *testing.T) {
		env := testenv.New(t)
		ctx := context.Background()
		org := env.NewOrg("alice")
		if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.1.0', 1, 1, true, false), ('1.0.0', 1, 1, false, true)"); err != nil {
			t.Fatal(err)
		}
		setPolicy(t, org, hold)
		dev, agent := setupAgent(t, env, org, nil)
		up := agent.WaitFor("recovery update", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetUpdateAgent() != nil }).GetCommand().GetUpdateAgent()
		if up.GetTargetVersion() != "1.1.0" || !up.GetRevocationRecovery() {
			t.Fatalf("update = %v", up)
		}
		settle(t, org, dev, agent)
		if _, w := count(agent); w != 0 {
			t.Fatalf("%d withdrawals under a revocation recovery", w)
		}
	})

	t.Run("an older agent answers UNIMPLEMENTED", func(t *testing.T) {
		env := testenv.New(t)
		ctx := context.Background()
		org := env.NewOrg("alice")
		if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.1.0', 1, 1, true, false), ('1.0.0', 1, 1, false, false)"); err != nil {
			t.Fatal(err)
		}
		dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
		agent := env.NewFakeAgent(dev)
		agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
			if cmd.GetWithdrawAgentUpdate() != nil {
				return &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNIMPLEMENTED, Message: "unknown command"}}
			}
			return a.DefaultAnswer(cmd)
		})
		agent.Connect()
		agent.WaitFor("update command", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetUpdateAgent() != nil })
		setPolicy(t, org, hold)
		agent.WaitFor("withdrawal", isWithdraw)
		settle(t, org, dev, agent)
		testenv.Eventually(t, "the UNIMPLEMENTED result in the logs", func() bool {
			logs := env.Logs.String()
			return strings.Contains(logs, "agent_command_result") && strings.Contains(logs, `"result":"ERROR_CODE_UNIMPLEMENTED"`)
		})
		// The channel stays open and the server does not retry.
		select {
		case <-agent.Closed():
			t.Fatal("the channel closed after UNIMPLEMENTED")
		default:
		}
		if _, w := count(agent); w != 1 {
			t.Fatalf("%d withdrawals, want 1", w)
		}
	})

	// The channel handler and the control event processor both evaluate the
	// update of one channel. While another decision for the channel runs, a
	// policy change must wait: a decision that read an older policy could
	// otherwise queue its command after the command of a newer decision.
	t.Run("an update decision waits for the decision that runs on the channel", func(t *testing.T) {
		env := testenv.New(t)
		ctx := context.Background()
		org := env.NewOrg("alice")
		if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.1.0', 1, 1, true, false), ('1.0.0', 1, 1, false, false)"); err != nil {
			t.Fatal(err)
		}
		dev, agent := setupAgent(t, env, org, nil)
		agent.WaitFor("update command", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetUpdateAgent() != nil })
		conn := env.App.Service.Hub.Live(dev.ID)
		if conn == nil {
			t.Fatal("the device has no live channel")
		}

		unlock, err := conn.LockUpdates(ctx)
		if err != nil {
			t.Fatal(err)
		}
		unlocked := false
		defer func() {
			if !unlocked {
				unlock()
			}
		}()
		setPolicy(t, org, hold)
		// The policy change reaches the control event processor, which
		// evaluates the update of the channel and blocks on the update lock.
		// Wait until a goroutine is parked there before the lock is released;
		// a fixed sleep cannot tell a blocked processor from a slow one.
		awaitUpdateLockWait(t)
		// The blocked decision sends nothing while the lock is held; a short
		// bounded wait catches a withdrawal that would arrive early.
		time.Sleep(100 * time.Millisecond)
		if _, w := count(agent); w != 0 {
			t.Fatalf("%d withdrawals while another decision held the channel", w)
		}
		unlock()
		unlocked = true
		agent.WaitFor("withdrawal after the decision ended", isWithdraw)
	})
}

// goroutineStacks returns the stack traces of all goroutines.
func goroutineStacks() string {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return string(buf[:n])
		}
		buf = make([]byte, 2*len(buf))
	}
}

// updateLockWaiters counts the goroutines parked in an update evaluation
// while they wait for the channel's update lock.
func updateLockWaiters(stacks string) int {
	waiters := 0
	for _, trace := range strings.Split(stacks, "\n\n") {
		header, _, _ := strings.Cut(trace, "\n")
		blocked := strings.Contains(header, "[select")
		if blocked && strings.Contains(trace, "(*Service).evaluateUpdate") && strings.Contains(trace, "(*Conn).LockUpdates") {
			waiters++
		}
	}
	return waiters
}

// awaitUpdateLockWait fails the test unless a goroutine reaches the wait for
// the update lock of a channel before the deadline. It reports the stacks of
// all goroutines on failure.
func awaitUpdateLockWait(t *testing.T) {
	t.Helper()
	const deadline = 10 * time.Second
	end := time.Now().Add(deadline)
	for time.Now().Before(end) {
		if updateLockWaiters(goroutineStacks()) > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no goroutine waited for the update lock within %s; goroutines:\n%s", deadline, goroutineStacks())
}

// TestAgentUpdateTargetOrdering checks which update target the control
// plane sends for a running version, the releases of the platform and the
// organization policy: an ordinary default is a target only when it is
// strictly newer, a pin is sent as it is, and a revocation recovery selects
// the default even when it is lower.
func TestAgentUpdateTargetOrdering(t *testing.T) {
	t.Parallel()
	type release struct {
		version            string
		isDefault, revoked bool
	}
	const (
		follow = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_FOLLOW_DEFAULT
		pin    = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN
		hold   = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD
	)
	cases := []struct {
		name         string
		running      string
		releases     []release
		mode         ownsandv1.AgentVersionPolicyMode
		pinned       string
		wantTarget   string // empty: no update command
		wantRecovery bool
		wantWarning  bool
	}{
		{name: "lower default is not a downgrade", running: "1.10.0", releases: []release{{"1.9.0", true, false}, {"1.10.0", false, false}}, mode: follow},
		{name: "numeric minor ordering sends a newer default", running: "1.9.0", releases: []release{{"1.10.0", true, false}, {"1.9.0", false, false}}, mode: follow, wantTarget: "1.10.0"},
		{name: "numeric patch ordering sends a newer default", running: "1.2.9", releases: []release{{"1.2.10", true, false}}, mode: follow, wantTarget: "1.2.10"},
		{name: "equal default with a v prefix", running: "1.9.0", releases: []release{{"v1.9.0", true, false}}, mode: follow},
		{name: "a release is newer than its pre-release", running: "1.9.0-rc.1", releases: []release{{"1.9.0", true, false}}, mode: follow, wantTarget: "1.9.0"},
		{name: "a pre-release default is older than the release", running: "1.9.0", releases: []release{{"1.9.0-rc.1", true, false}}, mode: follow},
		{name: "a higher numeric pre-release identifier is not a downgrade", running: "1.9.0-rc.10", releases: []release{{"1.9.0-rc.2", true, false}}, mode: follow},
		{name: "a higher numeric pre-release identifier is newer", running: "1.9.0-rc.2", releases: []release{{"1.9.0-rc.10", true, false}}, mode: follow, wantTarget: "1.9.0-rc.10"},
		{name: "unrecognized running version", running: "dev-build", releases: []release{{"1.9.0", true, false}}, mode: follow, wantWarning: true},
		{name: "unrecognized default version", running: "1.9.0", releases: []release{{"latest", true, false}}, mode: follow, wantWarning: true},
		{name: "zero-padded running version", running: "01.0.0", releases: []release{{"1.1.0", true, false}}, mode: follow, wantWarning: true},
		{name: "zero-padded default version", running: "1.0.0", releases: []release{{"01.1.0", true, false}}, mode: follow, wantWarning: true},
		{name: "signed default version", running: "1.0.0", releases: []release{{"+1.1.0", true, false}}, mode: follow, wantWarning: true},
		{name: "no default release", running: "1.9.0", releases: []release{{"1.8.0", false, false}}, mode: follow},
		{name: "lower pin is sent without recovery", running: "1.10.0", releases: []release{{"1.10.0", true, false}, {"1.9.0", false, false}}, mode: pin, pinned: "1.9.0", wantTarget: "1.9.0"},
		{name: "a pin equal to the running version is sent without recovery", running: "1.9.0", releases: []release{{"1.10.0", true, false}, {"1.9.0", false, false}}, mode: pin, pinned: "1.9.0", wantTarget: "1.9.0"},
		{name: "a pin equal to the running version with a v prefix is sent as pinned", running: "1.9.0", releases: []release{{"1.10.0", true, false}}, mode: pin, pinned: "v1.9.0", wantTarget: "v1.9.0"},
		{name: "healthy hold sends nothing", running: "1.0.0", releases: []release{{"1.1.0", true, false}}, mode: hold},
		{name: "revoked running version recovers to a lower default", running: "1.10.0", releases: []release{{"1.9.0", true, false}, {"1.10.0", false, true}}, mode: follow, wantTarget: "1.9.0", wantRecovery: true},
		{name: "revoked running version recovers under hold", running: "1.10.0", releases: []release{{"1.9.0", true, false}, {"1.10.0", false, true}}, mode: hold, wantTarget: "1.9.0", wantRecovery: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := testenv.New(t)
			ctx := context.Background()
			org := env.NewOrg("alice")
			for _, r := range c.releases {
				if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ($1, 1, 1, $2, $3)", r.version, r.isDefault, r.revoked); err != nil {
					t.Fatal(err)
				}
			}
			if c.mode != follow {
				if _, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{OrganizationId: org.ID, Mode: c.mode, PinnedVersion: c.pinned})); err != nil {
					t.Fatal(err)
				}
			}
			dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
			agent := env.NewFakeAgent(dev)
			agent.AgentVersion = c.running
			agent.Connect()
			if c.wantTarget != "" {
				up := agent.WaitFor("update command", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetUpdateAgent() != nil }).GetCommand().GetUpdateAgent()
				if up.GetTargetVersion() != c.wantTarget || up.GetRevocationRecovery() != c.wantRecovery {
					t.Fatalf("update = %v, want target %q recovery %t", up, c.wantTarget, c.wantRecovery)
				}
			}
			// The channel handles envelopes in order, so the acknowledgement
			// of a heartbeat that follows the capability and state reports
			// shows that their update evaluation finished.
			agent.Heartbeat(1)
			agent.WaitFor("heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 1 })
			var updates []*ownsandv1.UpdateAgentCommand
			for _, e := range agent.Received() {
				if u := e.GetCommand().GetUpdateAgent(); u != nil {
					updates = append(updates, u)
				}
			}
			wantCount := 0
			if c.wantTarget != "" {
				wantCount = 1
			}
			if len(updates) != wantCount {
				t.Fatalf("update commands = %v, want %d", updates, wantCount)
			}
			logs := env.Logs.String()
			warned := strings.Contains(logs, "agent_update_skipped") && strings.Contains(logs, fmt.Sprintf(`"device_id":%q`, dev.ID)) && strings.Contains(logs, "version_not_comparable")
			if warned != c.wantWarning || (!c.wantWarning && strings.Contains(logs, "agent_update_skipped")) {
				t.Fatalf("warning logged = %t, want %t", warned, c.wantWarning)
			}
		})
	}
}

// TestPinEqualToRunningVersionDropsQueuedUpdate checks that a PIN whose
// version equals the running version is still sent, once per channel and
// decision: the agent may hold a queued newer update, and a command for the
// version that it already runs makes it drop that update. FOLLOW_DEFAULT with
// an equal default sends nothing.
func TestPinEqualToRunningVersionDropsQueuedUpdate(t *testing.T) {
	t.Parallel()
	const (
		follow = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_FOLLOW_DEFAULT
		pin    = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN
	)
	setPolicy := func(t *testing.T, org *testenv.Org, mode ownsandv1.AgentVersionPolicyMode, pinned string) {
		t.Helper()
		if _, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(context.Background(), connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{OrganizationId: org.ID, Mode: mode, PinnedVersion: pinned})); err != nil {
			t.Fatal(err)
		}
	}
	// settle waits until the lease holder evaluated every earlier policy
	// event (it processes control events in order, so the configuration of a
	// later limits change shows it) and the channel handled the earlier
	// envelopes.
	var settleN int32
	settle := func(t *testing.T, org *testenv.Org, dev *testenv.Device, agent *testenv.FakeAgent) {
		t.Helper()
		settleN++
		if _, err := org.OwnerClient.Device.UpdateDeviceLimits(context.Background(), connect.NewRequest(&ownsandv1.UpdateDeviceLimitsRequest{OrganizationId: org.ID, DeviceId: dev.ID,
			Limits: &ownsandv1.DeviceLimits{VcpuCount: 10 + settleN, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 200}})); err != nil {
			t.Fatal(err)
		}
		agent.WaitFor("new configuration", func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetConfiguration().GetLimits().GetVcpuCount() == 10+settleN
		})
		agent.Heartbeat(uint64(100 + settleN))
		agent.WaitFor("heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == uint64(100+settleN) })
	}
	updates := func(agent *testenv.FakeAgent) (out []*ownsandv1.UpdateAgentCommand) {
		for _, c := range agent.Commands() {
			if u := c.GetUpdateAgent(); u != nil {
				out = append(out, u)
			}
		}
		return out
	}
	wantUpdates := func(t *testing.T, agent *testenv.FakeAgent, want ...string) {
		t.Helper()
		got := updates(agent)
		if len(got) != len(want) {
			t.Fatalf("update commands = %v, want targets %v", got, want)
		}
		for i, u := range got {
			if u.GetTargetVersion() != want[i] || u.GetRevocationRecovery() {
				t.Fatalf("update %d = %v, want target %q without recovery", i, u, want[i])
			}
		}
	}

	t.Run("a pin to the running version drops a queued update", func(t *testing.T) {
		env := testenv.New(t)
		ctx := context.Background()
		org := env.NewOrg("alice")
		if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.1.0', 1, 1, true, false), ('1.0.0', 1, 1, false, false)"); err != nil {
			t.Fatal(err)
		}
		dev, agent := setupAgent(t, env, org, nil)
		agent.WaitFor("queued update target", func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetCommand().GetUpdateAgent().GetTargetVersion() == "1.1.0"
		})
		// The agent verified the target and holds it until it is idle.
		agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: 1, UpdateState: ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE, UpdateTargetVersion: "1.1.0"}}})
		agent.WaitFor("heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 1 })

		setPolicy(t, org, pin, "1.0.0")
		agent.Eventually("the pin command", func() bool { return len(updates(agent)) == 2 })
		wantUpdates(t, agent, "1.1.0", "1.0.0")

		// The agent drops the queued update and reports it.
		agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: 2, UpdateState: ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE}}})
		agent.WaitFor("heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 2 })
		eventuallyChannel(t, "up to date stored", func(ctx context.Context) (bool, error) {
			var state int16
			var since *time.Time
			err := env.DB.Pool.QueryRow(ctx, "SELECT update_state, pending_idle_since FROM devices WHERE device_id = $1", dev.ID).Scan(&state, &since)
			return state == int16(ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE) && since == nil, err
		})

		// The same decision on the same channel sends nothing again.
		setPolicy(t, org, pin, "1.0.0")
		settle(t, org, dev, agent)
		wantUpdates(t, agent, "1.1.0", "1.0.0")

		// A change back to FOLLOW_DEFAULT sends the newer default again.
		setPolicy(t, org, follow, "")
		agent.Eventually("the default again", func() bool { return len(updates(agent)) == 3 })
		wantUpdates(t, agent, "1.1.0", "1.0.0", "1.1.0")
	})

	t.Run("a pin to the running version is sent once per channel", func(t *testing.T) {
		env := testenv.New(t)
		ctx := context.Background()
		org := env.NewOrg("alice")
		if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.0.0', 1, 1, true, false)"); err != nil {
			t.Fatal(err)
		}
		setPolicy(t, org, pin, "1.0.0")
		dev, agent := setupAgent(t, env, org, nil)
		agent.WaitFor("pin command", func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetCommand().GetUpdateAgent().GetTargetVersion() == "1.0.0"
		})
		// Repeated evaluations on the same channel send no second command.
		setPolicy(t, org, pin, "1.0.0")
		settle(t, org, dev, agent)
		agent.SendStateReport()
		settle(t, org, dev, agent)
		wantUpdates(t, agent, "1.0.0")

		// A new channel may meet an agent that still holds a queued update,
		// so it gets the command once more.
		agent.Close()
		again := env.NewFakeAgent(dev)
		again.Connect()
		again.WaitFor("pin command on the new channel", func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetCommand().GetUpdateAgent().GetTargetVersion() == "1.0.0"
		})
		again.Heartbeat(1)
		again.WaitFor("heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 1 })
		wantUpdates(t, again, "1.0.0")
	})

	t.Run("an equal default under FOLLOW_DEFAULT sends nothing", func(t *testing.T) {
		env := testenv.New(t)
		ctx := context.Background()
		org := env.NewOrg("alice")
		if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.0.0', 1, 1, true, false)"); err != nil {
			t.Fatal(err)
		}
		dev, agent := setupAgent(t, env, org, nil)
		settle(t, org, dev, agent)
		wantUpdates(t, agent)
		for _, cmd := range agent.Commands() {
			if cmd.GetWithdrawAgentUpdate() != nil {
				t.Fatal("fresh agent received a withdrawal")
			}
		}
	})
}

func TestFollowDefaultWithdrawsObsoleteUpdate(t *testing.T) {
	t.Parallel()
	const (
		follow = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_FOLLOW_DEFAULT
		pin    = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN
	)
	for _, tc := range []struct {
		name, platformDefault string
		reconnect             bool
		legacyOffer           bool
	}{
		{name: "equal default on the same channel", platformDefault: "1.0.0"},
		{name: "equal default on reconnect before the first heartbeat", platformDefault: "1.0.0", reconnect: true},
		{name: "older default", platformDefault: "0.9.0"},
		{name: "no default"},
		{name: "offer from an older control plane appears in a later heartbeat", platformDefault: "1.0.0", reconnect: true, legacyOffer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			ctx := context.Background()
			org := env.NewOrg("alice")
			if tc.platformDefault != "" {
				if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ($1, 1, 1, true, false)", tc.platformDefault); err != nil {
					t.Fatal(err)
				}
			}
			setPolicy := func(mode ownsandv1.AgentVersionPolicyMode, version string) {
				t.Helper()
				if _, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{
					OrganizationId: org.ID, Mode: mode, PinnedVersion: version,
				})); err != nil {
					t.Fatal(err)
				}
			}
			setPolicy(pin, "0.8.0")
			dev, agent := setupAgent(t, env, org, nil)
			agent.WaitFor("pinned downgrade", func(e *ownsandv1.AgentEnvelope) bool {
				return e.GetCommand().GetUpdateAgent().GetTargetVersion() == "0.8.0"
			})
			if tc.reconnect {
				agent.Close()
				testenv.Eventually(t, "original channel removed from the hub", func() bool { return env.App.Service.Hub.Get(dev.ID) == nil })
			}
			if tc.legacyOffer {
				if _, err := env.DB.Pool.Exec(ctx, "UPDATE devices SET update_offer_id = NULL WHERE device_id = $1", dev.ID); err != nil {
					t.Fatal(err)
				}
			}
			setPolicy(follow, "")
			if tc.reconnect {
				// Process the FOLLOW_DEFAULT event while the device is offline.
				// A pending event could otherwise deliver to the replacement
				// channel and send the withdrawal that the reconnect trigger
				// under test has to send: the startup evaluation of the stored
				// offer, or the heartbeat evaluation of the legacy offer.
				followEvent, err := events.LatestID(ctx, env.DB.Pool)
				if err != nil {
					t.Fatal(err)
				}
				testenv.Eventually(t, "FOLLOW_DEFAULT event processed while the device is offline", func() bool {
					cursor, ok := env.App.Control.ProcessedCursor()
					return ok && cursor >= followEvent
				})
				agent = env.NewFakeAgent(dev)
				agent.Connect()
			}
			isWithdraw := func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetWithdrawAgentUpdate() != nil }
			// The agent sends no heartbeat before the withdrawal in the
			// stored-offer reconnect case, so the startup evaluation of the
			// reconciled channel has to send it.
			heartbeatSeq := uint64(1)
			if tc.legacyOffer {
				// The channel handler runs the envelopes of a channel in order,
				// so the acknowledgement of this heartbeat shows that the startup
				// evaluation returned. The recorded offer is missing, so it sends
				// nothing. Only the state-reporting heartbeat below can produce
				// the withdrawal.
				agent.Heartbeat(heartbeatSeq)
				agent.WaitFor("barrier heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool {
					return e.GetHeartbeatAck().GetSequence() == heartbeatSeq
				})
				for _, cmd := range agent.Commands() {
					if cmd.GetWithdrawAgentUpdate() != nil {
						t.Fatal("received a withdrawal before the state-reporting heartbeat")
					}
				}
				heartbeatSeq++
				agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{
					Sequence: heartbeatSeq, UpdateState: ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE, UpdateTargetVersion: "0.8.0",
				}}})
				heartbeatSeq++
			}
			agent.WaitFor("withdrawal", isWithdraw)
			eventuallyChannel(t, "successful withdrawal clears the recorded offer", func(ctx context.Context) (bool, error) {
				var cleared bool
				err := env.DB.Pool.QueryRow(ctx, "SELECT update_offer_id IS NULL FROM devices WHERE device_id = $1", dev.ID).Scan(&cleared)
				return cleared, err
			})

			agent.SendStateReport()
			agent.Heartbeat(heartbeatSeq)
			agent.WaitFor("heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool {
				return e.GetHeartbeatAck().GetSequence() == heartbeatSeq
			})
			var updates, withdrawals int
			for _, cmd := range agent.Commands() {
				if cmd.GetUpdateAgent() != nil {
					updates++
				}
				if cmd.GetWithdrawAgentUpdate() != nil {
					withdrawals++
				}
			}
			wantUpdates := 1
			if tc.reconnect {
				wantUpdates = 0
			}
			if updates != wantUpdates || withdrawals != 1 {
				t.Fatalf("got %d updates and %d withdrawals, want %d and 1", updates, withdrawals, wantUpdates)
			}
		})
	}
}

func TestRevokedPinRecoversToRunningDefault(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		initialPin string
	}{
		{name: "replaces a newer pin", initialPin: "1.1.0"},
		{name: "replaces an ordinary command for the same target", initialPin: "1.0.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			ctx := context.Background()
			org := env.NewOrg("alice")
			if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.0.0', 1, 1, true, false), ('1.1.0', 1, 1, false, false)"); err != nil {
				t.Fatal(err)
			}
			setPin := func(version string) {
				t.Helper()
				if _, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{
					OrganizationId: org.ID, Mode: ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN, PinnedVersion: version,
				})); err != nil {
					t.Fatal(err)
				}
			}
			setPin(tc.initialPin)
			dev, agent := setupAgent(t, env, org, nil)

			type update struct {
				target   string
				recovery bool
			}
			recovery := update{target: "1.0.0", recovery: true}
			var sequence uint64
			checkUpdates := func(agent *testenv.FakeAgent, want ...update) {
				t.Helper()
				// A heartbeat acknowledgment follows the update evaluations
				// from earlier capability and state reports on this channel.
				sequence++
				agent.Heartbeat(sequence)
				agent.WaitFor("heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool {
					return e.GetHeartbeatAck().GetSequence() == sequence
				})
				var got []update
				for _, cmd := range agent.Commands() {
					if u := cmd.GetUpdateAgent(); u != nil {
						got = append(got, update{target: u.GetTargetVersion(), recovery: u.GetRevocationRecovery()})
					}
				}
				if !slices.Equal(got, want) {
					t.Fatalf("update commands = %v, want %v", got, want)
				}
			}
			ordinary := update{target: tc.initialPin}
			checkUpdates(agent, ordinary)

			func() {
				if tc.initialPin != "1.1.0" {
					// Change the stored pin while the release is still valid.
					// Keep evaluation waiting until the revocation is visible.
					conn := env.App.Service.Hub.Live(dev.ID)
					unlock, err := conn.LockUpdates(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer unlock()
					setPin("1.1.0")
				}
				if _, err := env.DB.Pool.Exec(ctx, "UPDATE agent_releases SET revoked = true WHERE version = '1.1.0' AND host_os = 1 AND arch = 1"); err != nil {
					t.Fatal(err)
				}
			}()

			agent.SendStateReport()
			checkUpdates(agent, ordinary, recovery)
			agent.SendStateReport()
			checkUpdates(agent, ordinary, recovery)

			agent.Close()
			again := env.NewFakeAgent(dev)
			again.Connect()
			checkUpdates(again, recovery)
			again.SendStateReport()
			checkUpdates(again, recovery)
		})
	}
}

func TestDeviceRemovalOverTheChannel(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	created, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatalf("CreateSandbox: %v", err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if _, err := org.OwnerClient.Device.RemoveDevice(ctx, connect.NewRequest(&ownsandv1.RemoveDeviceRequest{OrganizationId: org.ID, DeviceId: dev.ID})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("clean-up command", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetCleanUp() != nil })
	select {
	case <-agent.Closed():
	case <-time.After(5 * time.Second):
		t.Fatal("the channel stayed open after the removal")
	}
	var state int16
	if err := env.DB.Pool.QueryRow(ctx, "SELECT state FROM devices WHERE device_id = $1", dev.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if got := ownsandv1.DeviceState(state); got != ownsandv1.DeviceState_DEVICE_STATE_REMOVED {
		t.Fatalf("device state after channel cleanup = %s, want REMOVED", got)
	}
	sb := getSandbox(t, org.OwnerClient, org.ID, id)
	if sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED || sb.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DEVICE_REMOVED {
		t.Fatalf("sandbox after removal = %v", sb)
	}
}

// TestDeleteSnapshotDeletesLocalCopy checks that DeleteSnapshot sends the
// delete-snapshot command to the device, and that a state report that
// lists a snapshot without a record gets the command too.
func TestDeleteSnapshotDeletesLocalCopy(t *testing.T) {
	t.Parallel()
	timing := api.Timing{HeartbeatTimeout: 45 * time.Second, CommandWait: time.Second, EventPoll: 50 * time.Millisecond, OfflineSweep: 100 * time.Millisecond, CleanupPoll: time.Hour, ImportWait: time.Second}
	env := testenv.New(t, func(o *app.Options) { o.Timing = &timing })
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	c := org.OwnerClient
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatalf("CreateSandbox: %v", err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, c, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	snap, err := c.Snapshot.CreateSnapshot(ctx, connect.NewRequest(&ownsandv1.CreateSnapshotRequest{OrganizationId: org.ID, SandboxId: sandboxID}))
	if err != nil {
		t.Fatal(err)
	}
	snapID := snap.Msg.GetSnapshot().GetSnapshotId()
	agent.Eventually("snapshot on the device", func() bool { return agent.HasSnapshot(snapID) })
	eventuallyChannel(t, "snapshot ready", func(ctx context.Context) (bool, error) {
		s, err := c.Snapshot.GetSnapshot(ctx, connect.NewRequest(&ownsandv1.GetSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID}))
		return err == nil && s.Msg.GetSnapshot().GetState() == ownsandv1.SnapshotState_SNAPSHOT_STATE_READY, nil
	})
	if _, err := c.Snapshot.DeleteSnapshot(ctx, connect.NewRequest(&ownsandv1.DeleteSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("delete snapshot command", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetDeleteSnapshot().GetSnapshotId() == snapID
	})
	agent.Eventually("local copy deleted", func() bool { return !agent.HasSnapshot(snapID) })

	// A copy that the device kept while it missed the command (offline, or
	// an older agent) is deleted after its next state report.
	agent.Close()
	stale, _ := uuidv7.NewString()
	agent2 := env.NewFakeAgent(dev)
	agent2.OnCommand = func(fa *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		return fa.DefaultAnswer(cmd)
	}
	agent2.SetSandbox(sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, 0)
	agent2.AddSnapshot(&ownsandv1.SnapshotStateEntry{SnapshotId: stale, State: ownsandv1.SnapshotState_SNAPSHOT_STATE_READY, GuestOs: ownsandv1.GuestOs_GUEST_OS_LINUX})
	agent2.Connect()
	agent2.WaitFor("delete stale snapshot command", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetDeleteSnapshot().GetSnapshotId() == stale
	})
	agent2.Eventually("stale copy deleted", func() bool { return !agent2.HasSnapshot(stale) })
}

func TestSnapshotsTemplatesAndExport(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, nil)
	c := org.OwnerClient
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatalf("CreateSandbox: %v", err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, c, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)

	snap, err := c.Snapshot.CreateSnapshot(ctx, connect.NewRequest(&ownsandv1.CreateSnapshotRequest{OrganizationId: org.ID, SandboxId: sandboxID}))
	if err != nil || snap.Msg.GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_CREATING {
		t.Fatalf("create snapshot: %v %v", snap, err)
	}
	snapID := snap.Msg.GetSnapshot().GetSnapshotId()
	eventuallyChannel(t, "snapshot ready", func(ctx context.Context) (bool, error) {
		s, err := c.Snapshot.GetSnapshot(ctx, connect.NewRequest(&ownsandv1.GetSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID}))
		return err == nil && s.Msg.GetSnapshot().GetState() == ownsandv1.SnapshotState_SNAPSHOT_STATE_READY && s.Msg.GetSnapshot().GetHasMemoryState(), nil
	})
	tmpl, err := c.Snapshot.CreateTemplate(ctx, connect.NewRequest(&ownsandv1.CreateTemplateRequest{OrganizationId: org.ID, SnapshotId: snapID, Name: "base"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Snapshot.CreateTemplate(ctx, connect.NewRequest(&ownsandv1.CreateTemplateRequest{OrganizationId: org.ID, SnapshotId: snapID, Name: "base"})); testenv.Code(err) != connect.CodeAlreadyExists {
		t.Fatalf("duplicate template: %v", err)
	}
	// A sandbox from the template restores memory state on the same device
	// with equal resources.
	fromTemplate := createReq(org.ID)
	fromTemplate.Source = &ownsandv1.SandboxSource{Source: &ownsandv1.SandboxSource_TemplateId{TemplateId: tmpl.Msg.GetTemplate().GetTemplateId()}}
	fromTemplate.Resources.VcpuCount = 1
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(fromTemplate)); err != nil {
		t.Fatalf("from template: %v", err)
	}
	cmd := agent.WaitFor("create from snapshot", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetCreateSandbox().GetSnapshotId() == snapID
	}).GetCommand().GetCreateSandbox()
	if cmd.GetMemoryRestoreAllowed() {
		t.Fatal("memory restore with different resources")
	}
	small := createReq(org.ID)
	small.Source = fromTemplate.Source
	small.Resources.DiskGib = 5
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(small)); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("smaller disk: %v", err)
	}
	if _, err := c.Snapshot.DeleteSnapshot(ctx, connect.NewRequest(&ownsandv1.DeleteSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID})); testenv.Code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("delete with a template: %v", err)
	}

	exp, err := c.Snapshot.ExportSnapshot(ctx, connect.NewRequest(&ownsandv1.ExportSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID}))
	if err != nil || exp.Msg.GetSnapshot().GetExportState() != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("export: %v %v", exp, err)
	}
	grant := agent.WaitFor("signed urls", func(e *ownsandv1.AgentEnvelope) bool { return e.GetSignedUrlGrant() != nil }).GetSignedUrlGrant()
	if len(grant.GetPartUrls()) != 2 || grant.GetError() != nil {
		t.Fatalf("grant = %v", grant)
	}
	eventuallyChannel(t, "snapshot exported", func(ctx context.Context) (bool, error) {
		s, err := c.Snapshot.GetSnapshot(ctx, connect.NewRequest(&ownsandv1.GetSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID}))
		return err == nil && s.Msg.GetSnapshot().GetExportState() == ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED, nil
	})
	if logs := env.Logs.String(); containsAny(logs, grant.GetPartUrls()[0].GetUrl()) {
		t.Fatal("a signed URL appears in the logs")
	}
	// Deleting the exported snapshot starts the clean-up of its prefix, which
	// sweeps again after the signed URLs expired.
	if _, err := c.Snapshot.DeleteTemplate(ctx, connect.NewRequest(&ownsandv1.DeleteTemplateRequest{OrganizationId: org.ID, TemplateId: tmpl.Msg.GetTemplate().GetTemplateId()})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Snapshot.DeleteSnapshot(ctx, connect.NewRequest(&ownsandv1.DeleteSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID})); err != nil {
		t.Fatal(err)
	}
	prefix := "organizations/" + org.ID + "/snapshots/" + snapID + "/"
	env.App.Control.RunCleanupOnce(ctx)
	if got := env.Objects.DeletedPrefixes(); len(got) != 1 || got[0] != prefix {
		t.Fatalf("first sweep = %v", got)
	}
	env.Clock.Advance(16 * time.Minute)
	env.App.Control.RunCleanupOnce(ctx)
	var jobs int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM r2_cleanup_jobs").Scan(&jobs); err != nil {
		t.Fatalf("count cleanup jobs: %v", err)
	}
	// Both sweeps use the snapshot prefix and the finished job is deleted.
	if got := env.Objects.DeletedPrefixes(); len(got) != 2 || got[0] != prefix || got[1] != prefix || jobs != 0 {
		t.Fatalf("final sweep = %v, jobs left = %d", got, jobs)
	}
}

func TestOrganizationDeletionFinalSweepRetries(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	if _, err := org.OwnerClient.Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID})); err != nil {
		t.Fatal(err)
	}
	env.Objects.SetFail(errFake)
	env.App.Control.RunCleanupOnce(ctx)
	var attempts int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT attempts FROM r2_cleanup_jobs").Scan(&attempts); err != nil {
		t.Fatalf("read cleanup job attempts: %v", err)
	}
	if attempts != 1 || len(env.Objects.DeletedPrefixes()) != 0 {
		t.Fatalf("attempts = %d", attempts)
	}
	env.Objects.SetFail(nil)
	env.Clock.Advance(20 * time.Minute)
	env.App.Control.RunCleanupOnce(ctx)
	var jobs int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM r2_cleanup_jobs").Scan(&jobs); err != nil {
		t.Fatalf("count cleanup jobs: %v", err)
	}
	// The failed attempt deleted nothing; the first and the final sweep then
	// both use the organization prefix and the finished job is deleted.
	orgPrefix := "organizations/" + org.ID + "/"
	if got := env.Objects.DeletedPrefixes(); len(got) != 2 || got[0] != orgPrefix || got[1] != orgPrefix || jobs != 0 {
		t.Fatalf("sweeps = %v, jobs = %d", got, jobs)
	}
}

type fakeError struct{}

func (fakeError) Error() string { return "fake R2 failure" }

var errFake = fakeError{}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if sub != "" && len(s) >= len(sub) {
			for i := 0; i+len(sub) <= len(s); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
		}
	}
	return false
}

func TestChannelNeedsLease(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	env.WaitForChannelAdmission()
	// A second instance on the same database does not get the lease and
	// refuses agent channels.
	second, err := app.New(app.Options{DB: env.DB, Logger: env.Logger, Now: env.Clock.Now, Logto: nil})
	if err != nil {
		t.Fatal(err)
	}
	held, err := second.Lease.TryAcquire(context.Background())
	if err != nil || held {
		t.Fatalf("second instance lease: %v %v", held, err)
	}
	secondServer := httptest.NewUnstartedServer(second.Handler())
	secondServer.EnableHTTP2 = true
	secondServer.StartTLS()
	t.Cleanup(secondServer.Close)
	secondInstance := &instance{app: second, server: secondServer}
	cred := env.SessionCredential(dev)

	// A valid device stream to the instance without the lease ends
	// unavailable before any configuration arrives.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream := secondInstance.channel(ctx, cred)
	if err := stream.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{}}); err != nil {
		t.Fatal(err)
	}
	if r := awaitReceive(t, "the refusal", receive(stream)); testenv.Code(r.err) != connect.CodeUnavailable || r.msg != nil {
		t.Fatalf("device stream on the instance without the lease: %v %v", r.msg, r.err)
	}

	// Control: the same credential on the lease holder receives the
	// configuration.
	holder := (&instance{app: env.App, server: env.Server}).channel(ctx, cred)
	if err := holder.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{}}); err != nil {
		t.Fatal(err)
	}
	cfg := awaitReceive(t, "the configuration from the holder", receive(holder))
	if cfg.err != nil || cfg.msg.GetEnvelope().GetConfiguration() == nil {
		t.Fatalf("first message from the lease holder: %v %v", cfg.msg, cfg.err)
	}

	// The API key of the device's own organization is rejected on the
	// channel of the lease holder.
	keyCtx, keyCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer keyCancel()
	keyStream := env.Clients(org.APIKey).Agent.Channel(keyCtx)
	_ = keyStream.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{}})
	if r := awaitReceive(t, "the API key rejection", receive(keyStream)); testenv.Code(r.err) != connect.CodePermissionDenied {
		t.Fatalf("api key on the channel: %v", r.err)
	}
}

// gateLease is a LeaseHolder test double with the ownership semantics of
// the real lease: WhileHeld holds the ownership lock while fn runs and the
// loss transition takes the same lock before it closes the channels. The
// gate pauses an admission before it reaches the lock.
type gateLease struct {
	mu   sync.Mutex
	held bool
	hub  interface{ CloseAll(error) }

	// entered receives once when an admission reaches the gate; the
	// admission continues after proceed is closed. Close proceed only
	// through release, so that a normal release and a cleanup release never
	// close it twice.
	entered chan struct{}
	proceed chan struct{}

	releaseOnce sync.Once
	// parked counts the admissions that wait at the gate.
	parked atomic.Int32
}

// release lets every admission at the gate, and every later one, continue.
// It is idempotent.
func (g *gateLease) release() {
	g.releaseOnce.Do(func() { close(g.proceed) })
}

// waitUnparked waits, bounded by testenv.Eventually, until no admission waits
// at the gate. A test calls it after release so that server cleanup, which
// waits for the handlers, cannot hang on a parked admission.
func (g *gateLease) waitUnparked(t testing.TB) {
	t.Helper()
	testenv.Eventually(t, "no admission parked at the gate", func() bool { return g.parked.Load() == 0 })
}

func (g *gateLease) Held() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.held
}

func (g *gateLease) WhileHeld(fn func(*lease.Period)) bool {
	if g.entered != nil {
		g.parked.Add(1)
		// Neither step blocks after release, even when entered is already
		// full from an earlier admission that nobody consumed.
		select {
		case g.entered <- struct{}{}:
		case <-g.proceed:
		}
		<-g.proceed
		g.parked.Add(-1)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.held {
		return false
	}
	fn(nil)
	return true
}

// lose clears ownership under the lock and then closes every channel, like
// Lease.set(false) followed by OnLose.
func (g *gateLease) lose() {
	g.mu.Lock()
	g.held = false
	g.mu.Unlock()
	g.hub.CloseAll(errors.New("lease lost"))
}

// alwaysHeld is the lease of a successor instance that holds the lease.
type alwaysHeld struct{}

func (alwaysHeld) Held() bool { return true }

func (alwaysHeld) WhileHeld(fn func(*lease.Period)) bool {
	fn(nil)
	return true
}

// instance is a second control plane instance on the database of env. It is
// not run (no lease loop, no workers); lease replaces its lease.
type instance struct {
	app    *app.App
	server *httptest.Server
}

func newInstance(t *testing.T, env *testenv.Env, lease api.LeaseHolder) *instance {
	t.Helper()
	a, err := app.New(app.Options{DB: env.DB, Logger: env.Logger, Now: env.Clock.Now, STUNURLs: []string{"stun:127.0.0.1:3478"}})
	if err != nil {
		t.Fatal(err)
	}
	if g, ok := lease.(*gateLease); ok {
		g.hub = a.Service.Hub
	}
	a.Service.Lease = lease
	// The instance runs no control worker, so it never stores a control event
	// baseline; the stub lease decides admission alone.
	a.Service.BaselineReady = nil
	srv := httptest.NewUnstartedServer(a.Handler())
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return &instance{app: a, server: srv}
}

// channel opens the agent channel of the device on the instance.
func (i *instance) channel(ctx context.Context, cred string) *connect.BidiStreamForClient[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse] {
	client := ownsandv1connect.NewAgentServiceClient(i.server.Client(), i.server.URL)
	stream := client.Channel(ctx)
	stream.RequestHeader().Set("Authorization", "Bearer "+cred)
	return stream
}

type receiveResult struct {
	msg *ownsandv1.ChannelResponse
	err error
}

// receive reads the next message in the background so a test can time out.
func receive(stream *connect.BidiStreamForClient[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) <-chan receiveResult {
	out := make(chan receiveResult, 1)
	go func() {
		msg, err := stream.Receive()
		out <- receiveResult{msg, err}
	}()
	return out
}

func awaitReceive(t *testing.T, what string, ch <-chan receiveResult) receiveResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		return receiveResult{}
	}
}

// TestChannelAdmissionAfterLeaseLoss checks that an admission that passed
// the pre-lock stage after ownership was cleared and the channels were
// closed is answered unavailable, sends no configuration and leaves the hub
// unchanged.
func TestChannelAdmissionAfterLeaseLoss(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	cred := env.SessionCredential(dev)

	gate := &gateLease{held: true, entered: make(chan struct{}, 1), proceed: make(chan struct{})}
	former := newInstance(t, env, gate)
	// Release the gate on every exit path, including a t.Fatal before the
	// admission reaches it. Cleanups run last-in first-out, so this runs
	// before the server cleanup that newInstance registered and that waits
	// for the handler.
	t.Cleanup(func() {
		gate.release()
		gate.waitUnparked(t)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := former.channel(ctx, cred)
	_ = stream.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{}})
	first := receive(stream)

	// The admission is paused at the ownership step; the instance loses the
	// lease and finishes its loss transition meanwhile.
	select {
	case <-gate.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the admission did not reach the ownership step")
	}
	gate.lose()
	gate.release()

	r := awaitReceive(t, "the admission result", first)
	if r.err == nil {
		t.Fatalf("the former holder admitted the channel and sent %v", r.msg)
	}
	if testenv.Code(r.err) != connect.CodeUnavailable {
		t.Fatalf("admission after lease loss: %v", r.err)
	}
	if former.app.Service.Hub.Get(dev.ID) != nil || len(former.app.Service.Hub.All()) != 0 {
		t.Fatal("the hub holds a channel that was admitted after lease loss")
	}
}

func TestChannelAdmissionCanceledBeforeRegistration(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	cred := env.SessionCredential(dev)
	a, err := app.New(app.Options{DB: env.DB, Logger: env.Logger, Now: env.Clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	gate := &gateLease{held: true, entered: make(chan struct{}, 1), proceed: make(chan struct{})}
	a.Service.Lease = gate
	a.Service.BaselineReady = nil
	old := a.Service.Hub.Register(t.Context(), dev.ID, org.ID)

	// Cancel the handler's context while keeping the client transport open
	// so Receive reports the status produced by the server.
	cancelHandler := make(chan context.CancelFunc, 1)
	handler := a.Handler()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-Cancel-Admission") != "" {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			cancelHandler <- cancel
			r = r.WithContext(ctx)
		}
		handler.ServeHTTP(w, r)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	t.Cleanup(gate.release)
	i := &instance{app: a, server: server}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	start := &ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{}}
	stream := i.channel(ctx, cred)
	stream.RequestHeader().Set("X-Test-Cancel-Admission", "true")
	if err := stream.Send(start); err != nil {
		t.Fatal(err)
	}
	if err := stream.CloseRequest(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gate.entered:
	case <-ctx.Done():
		t.Fatal("the replacement did not reach lease admission")
	}
	(<-cancelHandler)()
	gate.release()
	r := awaitReceive(t, "the canceled admission result", receive(stream))
	if r.msg != nil || connect.CodeOf(r.err) != connect.CodeCanceled {
		t.Fatalf("canceled admission response: %v, error: %v", r.msg, r.err)
	}
	if a.Service.Hub.Get(dev.ID) != old || old.Context().Err() != nil {
		t.Fatal("the canceled admission displaced the previous channel")
	}

	live := i.channel(ctx, cred)
	if err := live.Send(start); err != nil {
		t.Fatal(err)
	}
	r = awaitReceive(t, "the live replacement configuration", receive(live))
	if r.err != nil || r.msg.GetEnvelope().GetConfiguration() == nil {
		t.Fatalf("live admission response: %v, error: %v", r.msg, r.err)
	}
	if current := a.Service.Hub.Get(dev.ID); current == nil || current == old || old.Context().Err() == nil {
		t.Fatal("the live admission did not displace the previous channel")
	}
	if err := live.CloseRequest(); err != nil {
		t.Fatal(err)
	}
	awaitReceive(t, "the live replacement to close", receive(live))
}

// TestGateLeaseRelease checks that release unblocks a parked admission and
// every later one, also when entered is full, and that a second release does
// not panic.
func TestGateLeaseRelease(t *testing.T) {
	t.Parallel()
	gate := &gateLease{held: true, entered: make(chan struct{}, 1), proceed: make(chan struct{})}
	t.Cleanup(gate.release)

	done := make(chan bool, 2)
	go func() { done <- gate.WhileHeld(func(*lease.Period) {}) }()
	select {
	case <-gate.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the admission did not reach the gate")
	}
	if got := gate.parked.Load(); got != 1 {
		t.Fatalf("parked admissions = %d, want 1", got)
	}
	select {
	case <-done:
		t.Fatal("the admission passed the gate before release")
	default:
	}
	gate.release()
	gate.release()
	gate.waitUnparked(t)
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("the released admission was refused although the lease is held")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the released admission did not return")
	}

	// A late admission, with the entered signal already unconsumed, passes.
	gate.entered <- struct{}{}
	go func() { done <- gate.WhileHeld(func(*lease.Period) {}) }()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("the late admission was refused although the lease is held")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the late admission stayed blocked after release")
	}
}

// singleAcquisitionLease lets the real worker acquire once. It rejects
// further attempts before they reach the database so the same worker
// cannot start another ownership period during the admission checks.
func singleAcquisitionLease() (testenv.Option, func(*testing.T)) {
	ticks := make(chan time.Time)
	blocked := make(chan struct{}, 1)
	blockedErr := errors.New("fixture blocks lease renewal after acquisition")
	var acquired bool // Only the lease worker calls the hook.
	configure := func(o *app.Options) {
		o.LeaseRenewTicks = ticks
		o.LeaseRenew = func(ctx context.Context, tryAcquire lease.RenewFunc) (bool, error) {
			if acquired {
				select {
				case blocked <- struct{}{}:
				default:
				}
				return false, blockedErr
			}
			held, err := tryAcquire(ctx)
			acquired = held && err == nil
			return held, err
		}
	}
	attemptRenewal := func(t *testing.T) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		select {
		case ticks <- time.Now():
		case <-ctx.Done():
			t.Fatal("the lease worker did not receive the renewal tick")
		}
		select {
		case <-blocked:
		case <-ctx.Done():
			t.Fatal("the lease worker did not hit the renewal gate")
		}
	}
	return configure, attemptRenewal
}

// TestChannelRegisteredBeforeLeaseLossCloses checks that a channel that is
// registered when the real lease is lost closes during the loss transition,
// and that the device then connects to the successor and gets its
// configuration and heartbeat acknowledgements.
func TestChannelRegisteredBeforeLeaseLossCloses(t *testing.T) {
	t.Parallel()
	configureLease, attemptRenewal := singleAcquisitionLease()
	env := testenv.New(t, configureLease)
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	env.WaitForLease()
	agent := env.NewFakeAgent(dev)
	agent.Connect()
	conn := env.App.Service.Hub.Get(dev.ID)
	if conn == nil {
		t.Fatal("the holder has no channel for the device")
	}

	// The holder releases the lease, for example when it starts to drain.
	env.App.Lease.Release()
	attemptRenewal(t)
	select {
	case <-conn.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the channel stayed open after the lease was lost")
	}
	select {
	case <-agent.Closed():
	case <-time.After(5 * time.Second):
		t.Fatal("the agent did not see the channel close")
	}
	// A new admission to the former holder is refused.
	lateCtx, lateCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer lateCancel()
	late := env.Clients(env.SessionCredential(dev)).Agent.Channel(lateCtx)
	_ = late.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{}})
	if r := awaitReceive(t, "the refusal by the former holder", receive(late)); testenv.Code(r.err) != connect.CodeUnavailable {
		t.Fatalf("admission to the former holder: %v", r.err)
	}

	// The successor holds the lease: the device reconnects there.
	successor := newInstance(t, env, alwaysHeld{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := successor.channel(ctx, env.SessionCredential(dev))
	// End the successor's request stream before its test server shuts down.
	defer func() { _ = stream.CloseRequest() }()
	// The client request starts with its first message.
	if err := stream.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{}}); err != nil {
		t.Fatal(err)
	}
	cfg := awaitReceive(t, "the configuration", receive(stream))
	if cfg.err != nil || cfg.msg.GetEnvelope().GetConfiguration() == nil {
		t.Fatalf("first message from the successor: %v %v", cfg.msg, cfg.err)
	}
	if err := stream.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{
		Sequence: 7, UpdateState: ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE,
	}}}}); err != nil {
		t.Fatal(err)
	}
	ack := awaitReceive(t, "the heartbeat acknowledgement", receive(stream))
	if ack.err != nil || ack.msg.GetEnvelope().GetHeartbeatAck().GetSequence() != 7 {
		t.Fatalf("heartbeat acknowledgement from the successor: %v %v", ack.msg, ack.err)
	}
}

// importFixture exports a snapshot from device A and returns a second
// connected device B that has no copy of it, so a create on B imports first.
func importFixture(t *testing.T, env *testenv.Env, org *testenv.Org) (snapID string, devB *testenv.Device, agentB *testenv.FakeAgent) {
	t.Helper()
	ctx := context.Background()
	c := org.OwnerClient
	_, agentA := setupAgent(t, env, org, nil)
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, c, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	snap, err := c.Snapshot.CreateSnapshot(ctx, connect.NewRequest(&ownsandv1.CreateSnapshotRequest{OrganizationId: org.ID, SandboxId: sandboxID}))
	if err != nil {
		t.Fatal(err)
	}
	snapID = snap.Msg.GetSnapshot().GetSnapshotId()
	eventuallyChannel(t, "snapshot ready", func(ctx context.Context) (bool, error) {
		s, err := c.Snapshot.GetSnapshot(ctx, connect.NewRequest(&ownsandv1.GetSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID}))
		return err == nil && s.Msg.GetSnapshot().GetState() == ownsandv1.SnapshotState_SNAPSHOT_STATE_READY, nil
	})
	if _, err := c.Snapshot.ExportSnapshot(ctx, connect.NewRequest(&ownsandv1.ExportSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID})); err != nil {
		t.Fatal(err)
	}
	eventuallyChannel(t, "snapshot exported", func(ctx context.Context) (bool, error) {
		s, err := c.Snapshot.GetSnapshot(ctx, connect.NewRequest(&ownsandv1.GetSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID}))
		return err == nil && s.Msg.GetSnapshot().GetExportState() == ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED, nil
	})
	_ = agentA
	devB, agentB = setupAgent(t, env, org, nil)
	return snapID, devB, agentB
}

func importCreateReq(orgID, snapID, deviceID string) *ownsandv1.CreateSandboxRequest {
	req := createReq(orgID)
	req.Source = &ownsandv1.SandboxSource{Source: &ownsandv1.SandboxSource_SnapshotId{SnapshotId: snapID}}
	req.Placement = &ownsandv1.Placement{DeviceId: &deviceID}
	return req
}

// TestImportWaitExpiryFailsCreate checks that an expired import wait on a
// connected device fails the create, releases its reservation and keeps a
// late import success from reviving it.
func TestImportWaitExpiryFailsCreate(t *testing.T) {
	t.Parallel()
	timing := api.Timing{HeartbeatTimeout: 45 * time.Second, CommandWait: time.Second, EventPoll: 50 * time.Millisecond, OfflineSweep: 100 * time.Millisecond, CleanupPoll: time.Hour, ImportWait: 300 * time.Millisecond}
	env := testenv.New(t, func(o *app.Options) { o.Timing = &timing })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	org := env.NewOrg("alice")
	c := org.OwnerClient
	snapID, devB, agentB := importFixture(t, env, org)

	releaseImportHook := make(chan struct{})
	importHookRan := make(chan string, 1)
	agentB.SetOnCommand(func(fa *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if cmd.GetImportSnapshot().GetSnapshot().GetSnapshotId() != snapID {
			return fa.DefaultAnswer(cmd)
		}
		select {
		case <-releaseImportHook:
			select {
			case importHookRan <- cmd.GetCommandId():
			default:
			}
		case <-ctx.Done():
		}
		return nil // The test will send the result.
	})
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(org.ID, snapID, devB.ID)))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	sb := waitState(t, c, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	if sb.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("end reason = %v", sb.GetEndReason())
	}
	d, err := c.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: devB.ID}))
	if err != nil {
		t.Fatal(err)
	}
	if d.Msg.GetDevice().GetAllocation().GetVcpuCount() != 0 {
		t.Fatalf("reservation not released: %v", d.Msg.GetDevice().GetAllocation())
	}
	// Read the command while the hook is still held past the import expiry.
	importCmd := agentB.WaitFor("import command for the expired create", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetImportSnapshot().GetSnapshot().GetSnapshotId() == snapID
	}).GetCommand()
	cmdID := importCmd.GetCommandId()
	if cmdID == "" {
		t.Fatal("import command has no command ID")
	}
	close(releaseImportHook)
	select {
	case got := <-importHookRan:
		if got != cmdID {
			t.Fatalf("withheld command ID = %q, want %q", got, cmdID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("import hook did not finish after expiry")
	}

	agentB.AddSnapshot(importCmd.GetImportSnapshot().GetSnapshot())
	sendImportResult(agentB, cmdID)
	eventuallyChannel(t, "late copy recorded", func(ctx context.Context) (bool, error) {
		var n int
		err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM snapshot_copies WHERE snapshot_id = $1 AND device_id = $2", snapID, devB.ID).Scan(&n)
		return n == 1, err
	})
	// The released capacity and the recorded copy allow a fresh create.
	again, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(org.ID, snapID, devB.ID)))
	if err != nil {
		t.Fatalf("create after release: %v", err)
	}
	waitState(t, c, org.ID, again.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	for _, cmd := range agentB.Commands() {
		if cmd.GetCreateSandbox().GetSandboxId() == id {
			t.Fatal("create dispatched for the failed sandbox")
		}
	}
	if got := getSandbox(t, c, org.ID, id); got.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED {
		t.Fatalf("state after late result = %v", got.GetState())
	}
}

// TestImportBeforeWaitExpiryCreates checks that a timely import result
// registers the destination copy before the server sends the create command.
func TestImportBeforeWaitExpiryCreates(t *testing.T) {
	t.Parallel()
	timing := api.Timing{HeartbeatTimeout: 45 * time.Second, CommandWait: time.Second, EventPoll: 50 * time.Millisecond, OfflineSweep: 100 * time.Millisecond, CleanupPoll: time.Hour, ImportWait: 5 * time.Second}
	env := testenv.New(t, func(o *app.Options) { o.Timing = &timing })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	org := env.NewOrg("alice")
	c := org.OwnerClient
	snapID, devB, agentB := importFixture(t, env, org)
	if n := copyRowCount(t, env, snapID, devB.ID); n != 0 {
		t.Fatalf("destination copy rows before create request = %d, want 0", n)
	}

	// A deferred trigger holds the copy transaction at COMMIT. The advisory
	// lock leaves the sandbox reservation and the outbound channel available.
	const copyCommitLock = "SELECT pg_advisory_xact_lock(hashtextextended('fixture:import-copy-commit', 0))"
	if _, err := env.DB.Pool.Exec(ctx, `
		CREATE FUNCTION gate_import_copy_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_advisory_xact_lock(hashtextextended('fixture:import-copy-commit', 0));
			RETURN NEW;
		END;
		$$;
		CREATE CONSTRAINT TRIGGER gate_import_copy_commit AFTER INSERT ON snapshot_copies
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION gate_import_copy_commit();
	`); err != nil {
		t.Fatal(err)
	}

	replyToCreate := make(chan struct{})
	agentB.SetOnCommand(func(fa *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if cmd.GetImportSnapshot() != nil {
			return nil // The test sends the result after checking the pending import.
		}
		if cmd.GetCreateSandbox() != nil {
			select {
			case <-replyToCreate:
			case <-ctx.Done():
				return nil
			}
		}
		return fa.DefaultAnswer(cmd)
	})

	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(org.ID, snapID, devB.ID)))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	isCreate := func(cmd *ownsandv1.AgentCommand) bool {
		return cmd.GetCreateSandbox().GetSandboxId() == id
	}
	importCmd := agentB.WaitFor("import command for the requested snapshot", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetImportSnapshot().GetSnapshot().GetSnapshotId() == snapID
	}).GetCommand()
	importID := importCmd.GetCommandId()
	if importID == "" {
		t.Fatal("import command has no command ID")
	}
	if n := copyRowCount(t, env, snapID, devB.ID); n != 0 {
		t.Fatalf("destination copy rows while import result is withheld = %d, want 0", n)
	}

	// Read through a heartbeat acknowledgement while the import result is
	// withheld, so commands already queued on the stream appear in history.
	const sequence = 7
	agentB.Heartbeat(sequence)
	agentB.WaitFor("heartbeat acknowledgement during import", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetHeartbeatAck().GetSequence() == sequence
	})
	if slices.ContainsFunc(agentB.Commands(), isCreate) {
		t.Fatal("create command arrived before the import result was sent")
	}

	gate := holdFixtureLock(t, env.DB.Pool, copyCommitLock)
	agentB.AddSnapshot(importCmd.GetImportSnapshot().GetSnapshot())
	sendImportResult(agentB, importID)
	waitForBlockedFixtureQuery(t, env, "commit", gate.Conn().PgConn().PID())
	if n := copyRowCount(t, env, snapID, devB.ID); n != 0 {
		t.Fatalf("destination copy rows with commit blocked = %d, want 0", n)
	}
	// Give a premature dispatch time to reach the agent on the open stream.
	select {
	case <-agentB.Closed():
		t.Fatalf("agent channel closed while copy commit was blocked: %v", agentB.CloseErr())
	case <-time.After(250 * time.Millisecond):
	}
	if slices.ContainsFunc(agentB.Commands(), isCreate) {
		t.Fatal("create command arrived while copy commit was blocked")
	}

	finishFixtureLock(t, "release copy commit gate", gate.Rollback)
	agentB.WaitFor("create command after import", func(e *ownsandv1.AgentEnvelope) bool {
		return isCreate(e.GetCommand())
	})
	if n := copyRowCount(t, env, snapID, devB.ID); n != 1 {
		t.Fatalf("destination copy rows when create arrived = %d, want 1", n)
	}
	if !importResultLogged(env, importID, snapID, "ok") {
		t.Fatalf("no successful result logged for import command %s", importID)
	}
	close(replyToCreate)
	waitState(t, c, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
}

// offsetClock is the real clock plus an offset that a test moves forward.
type offsetClock struct{ offset atomic.Int64 }

func (c *offsetClock) Now() time.Time { return time.Now().Add(time.Duration(c.offset.Load())) }

func (c *offsetClock) Advance(d time.Duration) { c.offset.Add(int64(d)) }

// TestChannelClosesAtLeaseExpiry checks that a holder that cannot confirm a
// renewal stops serving at the confirmed expiry: the connected agent channel
// closes, the instance no longer holds the lease and a new admission is
// refused. The test moves the local lease deadline clock past the TTL and
// waits for the watcher to close the channel before it triggers a renewal.
func TestChannelClosesAtLeaseExpiry(t *testing.T) {
	t.Parallel()
	clock := &offsetClock{}
	configureLease, attemptRenewal := singleAcquisitionLease()
	env := testenv.New(t, configureLease, func(o *app.Options) { o.LeaseDeadlineNow = clock.Now })
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	agent := env.NewFakeAgent(dev)
	agent.Connect()
	conn := env.App.Service.Hub.Get(dev.ID)
	if conn == nil {
		t.Fatal("the holder has no channel for the device")
	}

	clock.Advance(lease.TTL)
	if env.App.Lease.Held() {
		t.Fatal("the instance holds the lease at the confirmed expiry")
	}
	select {
	case <-conn.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the channel stayed open after the lease expired")
	}
	select {
	case <-agent.Closed():
	case <-time.After(5 * time.Second):
		t.Fatal("the agent did not see the channel close")
	}
	attemptRenewal(t)
	lateCtx, lateCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer lateCancel()
	late := env.Clients(env.SessionCredential(dev)).Agent.Channel(lateCtx)
	_ = late.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{}})
	if r := awaitReceive(t, "the refusal after the lease expired", receive(late)); testenv.Code(r.err) != connect.CodeUnavailable {
		t.Fatalf("admission after the lease expired: %v", r.err)
	}
}

// TestAggregateVCPUAllocationAboveInt32 checks that reservations whose vCPU
// sum exceeds the int32 range are reported exactly, and that placement uses
// the exact sum instead of failing in SQL.
func TestAggregateVCPUAllocationAboveInt32(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, &ownsandv1.DeviceLimits{VcpuCount: math.MaxInt32, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 400})
	agent.WaitFor("state report ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateAck().GetStateReport() != nil })
	// Two RUNNING sandboxes of 2147483647 vCPUs each sum to 4294967294.
	const total = 2 * int64(math.MaxInt32)
	for range 2 {
		id, _ := uuidv7.NewString()
		if _, err := env.DB.Pool.Exec(ctx, `INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
			guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, max_deadline, created_by_kind, created_by_id, create_time)
			VALUES ($1, $2, $3, 2, $4, 100, 1, 1, 1, 1, 1, 60000, 60000, now(), 1, 'alice', now())`, id, org.ID, dev.ID, int32(math.MaxInt32)); err != nil {
			t.Fatal(err)
		}
	}
	c := org.OwnerClient
	got, err := c.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: dev.ID}))
	if err != nil {
		t.Fatalf("get device: %v", err)
	}
	list, err := c.Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID}))
	if err != nil || len(list.Msg.GetDevices()) != 1 {
		t.Fatalf("list devices: %v, %v", list, err)
	}
	for name, d := range map[string]*ownsandv1.Device{"get": got.Msg.GetDevice(), "list": list.Msg.GetDevices()[0]} {
		a := d.GetAllocation()
		if a.VcpuTotalCount == nil || a.GetVcpuTotalCount() != total || a.GetVcpuCount() != math.MaxInt32 {
			t.Errorf("%s allocation = %v, want total %d and a capped count", name, a, total)
		}
	}
	// The effective limit is 8589934588, so a sandbox of 2 vCPUs fits.
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID))); err != nil {
		t.Fatalf("create with room: %v", err)
	}
	// A limit below the exact allocation is a capacity outcome, not an SQL
	// integer overflow. The 150% limit is 3221225470 vCPUs. It sits between the
	// capped placement total (2147483647 + 2 = 2147483649, accepted) and the
	// exact total (4294967294 + 2 = 4294967296, rejected), so the rejection
	// only happens when placement uses the exact 64-bit sum. A 100% limit
	// (2147483647) would reject both totals and could not tell them apart.
	if _, err := c.Device.UpdateDeviceLimits(ctx, connect.NewRequest(&ownsandv1.UpdateDeviceLimitsRequest{
		OrganizationId: org.ID, DeviceId: dev.ID,
		Limits: &ownsandv1.DeviceLimits{VcpuCount: math.MaxInt32, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 150},
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID))); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("create above the limit: %v", err)
	}
}
