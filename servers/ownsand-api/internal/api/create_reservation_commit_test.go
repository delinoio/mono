// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func sandboxCommitFault(t *testing.T, early, rollback bool) (*transactionCommitFault, func()) {
	t.Helper()
	var armed atomic.Bool
	fault := newTransactionCommitFault(t, early, rollback, func(query string) bool {
		return armed.Load() && strings.HasPrefix(query, "INSERT INTO sandboxes (")
	})
	return fault, func() { armed.Store(true) }
}

func createCommitEnv(t *testing.T, fault *transactionCommitFault, budget time.Duration) *testenv.Env {
	t.Helper()
	return testenv.New(t, func(o *app.Options) {
		o.Timing.CreateFailTimeout = budget
		o.Timing.ExportApplyRetryBackoff = 20 * time.Millisecond
		fault.install(t, o)
	})
}

func setupLastSlotAgent(t *testing.T, env *testenv.Env, org *testenv.Org) (*testenv.Device, *testenv.FakeAgent) {
	t.Helper()
	return setupAgent(t, env, org, &ownsandv1.DeviceLimits{
		VcpuCount: 2, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 100,
	})
}

func startFaultedCreate(ctx context.Context, org *testenv.Org, req *ownsandv1.CreateSandboxRequest) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
		done <- err
	}()
	return done
}

