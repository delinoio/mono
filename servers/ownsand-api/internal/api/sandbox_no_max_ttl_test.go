// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func createReqWithoutMaxTTL(orgID string, idle time.Duration) *ownsandv1.CreateSandboxRequest {
	req := createReq(orgID)
	req.IdleTtl, req.MaxTtl = durationpb.New(idle), nil
	return req
}

// TestCreateSandboxWithoutMaxTTL checks that every reader and the create
// command omit max_ttl and max_deadline, that the idle values stay exact, and
// that the columns that the previous release reads stay readable for it.
func TestCreateSandboxWithoutMaxTTL(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := t.Context()
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, nil)
	withholdAll(agent)
	c := org.OwnerClient
	env.Clock.Advance(321 * time.Nanosecond)
	creation := env.Clock.Now()
	const idle = 90*time.Second + 1500007*time.Nanosecond

	req := createReqWithoutMaxTTL(org.ID, idle)
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	check := func(where string, sb *ownsandv1.Sandbox) {
		t.Helper()
		if sb.GetSandboxId() != id || sb.MaxTtl != nil || sb.MaxDeadline != nil {
			t.Errorf("%s = sandbox %s, max_ttl %v, max_deadline %v; want %s and neither", where, sb.GetSandboxId(), sb.MaxTtl, sb.MaxDeadline, id)
		}
		if got := sb.GetIdleTtl().AsDuration(); got != idle {
			t.Errorf("%s idle_ttl = %v, want %v", where, got, idle)
		}
		if got, want := sb.GetIdleDeadline().AsTime(), creation.Add(idle); !got.Equal(want) {
			t.Errorf("%s idle_deadline = %v, want %v", where, got, want)
		}
	}
	check("create", created.Msg.GetSandbox())
	check("get", getSandbox(t, c, org.ID, id))
	replay, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	check("replay", replay.Msg.GetSandbox())
	lookup, err := c.Sandbox.GetSandboxByCreateRequest(ctx, connect.NewRequest(&ownsandv1.GetSandboxByCreateRequestRequest{CreateRequest: req}))
	if err != nil {
		t.Fatalf("read by create request: %v", err)
	}
	check("read by create request", lookup.Msg.GetSandbox())
	list, err := c.Sandbox.ListSandboxes(ctx, connect.NewRequest(&ownsandv1.ListSandboxesRequest{OrganizationId: org.ID}))
	if err != nil || len(list.Msg.GetSandboxes()) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	check("list", list.Msg.GetSandboxes()[0])

	cmd := agent.WaitFor("create command", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetCreateSandbox().GetSandboxId() == id
	}).GetCommand().GetCreateSandbox()
	if cmd.MaxTtl != nil || cmd.MaxDeadline != nil || cmd.GetIdleTtl().AsDuration() != idle || !cmd.GetCreateTime().AsTime().Equal(creation) {
		t.Errorf("create command = %v, want no maximum lifetime, idle_ttl %v and create_time %v", cmd, idle, creation)
	}

	// The same key with a max_ttl is another request, in both directions.
	withMax := proto.CloneOf(req)
	withMax.MaxTtl = durationpb.New(2 * time.Hour)
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(withMax)); testenv.Code(err) != connect.CodeAlreadyExists {
		t.Errorf("replay with an added max_ttl: %v, want already_exists", err)
	}
	limited := createReq(org.ID)
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(limited)); err != nil {
		t.Fatal(err)
	}
	limited.MaxTtl = nil
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(limited)); testenv.Code(err) != connect.CodeAlreadyExists {
		t.Errorf("replay without its max_ttl: %v, want already_exists", err)
	}

	// The columns and target types of the previous release. A NULL fails the
	// scan, and with it the page of ListSandboxes that holds the row.
	var maxNs int64
	var maxDeadline time.Time
	if err := env.DB.Pool.QueryRow(ctx, "SELECT COALESCE(max_ttl_ns, max_ttl_ms * 1000000), max_deadline FROM sandboxes WHERE sandbox_id = $1", id).
		Scan(&maxNs, &maxDeadline); err != nil {
		t.Fatalf("read as the previous release: %v", err)
	}
	const placeholder = 100 * 365 * 24 * time.Hour
	if want := creation.Add(placeholder).Truncate(time.Microsecond); time.Duration(maxNs) != placeholder || !maxDeadline.Equal(want) {
		t.Errorf("placeholders = %v and %v, want %v and %v", time.Duration(maxNs), maxDeadline, placeholder, want)
	}
}

