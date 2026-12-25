// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func seedSweepDevice(t *testing.T, env *testenv.Env, org *testenv.Org, state ownsandv1.DeviceState, seen *time.Time) string {
	t.Helper()
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	setSweepDevice(t, env, dev.ID, state, seen)
	return dev.ID
}

func setSweepDevice(t *testing.T, env *testenv.Env, id string, state ownsandv1.DeviceState, seen *time.Time) {
	t.Helper()
	if _, err := env.DB.Pool.Exec(context.Background(), "UPDATE devices SET state = $2, last_seen_time = $3 WHERE device_id = $1",
		id, int16(state), seen); err != nil {
		t.Fatal(err)
	}
}

func seedSweepSandbox(t *testing.T, env *testenv.Env, org *testenv.Org, deviceID string,
	state ownsandv1.SandboxState, reason *int16,
) string {
	t.Helper()
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Pool.Exec(context.Background(), `INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, end_reason, vcpu_count, memory_mib, disk_gib,
		guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, max_deadline, created_by_kind, created_by_id, create_time)
		VALUES ($1, $2, $3, $4, $5, 1, 512, 1, 1, 1, 1, 1, 60000, 60000, now() + interval '1 hour', 1, 'alice', now())`,
		id, org.ID, deviceID, int16(state), reason); err != nil {
		t.Fatal(err)
	}
	return id
}

// sweepSelectTracer counts the device row selections of the offline sweep
// that PostgreSQL completed. The sweep issues this statement first on every
// pass, so each completion marks one more pass that has read the ONLINE
// candidates. The sweep has no completion hook in production code.
type sweepSelectTracer struct {
	completed atomic.Int64
}

type sweepSelectKey struct{}

func (tr *sweepSelectTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "FROM devices WHERE state = $1") && strings.HasSuffix(data.SQL, "ORDER BY devices.device_id FOR UPDATE") {
		return context.WithValue(ctx, sweepSelectKey{}, true)
	}
	return ctx
}

func (tr *sweepSelectTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if marked, _ := ctx.Value(sweepSelectKey{}).(bool); marked && data.Err == nil {
		tr.completed.Add(1)
	}
}

func newSweepSelectEnv(t *testing.T, tracer *sweepSelectTracer) *testenv.Env {
	t.Helper()
	return testenv.New(t, func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.Tracer = tracer
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})
}