func wantCreateError(t *testing.T, done <-chan error, code connect.Code) {
	t.Helper()
	select {
	case err := <-done:
		if got := connect.CodeOf(err); got != code {
			t.Fatalf("CreateSandbox = %v, want %v", err, code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("CreateSandbox did not return the reservation commit error")
	}
}

func reservedSandboxID(t *testing.T, env *testenv.Env, req *ownsandv1.CreateSandboxRequest) string {
	t.Helper()
	var id string
	if err := env.DB.Pool.QueryRow(t.Context(), `SELECT sandbox_id::text FROM sandbox_create_keys
		WHERE organization_id = $1 AND idempotency_key = $2`, req.GetOrganizationId(), req.GetIdempotencyKey()).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func assertCreateRecoveryAudits(t *testing.T, env *testenv.Env, orgID, sandboxID string, reason ownsandv1.SandboxEndReason) {
	t.Helper()
	if err := checkCreateRecoveryAudits(t.Context(), env, orgID, sandboxID, reason); err != nil {
		t.Fatal(err)
	}
}

// checkCreateRecoveryAudits requires exactly one creation audit event and
// exactly one terminal audit event for the sandbox. It counts every terminal
// event, whatever its end reason (including NULL), so an extra row fails, and
// it checks the end reason of the sole terminal row separately.
func checkCreateRecoveryAudits(ctx context.Context, env *testenv.Env, orgID, sandboxID string, reason ownsandv1.SandboxEndReason) error {
	rows, err := env.DB.Pool.Query(ctx, `SELECT action, end_reason FROM audit_events
		WHERE organization_id = $1 AND target_id = $2 AND action IN ($3, $4)`, orgID, sandboxID,
		int16(ownsandv1.AuditAction_AUDIT_ACTION_SANDBOX_CREATED), int16(ownsandv1.AuditAction_AUDIT_ACTION_SANDBOX_DELETED))
	if err != nil {
		return err
	}
	defer rows.Close()
	var created int
	var endReasons []*int16
	for rows.Next() {
		var action int16
		var endReason *int16
		if err := rows.Scan(&action, &endReason); err != nil {
			return err
		}
		switch ownsandv1.AuditAction(action) {
		case ownsandv1.AuditAction_AUDIT_ACTION_SANDBOX_CREATED:
			created++
		case ownsandv1.AuditAction_AUDIT_ACTION_SANDBOX_DELETED:
			endReasons = append(endReasons, endReason)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if created != 1 || len(endReasons) != 1 {
		return fmt.Errorf("creation and terminal audit counts = %d and %d, want one each", created, len(endReasons))
	}
	if got := endReasons[0]; got == nil || ownsandv1.SandboxEndReason(*got) != reason {
		return fmt.Errorf("terminal audit end reason = %v, want %s", got, reason)
	}
	return nil
}

func TestCheckCreateRecoveryAuditsRejectsExtraTerminalRows(t *testing.T) {
	t.Parallel()
	const reason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED
	other := int16(ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER)
	for _, tc := range []struct {
		name     string
		extraRow bool
		extra    *int16
		wrong    bool
	}{
		{name: "exact"},
		{name: "extra terminal row with another reason", extraRow: true, extra: &other},
		{name: "extra terminal row with NULL reason", extraRow: true},
		{name: "sole terminal row with another reason", wrong: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t)
			orgID, sandboxID := "00000000-0000-4000-8000-0000000000a1", "00000000-0000-4000-8000-0000000000b1"
			insert := func(action ownsandv1.AuditAction, endReason *int16) {
				t.Helper()
				if _, err := env.DB.Pool.Exec(t.Context(), `INSERT INTO audit_events (audit_event_id, organization_id, action, actor_kind, actor_id, end_reason, target_kind, target_id, request_id, create_time)
					VALUES (gen_random_uuid(), $1, $2, 1, 'test', $3, 1, $4, 'test', now())`, orgID, int16(action), endReason, sandboxID); err != nil {
					t.Fatal(err)
				}
			}
			first := int16(reason)
			if tc.wrong {
				first = other
			}
			insert(ownsandv1.AuditAction_AUDIT_ACTION_SANDBOX_CREATED, nil)
			insert(ownsandv1.AuditAction_AUDIT_ACTION_SANDBOX_DELETED, &first)
			if tc.extraRow {
				insert(ownsandv1.AuditAction_AUDIT_ACTION_SANDBOX_DELETED, tc.extra)
			}
			err := checkCreateRecoveryAudits(t.Context(), env, orgID, sandboxID, reason)
			if tc.name == "exact" {
				if err != nil {
					t.Fatalf("exact audits rejected: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("audits with an extra or wrong terminal row were accepted")
			}
		})
	}
}

// waitStreamDrained sends a heartbeat with a sequence that is unique among the
// device's heartbeats and waits for its acknowledgement. The acknowledgement
// follows every envelope the control plane queued earlier on the same stream,
// so afterwards agent.Commands() lists all of them. Enqueueing a command
// returns before the fake receives it, so a negative check on Commands() needs
// this barrier first.
func waitStreamDrained(t *testing.T, agent *testenv.FakeAgent, sequence uint64, what string) {
	t.Helper()
	agent.Heartbeat(sequence)
	agent.WaitFor(what, func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetHeartbeatAck().GetSequence() == sequence
	})
}

// Heartbeat sequences of the no-command checks. A check waits for the first
// acknowledgement of its sequence in everything the stream has received, so two
// checks on one stream must use different sequences: the later check would
// otherwise match the earlier acknowledgement at once and miss a command that
// the control plane queued after it.
const (
	// firstNoCreateSequence marks the first check on a device's stream.
	firstNoCreateSequence uint64 = 571
	// secondNoCreateSequence marks a later check on a stream that already
	// had one, such as the replacement stream after the sandbox reached its
	// terminal state.
	secondNoCreateSequence uint64 = 574
)

// assertNoCreateCommands checks the device's command stream through a
// heartbeat acknowledgement sent after the faulted call stopped. The sequence
// must be one that no earlier check on the same device used.
func assertNoCreateCommands(t *testing.T, agent *testenv.FakeAgent, sequence uint64) {
	t.Helper()
	waitStreamDrained(t, agent, sequence, "heartbeat after reservation recovery")
	for _, cmd := range agent.Commands() {
		if cmd.GetCreateSandbox() != nil || cmd.GetImportSnapshot() != nil {
			t.Fatalf("unexpected command for the unsent reservation: %v", cmd)
		}
	}
}

func assertLastSlotReusable(t *testing.T, org *testenv.Org, deviceID string) {
	t.Helper()
	req := createReq(org.ID)
	req.Placement = &ownsandv1.Placement{DeviceId: &deviceID}
	next, err := org.OwnerClient.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(req))
	if err != nil {
		t.Fatalf("create with a new key: %v", err)
	}
	waitState(t, org.OwnerClient, org.ID, next.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
}

func TestCreateSandboxLostReservationCommitReply(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                                        string
		cancelCaller, importSnapshot, pendingDelete bool
	}{
		{name: "committed"},
		{name: "canceled caller", cancelCaller: true},
		{name: "import placement", importSnapshot: true},
		{name: "pending delete", pendingDelete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fault, arm := sandboxCommitFault(t, false, false)
			env := createCommitEnv(t, fault, 8*time.Second)
			org := env.NewOrg("alice")
			c := org.OwnerClient
			var dev *testenv.Device
			var agent *testenv.FakeAgent
			req := createReq(org.ID)
			if tc.importSnapshot {
				snapID, importDev, importAgent := importFixture(t, env, org)
				dev, agent = importDev, importAgent
				req = importCreateReq(org.ID, snapID, dev.ID)
			} else {
				dev, agent = setupLastSlotAgent(t, env, org)
			}
			original := env.App.Service.Hub.Live(dev.ID)
			if original == nil {
				t.Fatal("original channel is missing")
			}

			arm()
			rpcCtx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := startFaultedCreate(rpcCtx, org, req)
			fault.wantOutcome(t, "COMMIT")
			id := reservedSandboxID(t, env, req)
			// The direct pool and a concurrent replay see the committed row
			// while the first request is still waiting for the reply.
			replay := replayCreateDuringFault(t, c, req)
			if sb := replay.Msg.GetSandbox(); sb.GetSandboxId() != id || sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
				t.Fatalf("overlapping replay = %v, want the original CREATING reservation %s", sb, id)
			}

			if tc.pendingDelete {
				agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
					if cmd.GetDeleteSandbox() != nil {
						return nil
					}
					return a.DefaultAnswer(cmd)
				})
				deleted := make(chan error, 1)
				go func() {
					_, err := c.Sandbox.DeleteSandbox(t.Context(), connect.NewRequest(&ownsandv1.DeleteSandboxRequest{OrganizationId: org.ID, SandboxId: id}))
					deleted <- err
				}()
				cmd := agent.WaitFor("delete command", func(e *ownsandv1.AgentEnvelope) bool {
					return e.GetCommand().GetDeleteSandbox().GetSandboxId() == id
				}).GetCommand()
				fault.release()
				wantCreateError(t, done, connect.CodeInternal)
				waitState(t, c, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETING)
				result := agent.DefaultAnswer(cmd)
				result.CommandId = cmd.GetCommandId()
				agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: result}})
				select {
				case err := <-deleted:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("DeleteSandbox did not finish")
				}
				const deletedByCaller = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DELETED_BY_CALLER
				if sb := waitState(t, c, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_DELETED); sb.GetEndReason() != deletedByCaller {
					t.Fatalf("delete end reason = %v, want %v", sb.GetEndReason(), deletedByCaller)
				}
				assertCreateRecoveryAudits(t, env, org.ID, id, deletedByCaller)
				assertNoCreateCommands(t, agent, firstNoCreateSequence)
				connStaysOpen(t, original)
				return
			}

			changed, unsubscribe := env.App.Service.WatchSandboxForTest(id)
			defer unsubscribe()
			wantCode := connect.CodeInternal
			if tc.cancelCaller {
				cancel()
				wantCode = connect.CodeCanceled
			}
			fault.release()
			wantCreateError(t, done, wantCode)
			select {
			case <-changed:
			case <-time.After(10 * time.Second):
				sb, err := c.Sandbox.GetSandbox(t.Context(), connect.NewRequest(&ownsandv1.GetSandboxRequest{OrganizationId: org.ID, SandboxId: id}))
				t.Fatalf("reservation recovery did not notify the watcher, GetSandbox = %v, %v", sb, err)
			}

			assertImportCreateFailed(t, org, id, dev.ID)
			const createFailed = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED
			assertCreateRecoveryAudits(t, env, org.ID, id, createFailed)
			replay, err := c.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(req))
			if err != nil {
				t.Fatal(err)
			}
			sb := replay.Msg.GetSandbox()
			if sb.GetSandboxId() != id || sb.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED || sb.GetEndReason() != createFailed {
				t.Fatalf("replay after recovery = %v, want failed sandbox %s", sb, id)
			}
			connStaysOpen(t, original)
			assertNoCreateCommands(t, agent, firstNoCreateSequence)
			if !tc.importSnapshot {
				assertLastSlotReusable(t, org, dev.ID)
			}
		})
	}
}

