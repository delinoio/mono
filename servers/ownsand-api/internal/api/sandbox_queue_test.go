// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestSandboxPriorityQueue(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev, _ := setupLastSlotAgent(t, env, org)
	c := org.OwnerClient
	create := func(priority pb.SandboxPriority) *pb.Sandbox {
		t.Helper()
		env.Clock.Advance(time.Nanosecond)
		req := createReq(org.ID)
		req.Priority = priority
		req.MaxQueueWait = durationpb.New(24 * time.Hour)
		req.Placement = &pb.Placement{DeviceId: &dev.ID}
		res, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.Sandbox
	}
	first := create(0)
	if first.State != pb.SandboxState_SANDBOX_STATE_CREATING || first.QueueDeadline != nil || first.Priority != pb.SandboxPriority_SANDBOX_PRIORITY_NORMAL {
		t.Fatal(first)
	}
	waitState(t, c, org.ID, first.SandboxId, pb.SandboxState_SANDBOX_STATE_RUNNING)
	low := create(pb.SandboxPriority_SANDBOX_PRIORITY_LOW)
	normal := create(0)
	high := create(pb.SandboxPriority_SANDBOX_PRIORITY_HIGH)
	next := create(pb.SandboxPriority_SANDBOX_PRIORITY_HIGH)
	// An unrelated device cannot satisfy the stored device filter.
	setupAgent(t, env, org, nil)
	for _, state := range []*pb.SandboxState{nil, pb.SandboxState_SANDBOX_STATE_QUEUED.Enum()} {
		page, err := c.Sandbox.ListSandboxes(ctx, connect.NewRequest(&pb.ListSandboxesRequest{OrganizationId: org.ID, State: state}))
		want := 5
		if state != nil {
			want = 4
		}
		if err != nil || len(page.Msg.Sandboxes) != want {
			t.Fatalf("list: %v %v", page, err)
		}
	}
	// Stop the worker after it has seen the first high-priority request
	// blocked. Free the slot before it checks the second one in the same pass.
	lock := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM sandboxes WHERE sandbox_id = $1 FOR UPDATE", next.SandboxId)
	waitForBlockedFixtureQuery(t, env, "SELECT s.sandbox_id%", lock.Conn().PgConn().PID())
	for _, sb := range []*pb.Sandbox{high, next, normal, low} {
		if sb.State != pb.SandboxState_SANDBOX_STATE_QUEUED || sb.DeviceId != "" || sb.IdleDeadline != nil || !sb.QueueDeadline.AsTime().Equal(sb.CreateTime.AsTime().Add(24*time.Hour)) {
			t.Fatal(sb)
		}
		if sb == high {
			deleteSandboxAndWait(t, org, first.SandboxId)
			finishFixtureLock(t, "release second queued request", lock.Rollback)
			testenv.Eventually(t, "first queued reservation", func() bool {
				if getSandbox(t, c, org.ID, high.SandboxId).State != pb.SandboxState_SANDBOX_STATE_QUEUED {
					return true
				}
				if got := getSandbox(t, c, org.ID, next.SandboxId); got.State != pb.SandboxState_SANDBOX_STATE_QUEUED {
					t.Fatalf("second high-priority sandbox jumped ahead: %v", got)
				}
				return false
			})
		} else if _, err := c.Sandbox.DeleteSandbox(ctx, connect.NewRequest(&pb.DeleteSandboxRequest{OrganizationId: org.ID, SandboxId: first.SandboxId})); err != nil {
			t.Fatal(err)
		}
		got := waitState(t, c, org.ID, sb.SandboxId, pb.SandboxState_SANDBOX_STATE_RUNNING)
		if got.DeviceId != dev.ID || got.Priority != sb.Priority || !proto.Equal(got.CreateTime, sb.CreateTime) {
			t.Fatal(got)
		}
		first = sb
	}
}

