// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// createOrgLockFixture is an organization with a connected device, a running
// sandbox and a READY snapshot of it: the inputs of CreateSandbox,
// CreateSnapshot and CreateTemplate.
type createOrgLockFixture struct {
	env        *testenv.Env
	org        *testenv.Org
	sandboxID  string
	snapshotID string
}

func newCreateOrgLockFixture(t *testing.T, env *testenv.Env) *createOrgLockFixture {
	t.Helper()
	org := env.NewOrg("alice")
	setupAgent(t, env, org, nil)
	created, err := org.OwnerClient.Sandbox.CreateSandbox(context.Background(), connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	return &createOrgLockFixture{env: env, org: org, sandboxID: sandboxID, snapshotID: plainSnapshot(t, org, sandboxID)}
}

// createRPC is one of the RPCs that insert a row with a foreign key to the
// organization after they lock child rows. The test holds the row with
// childLock and observes the RPC waiting on it with childWaitQuery.
type createRPC struct {
	name           string
	childLock      func(f *createOrgLockFixture) (sql string, args []any)
	childWaitQuery string
	call           func(context.Context, *createOrgLockFixture) error
	// postCommitAgentStep is true for the RPCs that send a command to the
	// agent after their transaction commits. Only those can return
	// unavailable once the deletion closed the agent channel although their
	// row committed. CreateTemplate is a single transaction, so an
	// unavailable result of it is never evidence of a commit.
	postCommitAgentStep bool
	// auditedAction is the audit action that the RPC writes in the same
	// transaction as its row, or UNSPECIFIED when it writes none. Audit events
	// have no foreign key to the organization and survive its deletion, so a
	// new event is durable evidence of a commit.
	auditedAction ownsandv1.AuditAction
}

// createOutcome is the serial order of a create RPC and the organization deletion.
type createOutcome int

const (
	// createOutcomeCommittedFirst: the RPC committed before the deletion.
	createOutcomeCommittedFirst createOutcome = iota + 1
	// createOutcomeDeletedFirst: the deletion won and the RPC wrote nothing.
	createOutcomeDeletedFirst
)

// classifyCreateOutcome orders one RPC result against the deletion. newAudits
// is the number of audit events of the RPC's audited action that were written
// since the fixture was built; it is the commit evidence that does not depend
// on the RPC status. The error is non-nil for a status that no serial order
// explains.
func classifyCreateOutcome(rpc createRPC, rpcErr error, newAudits int) (createOutcome, error) {
	committed := rpc.auditedAction != ownsandv1.AuditAction_AUDIT_ACTION_UNSPECIFIED && newAudits > 0
	switch code := testenv.Code(rpcErr); {
	case rpcErr == nil:
		return createOutcomeCommittedFirst, nil
	case code == connect.CodeUnavailable && rpc.postCommitAgentStep:
		// An RPC with an audited action writes its audit event in the commit
		// transaction. Without it, unavailable can also come from a placement
		// that aborted before the commit, which is no evidence of a commit.
		if rpc.auditedAction != ownsandv1.AuditAction_AUDIT_ACTION_UNSPECIFIED && !committed {
			return 0, fmt.Errorf("%s returned unavailable without a new %v audit event, so the commit is unconfirmed: %w",
				rpc.name, rpc.auditedAction, rpcErr)
		}
		return createOutcomeCommittedFirst, nil
	case code == connect.CodeUnavailable:
		return 0, fmt.Errorf("%s returned unavailable but has no step after its commit: %w", rpc.name, rpcErr)
	case code == connect.CodeNotFound && committed:
		// The placement committed and the reload after the commit found the
		// row already deleted.
		return createOutcomeCommittedFirst, nil
	case code == connect.CodeNotFound:
		return createOutcomeDeletedFirst, nil
	default:
		return 0, fmt.Errorf("%s: %w", rpc.name, rpcErr)
	}
}

// countCreateAudits counts the audit events of the RPC's audited action of an
// organization, also after the deletion of the organization.
func countCreateAudits(t *testing.T, env *testenv.Env, rpc createRPC, orgID string) int {
	t.Helper()
	if rpc.auditedAction == ownsandv1.AuditAction_AUDIT_ACTION_UNSPECIFIED {
		return 0
	}
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	var n int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2",
		orgID, int16(rpc.auditedAction)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestClassifyCreateOutcome covers the controlled results that the serial
// order checks of the organization deletion tests used to accept or reject by
// status alone.
func TestClassifyCreateOutcome(t *testing.T) {
	t.Parallel()
	byName := map[string]createRPC{}
	for _, rpc := range createRPCs {
		byName[rpc.name] = rpc
	}
	unavailable := connect.NewError(connect.CodeUnavailable, errors.New("agent channel closed"))
	notFound := connect.NewError(connect.CodeNotFound, errors.New("gone"))
	internal := connect.NewError(connect.CodeInternal, errors.New("deadlock"))
	for _, tc := range []struct {
		name    string
		rpc     string
		err     error
		audits  int
		want    createOutcome
		wantErr bool
	}{
		{name: "sandbox success", rpc: "CreateSandbox", want: createOutcomeCommittedFirst},
		{name: "sandbox unavailable after commit", rpc: "CreateSandbox", err: unavailable, audits: 1, want: createOutcomeCommittedFirst},
		{name: "sandbox unavailable without audit", rpc: "CreateSandbox", err: unavailable, wantErr: true},
		{name: "sandbox not found after audited commit", rpc: "CreateSandbox", err: notFound, audits: 1, want: createOutcomeCommittedFirst},
		{name: "sandbox not found without audit", rpc: "CreateSandbox", err: notFound, want: createOutcomeDeletedFirst},
		{name: "sandbox internal", rpc: "CreateSandbox", err: internal, wantErr: true},
		{name: "snapshot unavailable after commit", rpc: "CreateSnapshot", err: unavailable, want: createOutcomeCommittedFirst},
		{name: "snapshot not found", rpc: "CreateSnapshot", err: notFound, want: createOutcomeDeletedFirst},
		{name: "template success", rpc: "CreateTemplate", want: createOutcomeCommittedFirst},
		{name: "template unavailable", rpc: "CreateTemplate", err: unavailable, wantErr: true},
		{name: "template not found", rpc: "CreateTemplate", err: notFound, want: createOutcomeDeletedFirst},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := classifyCreateOutcome(byName[tc.rpc], tc.err, tc.audits)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("classifyCreateOutcome = %v, %v; want %v, error %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

const placementDeviceLock = "SELECT 1 FROM devices WHERE organization_id = $1 AND state <> $2 ORDER BY device_id FOR UPDATE"

var createRPCs = []createRPC{
	{
		name: "CreateSandbox",
		childLock: func(f *createOrgLockFixture) (string, []any) {
			return "SELECT 1 FROM devices WHERE organization_id = $1 FOR UPDATE", []any{f.org.ID}
		},
		childWaitQuery: placementDeviceLock,
		call: func(ctx context.Context, f *createOrgLockFixture) error {
			_, err := f.org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(f.org.ID)))
			return err
		},
		postCommitAgentStep: true,
		auditedAction:       ownsandv1.AuditAction_AUDIT_ACTION_SANDBOX_CREATED,
	},
	{
		name: "CreateSnapshot",
		childLock: func(f *createOrgLockFixture) (string, []any) {
			return "SELECT 1 FROM sandboxes WHERE sandbox_id = $1 FOR UPDATE", []any{f.sandboxID}
		},
		// PostgreSQL can truncate the end of the sandbox lookup in pg_stat_activity.
		childWaitQuery: "SELECT s.sandbox_id::text, s.organization_id::text, s.device_id::text,%",
		call: func(ctx context.Context, f *createOrgLockFixture) error {
			_, err := f.org.OwnerClient.Snapshot.CreateSnapshot(ctx,
				connect.NewRequest(&ownsandv1.CreateSnapshotRequest{OrganizationId: f.org.ID, SandboxId: f.sandboxID}))
			return err
		},
		postCommitAgentStep: true,
	},
	{
		name: "CreateTemplate",
		childLock: func(f *createOrgLockFixture) (string, []any) {
			return "SELECT 1 FROM snapshots WHERE snapshot_id = $1 FOR UPDATE", []any{f.snapshotID}
		},
		childWaitQuery: "SELECT % FROM snapshots WHERE organization_id = $1 AND snapshot_id = $2 FOR UPDATE",
		call: func(ctx context.Context, f *createOrgLockFixture) error {
			_, err := f.org.OwnerClient.Snapshot.CreateTemplate(ctx,
				connect.NewRequest(&ownsandv1.CreateTemplateRequest{OrganizationId: f.org.ID, SnapshotId: f.snapshotID, Name: "tpl"}))
			return err
		},
	},
}

// createDeletionRaceMinPoolConns counts the create RPC and DeleteOrganization.
// The fixture lock holder and the observer use dedicated connections.
const createDeletionRaceMinPoolConns = 2

// placementRaceMinPoolConns counts the two creates that wait for a device row.
const placementRaceMinPoolConns = 2

// TestCreateRPCCommitsBeforeOrganizationDeletion holds the child row lock that
// the RPC takes first, so that the RPC stays in flight, starts
// DeleteOrganization and releases the child row. The deletion locks the
// organization row and then the child rows, and the RPC's insert needs a
// share of the organization row. If the RPC locked its child rows first,
// each transaction would wait for the other: a deadlock (40P01) that
// surfaces as an internal error. The RPC has to lock the organization row
// first and commit before the deletion, which then deletes the new row.
func TestCreateRPCCommitsBeforeOrganizationDeletion(t *testing.T) {
	t.Parallel()
	for _, rpc := range createRPCs {
		t.Run(rpc.name, func(t *testing.T) {
			env := testenv.New(t)
			// The create RPC and DeleteOrganization wait on the lock together.
			requireRacePoolCapacity(t, env.DB.Pool, createDeletionRaceMinPoolConns)
			f := newCreateOrgLockFixture(t, env)

			auditsBefore := countCreateAudits(t, env, rpc, f.org.ID)
			sql, args := rpc.childLock(f)
			holder := holdFixtureLock(t, env.DB.Pool, sql, args...)

			rpcDone, cancelRPC := startCancelableFixtureLockWorker(t, rpc.name, func(ctx context.Context) error {
				return rpc.call(ctx, f)
			})
			createPID := waitForBlockedFixtureQuery(t, env, rpc.childWaitQuery, holder.Conn().PgConn().PID())
			deleteDone, cancelDelete := startCancelableFixtureLockWorker(t, "DeleteOrganization", func(ctx context.Context) error {
				_, err := f.org.OwnerClient.Organization.DeleteOrganization(ctx,
					connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: f.org.ID}))
				return err
			})
			// The create RPC holds the organization lock while it waits.
			waitForBlockedFixtureQuery(t, env, organizationUpdateLock, createPID)
			finishFixtureLock(t, "roll back", holder.Rollback)

			rpcErr := awaitFixtureLockWorker(t, rpcDone, cancelRPC, rpc.name+" after the lock release")
			deleteErr := awaitFixtureLockWorker(t, deleteDone, cancelDelete, "DeleteOrganization after the lock release")
			requireNoDeadlock(t, rpc.name, rpcErr)
			requireNoDeadlock(t, "deletion", deleteErr)
			if deleteErr != nil {
				t.Fatalf("deletion: %v", deleteErr)
			}
			// The RPC committed first. It may report unavailable when it sends
			// a command after its commit and the deletion closed the agent
			// channel, or not_found when the deletion removed its row before
			// the reload after the commit; the audit event then proves the
			// commit. A not_found without that evidence is a deletion that
			// came first, which the RPC's lock order excludes.
			outcome, err := classifyCreateOutcome(rpc, rpcErr, countCreateAudits(t, env, rpc, f.org.ID)-auditsBefore)
			if err != nil {
				t.Fatal(err)
			}
			if outcome != createOutcomeCommittedFirst {
				t.Fatalf("%s: %v: the deletion came first although the RPC locked the organization first", rpc.name, rpcErr)
			}
			ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
			defer cancel()
			var remaining int
			if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM organizations WHERE organization_id = $1", f.org.ID).Scan(&remaining); err != nil {
				t.Fatal(err)
			}
			if remaining != 0 {
				t.Fatalf("organization rows after the deletion = %d, want 0", remaining)
			}
		})
	}
}

