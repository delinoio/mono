// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/dbtesturl"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

type agentPolicyLookupFault struct {
	deviceID   string
	attempts   atomic.Int32
	entered    chan struct{}
	resume     <-chan struct{}
	lookupDone <-chan struct{}
}

type agentPolicyLookupTracer struct {
	fault   atomic.Pointer[agentPolicyLookupFault]
	lookups atomic.Int32
}

func (tr *agentPolicyLookupTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, query pgx.TraceQueryStartData) context.Context {
	if !strings.HasPrefix(query.SQL, "SELECT organization_id::text, agent_version, host_os, arch, update_state,") {
		return ctx
	}
	tr.lookups.Add(1)
	fault := tr.fault.Load()
	if fault == nil || query.Args[0] != fault.deviceID {
		return ctx
	}
	attempt := fault.attempts.Add(1)
	if fault.entered == nil {
		// Fail only the query context. The channel stays open.
		queryCtx, cancel := context.WithCancel(ctx)
		cancel()
		return queryCtx
	}
	if attempt == 1 {
		fault.lookupDone = ctx.Done()
		close(fault.entered)
		select {
		case <-fault.resume:
		case <-ctx.Done():
		}
	}
	return ctx
}

func (*agentPolicyLookupTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func withAgentPolicyLookupTracer(t *testing.T, tracer *agentPolicyLookupTracer) testenv.Option {
	return func(o *app.Options) {
		cfg, err := pgxpool.ParseConfig(o.DB.Pool.Config().ConnString())
		if err != nil {
			t.Fatal("parse fixture database config")
		}
		cfg.ConnConfig.Tracer = tracer
		database, err := db.OpenWithPoolConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(database.Close)
		o.DB = database
	}
}

func TestAgentChannelReceivesDuringUpdateEvaluation(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"heartbeats", "relay grant acknowledgement"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			tracer := &agentPolicyLookupTracer{}
			env := testenv.New(t, withAgentPolicyLookupTracer(t, tracer), func(o *app.Options) {
				o.Timing.HeartbeatTimeout = 3 * time.Second
				o.RelayTiming.GrantAck = 2 * time.Second
			})
			org, agent, sandboxID := runningSandbox(t, env)
			conn := env.App.Service.Hub.Live(agent.Device.ID)
			agent.Heartbeat(1)
			waitHeartbeatAck(agent, 1)

			resume := make(chan struct{})
			defer close(resume)
			fault := &agentPolicyLookupFault{deviceID: agent.Device.ID, entered: make(chan struct{}), resume: resume}
			tracer.fault.Store(fault)
			if _, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{
				OrganizationId: org.ID, Mode: ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD,
			})); err != nil {
				t.Fatal(err)
			}
			select {
			case <-fault.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("the policy lookup did not start")
			}

			switch name {
			case "heartbeats":
				// The server sends the ack before storing the heartbeat.
				// Check a second ack to catch a handler that waits for the
				// update lock after it sends the first ack.
				for _, seq := range []uint64{2, 3} {
					agent.Heartbeat(seq)
					waitHeartbeatAck(agent, seq)
				}
			case "relay grant acknowledgement":
				if _, err := authorizeExec(t, env.Clients(org.APIKey), newExec(org.ID, sandboxID)); err != nil {
					t.Fatalf("relay authorization during the policy lookup: %v", err)
				}
			}
			if env.App.Service.Hub.Live(agent.Device.ID) != conn {
				t.Fatal("the original channel closed during the policy lookup")
			}
			if name == "heartbeats" {
				agent.Close()
			} else {
				replacement := env.NewFakeAgentT(t, agent.Device)
				replacement.Connect()
				replacement.WaitFor("withdrawal on the replacement channel", func(e *ownsandv1.AgentEnvelope) bool {
					return e.GetCommand().GetWithdrawAgentUpdate() != nil
				})
			}
			select {
			case <-fault.lookupDone:
			case <-time.After(5 * time.Second):
				t.Fatal("the closed or replaced channel did not cancel the policy lookup")
			}
		})
	}
}