func TestQueuedSandboxLifecycle(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	_, agent := setupLastSlotAgent(t, env, org)
	c := org.OwnerClient
	agent.Close()
	testenv.Eventually(t, "offline", func() bool {
		devs, err := c.Device.ListDevices(ctx, connect.NewRequest(&pb.ListDevicesRequest{OrganizationId: org.ID}))
		return err == nil && len(devs.Msg.Devices) == 1 && devs.Msg.Devices[0].State == pb.DeviceState_DEVICE_STATE_OFFLINE
	})
	create := func(req *pb.CreateSandboxRequest) *pb.Sandbox {
		t.Helper()
		res, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.Sandbox
	}
	req := createReq(org.ID)
	req.MaxQueueWait = durationpb.New(time.Minute + time.Nanosecond)
	sb := create(req)
	req.Priority = pb.SandboxPriority_SANDBOX_PRIORITY_NORMAL
	if replay := create(req); sb.State != pb.SandboxState_SANDBOX_STATE_QUEUED || !proto.Equal(sb, replay) {
		t.Fatal(sb, replay)
	}
	lookup, err := c.Sandbox.GetSandboxByCreateRequest(ctx, connect.NewRequest(&pb.GetSandboxByCreateRequestRequest{CreateRequest: req}))
	if err != nil || !proto.Equal(sb, lookup.Msg.Sandbox) {
		t.Fatal(lookup, err)
	}
	req.Priority = pb.SandboxPriority_SANDBOX_PRIORITY_HIGH
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req)); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatal(err)
	}
	check := func(_ any, err error) {
		t.Helper()
		if connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("queued sandbox: %v", err)
		}
	}
	id := sb.SandboxId
	check(c.Sandbox.PauseSandbox(ctx, connect.NewRequest(&pb.PauseSandboxRequest{OrganizationId: org.ID, SandboxId: id})))
	check(c.Sandbox.ResumeSandbox(ctx, connect.NewRequest(&pb.ResumeSandboxRequest{OrganizationId: org.ID, SandboxId: id})))
	check(c.Snapshot.CreateSnapshot(ctx, connect.NewRequest(&pb.CreateSnapshotRequest{OrganizationId: org.ID, SandboxId: id})))
	check(c.DataPath.OpenSession(ctx, connect.NewRequest(&pb.OpenSessionRequest{OrganizationId: org.ID, SandboxId: id, SdpOffer: "offer"})))
	check(c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(&pb.AuthorizeRelayRequest{OrganizationId: org.ID, SandboxId: id, AuthorizationId: newUUID(t), OperationId: newUUID(t), OperationKind: pb.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC})))
	del, err := c.Sandbox.DeleteSandbox(ctx, connect.NewRequest(&pb.DeleteSandboxRequest{OrganizationId: org.ID, SandboxId: id}))
	if err != nil || del.Msg.Sandbox.State != pb.SandboxState_SANDBOX_STATE_DELETED || del.Msg.Sandbox.GetEndReason() != pb.SandboxEndReason_SANDBOX_END_REASON_CANCELED || del.Msg.Sandbox.EndTime == nil {
		t.Fatal(del, err)
	}
	req.IdempotencyKey = newUUID(t)
	expiring := create(req)
	env.Clock.Advance(req.MaxQueueWait.AsDuration())
	expired := waitState(t, c, org.ID, expiring.SandboxId, pb.SandboxState_SANDBOX_STATE_FAILED)
	if expired.GetEndReason() != pb.SandboxEndReason_SANDBOX_END_REASON_QUEUE_EXPIRED || expired.EndTime == nil || expired.DeviceId != "" {
		t.Fatal(expired)
	}

	// A late poll sees both deadlines elapsed, one nanosecond apart or tied.
	req.IdleTtl = durationpb.New(time.Minute)
	withLifetime := func(lifetime time.Duration) *pb.Sandbox {
		req.IdempotencyKey = newUUID(t)
		req.MaxTtl = durationpb.New(lifetime)
		return create(req)
	}
	wait := req.MaxQueueWait.AsDuration()
	lifetimeFirst := withLifetime(wait - time.Nanosecond)
	tied := withLifetime(wait)
	queueFirst := withLifetime(wait + time.Nanosecond)
	env.Clock.Advance(wait + time.Second)
	checkExpiry := func(queued *pb.Sandbox, state pb.SandboxState, reason pb.SandboxEndReason) {
		t.Helper()
		var got *pb.Sandbox
		testenv.Eventually(t, "queued sandbox expiry", func() bool {
			got = getSandbox(t, c, org.ID, queued.SandboxId)
			return got.EndTime != nil
		})
		if got.State != state || got.GetEndReason() != reason {
			t.Fatalf("got %v, want %v with %v", got, state, reason)
		}
	}
	checkExpiry(lifetimeFirst, pb.SandboxState_SANDBOX_STATE_DELETED, pb.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED)
	checkExpiry(tied, pb.SandboxState_SANDBOX_STATE_FAILED, pb.SandboxEndReason_SANDBOX_END_REASON_QUEUE_EXPIRED)
	checkExpiry(queueFirst, pb.SandboxState_SANDBOX_STATE_FAILED, pb.SandboxEndReason_SANDBOX_END_REASON_QUEUE_EXPIRED)
}