// TestCreateRPCAfterOrganizationDeletionCommits holds the organization row
// lock as a deletion does, lets the RPC wait for it, commits the deletion
// and expects not_found. The RPC has to wait on the organization row before
// any child row.
func TestCreateRPCAfterOrganizationDeletionCommits(t *testing.T) {
	t.Parallel()
	for _, rpc := range createRPCs {
		t.Run(rpc.name, func(t *testing.T) {
			env := testenv.New(t)
			ctx := context.Background()
			f := newCreateOrgLockFixture(t, env)

			// Delete the organization in a transaction that the test
			// commits later: the real handler cannot be paused midway.
			holder := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM organizations WHERE organization_id = $1 FOR UPDATE", f.org.ID)
			rpcDone, cancelRPC := startCancelableFixtureLockWorker(t, rpc.name, func(ctx context.Context) error {
				return rpc.call(ctx, f)
			})
			waitForLockWaiter(t, env, "FROM organizations WHERE organization_id", "FOR KEY SHARE")

			// Lock the child rows like the deletion, which would deadlock
			// with an RPC that already holds one of them.
			for _, stmt := range []string{
				"SELECT 1 FROM devices WHERE organization_id = $1 FOR UPDATE",
				"SELECT 1 FROM sandboxes WHERE organization_id = $1 FOR UPDATE",
				"SELECT 1 FROM snapshots WHERE organization_id = $1 FOR UPDATE",
			} {
				if _, err := holder.Exec(ctx, stmt, f.org.ID); err != nil {
					t.Fatalf("lock child rows (deadlock with the RPC?): %v", err)
				}
			}
			for _, table := range []string{"templates", "snapshots", "sandbox_create_keys", "sandboxes"} {
				if _, err := holder.Exec(ctx, fmt.Sprintf("DELETE FROM %s WHERE organization_id = $1", table), f.org.ID); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := holder.Exec(ctx, "DELETE FROM devices WHERE organization_id = $1", f.org.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := holder.Exec(ctx, "DELETE FROM organizations WHERE organization_id = $1", f.org.ID); err != nil {
				t.Fatal(err)
			}
			if err := holder.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := awaitFixtureLockWorker(t, rpcDone, cancelRPC, rpc.name+" after the deletion commit"); testenv.Code(err) != connect.CodeNotFound {
				t.Fatalf("%s after the deletion: %v", rpc.name, err)
			}
		})
	}
}

// TestCreateRPCWhenOrganizationDeletionCommitsBeforeBillingCheck lets the
// RPC authorize, holds its read of the billing status row and commits the
// organization deletion in that window. The deletion removes the status row
// with the organization, so the billing check finds neither: the RPC must
// report not_found as for an earlier deletion, not resource_exhausted with
// a missing billing account.
func TestCreateRPCWhenOrganizationDeletionCommitsBeforeBillingCheck(t *testing.T) {
	t.Parallel()
	for _, rpc := range createRPCs {
		t.Run(rpc.name, func(t *testing.T) {
			env := testenv.New(t)
			ctx := context.Background()
			f := newCreateOrgLockFixture(t, env)

			// The billing check is the first statement of the RPC that
			// reads organization_billing, and it runs after the membership
			// read of the authorization.
			holder := holdFixtureLock(t, env.DB.Pool, "LOCK TABLE organization_billing IN ACCESS EXCLUSIVE MODE")
			rpcDone, cancelRPC := startCancelableFixtureLockWorker(t, rpc.name, func(ctx context.Context) error {
				return rpc.call(ctx, f)
			})
			waitForLockWaiter(t, env, "FROM organization_billing", "WHERE organization_id")

			if _, err := holder.Exec(ctx, "DELETE FROM organizations WHERE organization_id = $1", f.org.ID); err != nil {
				t.Fatal(err)
			}
			if err := holder.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := awaitFixtureLockWorker(t, rpcDone, cancelRPC, rpc.name+" after the deletion commit"); testenv.Code(err) != connect.CodeNotFound {
				t.Fatalf("%s after the deletion committed before its billing check: %v, want not_found", rpc.name, err)
			}
		})
	}
}

// TestConcurrentCreateRPCAndOrganizationDeletion starts an RPC and the
// deletion together and expects a serial outcome without a deadlock: the RPC
// either commits first, or the deletion wins and the RPC gets not_found.
func TestConcurrentCreateRPCAndOrganizationDeletion(t *testing.T) {
	t.Parallel()
	for _, rpc := range createRPCs {
		t.Run(rpc.name, func(t *testing.T) {
			env := testenv.New(t)
			ctx := context.Background()
			var committedFirst, deletedFirst int
			for i := 0; i < 8; i++ {
				f := newCreateOrgLockFixture(t, env)
				auditsBefore := countCreateAudits(t, env, rpc, f.org.ID)
				start := make(chan struct{})
				rpcDone, cancelRPC := startCancelableFixtureLockWorker(t, rpc.name, func(ctx context.Context) error {
					<-start
					return rpc.call(ctx, f)
				})
				deleteDone, cancelDelete := startCancelableFixtureLockWorker(t, "DeleteOrganization", func(ctx context.Context) error {
					<-start
					// The growing delay moves the deletion across the
					// RPC's transaction, so both orders and the overlap occur.
					time.Sleep(time.Duration(i%8) * 300 * time.Microsecond)
					_, err := f.org.OwnerClient.Organization.DeleteOrganization(ctx,
						connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: f.org.ID}))
					return err
				})
				close(start)
				rpcErr := awaitFixtureLockWorker(t, rpcDone, cancelRPC, fmt.Sprintf("iteration %d: %s", i, rpc.name))
				deleteErr := awaitFixtureLockWorker(t, deleteDone, cancelDelete, fmt.Sprintf("iteration %d: DeleteOrganization", i))

				requireNoDeadlock(t, rpc.name, rpcErr)
				requireNoDeadlock(t, "deletion", deleteErr)
				if deleteErr != nil {
					t.Fatalf("iteration %d: deletion: %v", i, deleteErr)
				}
				outcome, err := classifyCreateOutcome(rpc, rpcErr, countCreateAudits(t, env, rpc, f.org.ID)-auditsBefore)
				if err != nil {
					t.Fatalf("iteration %d: %v", i, err)
				}
				switch outcome {
				case createOutcomeCommittedFirst:
					committedFirst++
				case createOutcomeDeletedFirst:
					deletedFirst++
				}
				var rows int
				if err := env.DB.Pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM sandboxes WHERE organization_id = $1) + (SELECT count(*) FROM snapshots WHERE organization_id = $1) + (SELECT count(*) FROM templates WHERE organization_id = $1)", f.org.ID).Scan(&rows); err != nil {
					t.Fatal(err)
				}
				if rows != 0 {
					t.Fatalf("iteration %d: %d rows remain for the deleted organization", i, rows)
				}
			}
			t.Logf("%s committed first: %d, deletion first: %d", rpc.name, committedFirst, deletedFirst)
		})
	}
}