func TestAgentUpdateQueriesLeaveRequestPoolAvailable(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := testenv.NewWithoutPeriodicRevocationSweep(t, func(o *app.Options) {
		// Use the smallest supported request pool on the application's normal
		// database path. The fixture uses its original pool to observe it.
		url := dbtesturl.AppendParams(o.DB.Pool.Config().ConnString(), "pool_max_conns=2")
		database, err := db.Open(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(database.Close)
		o.DB = database
	})
	org, agent, sandboxID := runningSandbox(t, env)
	_, second := setupAgent(t, env, org, nil)
	_, third := setupAgent(t, env, org, nil)
	conn := env.App.Service.Hub.Live(agent.Device.ID)
	agent.Heartbeat(1)
	waitHeartbeatAck(agent, 1)

	// Block the policy read while allowing writes to devices and control
	// events. The lock holder and observer use fixture connections.
	policyLock := holdFixtureLock(t, env.DB.Pool, "LOCK TABLE agent_version_policies IN ACCESS EXCLUSIVE MODE")
	if err := env.DB.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default) VALUES ('1.1.0', 1, 1, true)"); err != nil {
			return err
		}
		return events.Write(ctx, tx, events.Event{Kind: events.KindAgentReleasesChanged})
	}); err != nil {
		t.Fatal(err)
	}
	const blockedLookups = `SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'
		AND query LIKE 'SELECT mode, pinned_version,% FROM agent_version_policies WHERE organization_id%'`
	waitForFixtureLockCount(t, env, 2, "reading agent update policy", blockedLookups)

	env.Clock.Advance(time.Second)
	now := env.Clock.Now()
	agent.Heartbeat(2)
	eventuallyChannel(t, "heartbeat persisted while both policy reads waited", func(ctx context.Context) (bool, error) {
		var stored time.Time
		err := env.DB.Pool.QueryRow(ctx, "SELECT last_seen_time FROM devices WHERE device_id = $1", agent.Device.ID).Scan(&stored)
		return stored.Equal(now), err
	})
	waitHeartbeatAck(agent, 2)

	// Keep a request connection checked out, as a sandbox ordering lock does
	// without a separate session pool. Grant authorization and delivery of a
	// later revocation must still be able to use the other connection.
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	held, err := env.App.Service.DB.Pool.Acquire(requestCtx)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	client := env.Clients(org.APIKey)
	grant, err := client.DataPath.AuthorizeRelay(requestCtx, connect.NewRequest(relayAuthorization(t, org.ID, sandboxID, newExec(org.ID, sandboxID))))
	if err != nil {
		t.Fatalf("authorize relay while policy queries wait: %v", err)
	}
	if _, err := org.OwnerClient.APIKey.RevokeApiKey(requestCtx, connect.NewRequest(&ownsandv1.RevokeApiKeyRequest{
		OrganizationId: org.ID, ApiKeyId: org.APIKeyID,
	})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("grant revocation before the policy lock is released", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSessionRevocation().GetRelayGrantId() == grant.Msg.GetGrantId()
	})
	last, err := events.LatestID(ctx, env.DB.Pool)
	if err != nil {
		t.Fatal(err)
	}
	testenv.Eventually(t, "control cursor reached the revocation", func() bool {
		cursor, ok := env.App.Control.ProcessedCursor()
		return ok && cursor == last
	})
	if env.App.Service.Hub.Live(agent.Device.ID) != conn {
		t.Fatal("the original channel closed while policy queries waited")
	}
	var waiting int
	if err := env.DB.Pool.QueryRow(ctx, blockedLookups).Scan(&waiting); err != nil || waiting != 2 {
		t.Fatalf("blocked policy reads = %d, want 2 while three channels need evaluation: %v", waiting, err)
	}

	finishFixtureLock(t, "release policy table lock", policyLock.Rollback)
	for _, stream := range []*testenv.FakeAgent{agent, second, third} {
		stream.WaitFor("update after releasing policy table lock", func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetCommand().GetUpdateAgent().GetTargetVersion() == "1.1.0"
		})
	}
}