func TestSandboxQueueValidation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	setupAgent(t, env, org, nil)
	for _, wait := range []*durationpb.Duration{durationpb.New(-1), {}, durationpb.New(24*time.Hour + 1), {Seconds: 1, Nanos: -1}, nil} {
		req := createReq(org.ID)
		req.MaxQueueWait = wait
		if wait == nil {
			req.Priority = 99
		}
		if _, err := org.OwnerClient.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("%v: %v", req, err)
		}
	}
	req := createReq(org.ID)
	req.Resources.VcpuCount = 5
	req.MaxQueueWait = durationpb.New(time.Minute)
	if _, err := org.OwnerClient.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(req)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("permanent refusal: %v", err)
	}
}

// A non-holder has no live device channels. The holder must observe the
// persisted request and its resolved source, including after a billing block.
func TestQueuedTemplateDispatch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	snapshotID, dev, agent := importFixture(t, env, org)
	c := org.OwnerClient
	tpl, err := c.Snapshot.CreateTemplate(ctx, connect.NewRequest(&pb.CreateTemplateRequest{OrganizationId: org.ID, SnapshotId: snapshotID, Name: "queued"}))
	if err != nil {
		t.Fatal(err)
	}
	templateID := tpl.Msg.Template.TemplateId
	req := importCreateReq(org.ID, snapshotID, dev.ID)
	req.Source = &pb.SandboxSource{Source: &pb.SandboxSource_TemplateId{TemplateId: templateID}}
	req.MaxQueueWait = durationpb.New(time.Hour)
	// A full device keeps the request queued until billing blocks dispatch.
	full := createReq(org.ID)
	full.Resources.VcpuCount = 4
	full.Placement = req.Placement
	holder, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(full))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, c, org.ID, holder.Msg.Sandbox.SandboxId, pb.SandboxState_SANDBOX_STATE_RUNNING)
	peer := env.StartPeer()
	queued, err := peer.User("alice").Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
	if err != nil || queued.Msg.Sandbox.State != pb.SandboxState_SANDBOX_STATE_QUEUED {
		t.Fatal(queued, err)
	}
	id := queued.Msg.Sandbox.SandboxId
	if _, err := c.Snapshot.DeleteTemplate(ctx, connect.NewRequest(&pb.DeleteTemplateRequest{OrganizationId: org.ID, TemplateId: templateID})); err != nil {
		t.Fatal(err)
	}
	setOrgPhase(t, env, org, pb.BillingPhase_BILLING_PHASE_SUSPENDED)
	deleteSandboxAndWait(t, org, holder.Msg.Sandbox.SandboxId)
	testenv.Eventually(t, "billing gate on queued placement", func() bool { return strings.Contains(env.Logs.String(), "billing_rpc_rejected") })
	if got := getSandbox(t, c, org.ID, id); got.State != pb.SandboxState_SANDBOX_STATE_QUEUED {
		t.Fatal(got)
	}
	setOrgPhase(t, env, org, pb.BillingPhase_BILLING_PHASE_ALLOWED)
	agent.WaitFor("import pinned snapshot", func(e *pb.AgentEnvelope) bool {
		return e.GetCommand().GetImportSnapshot().GetSnapshot().GetSnapshotId() == snapshotID
	})
	got := waitState(t, c, org.ID, id, pb.SandboxState_SANDBOX_STATE_RUNNING)
	if got.SourceSnapshotId != snapshotID || got.Source.GetTemplateId() != templateID || got.DeviceId != dev.ID {
		t.Fatal(got)
	}
}