// TestPlacementLocksDevicesInAscendingIDOrder checks that the locking query
// takes the lower device lock first, even when a heap scan sees it last.
func TestPlacementLocksDevicesInAscendingIDOrder(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	lower, higher := setupPlacementDevices(t, env, org, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	// Put the higher ID first in the heap and force the placement query to
	// scan the heap. An index scan could hide a missing ORDER BY.
	config := env.DB.Pool.Config().ConnConfig
	database := pgx.Identifier{config.Database}.Sanitize()
	for _, stmt := range []string{
		"CREATE INDEX placement_test_reverse_devices ON devices (device_id DESC)",
		"CLUSTER devices USING placement_test_reverse_devices",
		"ALTER DATABASE " + database + " SET enable_indexscan = off",
		"ALTER DATABASE " + database + " SET enable_bitmapscan = off",
	} {
		if _, err := env.DB.Pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	env.DB.Pool.Reset()

	observer, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = observer.Close(context.Background()) }()
	var first string
	if err := observer.QueryRow(ctx, "SELECT device_id::text FROM devices ORDER BY ctid LIMIT 1").Scan(&first); err != nil {
		t.Fatal(err)
	}
	if first != higher {
		t.Fatalf("first device in heap order = %s, want higher ID %s", first, higher)
	}

	holder := holdPlacementDevice(t, env, higher)
	req := createReq(org.ID)
	req.Placement = &ownsandv1.Placement{DeviceId: &lower}
	done := make(chan error, 1)
	go func() {
		_, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
		done <- err
	}()

	waitForLockWaiter(t, env, "SELECT 1 FROM devices WHERE organization_id", "FOR UPDATE")
	_, err = observer.Exec(ctx, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE NOWAIT", lower)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("lock lower device while placement waits for higher device: got %v, want SQLSTATE 55P03", err)
	}
	t.Log("placement holds the lower device lock while waiting for the higher device lock")

	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	err = <-done
	requireNoDeadlock(t, "explicit create", err)
	if err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentPlacementReservesCapacityAcrossDevices(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	requireRacePoolCapacity(t, env.DB.Pool, placementRaceMinPoolConns)
	org := env.NewOrg("alice")
	limits := &ownsandv1.DeviceLimits{VcpuCount: 2, MemoryMib: 1024, DiskGib: 10, VcpuOvercommitPercent: 100}
	lower, higher := setupPlacementDevices(t, env, org, limits)
	// The holder is a dedicated connection, so both requests can reach placement.
	holder := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", lower)
	automatic, explicit := createReq(org.ID), createReq(org.ID)
	explicit.Placement = &ownsandv1.Placement{DeviceId: &higher}
	type result struct {
		deviceID string
		err      error
	}
	start := func(name string, req *ownsandv1.CreateSandboxRequest) <-chan result {
		return startFixtureLockWorker(t, name, func(ctx context.Context) result {
			response, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
			if err != nil {
				return result{err: err}
			}
			return result{deviceID: response.Msg.GetSandbox().GetDeviceId()}
		})
	}
	automaticDone, explicitDone := start("automatic create", automatic), start("explicit create", explicit)
	const placementWaiters = `SELECT count(*) FROM pg_catalog.pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'
		AND query = $1`
	waitForFixtureLockCount(t, env, 2, "on device row locks", placementWaiters, placementDeviceLock)
	t.Log("observed both placement lock waits")
	finishFixtureLock(t, "roll back", holder.Rollback)

	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	for _, call := range []struct {
		name, deviceID string
		done           <-chan result
	}{
		{"automatic", lower, automaticDone},
		{"explicit", higher, explicitDone},
	} {
		r := <-call.done
		requireNoDeadlock(t, call.name, r.err)
		if r.err != nil || r.deviceID != call.deviceID {
			t.Fatalf("%s create: device = %s, err = %v, want device %s", call.name, r.deviceID, r.err, call.deviceID)
		}
		response, err := org.OwnerClient.Device.GetDevice(ctx,
			connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: call.deviceID}))
		if err != nil {
			t.Fatal(err)
		}
		allocation := response.Msg.GetDevice().GetAllocation()
		if allocation.GetVcpuCount() != limits.GetVcpuCount() || allocation.GetMemoryMib() != limits.GetMemoryMib() || allocation.GetDiskGib() != limits.GetDiskGib() {
			t.Fatalf("%s device allocation = %v, want 2 vCPU, 1024 MiB, 10 GiB", call.name, allocation)
		}
	}
	if _, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID))); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("create with both devices full: got %v, want unavailable", err)
	}
	t.Log("both creates completed with one full reservation per device; a third create returned unavailable")
}

func setupPlacementDevices(t *testing.T, env *testenv.Env, org *testenv.Org, limits *ownsandv1.DeviceLimits) (lower, higher string) {
	t.Helper()
	a, _ := setupAgent(t, env, org, limits)
	b, _ := setupAgent(t, env, org, limits)
	return min(a.ID, b.ID), max(a.ID, b.ID)
}

// holdPlacementDevice locks the device row on a dedicated connection, so the
// application pool still serves the placement request under test.
func holdPlacementDevice(t *testing.T, env *testenv.Env, deviceID string) pgx.Tx {
	t.Helper()
	return holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", deviceID)
}
