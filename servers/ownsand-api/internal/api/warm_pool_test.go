// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func poolReq(org string, count int32) *pb.CreateWarmPoolRequest {
	m := createReq(org)
	return &pb.CreateWarmPoolRequest{OrganizationId: org, Name: "build", Source: m.Source, Resources: m.Resources, IdleTtl: m.IdleTtl, MaxTtl: m.MaxTtl, TargetCount: count, Labels: map[string]string{"pool": "private"}}
}

func waitPool(t *testing.T, c *testenv.Clients, org, id string, ready int32) {
	t.Helper()
	testenv.Eventually(t, "warm pool target", func() bool {
		r, err := c.Pool.GetWarmPool(t.Context(), connect.NewRequest(&pb.GetWarmPoolRequest{OrganizationId: org, WarmPoolId: id}))
		return err == nil && r.Msg.WarmPool.ReadyCount == ready && r.Msg.WarmPool.CreatingCount == 0
	})
}

func TestWarmPoolClaim(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	c := org.OwnerClient
	dev, agent := setupAgent(t, env, org, nil)
	r, err := c.Pool.CreateWarmPool(ctx, connect.NewRequest(poolReq(org.ID, 1)))
	if err != nil {
		t.Fatal(err)
	}
	id := r.Msg.WarmPool.WarmPoolId
	waitPool(t, c, org.ID, id, 1)
	sbid := agent.WaitFor("warm create", func(e *pb.AgentEnvelope) bool { return e.GetCommand().GetCreateSandbox() != nil }).GetCommand().GetCreateSandbox().SandboxId
	page, err := c.Sandbox.ListSandboxes(ctx, connect.NewRequest(&pb.ListSandboxesRequest{OrganizationId: org.ID, IncludeEnded: true}))
	if err != nil || len(page.Msg.Sandboxes) != 0 {
		t.Fatal(page, err)
	}
	hidden := func(_ any, err error) {
		t.Helper()
		if connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatal(err)
		}
	}
	hidden(c.Sandbox.GetSandbox(ctx, connect.NewRequest(&pb.GetSandboxRequest{OrganizationId: org.ID, SandboxId: sbid})))
	hidden(c.Sandbox.PauseSandbox(ctx, connect.NewRequest(&pb.PauseSandboxRequest{OrganizationId: org.ID, SandboxId: sbid})))
	hidden(c.Sandbox.DeleteSandbox(ctx, connect.NewRequest(&pb.DeleteSandboxRequest{OrganizationId: org.ID, SandboxId: sbid})))
	hidden(c.DataPath.OpenSession(ctx, connect.NewRequest(&pb.OpenSessionRequest{OrganizationId: org.ID, SandboxId: sbid, SdpOffer: "offer"})))
	hidden(c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(membershipGrantRequest(newExec(org.ID, sbid)))))
	d, err := c.Device.GetDevice(ctx, connect.NewRequest(&pb.GetDeviceRequest{OrganizationId: org.ID, DeviceId: dev.ID}))
	if err != nil || d.Msg.Device.GetAllocation().GetVcpuTotalCount() != 2 {
		t.Fatal(d, err)
	}
	// An unacknowledged state update may be resent on the same channel
	// while the server is waiting for the lifetime reset.
	agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *pb.AgentCommand) *pb.AgentCommandResult {
		if claim := cmd.GetClaimWarmSandbox(); claim != nil {
			a.SendUpdate(a.Sandbox(claim.SandboxId))
			result := a.DefaultAnswer(cmd)
			a.SendUpdate(result.GetSandbox().GetSandbox())
			return result
		}
		return a.DefaultAnswer(cmd)
	})
	env.Clock.Advance(3*time.Minute + 15*time.Nanosecond)
	m := createReq(org.ID)
	m.MaxTtl = nil
	m.IdleTtl = durationpb.New(time.Minute + 87*time.Nanosecond)
	m.Priority = pb.SandboxPriority_SANDBOX_PRIORITY_HIGH
	m.Placement = &pb.Placement{DeviceId: &dev.ID, HostOs: pb.HostOs_HOST_OS_LINUX.Enum(), Arch: pb.Arch_ARCH_AMD64.Enum()}
	create, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(m))
	if err != nil {
		t.Fatalf("%v %s", err, env.Logs.String())
	}
	sb := create.Msg.Sandbox
	if sb.State != pb.SandboxState_SANDBOX_STATE_RUNNING || sb.SandboxId != sbid || sb.WarmPoolId != id || sb.CreatedBy.Id != "alice" || sb.Labels["purpose"] != "test" || len(sb.Labels) != 1 || sb.MaxTtl != nil || sb.MaxDeadline != nil || sb.Priority != m.Priority || !sb.CreateTime.AsTime().Equal(env.Clock.Now()) || !sb.IdleDeadline.AsTime().Equal(env.Clock.Now().Add(m.IdleTtl.AsDuration())) {
		t.Fatal(sb)
	}
	replay, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(m))
	if err != nil || !proto.Equal(sb, replay.Msg.Sandbox) {
		t.Fatal(replay, err)
	}
	if _, err := c.DataPath.OpenSession(ctx, connect.NewRequest(&pb.OpenSessionRequest{OrganizationId: org.ID, SandboxId: sbid, SdpOffer: "offer"})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(membershipGrantRequest(newExec(org.ID, sbid)))); err != nil {
		t.Fatal(err)
	}
	waitPool(t, c, org.ID, id, 1)
	if _, err := c.Pool.DeleteWarmPool(ctx, connect.NewRequest(&pb.DeleteWarmPoolRequest{OrganizationId: org.ID, WarmPoolId: id})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("drain", func(e *pb.AgentEnvelope) bool {
		return e.GetCommand().GetDeleteSandbox() != nil && e.GetCommand().GetDeleteSandbox().SandboxId != sbid
	})
	if getSandbox(t, c, org.ID, sbid).State != pb.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatal("claimed sandbox deleted")
	}
}