func TestControlRevokesGrantDuringAgentUpdateEvaluation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	tracer := &agentPolicyLookupTracer{}
	env := testenv.NewWithoutPeriodicRevocationSweep(t, withAgentPolicyLookupTracer(t, tracer))
	org, agent, sandboxID := runningSandbox(t, env)
	conn := env.App.Service.Hub.Live(agent.Device.ID)
	agent.Heartbeat(1)
	waitHeartbeatAck(agent, 1)
	grant, err := authorizeExec(t, env.Clients(org.APIKey), newExec(org.ID, sandboxID))
	if err != nil {
		t.Fatal(err)
	}

	resume := make(chan struct{})
	releaseLookup := sync.OnceFunc(func() { close(resume) })
	defer releaseLookup()
	fault := &agentPolicyLookupFault{deviceID: agent.Device.ID, entered: make(chan struct{}), resume: resume}
	tracer.fault.Store(fault)
	if err := env.DB.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default) VALUES ('1.1.0', 1, 1, true)"); err != nil {
			return err
		}
		return events.Write(ctx, tx, events.Event{Kind: events.KindAgentReleasesChanged})
	}); err != nil {
		t.Fatal(err)
	}
	testenv.Eventually(t, "release evaluation blocked in lookup", func() bool {
		select {
		case <-fault.entered:
			return true
		default:
			return false
		}
	})

	// A second release event and a policy event arrive while the channel is
	// busy. Both request evaluation of the latest committed state.
	if err := env.DB.InTx(ctx, func(tx pgx.Tx) error {
		return events.Write(ctx, tx, events.Event{Kind: events.KindAgentReleasesChanged})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{
		OrganizationId: org.ID, Mode: ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN, PinnedVersion: "1.2.0",
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := org.OwnerClient.APIKey.RevokeApiKey(ctx, connect.NewRequest(&ownsandv1.RevokeApiKeyRequest{
		OrganizationId: org.ID, ApiKeyId: org.APIKeyID,
	})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("grant revocation while release evaluation is blocked", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSessionRevocation().GetRelayGrantId() == grant.GetGrantId()
	})
	last, err := events.LatestID(ctx, env.DB.Pool)
	if err != nil {
		t.Fatal(err)
	}
	testenv.Eventually(t, "cursor reached the revocation while release evaluation is blocked", func() bool {
		cursor, ok := env.App.Control.ProcessedCursor()
		return ok && cursor == last
	})
	if got := fault.attempts.Load(); got != 1 {
		t.Fatalf("update lookups while the first evaluation is blocked = %d, want 1", got)
	}
	if got := len(conn.UpdateEvaluationRequests()); got != 1 {
		t.Fatalf("pending requests after the release and policy events = %d, want 1", got)
	}
	releaseLookup()
	agent.WaitFor("latest policy target", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetUpdateAgent().GetTargetVersion() == "1.2.0"
	})
	testenv.Eventually(t, "pending evaluation ran after the first lookup resumed", func() bool {
		return fault.attempts.Load() == 2
	})
}

func TestControlRetryAgentUpdatePolicy(t *testing.T) {
	t.Parallel()
	const (
		hold = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD
		pin  = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN
	)
	isWithdrawal := func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetWithdrawAgentUpdate() != nil }
	heartbeat := func(agent *testenv.FakeAgent, seq uint64) {
		agent.Heartbeat(seq)
		agent.WaitFor("heartbeat acknowledgement", func(e *ownsandv1.AgentEnvelope) bool {
			return e.GetHeartbeatAck().GetSequence() == seq
		})
	}
	decisions := func(agent *testenv.FakeAgent) []string {
		var commands []string
		for _, cmd := range agent.Commands() {
			switch {
			case cmd.GetWithdrawAgentUpdate() != nil:
				commands = append(commands, "withdraw")
			case cmd.GetUpdateAgent().GetRevocationRecovery():
				commands = append(commands, "recover "+cmd.GetUpdateAgent().GetTargetVersion())
			case cmd.GetUpdateAgent() != nil:
				commands = append(commands, cmd.GetUpdateAgent().GetTargetVersion())
			}
		}
		return commands
	}

	for _, scenario := range []struct {
		name        string
		healthy     []string
		affected    []string
		replacement []string
	}{
		{name: "same channel", healthy: []string{"1.1.0", "withdraw"}, affected: []string{"1.1.0", "withdraw"}},
		{name: "latest policy", healthy: []string{"1.1.0", "withdraw", "1.2.0"}, affected: []string{"1.1.0", "1.2.0"}},
		{name: "revoked version", healthy: []string{"1.1.0", "withdraw", "recover 1.1.0"}, affected: []string{"1.1.0", "recover 1.1.0"}},
		{name: "closed channel", healthy: []string{"1.1.0", "withdraw"}, affected: []string{"1.1.0"}},
		{name: "replaced channel", healthy: []string{"1.1.0", "withdraw"}, affected: []string{"1.1.0"}, replacement: []string{"withdraw"}},
		{name: "missing device", healthy: []string{"1.1.0", "withdraw"}, affected: []string{"1.1.0"}},
		{name: "removed device", healthy: []string{"1.1.0", "withdraw"}, affected: []string{"1.1.0"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx := context.Background()
			tracer := &agentPolicyLookupTracer{}
			env := testenv.New(t, withAgentPolicyLookupTracer(t, tracer))
			org := env.NewOrg("alice")
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := env.DB.Pool.Exec(ctx, sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec("INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.1.0', 1, 1, true, false), ('1.0.0', 1, 1, false, false)")
			healthyDevice, healthy := setupAgent(t, env, org, nil)
			device, agent := setupAgent(t, env, org, nil)
			for _, stream := range []*testenv.FakeAgent{healthy, agent} {
				stream.WaitFor("initial target", func(e *ownsandv1.AgentEnvelope) bool {
					return e.GetCommand().GetUpdateAgent().GetTargetVersion() == "1.1.0"
				})
				heartbeat(stream, 1)
			}
			hub := env.App.Service.Hub
			original := hub.Live(device.ID)
			control := env.App.Control
			latestID := func() int64 {
				t.Helper()
				id, err := events.LatestID(ctx, env.DB.Pool)
				if err != nil {
					t.Fatal(err)
				}
				return id
			}
			waitForCursor := func(id int64) {
				t.Helper()
				testenv.Eventually(t, fmt.Sprintf("processed cursor %d", id), func() bool {
					got, ok := control.ProcessedCursor()
					return ok && got == id
				})
			}
			setPolicy := func(mode ownsandv1.AgentVersionPolicyMode, version string) {
				t.Helper()
				_, err := org.OwnerClient.Device.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{
					OrganizationId: org.ID, Mode: mode, PinnedVersion: version,
				}))
				if err != nil {
					t.Fatal(err)
				}
			}
			before := latestID()
			waitForCursor(before)
			fault := &agentPolicyLookupFault{deviceID: device.ID}
			tracer.fault.Store(fault)
			setPolicy(hold, "")
			holdID := latestID()
			healthy.WaitFor("withdrawal on the healthy channel", isWithdrawal)
			testenv.Eventually(t, "failed HOLD evaluation on the affected channel", func() bool {
				logs := env.Logs.String()
				return strings.Contains(logs, `"msg":"agent_update_evaluation_failed"`) &&
					strings.Contains(logs, "context canceled")
			})
			waitForCursor(holdID)
			if got := decisions(agent); !slices.Equal(got, []string{"1.1.0"}) {
				t.Fatalf("affected channel during lookup failure = %v, want only the initial target", got)
			}

			var replacement *testenv.FakeAgent
			wantFailures := int32(1)
			switch scenario.name {
			case "latest policy":
				wantFailures++
				setPolicy(pin, "1.2.0")
			case "revoked version":
				wantFailures++
				exec("UPDATE agent_releases SET revoked = true WHERE version = '1.0.0'")
				setPolicy(hold, "")
			case "closed channel":
				agent.Close()
				testenv.Eventually(t, "closed channel", func() bool { return hub.Get(device.ID) == nil })
			case "replaced channel":
				tracer.fault.Store(nil)
				replacement = env.NewFakeAgent(device)
				replacement.OpenChannel()
				testenv.Eventually(t, "replacement channel registered", func() bool {
					current := hub.Get(device.ID)
					return current != nil && current != original
				})
			case "missing device":
				exec("DELETE FROM devices WHERE device_id = $1", device.ID)
			case "removed device":
				exec("UPDATE devices SET state = $2 WHERE device_id = $1", device.ID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED))
			}

			// The cursor and healthy channel keep processing later events
			// while the affected channel's policy lookups still fail.
			_, err := org.OwnerClient.Device.ReplaceDeviceLimits(ctx, connect.NewRequest(&ownsandv1.ReplaceDeviceLimitsRequest{
				OrganizationId: org.ID, DeviceId: healthyDevice.ID,
				Limits: &ownsandv1.DeviceLimitsInput{VcpuCount: i32(6), MemoryMib: i64(8192), DiskGib: i64(100), VcpuOvercommitPercent: i32(100)},
			}))
			if err != nil {
				t.Fatal(err)
			}
			last := latestID()
			waitForCursor(last)
			healthy.WaitFor("configuration from the later event", func(e *ownsandv1.AgentEnvelope) bool {
				return e.GetConfiguration().GetLimits().GetVcpuCount() == 6
			})
			testenv.Eventually(t, "healthy channel received all update decisions", func() bool {
				return len(decisions(healthy)) >= len(scenario.healthy)
			})
			heartbeat(healthy, 2)
			if got := decisions(healthy); !slices.Equal(got, scenario.healthy) {
				t.Fatalf("healthy channel decisions = %v, want %v", got, scenario.healthy)
			}
			switch scenario.name {
			case "same channel", "latest policy", "revoked version":
				testenv.Eventually(t, "affected channel failed all event evaluations", func() bool {
					return fault.attempts.Load() >= wantFailures
				})
				tracer.fault.Store(nil)
				heartbeat(agent, 3)
				testenv.Eventually(t, "heartbeat retried the failed evaluation", func() bool {
					return len(decisions(agent)) >= len(scenario.affected)
				})
				heartbeat(agent, 4)
				if hub.Live(device.ID) != original {
					t.Fatal("the affected channel changed during the heartbeat retry")
				}
			case "missing device", "removed device":
				// The next heartbeat closes the channel with obsolete
				// inventory through the usual removal path.
				agent.Heartbeat(3)
			}
			if scenario.name == "replaced channel" || scenario.name == "removed device" || scenario.name == "missing device" {
				testenv.Eventually(t, "obsolete stream closed", func() bool {
					select {
					case <-agent.Closed():
						return true
					default:
						return false
					}
				})
			}
			if got := decisions(agent); !slices.Equal(got, scenario.affected) {
				t.Fatalf("affected channel decisions = %v, want %v", got, scenario.affected)
			}
			if replacement != nil {
				replacement.WaitFor("withdrawal on the replacement channel", isWithdrawal)
				heartbeat(replacement, 3)
				if got := decisions(replacement); !slices.Equal(got, scenario.replacement) {
					t.Fatalf("replacement channel decisions = %v, want %v", got, scenario.replacement)
				}
			}
			t.Logf("cursor advanced to %d with healthy decisions %v and affected decisions %v", last, decisions(healthy), decisions(agent))
		})
	}
}