func TestOfflineSweepEligibility(t *testing.T) {
	t.Parallel()
	for _, registry := range []string{"empty", "populated"} {
		t.Run(registry, func(t *testing.T) {
			tracer := &sweepSelectTracer{}
			env := newSweepSelectEnv(t, tracer)
			org := env.NewOrg("alice")
			now := env.Clock.Now()
			old := now.Add(-time.Hour)
			online := ownsandv1.DeviceState_DEVICE_STATE_ONLINE
			offline := ownsandv1.DeviceState_DEVICE_STATE_OFFLINE
			removed := ownsandv1.DeviceState_DEVICE_STATE_REMOVED
			running := ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
			deleted := ownsandv1.SandboxState_SANDBOX_STATE_DELETED

			wantDevices := make(map[string]ownsandv1.DeviceState)
			if registry == "populated" {
				live, _ := setupAgent(t, env, org, nil)
				setSweepDevice(t, env, live.ID, online, &old)
				wantDevices[live.ID] = online
			}
			recent := seedSweepDevice(t, env, org, online, &now)
			removedID := seedSweepDevice(t, env, org, removed, &old)
			stale := seedSweepDevice(t, env, org, online, &old)
			unheard := seedSweepDevice(t, env, org, online, nil)
			wantDevices[recent], wantDevices[removedID] = online, removed
			wantDevices[stale], wantDevices[unheard] = offline, offline

			staleRunning := seedSweepSandbox(t, env, org, stale, running, nil)
			unheardRunning := seedSweepSandbox(t, env, org, unheard, running, nil)
			recentRunning := seedSweepSandbox(t, env, org, recent, running, nil)
			endReason := int16(ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER)
			terminal := seedSweepSandbox(t, env, org, stale, deleted, &endReason)

			for _, id := range []string{stale, unheard} {
				testenv.Eventually(t, "committed offline transition for "+id, func() bool {
					for _, rec := range deviceOfflineLogs(t, env, id) {
						if rec.Msg == "device_offline" {
							return true
						}
					}
					return false
				})
			}
			// A transitioned device is OFFLINE, so the sweep must not select
			// or log it again. The pass that logged the transition has already
			// read its candidates. The first later completion belongs to a
			// pass that began after the commit, and the second shows that
			// pass is over.
			seen := tracer.completed.Load()
			testenv.Eventually(t, "two completed sweeps after the transitions", func() bool {
				return tracer.completed.Load() >= seen+2
			})
			for _, id := range []string{stale, unheard} {
				if records := deviceOfflineLogs(t, env, id); len(records) != 1 {
					t.Errorf("device %s logged %d device transitions, want exactly 1: %v", id, len(records), records)
				}
			}
			for id, want := range wantDevices {
				if got := deviceState(t, org, id); got != want {
					t.Errorf("device %s = %s, want %s", id, got, want)
				}
			}
			for _, id := range []string{staleRunning, unheardRunning} {
				sb := getSandbox(t, org.OwnerClient, org.ID, id)
				if sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE || sb.GetLastKnownState() != running {
					t.Errorf("sandbox %s = %s, last known %s", id, sb.GetState(), sb.GetLastKnownState())
				}
			}
			if sb := getSandbox(t, org.OwnerClient, org.ID, recentRunning); sb.GetState() != running {
				t.Errorf("sandbox on recent device = %s, want RUNNING", sb.GetState())
			}
			if sb := getSandbox(t, org.OwnerClient, org.ID, terminal); sb.GetState() != deleted || int16(sb.GetEndReason()) != endReason {
				t.Errorf("terminal sandbox = %s, end reason %s", sb.GetState(), sb.GetEndReason())
			}
			t.Log("GetDevice and GetSandbox confirmed the sweep changed only eligible devices and their nonterminal sandboxes")
		})
	}
}