func TestWarmPoolClaimRejectsSupersededResult(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	c := org.OwnerClient
	_, agent := setupAgent(t, env, org, nil)
	r, err := c.Pool.CreateWarmPool(t.Context(), connect.NewRequest(poolReq(org.ID, 1)))
	if err != nil {
		t.Fatal(err)
	}
	waitPool(t, c, org.ID, r.Msg.WarmPool.WarmPoolId, 1)
	agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *pb.AgentCommand) *pb.AgentCommandResult {
		result := a.DefaultAnswer(cmd)
		if claim := cmd.GetClaimWarmSandbox(); claim != nil {
			// A newer running revision must not be overwritten by a late reply.
			a.SendUpdate(a.SetSandbox(claim.SandboxId, pb.SandboxState_SANDBOX_STATE_RUNNING, 0))
		}
		return result
	})
	if _, err := c.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(createReq(org.ID))); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("claim with stale result: %v", err)
	}
	page, err := c.Sandbox.ListSandboxes(t.Context(), connect.NewRequest(&pb.ListSandboxesRequest{OrganizationId: org.ID, IncludeEnded: true}))
	if err != nil || len(page.Msg.Sandboxes) != 0 {
		t.Fatal(page, err)
	}
}

func TestWarmPoolAccess(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env, d := sharedEnv(t, func(o *app.Options) { o.ActForUserClientIDs = []string{"crew", "flow"} })
	owner := env.User("alice")
	key, err := owner.APIKey.CreateApiKey(ctx, connect.NewRequest(&pb.CreateApiKeyRequest{OrganizationId: d.org, Name: "org"}))
	if err != nil {
		t.Fatal(err)
	}
	bob := env.ClientsWith(testenv.UserToken("bob"), http.Header{"Delino-Key-Scope": {"personal"}})
	personal, err := bob.APIKey.CreateApiKey(ctx, connect.NewRequest(&pb.CreateApiKeyRequest{OrganizationId: d.org, Name: "personal"}))
	if err != nil {
		t.Fatal(err)
	}
	env.AllowBilling(ctx, d.org)
	managed := env.ClientsWith("machine-token", http.Header{productaccess.ManagedOrganizationHeader: {d.org}})
	if _, err := managed.Pool.CreateWarmPool(ctx, connect.NewRequest(poolReq(d.org, 0))); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal(err)
	}
	header := http.Header{"Delino-Acting-User": {"bob"}}
	for _, client := range []*testenv.Clients{env.Clients(key.Msg.ApiKeySecret), env.Clients(personal.Msg.ApiKeySecret), env.User("bob"), env.ClientsWith("crew", header), env.ClientsWith("flow", header)} {
		c := client.Pool
		r, err := c.CreateWarmPool(ctx, connect.NewRequest(poolReq(d.org, 0)))
		if err != nil {
			t.Fatal(err)
		}
		id := r.Msg.WarmPool.WarmPoolId
		if _, err := c.CreateWarmPool(ctx, connect.NewRequest(poolReq(d.org, 1))); connect.CodeOf(err) != connect.CodeAlreadyExists {
			t.Fatal(err)
		}
		if _, err := c.GetWarmPool(ctx, connect.NewRequest(&pb.GetWarmPoolRequest{OrganizationId: d.org, WarmPoolId: id})); err != nil {
			t.Fatal(err)
		}
		update, err := c.UpdateWarmPool(ctx, connect.NewRequest(&pb.UpdateWarmPoolRequest{OrganizationId: d.org, WarmPoolId: id, TargetCount: proto.Int32(50), ClearMaxTtl: true, Labels: &pb.WarmPoolLabels{}}))
		if err != nil || update.Msg.WarmPool.TargetCount != 50 || update.Msg.WarmPool.MaxTtl != nil || len(update.Msg.WarmPool.Labels) != 0 {
			t.Fatal(update, err)
		}
		page, err := c.ListWarmPools(ctx, connect.NewRequest(&pb.ListWarmPoolsRequest{OrganizationId: d.org}))
		if err != nil || len(page.Msg.WarmPools) != 1 {
			t.Fatal(page, err)
		}
		if _, err := c.DeleteWarmPool(ctx, connect.NewRequest(&pb.DeleteWarmPoolRequest{OrganizationId: d.org, WarmPoolId: id})); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWarmPoolValidationAndBilling(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	c := org.OwnerClient.Pool
	for _, count := range []int32{-1, 51} {
		if _, err := c.CreateWarmPool(ctx, connect.NewRequest(poolReq(org.ID, count))); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatal(err)
		}
	}
	r, err := c.CreateWarmPool(ctx, connect.NewRequest(poolReq(org.ID, 1)))
	if err != nil {
		t.Fatal(err)
	}
	id := r.Msg.WarmPool.WarmPoolId
	for _, phase := range []pb.BillingPhase{pb.BillingPhase_BILLING_PHASE_BLOCKED, pb.BillingPhase_BILLING_PHASE_SUSPENDED} {
		if phase == pb.BillingPhase_BILLING_PHASE_BLOCKED {
			now := env.Clock.Now()
			if _, err := env.DB.Pool.Exec(ctx, "UPDATE organization_billing SET phase=$2,reason=$3,blocked_since=$4,suspend_time=$5 WHERE organization_id=$1", org.ID, int16(phase), int16(pb.BillingReason_BILLING_REASON_BLOCKED), now, now.Add(72*time.Hour)); err != nil {
				t.Fatal(err)
			}
		} else {
			setOrgPhase(t, env, org, phase)
		}
		if _, err := c.CreateWarmPool(ctx, connect.NewRequest(poolReq(org.ID, 1))); connect.CodeOf(err) != connect.CodeResourceExhausted {
			t.Fatal(err)
		}
		if _, err := c.UpdateWarmPool(ctx, connect.NewRequest(&pb.UpdateWarmPoolRequest{OrganizationId: org.ID, WarmPoolId: id, TargetCount: proto.Int32(2)})); connect.CodeOf(err) != connect.CodeResourceExhausted {
			t.Fatal(err)
		}
		if _, err := c.UpdateWarmPool(ctx, connect.NewRequest(&pb.UpdateWarmPoolRequest{OrganizationId: org.ID, WarmPoolId: id, TargetCount: proto.Int32(0)})); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWarmPoolEviction(t *testing.T) {
	t.Parallel()
	for _, queued := range []bool{false, true} {
		t.Run(map[bool]string{false: "immediate", true: "queued"}[queued], func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			env := testenv.New(t)
			org := env.NewOrg("alice")
			c := org.OwnerClient
			_, agent := setupLastSlotAgent(t, env, org)
			r, err := c.Pool.CreateWarmPool(ctx, connect.NewRequest(poolReq(org.ID, 1)))
			if err != nil {
				t.Fatal(err)
			}
			waitPool(t, c, org.ID, r.Msg.WarmPool.WarmPoolId, 1)
			req := createReq(org.ID)
			req.Network = &pb.Network{Mode: pb.NetworkMode_NETWORK_MODE_NONE}
			if queued {
				// Pause admission so the initial request cannot evict anything.
				// Only the dispatcher can reclaim this slot after admission resumes.
				agent.Send(&pb.AgentEnvelope{Message: &pb.AgentEnvelope_Heartbeat{Heartbeat: &pb.Heartbeat{Sequence: 1, NewWorkPaused: true, UpdateState: pb.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE}}})
				testenv.Eventually(t, "new work paused", func() bool {
					d, err := c.Device.GetDevice(ctx, connect.NewRequest(&pb.GetDeviceRequest{OrganizationId: org.ID, DeviceId: agent.Device.ID}))
					return err == nil && d.Msg.Device.NewWorkPaused
				})
				req.MaxQueueWait = durationpb.New(time.Minute)
			}
			res, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
			if queued {
				if err != nil || res.Msg.Sandbox.State != pb.SandboxState_SANDBOX_STATE_QUEUED {
					t.Fatal(res, err)
				}
				var pending bool
				if err := env.DB.Pool.QueryRow(ctx, "SELECT delete_pending FROM sandboxes WHERE warm_pool_id=$1", r.Msg.WarmPool.WarmPoolId).Scan(&pending); err != nil || pending {
					t.Fatalf("eviction while paused: %v %v", pending, err)
				}
				agent.Heartbeat(2)
			} else if connect.CodeOf(err) != connect.CodeUnavailable {
				t.Fatal(res, err)
			}
			agent.WaitFor("warm eviction", func(e *pb.AgentEnvelope) bool { return e.GetCommand().GetDeleteSandbox() != nil })
			if !queued {
				testenv.Eventually(t, "cold placement", func() bool { res, err = c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req)); return err == nil })
			}
			sb := waitState(t, c, org.ID, res.Msg.Sandbox.SandboxId, pb.SandboxState_SANDBOX_STATE_RUNNING)
			if sb.WarmPoolId != "" || sb.Network.Mode != pb.NetworkMode_NETWORK_MODE_NONE {
				t.Fatal(sb)
			}
		})
	}
}

