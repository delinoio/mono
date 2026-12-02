// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// createDrainHeartbeatSequence is the heartbeat sequence that drains the agent
// queue before the create commands are counted.
const createDrainHeartbeatSequence uint64 = 1_252_001

// TestConcurrentCreateIdempotencyForLastSlot sends two identical create
// requests for the last slot of a device while a test transaction holds the
// device row lock. Both requests pass the first key lookup (nothing is
// committed yet) and wait on a lock, so the outcome does not depend on
// timing: the second must recover the sandbox of the first instead of
// failing with unavailable because the first took the slot.
func TestConcurrentCreateIdempotencyForLastSlot(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, &ownsandv1.DeviceLimits{VcpuCount: 2, MemoryMib: 1024, DiskGib: 10, VcpuOvercommitPercent: 100})
	c := org.OwnerClient

	// Hold the device row lock on a dedicated session so both creates can
	// check out a connection even when the application pool has only two.
	blocker := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM devices WHERE organization_id = $1 FOR UPDATE", org.ID)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	req := createReq(org.ID)
	type result struct {
		id  string
		err error
	}
	results := make(chan result, 2)
	for range cap(results) {
		go func() {
			resp, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
			r := result{err: err}
			if err == nil {
				r.id = resp.Msg.GetSandbox().GetSandboxId()
			}
			results <- r
		}()
	}
	// Count both creates before releasing placement. If the advisory lock
	// is absent, the observer must still recognize two placement waits.
	const createWaiters = `SELECT count(*) FROM pg_catalog.pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'
			AND (query LIKE 'SELECT pg_advisory_xact_lock(hashtextextended(%'
				OR query LIKE 'SELECT 1 FROM devices WHERE organization_id = $1 AND state <> $2 ORDER BY device_id FOR UPDATE%')`
	waitForFixtureLockCount(t, env, 2, "in sandbox create transactions", createWaiters)
	t.Log("observed both sandbox create lock waits")
	finishFixtureLock(t, "roll back", blocker.Rollback)

	var ids [2]string
	for i := range ids {
		select {
		case r := <-results:
			if r.err != nil {
				t.Fatalf("create: %v", r.err)
			}
			ids[i] = r.id
		case <-ctx.Done():
			t.Fatalf("wait for create results: %v", ctx.Err())
		}
	}
	if ids[0] == "" || ids[0] != ids[1] {
		t.Fatalf("sandbox ids = %v, want the same one twice", ids)
	}

	var sandboxes, audit int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM sandboxes WHERE organization_id = $1", org.ID).Scan(&sandboxes); err != nil {
		t.Fatal(err)
	}
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2",
		org.ID, int16(ownsandv1.AuditAction_AUDIT_ACTION_SANDBOX_CREATED)).Scan(&audit); err != nil {
		t.Fatal(err)
	}
	if sandboxes != 1 || audit != 1 {
		t.Fatalf("sandboxes = %d, SANDBOX_CREATED events = %d, want 1 and 1", sandboxes, audit)
	}
	agent.Eventually("create command", func() bool { return countCreateCommands(agent) >= 1 })
	// Both create RPCs have returned, so any duplicate command is already
	// queued on the outbound writer of the agent stream. A heartbeat with a
	// sequence no other message in this test uses is acknowledged on that same
	// writer, so its acknowledgement arrives after every earlier command. The
	// count below therefore needs no sleep and does not depend on how fast the
	// fake agent reads.
	syncAgentChannel(agent, createDrainHeartbeatSequence)
	if n := countCreateCommands(agent); n != 1 {
		t.Fatalf("create commands = %d, want 1", n)
	}

	// The same key with other valid parameters is already_exists once the
	// first request committed.
	changed := createReq(org.ID)
	changed.IdempotencyKey = req.IdempotencyKey
	changed.Labels = map[string]string{"purpose": "other"}
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(changed)); testenv.Code(err) != connect.CodeAlreadyExists {
		t.Fatalf("other parameters: %v", err)
	}
	// A distinct key finds no capacity.
	if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID))); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("new key: %v", err)
	}
	// A sequential retry still returns the stored sandbox while the device
	// is offline.
	agent.Close()
	testenv.Eventually(t, "device offline", func() bool { return env.App.Service.Hub.Get(agent.Device.ID) == nil })
	again, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
	if err != nil || again.Msg.GetSandbox().GetSandboxId() != ids[0] {
		t.Fatalf("retry with the device offline: %v %v", again, err)
	}
}

func countCreateCommands(agent *testenv.FakeAgent) int {
	n := 0
	for _, cmd := range agent.Commands() {
		if cmd.GetCreateSandbox() != nil {
			n++
		}
	}
	return n
}