// createKeyLockWaitPattern matches the statement of a recovery that waits for
// the advisory lock of a create key.
const createKeyLockWaitPattern = "SELECT pg_advisory_xact_lock(hashtextextended%"

// replayCreateDuringFault replays the request while the faulted request still
// waits for its commit reply. The replay is bounded, so a replay that cannot
// reach PostgreSQL fails locally instead of waiting for the reply that only the
// caller's later release would deliver.
func replayCreateDuringFault(t *testing.T, c *testenv.Clients, req *ownsandv1.CreateSandboxRequest) *connect.Response[ownsandv1.CreateSandboxResponse] {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	replay, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatalf("the overlapping replay did not reach PostgreSQL within %s while the commit reply was held: %v", fixtureLockTimeout, err)
	}
	return replay
}

// waitForCreateKeyLock observes the recovery wait on a separate connection, so
// the observation does not depend on a free connection of the application
// pool and ends at the fixture lock deadline.
func waitForCreateKeyLock(t *testing.T, env *testenv.Env) {
	t.Helper()
	const query = `SELECT count(*) FROM pg_catalog.pg_stat_activity
		WHERE datname = current_database() AND pid <> pg_backend_pid()
			AND wait_event = 'advisory' AND query LIKE $1`
	waitForFixtureLockCount(t, env, 1, "on the create advisory lock", query, createKeyLockWaitPattern)
}