func TestWarmPoolEvictionWaitsForDeletingInventory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	c := org.OwnerClient
	_, agent := setupAgent(t, env, org, &pb.DeviceLimits{
		VcpuCount: 4, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 100,
	})
	agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *pb.AgentCommand) *pb.AgentCommandResult {
		if del := cmd.GetDeleteSandbox(); del != nil {
			// Teardown has started but the VM still occupies its slot.
			a.SendUpdate(a.SetSandbox(del.SandboxId, pb.SandboxState_SANDBOX_STATE_DELETING, del.EndReason))
			return nil
		}
		return a.DefaultAnswer(cmd)
	})
	r, err := c.Pool.CreateWarmPool(ctx, connect.NewRequest(poolReq(org.ID, 2)))
	if err != nil {
		t.Fatal(err)
	}
	id := r.Msg.WarmPool.WarmPoolId
	waitPool(t, c, org.ID, id, 2)
	requestSlot := func() {
		t.Helper()
		req := createReq(org.ID)
		req.Network = &pb.Network{Mode: pb.NetworkMode_NETWORK_MODE_NONE}
		if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req)); connect.CodeOf(err) != connect.CodeUnavailable {
			t.Fatalf("create during teardown: %v", err)
		}
	}
	requestSlot()
	testenv.Eventually(t, "first eviction in progress", func() bool {
		var deleting int
		return env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM sandboxes WHERE warm_pool_id=$1 AND agent_state=4 AND delete_pending", id).Scan(&deleting) == nil && deleting == 1
	})
	requestSlot()
	var pending int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM sandboxes WHERE warm_pool_id=$1 AND delete_pending", id).Scan(&pending); err != nil || pending != 1 {
		t.Fatalf("pending deletes after retry = %d, want 1: %v", pending, err)
	}
}

