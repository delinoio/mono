// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestSandboxTTLKeepsSubMillisecondPrecision checks the TTLs and deadlines
// returned by the API and the maximum deadline sent to the agent.
func TestSandboxTTLKeepsSubMillisecondPrecision(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name                      string
		idle, max, creationOffset time.Duration
	}{
		{"sub-millisecond idle TTL", 500 * time.Microsecond, time.Hour, 0},
		{"fractional-millisecond TTLs", 1500*time.Microsecond + 7*time.Nanosecond, 3*time.Hour + 777*time.Nanosecond, 0},
		{"whole-millisecond TTLs", 90 * time.Second, 3 * time.Hour, 0},
		{"one nanosecond", time.Nanosecond, time.Nanosecond, 0},
		{"nearby deadlines", 100 * time.Nanosecond, 101 * time.Nanosecond, 899 * time.Nanosecond},
		{"same microsecond", time.Nanosecond, 2 * time.Nanosecond, 123 * time.Nanosecond},
		{"maximum TTL", time.Hour, 7 * 24 * time.Hour, 321 * time.Nanosecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			ctx := context.Background()
			org := env.NewOrg("alice")
			_, agent := setupAgent(t, env, org, &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: 100, VcpuOvercommitPercent: 100})
			withholdAll(agent)
			c := org.OwnerClient
			env.Clock.Advance(tc.creationOffset)
			wantCreation := env.Clock.Now()

			req := createReq(org.ID)
			req.IdleTtl, req.MaxTtl = durationpb.New(tc.idle), durationpb.New(tc.max)
			created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
			if err != nil {
				t.Fatal(err)
			}
			id := created.Msg.GetSandbox().GetSandboxId()
			// The previous release reads the whole-millisecond columns during a
			// rolling deployment, so the insert must keep writing them with the
			// truncated millisecond value next to the exact nanosecond columns.
			var gotIdleMs, gotMaxMs int64
			if err := env.DB.Pool.QueryRow(ctx, `SELECT idle_ttl_ms, max_ttl_ms FROM sandboxes WHERE sandbox_id = $1`, id).Scan(&gotIdleMs, &gotMaxMs); err != nil {
				t.Fatalf("read legacy TTL columns: %v", err)
			}
			if want := tc.idle.Milliseconds(); gotIdleMs != want {
				t.Errorf("sandboxes.idle_ttl_ms = %d, want %d (idle_ttl %v truncated to milliseconds)", gotIdleMs, want, tc.idle)
			}
			if want := tc.max.Milliseconds(); gotMaxMs != want {
				t.Errorf("sandboxes.max_ttl_ms = %d, want %d (max_ttl %v truncated to milliseconds)", gotMaxMs, want, tc.max)
			}
			wantTTL := func(where string, sb *ownsandv1.Sandbox) {
				t.Helper()
				if got := sb.GetIdleTtl().AsDuration(); got != tc.idle {
					t.Errorf("%s idle_ttl = %v, want %v", where, got, tc.idle)
				}
				if got := sb.GetMaxTtl().AsDuration(); got != tc.max {
					t.Errorf("%s max_ttl = %v, want %v", where, got, tc.max)
				}
				if got := sb.GetCreateTime().AsTime(); !got.Equal(wantCreation) {
					t.Errorf("%s create_time = %v, want %v", where, got, wantCreation)
				}
				if got, want := sb.GetIdleDeadline().AsTime(), wantCreation.Add(tc.idle); !got.Equal(want) {
					t.Errorf("%s idle_deadline = %v, want %v", where, got, want)
				}
				if got, want := sb.GetMaxDeadline().AsTime(), wantCreation.Add(tc.max); !got.Equal(want) {
					t.Errorf("%s max_deadline = %v, want %v", where, got, want)
				}
			}
			wantTTL("create", created.Msg.GetSandbox())
			wantTTL("get", getSandbox(t, c, org.ID, id))
			replay, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
			if err != nil || replay.Msg.GetSandbox().GetSandboxId() != id {
				t.Fatalf("replay: %v %v", replay, err)
			}
			wantTTL("replay", replay.Msg.GetSandbox())
			list, err := c.Sandbox.ListSandboxes(ctx, connect.NewRequest(&ownsandv1.ListSandboxesRequest{OrganizationId: org.ID}))
			if err != nil || len(list.Msg.GetSandboxes()) != 1 {
				t.Fatalf("list: %v %v", list, err)
			}
			wantTTL("list", list.Msg.GetSandboxes()[0])

			cmd := agent.WaitFor("create command", func(e *ownsandv1.AgentEnvelope) bool {
				return e.GetCommand().GetCreateSandbox().GetSandboxId() == id
			}).GetCommand().GetCreateSandbox()
			if cmd.GetIdleTtl().AsDuration() != tc.idle || cmd.GetMaxTtl().AsDuration() != tc.max {
				t.Errorf("command TTLs = %v and %v, want %v and %v", cmd.GetIdleTtl().AsDuration(), cmd.GetMaxTtl().AsDuration(), tc.idle, tc.max)
			}
			if got := cmd.GetCreateTime().AsTime(); !got.Equal(wantCreation) {
				t.Errorf("command create_time = %v, want %v", got, wantCreation)
			}
			if got, want := cmd.GetMaxDeadline().AsTime(), wantCreation.Add(tc.max); !got.Equal(want) {
				t.Errorf("command max_deadline = %v, want %v", got, want)
			}
		})
	}
}