func TestCreateSandboxReservationSettlesBeforeRecoveryRead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		early, rollback bool
	}{
		{name: "delayed commit", early: true},
		{name: "delayed rollback", early: true, rollback: true},
		{name: "definite rollback", rollback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fault, arm := sandboxCommitFault(t, tc.early, tc.rollback)
			fault.deliverReply = !tc.early
			env := createCommitEnv(t, fault, 8*time.Second)
			org := env.NewOrg("alice")
			dev, agent := setupLastSlotAgent(t, env, org)
			original := env.App.Service.Hub.Live(dev.ID)
			if original == nil {
				t.Fatal("original channel is missing")
			}

			req := createReq(org.ID)
			arm()
			done := startFaultedCreate(t.Context(), org, req)
			if tc.early {
				waitForCreateKeyLock(t, env)
				fault.release()
			}
			wantTag := "COMMIT"
			if tc.rollback {
				wantTag = "ROLLBACK"
			}
			fault.wantOutcome(t, wantTag)
			wantCreateError(t, done, connect.CodeInternal)
			if tc.rollback {
				var rows, keys, audits int
				err := env.DB.Pool.QueryRow(t.Context(), `SELECT
					(SELECT count(*) FROM sandboxes WHERE organization_id = $1),
					(SELECT count(*) FROM sandbox_create_keys WHERE organization_id = $1),
					(SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2)`,
					org.ID, int16(ownsandv1.AuditAction_AUDIT_ACTION_SANDBOX_CREATED)).Scan(&rows, &keys, &audits)
				if err != nil {
					t.Fatal(err)
				}
				if rows != 0 || keys != 0 || audits != 0 {
					t.Fatalf("rollback left %d sandboxes, %d keys and %d creation audits", rows, keys, audits)
				}
				logs := env.Logs.String()
				if tc.early && (!strings.Contains(logs, `"msg":"create_reservation_recovered"`) || !strings.Contains(logs, `"outcome":"absent"`)) {
					t.Fatal("ambiguous rollback did not log the absent outcome")
				}
				if !tc.early && strings.Contains(logs, "create_reservation_recover") {
					t.Fatal("definite rollback ran recovery")
				}
			} else {
				id := reservedSandboxID(t, env, req)
				assertImportCreateFailed(t, org, id, dev.ID)
			}
			connStaysOpen(t, original)
			assertNoCreateCommands(t, agent, firstNoCreateSequence)
			assertLastSlotReusable(t, org, dev.ID)
		})
	}
}