func waitForSweepTransactionEnd(t *testing.T, env *testenv.Env, pid uint32) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	expected := fmt.Sprintf("sweep transaction on PID %d to end", pid)
	if err := pollFixtureLockWait(ctx, t, env.DB.Pool, expected, func(ctx context.Context, conn *pgx.Conn) (bool, error) {
		var active bool
		err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_stat_activity
			WHERE datname = current_database() AND pid = $1 AND xact_start IS NOT NULL)`, int32(pid)).Scan(&active)
		return !active, err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestOfflineSweepDuringLeaseLossWhileDeviceRowHeld(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"takeover", "reacquisition"} {
		t.Run(scenario, func(t *testing.T) {
			var ticks chan time.Time
			if scenario == "takeover" {
				ticks = make(chan time.Time)
			}
			env, renewal := newHandoverEnv(t, ticks)
			env.WaitForLease()
			peer := env.StartPeer()
			org := env.NewOrg("alice")
			now := env.Clock.Now()
			online := ownsandv1.DeviceState_DEVICE_STATE_ONLINE
			running := ownsandv1.SandboxState_SANDBOX_STATE_RUNNING

			var oldPeriod *lease.Period
			if !env.App.Lease.WhileHeld(func(p *lease.Period) { oldPeriod = p }) {
				t.Fatal("the original holder lost its lease before the sweep")
			}
			id := seedSweepDevice(t, env, org, online, &now)
			sb := seedSweepSandbox(t, env, org, id, running, nil)
			holderTx := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", id)
			env.Clock.StepWall(time.Hour)
			// Matches both the unfenced UPDATE and the fenced row selection.
			pid := waitForBlockedFixtureQuery(t, env, "%devices%last_seen_time%", holderTx.Conn().PgConn().PID())
			// Only the pass already waiting on the row can see this device
			// as stale. A pass from a later period cannot mask its result.
			env.Clock.StepWall(-time.Hour)

			if scenario == "takeover" {
				renewal.close()
			}
			released := make(chan struct{})
			go func() {
				env.App.Lease.Release()
				close(released)
			}()
			select {
			case <-released:
			case <-time.After(5 * time.Second):
				t.Fatal("lease release waited for the device row")
			}

			holder := peer
			if scenario == "takeover" {
				waitForBlockedHandoverRenewal(t, env, renewal, ticks)
				runHandoverLease(t, peer)
				checkHandoverLeaseHolder(t, peer)
			} else {
				holder = env
				// The original instance keeps running. Its next normal
				// renewal attempt acquires a distinct period.
				ctx, cancel := context.WithTimeout(context.Background(), lease.RenewInterval+5*time.Second)
				defer cancel()
				join, err := testenv.WaitLease(ctx, holder.App.Lease)
				if err != nil {
					// The wait goroutine can sit behind a paused admission;
					// the fixture cleanup releases it, so do not join here.
					t.Cleanup(join)
					t.Fatal(err)
				}
				join()
			}
			var current *lease.Period
			if !holder.App.Lease.WhileHeld(func(p *lease.Period) { current = p }) || current == nil || current == oldPeriod {
				t.Fatal("no new lease period while the device row remained locked")
			}
			t.Log("lease released and a new period acquired while the original device row remained locked")

			finishFixtureLock(t, "roll back", holderTx.Rollback)
			waitForSweepTransactionEnd(t, env, pid)
			org.OwnerClient = holder.User(org.Owner)
			if got := deviceState(t, org, id); got != online {
				t.Errorf("device state after the old sweep = %s, want ONLINE", got)
			}
			if got := getSandbox(t, org.OwnerClient, org.ID, sb).GetState(); got != running {
				t.Errorf("sandbox state after the old sweep = %s, want RUNNING", got)
			}
			if strings.Contains(env.Logs.String(), `"msg":"offline_sweep_failed"`) || len(deviceOfflineLogs(t, env, id)) != 0 {
				t.Error("the superseded sweep logged a failure or a device transition")
			}
		})
	}
}

func TestOfflineSweepChecksDatabaseExpiryAtWrite(t *testing.T) {
	t.Parallel()
	// No renewal tick arrives, so no renewal can restore the expired lease
	// row and let a later sweep pass write the still stale device.
	env := testenv.New(t, func(o *app.Options) { o.LeaseRenewTicks = make(chan time.Time) })
	env.WaitForLease()
	var period *lease.Period
	if !env.App.Lease.WhileHeld(func(p *lease.Period) { period = p }) {
		t.Fatal("the lease was lost before the sweep")
	}
	org := env.NewOrg("alice")
	now := env.Clock.Now()
	online := ownsandv1.DeviceState_DEVICE_STATE_ONLINE
	id := seedSweepDevice(t, env, org, online, &now)

	tx := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM instance_leases WHERE lease_name = $1 FOR UPDATE", lease.Name)
	env.Clock.StepWall(2 * time.Hour)
	pid := waitForBlockedFixtureQuery(t, env, "%FROM instance_leases%FOR SHARE%", tx.Conn().PgConn().PID())
	env.Clock.StepWall(-time.Hour)
	// The device stays stale after the step back, so only the database expiry
	// guard can keep the write from setting it offline.
	if cutoff := env.Clock.Now().Add(-env.App.Service.Timing.HeartbeatTimeout); !cutoff.After(now) {
		t.Fatalf("cutoff %s is not after last_seen_time %s", cutoff, now)
	}
	// Expire only the shared row, while the local period is still current.
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	if _, err := tx.Exec(ctx, "UPDATE instance_leases SET expire_time = clock_timestamp() WHERE lease_name = $1", lease.Name); err != nil {
		t.Fatal(err)
	}
	finishFixtureLock(t, "commit", tx.Commit)
	waitForSweepTransactionEnd(t, env, pid)
	var current *lease.Period
	if !env.App.Lease.WhileHeld(func(p *lease.Period) { current = p }) || current != period {
		t.Fatal("local lease period ended before the expiry check could be observed")
	}
	if got := deviceState(t, org, id); got != online {
		t.Errorf("device state after database lease expiry = %s, want ONLINE", got)
	}
	if strings.Contains(env.Logs.String(), `"msg":"offline_sweep_failed"`) || len(deviceOfflineLogs(t, env, id)) != 0 {
		t.Error("the expired sweep logged a failure or a device transition")
	}
	t.Log("GetDevice stayed ONLINE after the shared lease row expired and the local period remained current")
}

// TestOfflineSweepSkipsDeviceReconnectedAfterSnapshot stages a reconnect and a
// backward clock step between the sweep snapshot and the lease lock. The
// device row stays stale for the first snapshot and after the step back, so
// only the live channel set read after both locks protects it.
func TestOfflineSweepSkipsDeviceReconnectedAfterSnapshot(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	env.WaitForLease()
	org := env.NewOrg("alice")
	now := env.Clock.Now()
	online := ownsandv1.DeviceState_DEVICE_STATE_ONLINE
	running := ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
	id := seedSweepDevice(t, env, org, online, &now)
	sb := seedSweepSandbox(t, env, org, id, running, nil)

	tx := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM instance_leases WHERE lease_name = $1 FOR UPDATE", lease.Name)
	env.Clock.StepWall(2 * time.Hour)
	// The sweep holds the device row lock and waits for the lease row.
	pid := waitForBlockedFixtureQuery(t, env, "%FROM instance_leases%FOR SHARE%", tx.Conn().PgConn().PID())
	// The reconnect registers its channel after the snapshot; its reconcile
	// would wait for the device row the sweep holds.
	conn := env.App.Service.Hub.Register(t.Context(), id, org.ID)
	if conn == nil {
		t.Fatal("the reconnect did not register a channel")
	}
	// The cutoff stays later than last_seen_time after the step back.
	env.Clock.StepWall(-time.Hour)
	finishFixtureLock(t, "commit", tx.Commit)
	waitForSweepTransactionEnd(t, env, pid)

	if got := deviceState(t, org, id); got != online {
		t.Errorf("device state after the sweep = %s, want ONLINE", got)
	}
	if got := getSandbox(t, org.OwnerClient, org.ID, sb).GetState(); got != running {
		t.Errorf("sandbox state after the sweep = %s, want RUNNING", got)
	}
	if strings.Contains(env.Logs.String(), `"msg":"offline_sweep_failed"`) || len(deviceOfflineLogs(t, env, id)) != 0 {
		t.Error("the sweep logged a failure or a device transition for the reconnected device")
	}
	t.Log("GetDevice and GetSandbox confirmed the reconnected device stayed ONLINE after the sweep held its row lock")
}

func TestOfflineSweepLogsCommitFailure(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	now := env.Clock.Now()
	online := ownsandv1.DeviceState_DEVICE_STATE_ONLINE
	id := seedSweepDevice(t, env, org, online, &now)
	// Reject the transaction at commit, after the UPDATE returns the ID.
	if _, err := env.DB.Pool.Exec(context.Background(), `
		CREATE FUNCTION reject_sweep_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'fixture rejected sweep commit';
		END;
		$$;
		CREATE CONSTRAINT TRIGGER reject_sweep_commit AFTER UPDATE ON devices
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_sweep_commit()
	`); err != nil {
		t.Fatal(err)
	}
	env.Clock.StepWall(time.Hour)
	testenv.Eventually(t, "the sweep reports the commit failure", func() bool {
		logs := env.Logs.String()
		return strings.Contains(logs, `"msg":"offline_sweep_failed"`) && strings.Contains(logs, "fixture rejected sweep commit")
	})
	if got := deviceState(t, org, id); got != online {
		t.Errorf("device state after rollback = %s, want ONLINE", got)
	}
	if records := deviceOfflineLogs(t, env, id); len(records) != 0 {
		t.Errorf("rolled-back sweep logged a device transition: %v", records)
	}
}

// offlineSweepAdvisoryKey is the advisory lock that the fixture trigger of
// TestOfflineSweepDecisionAgainstRegistrationDuringWrite waits for.
const offlineSweepAdvisoryKey = 6677

// TestOfflineSweepDecisionAgainstRegistrationDuringWrite stages the window
// between the final live channel snapshot and the sweep write: a fixture
// trigger holds the sweep update on an advisory lock after the sweep read the
// snapshot. A channel that wants to register in that window waits for the hub
// fence of the device, so the sweep sees it and keeps the device ONLINE with
// no device_offline log. Without a registration the stale device still goes
// OFFLINE and its sandbox shows as UNREACHABLE.
func TestOfflineSweepDecisionAgainstRegistrationDuringWrite(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"registration during the write", "no registration"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t)
			env.WaitForLease()
			org := env.NewOrg("alice")
			now := env.Clock.Now()
			online := ownsandv1.DeviceState_DEVICE_STATE_ONLINE
			running := ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
			id := seedSweepDevice(t, env, org, online, &now)
			sb := seedSweepSandbox(t, env, org, id, running, nil)
			agentHub := env.App.Service.Hub

			// The trigger fires only for the sweep write (ONLINE to OFFLINE) and
			// waits for the advisory lock that the test holds.
			if _, err := env.DB.Pool.Exec(t.Context(), fmt.Sprintf(`
				CREATE FUNCTION hold_sweep_write() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					PERFORM pg_advisory_xact_lock(%d);
					RETURN NEW;
				END;
				$$;
				CREATE TRIGGER hold_sweep_write BEFORE UPDATE ON devices
					FOR EACH ROW WHEN (OLD.state = %d AND NEW.state = %d) EXECUTE FUNCTION hold_sweep_write()`,
				offlineSweepAdvisoryKey, int16(online), int16(ownsandv1.DeviceState_DEVICE_STATE_OFFLINE))); err != nil {
				t.Fatal(err)
			}
			tx := holdFixtureLock(t, env.DB.Pool, "SELECT pg_advisory_xact_lock($1)", int64(offlineSweepAdvisoryKey))
			env.Clock.StepWall(2 * time.Hour)
			pid := waitForBlockedFixtureQuery(t, env, "%UPDATE devices SET state = $4%", tx.Conn().PgConn().PID())

			registered := make(chan *hub.Conn, 1)
			if scenario == "registration during the write" {
				go func() { registered <- agentHub.Register(t.Context(), id, org.ID) }()
				testenv.Eventually(t, "the registration to wait for the device fence", func() bool { return agentHub.RegisteringCount(id) > 0 })
				if agentHub.Get(id) != nil {
					t.Fatal("the channel registered while the sweep held the device")
				}
			}
			finishFixtureLock(t, "commit", tx.Commit)
			waitForSweepTransactionEnd(t, env, pid)
			if scenario == "registration during the write" {
				select {
				case c := <-registered:
					if c == nil {
						t.Fatal("the registration failed after the sweep")
					}
				case <-time.After(10 * time.Second):
					t.Fatal("the registration did not finish after the sweep")
				}
			}

			wantDevice, wantSandbox := online, running
			if scenario == "no registration" {
				wantDevice, wantSandbox = ownsandv1.DeviceState_DEVICE_STATE_OFFLINE, ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE
			}
			if got := deviceState(t, org, id); got != wantDevice {
				t.Errorf("device state after the sweep = %s, want %s", got, wantDevice)
			}
			if got := getSandbox(t, org.OwnerClient, org.ID, sb).GetState(); got != wantSandbox {
				t.Errorf("sandbox state after the sweep = %s, want %s", got, wantSandbox)
			}
			logs := env.Logs.String()
			offlineLogged := strings.Contains(logs, `"msg":"device_offline"`) && strings.Contains(logs, id)
			reconnectingLogged := strings.Contains(logs, `"msg":"offline_sweep_device_reconnecting"`)
			wantLogged := scenario == "no registration"
			if offlineLogged != wantLogged || reconnectingLogged == wantLogged {
				t.Errorf("device_offline logged = %t (want %t), offline_sweep_device_reconnecting logged = %t", offlineLogged, wantLogged, reconnectingLogged)
			}
			if strings.Contains(logs, `"msg":"offline_sweep_failed"`) {
				t.Error("the sweep logged a failure")
			}
			t.Logf("GetDevice = %s and GetSandbox = %s after the sweep (%s)", wantDevice, wantSandbox, scenario)
		})
	}
}