func TestWarmPoolSnapshotAndScale(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org, agent, sandbox := runningSandbox(t, env)
	ctx := t.Context()
	c := org.OwnerClient
	snap := plainSnapshot(t, org, sandbox)
	template, err := c.Snapshot.CreateTemplate(ctx, connect.NewRequest(&pb.CreateTemplateRequest{OrganizationId: org.ID, SnapshotId: snap, Name: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	tid := template.Msg.Template.TemplateId
	pool := poolReq(org.ID, 0)
	pool.Source = &pb.SandboxSource{Source: &pb.SandboxSource_TemplateId{TemplateId: tid}}
	r, err := c.Pool.CreateWarmPool(ctx, connect.NewRequest(pool))
	if err != nil {
		t.Fatal(err)
	}
	id := r.Msg.WarmPool.WarmPoolId
	if _, err := c.Snapshot.DeleteTemplate(ctx, connect.NewRequest(&pb.DeleteTemplateRequest{OrganizationId: org.ID, TemplateId: tid})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatal(err)
	}
	scale := func(n int32) {
		t.Helper()
		if _, err := c.Pool.UpdateWarmPool(ctx, connect.NewRequest(&pb.UpdateWarmPoolRequest{OrganizationId: org.ID, WarmPoolId: id, TargetCount: &n})); err != nil {
			t.Fatal(err)
		}
		waitPool(t, c, org.ID, id, n)
	}
	scale(1)
	scale(0)
	agent.WaitFor("scaled down", func(e *pb.AgentEnvelope) bool { return e.GetCommand().GetDeleteSandbox() != nil })
	scale(1)
	m := createReq(org.ID)
	m.Source = &pb.SandboxSource{Source: &pb.SandboxSource_SnapshotId{SnapshotId: snap}}
	claimed, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(m))
	if err != nil || claimed.Msg.Sandbox.WarmPoolId != id || !proto.Equal(claimed.Msg.Sandbox.Source, m.Source) || !claimed.Msg.Sandbox.MaxDeadline.AsTime().Equal(env.Clock.Now().Add(m.MaxTtl.AsDuration())) {
		t.Fatal(claimed, err)
	}
	if _, err := c.Pool.DeleteWarmPool(ctx, connect.NewRequest(&pb.DeleteWarmPoolRequest{OrganizationId: org.ID, WarmPoolId: id})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Snapshot.DeleteTemplate(ctx, connect.NewRequest(&pb.DeleteTemplateRequest{OrganizationId: org.ID, TemplateId: tid})); err != nil {
		t.Fatal(err)
	}
	pool.Source = m.Source
	if _, err := c.Pool.CreateWarmPool(ctx, connect.NewRequest(pool)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Snapshot.DeleteSnapshot(ctx, connect.NewRequest(&pb.DeleteSnapshotRequest{OrganizationId: org.ID, SnapshotId: snap})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatal(err)
	}
}

func TestWarmPoolCreatingAndConcurrentClaim(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	c := org.OwnerClient
	_, agent := setupLastSlotAgent(t, env, org)
	agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *pb.AgentCommand) *pb.AgentCommandResult {
		if cmd.GetCreateSandbox() != nil {
			return nil
		}
		return a.DefaultAnswer(cmd)
	})
	r, err := c.Pool.CreateWarmPool(ctx, connect.NewRequest(poolReq(org.ID, 1)))
	if err != nil {
		t.Fatal(err)
	}
	id := r.Msg.WarmPool.WarmPoolId
	cmd := agent.WaitFor("create", func(e *pb.AgentEnvelope) bool { return e.GetCommand().GetCreateSandbox() != nil }).GetCommand()
	got, err := c.Pool.GetWarmPool(ctx, connect.NewRequest(&pb.GetWarmPoolRequest{OrganizationId: org.ID, WarmPoolId: id}))
	if err != nil || got.Msg.WarmPool.CreatingCount != 1 || got.Msg.WarmPool.ReadyCount != 0 {
		t.Fatal(got, err)
	}
	other := env.NewOrg("other")
	if _, err := other.OwnerClient.Pool.GetWarmPool(ctx, connect.NewRequest(&pb.GetWarmPoolRequest{OrganizationId: other.ID, WarmPoolId: id})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal(err)
	}
	result := agent.DefaultAnswer(cmd)
	result.CommandId = cmd.CommandId
	agent.Send(&pb.AgentEnvelope{Message: &pb.AgentEnvelope_CommandResult{CommandResult: result}})
	waitPool(t, c, org.ID, id, 1)
	type response struct {
		sandbox *pb.Sandbox
		err     error
	}
	ch := make(chan response, 2)
	for range 2 {
		go func() {
			res, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
			if err != nil {
				ch <- response{err: err}
				return
			}
			ch <- response{sandbox: res.Msg.Sandbox}
		}()
	}
	claimed, refused := 0, 0
	for range 2 {
		res := <-ch
		if connect.CodeOf(res.err) == connect.CodeUnavailable {
			refused++
			continue
		}
		if res.err != nil || res.sandbox.WarmPoolId != id || res.sandbox.SandboxId != cmd.GetCreateSandbox().SandboxId {
			t.Fatal(res.err, res.sandbox)
		}
		claimed++
	}
	if claimed != 1 || refused != 1 {
		t.Fatalf("claims %d, refusals %d", claimed, refused)
	}
}