// TestSandboxTTLOfLegacyRows reads sandbox rows that an earlier release
// wrote with the millisecond columns only (the nanosecond columns are NULL)
// and checks that the stored whole-millisecond TTLs keep their values, also
// for a row that the previous release inserts after the migration during a
// rolling deployment. A row with both column sets reads the exact value.
func TestSandboxTTLOfLegacyRows(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev, _ := setupAgent(t, env, org, &ownsandv1.DeviceLimits{VcpuCount: 8, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 100})
	c := org.OwnerClient

	insert := func(idleMs, maxMs int64, idleNs, maxNs *int64) string {
		t.Helper()
		id, _ := uuidv7.NewString()
		if _, err := env.DB.Pool.Exec(ctx, `INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
			guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, idle_ttl_ns, max_ttl_ns, max_deadline, created_by_kind, created_by_id, create_time)
			VALUES ($1, $2, $3, 2, 1, 512, 1, 1, 1, 1, 1, $4, $5, $6, $7, now() + interval '1 hour', 1, 'alice', now())`,
			id, org.ID, dev.ID, idleMs, maxMs, idleNs, maxNs); err != nil {
			t.Fatal(err)
		}
		return id
	}
	legacy := insert(90000, 3600500, nil, nil)
	exact := int64(1500007)
	both := insert(1, 3600500, &exact, &exact)

	sb := getSandbox(t, c, org.ID, legacy)
	if sb.GetIdleTtl().AsDuration() != 90*time.Second || sb.GetMaxTtl().AsDuration() != 3600500*time.Millisecond {
		t.Fatalf("legacy row TTLs = %v and %v, want 1m30s and 1h0m0.5s", sb.GetIdleTtl().AsDuration(), sb.GetMaxTtl().AsDuration())
	}
	sb = getSandbox(t, c, org.ID, both)
	if sb.GetIdleTtl().AsDuration() != 1500007*time.Nanosecond || sb.GetMaxTtl().AsDuration() != 1500007*time.Nanosecond {
		t.Fatalf("exact row TTLs = %v and %v, want 1.500007ms", sb.GetIdleTtl().AsDuration(), sb.GetMaxTtl().AsDuration())
	}
}

func TestSandboxTTLUsesReportedIdleDeadline(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, nil)
	withholdAll(agent)
	req := createReq(org.ID)
	req.IdleTtl = durationpb.New(time.Second + 123*time.Nanosecond)
	resp, err := org.OwnerClient.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	id := resp.Msg.GetSandbox().GetSandboxId()
	initial := env.Clock.Now().Add(req.GetIdleTtl().AsDuration())
	reported := initial.Add(100 * time.Nanosecond)
	const running = ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
	const deleted = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
	for i, step := range []struct {
		state  ownsandv1.SandboxState
		report *timestamppb.Timestamp
		want   time.Time
	}{
		{running, nil, initial},
		{running, timestamppb.New(reported), reported},
		{deleted, timestamppb.New(reported.Add(time.Nanosecond)), reported.Add(time.Nanosecond)},
	} {
		entry := agent.SetSandbox(id, step.state, 0)
		entry.IdleDeadline = step.report
		agent.SendUpdate(entry)
		sequence := uint64(i + 10)
		agent.Heartbeat(sequence)
		agent.WaitFor("heartbeat acknowledgement after sandbox update", func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetHeartbeatAck().GetSequence() == sequence
		})
		sb := getSandbox(t, org.OwnerClient, org.ID, id)
		if sb.GetState() != step.state || !sb.GetIdleDeadline().AsTime().Equal(step.want) {
			t.Fatalf("update %d: state and idle deadline = %v and %v, want %v and %v", i, sb.GetState(), sb.GetIdleDeadline().AsTime(), step.state, step.want)
		}
		if !sb.GetMaxDeadline().AsTime().Equal(resp.Msg.GetSandbox().GetMaxDeadline().AsTime()) {
			t.Fatalf("update %d changed the maximum deadline", i)
		}
	}
}

func TestSandboxTTLMacOSLineageCutoff(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev, _ := macAgent(t, env, org, macModelA)
	req := macCreateReq(org.ID)
	req.IdleTtl = durationpb.New(time.Second)
	req.MaxTtl = durationpb.New(time.Minute + time.Nanosecond)
	resp, err := org.OwnerClient.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	id := resp.Msg.GetSandbox().GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	snapID := plainSnapshot(t, org, id)

	env.Clock.Advance(time.Minute)
	if _, err := macSnapshotCreate(org, snapID, dev.ID); connect.CodeOf(err) != connect.CodeUnavailable ||
		!strings.Contains(err.Error(), "uses the macOS machine identifier") {
		t.Fatalf("create one nanosecond before expiry: %v, want lineage conflict", err)
	}
	env.Clock.Advance(time.Nanosecond)
	if _, err := macSnapshotCreate(org, snapID, dev.ID); err != nil {
		t.Fatalf("create at expiry: %v", err)
	}
}