func TestCreateSandboxLostReservationCommitReplyFallsBackToReport(t *testing.T) {
	t.Parallel()
	for _, replace := range []bool{false, true} {
		t.Run(fmt.Sprintf("replacement before timeout=%t", replace), func(t *testing.T) {
			fault, arm := sandboxCommitFault(t, false, false)
			env := createCommitEnv(t, fault, 3*time.Second)
			org := env.NewOrg("alice")
			dev, agent := setupLastSlotAgent(t, env, org)
			original := env.App.Service.Hub.Live(dev.ID)
			if original == nil {
				t.Fatal("original channel is missing")
			}

			req := createReq(org.ID)
			arm()
			done := startFaultedCreate(t.Context(), org, req)
			fault.wantOutcome(t, "COMMIT")
			id := reservedSandboxID(t, env, req)
			// The holder uses a connection outside the application pools, so
			// the fixture needs no free pool connection to keep the lock.
			holder := holdFixtureLock(t, env.DB.Pool, "SELECT pg_advisory_xact_lock(hashtextextended($1::text || ':' || $2::text, 0))",
				org.ID, req.GetIdempotencyKey())
			holderPID := holder.Conn().PgConn().PID()
			// With a replacement, make it the current channel before the recovery
			// budget starts at fault.release(). Otherwise a loaded host can spend
			// the whole budget first, and the expiry then closes the still-current
			// original channel.
			replacement := env.NewFakeAgent(dev)
			if replace {
				replacement.Connect()
			}
			fault.release()
			// The recovery waits on the advisory lock while the holder still
			// owns it.
			waitForBlockedFixtureQuery(t, env, createKeyLockWaitPattern, holderPID)

			if replace {
				assertNoCreateCommands(t, replacement, firstNoCreateSequence)
			} else {
				assertNoCreateCommands(t, agent, firstNoCreateSequence)
			}
			wantCreateError(t, done, connect.CodeInternal)
			waitConnClosed(t, original)
			if !replace {
				replacement.Connect()
			}
			logs := env.Logs.String()
			if !strings.Contains(logs, `"msg":"create_reservation_recovery_failed"`) ||
				!strings.Contains(logs, fmt.Sprintf(`"channel_closed":%t`, !replace)) {
				t.Fatal("the recovery fallback did not report whether it closed the original channel")
			}

			const lost = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE
			sb := waitState(t, org.OwnerClient, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
			if sb.GetEndReason() != lost {
				t.Fatalf("end reason = %v, want %v", sb.GetEndReason(), lost)
			}
			assertCreateRecoveryAudits(t, env, org.ID, id, lost)
			assertNoCreateCommands(t, replacement, secondNoCreateSequence)
			assertLastSlotReusable(t, org, dev.ID)
		})
	}
}