func TestCreateSandboxWithoutMaxTTLValidation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	setupAgent(t, env, org, nil)
	const week = 7 * 24 * time.Hour
	for _, tc := range []struct {
		name string
		idle *durationpb.Duration
		want connect.Code
	}{
		{"idle_ttl of 7 days", durationpb.New(week), 0},
		{"idle_ttl over 7 days", durationpb.New(week + time.Nanosecond), connect.CodeInvalidArgument},
		{"zero idle_ttl", durationpb.New(0), connect.CodeInvalidArgument},
		{"negative idle_ttl", durationpb.New(-time.Nanosecond), connect.CodeInvalidArgument},
		{"no idle_ttl", nil, connect.CodeInvalidArgument},
	} {
		req := createReqWithoutMaxTTL(org.ID, time.Hour)
		req.IdleTtl = tc.idle
		_, err := org.OwnerClient.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(req))
		if tc.want == 0 && err != nil || tc.want != 0 && testenv.Code(err) != tc.want {
			t.Errorf("%s: %v, want code %v", tc.name, err, tc.want)
		}
	}
}

// TestCreateSandboxWithoutMaxTTLNeedsAgentSupport checks that an agent that
// predates the optional max_ttl gets no create command that it would reject.
func TestCreateSandboxWithoutMaxTTLNeedsAgentSupport(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev := env.EnrollDeviceT(t, org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	if _, err := org.OwnerClient.Device.UpdateDeviceLimits(t.Context(), connect.NewRequest(&ownsandv1.UpdateDeviceLimitsRequest{
		OrganizationId: org.ID, DeviceId: dev.ID,
		Limits: &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 100},
	})); err != nil {
		t.Fatal(err)
	}
	agent := env.NewFakeAgentT(t, dev)
	agent.Capabilities.OptionalMaxTtlSupported = false
	agent.Connect()

	req := createReqWithoutMaxTTL(org.ID, time.Hour)
	_, err := org.OwnerClient.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(req))
	if testenv.Code(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "max_ttl") {
		t.Fatalf("create without max_ttl on an older agent: %v, want failed_precondition", err)
	}
	list, err := org.OwnerClient.Sandbox.ListSandboxes(t.Context(), connect.NewRequest(&ownsandv1.ListSandboxesRequest{OrganizationId: org.ID, IncludeEnded: true}))
	if err != nil || len(list.Msg.GetSandboxes()) != 0 || len(commandKinds(agent)) != 0 {
		t.Fatalf("after the refused create: list %v %v, commands %v, want none", list, err, commandKinds(agent))
	}
	created, err := org.OwnerClient.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatalf("create with max_ttl on an older agent: %v", err)
	}
	waitState(t, org.OwnerClient, org.ID, created.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
}

// TestSandboxWithoutMaxTTLKeepsMacOSLineage checks that a macOS sandbox
// without a maximum lifetime reserves its machine identifier until it ends,
// and, when its offline device was removed, until the tombstone expires.
func TestSandboxWithoutMaxTTLKeepsMacOSLineage(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	devA, agentA := macAgent(t, env, org, macModelA)
	snapID := exportedMacSnapshot(t, org, devA.ID)
	devB, _ := macAgent(t, env, org, macModelA)

	req := macCreateReq(org.ID)
	req.Source = &ownsandv1.SandboxSource{Source: &ownsandv1.SandboxSource_SnapshotId{SnapshotId: snapID}}
	req.Placement = &ownsandv1.Placement{DeviceId: &devA.ID}
	req.MaxTtl = nil
	resp, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, org.OwnerClient, org.ID, resp.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)

	wantReserved := func(when string) {
		t.Helper()
		if _, err := macSnapshotCreate(org, snapID, devB.ID); connect.CodeOf(err) != connect.CodeUnavailable ||
			!strings.Contains(err.Error(), "uses the macOS machine identifier") {
			t.Fatalf("%s: %v, want lineage conflict", when, err)
		}
	}
	env.Clock.Advance(30 * 24 * time.Hour)
	wantReserved("30 days after the create")

	agentA.Close()
	if _, err := org.OwnerClient.Device.RemoveDevice(ctx, connect.NewRequest(&ownsandv1.RemoveDeviceRequest{OrganizationId: org.ID, DeviceId: devA.ID})); err != nil {
		t.Fatal(err)
	}
	env.Clock.Advance(30 * 24 * time.Hour)
	wantReserved("while the removal is unconfirmed")

	var expire time.Time
	if err := env.DB.Pool.QueryRow(ctx, "SELECT tombstone_expire_time FROM devices WHERE device_id = $1", devA.ID).Scan(&expire); err != nil {
		t.Fatal(err)
	}
	env.Clock.Advance(expire.Sub(env.Clock.Now()))
	if _, err := macSnapshotCreate(org, snapID, devB.ID); err != nil {
		t.Fatalf("create after the tombstone expired: %v", err)
	}
}
