// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func incompressibleBytes(n int) []byte {
	out := make([]byte, n)
	var block [8]byte
	for i := 0; i < n; i += sha256.Size {
		binary.BigEndian.PutUint64(block[:], uint64(i/sha256.Size))
		sum := sha256.Sum256(block[:])
		copy(out[i:], sum[:])
	}
	return out
}

func withNewOrgQuotas(q api.NewOrgQuotas) testenv.Option {
	return func(o *app.Options) {
		copyQ := q
		o.NewOrgQuotas = &copyQ
	}
}

func assertQuotaExhausted(t *testing.T, label string, err error) {
	t.Helper()
	if testenv.Code(err) != connect.CodeResourceExhausted {
		t.Fatalf("%s: err = %v (code %v), want resource_exhausted", label, err, testenv.Code(err))
	}
	detail := errDetail(err)
	if detail == nil || detail.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED {
		t.Fatalf("%s: ErrorDetail = %v, want ERROR_CODE_RESOURCE_EXHAUSTED", label, detail)
	}
	if detail.GetBillingReason() != ownsandv1.BillingReason_BILLING_REASON_UNSPECIFIED {
		t.Fatalf("%s: BillingReason = %v, want UNSPECIFIED", label, detail.GetBillingReason())
	}
}

func createReadySnapshot(t *testing.T, org *testenv.Org, sandboxID string) string {
	t.Helper()
	ctx := context.Background()
	resp, err := org.OwnerClient.Snapshot.CreateSnapshot(ctx, connect.NewRequest(&ownsandv1.CreateSnapshotRequest{
		OrganizationId: org.ID,
		SandboxId:      sandboxID,
	}))
	if err != nil {
		t.Fatalf("create snapshot: %v", err)
	}
	snapID := resp.Msg.GetSnapshot().GetSnapshotId()
	testenv.Eventually(t, "snapshot ready", func() bool {
		got, err := org.OwnerClient.Snapshot.GetSnapshot(ctx, connect.NewRequest(&ownsandv1.GetSnapshotRequest{
			OrganizationId: org.ID,
			SnapshotId:     snapID,
		}))
		return err == nil && got.Msg.GetSnapshot().GetState() == ownsandv1.SnapshotState_SNAPSHOT_STATE_READY
	})
	return snapID
}

func TestNewOrgSnapshotExportCountQuota(t *testing.T) {
	t.Parallel()
	quotas := api.DefaultNewOrgQuotas()
	quotas.MaxExportedSnapshots = 2
	env := testenv.New(t, withNewOrgQuotas(quotas))
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	c := org.OwnerClient

	snap1 := createReadySnapshot(t, org, sandboxID)
	snap2 := createReadySnapshot(t, org, sandboxID)
	snap3 := createReadySnapshot(t, org, sandboxID)
	snap4 := createReadySnapshot(t, org, sandboxID)

	// Export up to the limit (2).
	if got := exportSnapshotRPC(t, c, org.ID, snap1); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("snap1 export state = %v, want EXPORTING", got)
	}
	waitExportState(t, c, org.ID, snap1, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED)

	if got := exportSnapshotRPC(t, c, org.ID, snap2); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("snap2 export state = %v, want EXPORTING", got)
	}
	waitExportState(t, c, org.ID, snap2, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED)

	// Idempotent retry of an already-EXPORTED snapshot still succeeds at the cap.
	if got := exportSnapshotRPC(t, c, org.ID, snap1); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED {
		t.Fatalf("idempotent snap1 retry = %v, want EXPORTED", got)
	}

	// Next export fails with resource_exhausted and logs export_quota_exceeded.
	_, err := c.Snapshot.ExportSnapshot(ctx, connect.NewRequest(&ownsandv1.ExportSnapshotRequest{
		OrganizationId: org.ID,
		SnapshotId:     snap3,
	}))
	assertQuotaExhausted(t, "third snapshot export", err)
	if !strings.Contains(env.Logs.String(), `"msg":"export_quota_exceeded"`) {
		t.Fatalf("missing export_quota_exceeded log:\n%s", env.Logs.String())
	}

	// Deleting one exported snapshot frees a slot.
	if _, err := c.Snapshot.DeleteSnapshot(ctx, connect.NewRequest(&ownsandv1.DeleteSnapshotRequest{
		OrganizationId: org.ID,
		SnapshotId:     snap2,
	})); err != nil {
		t.Fatalf("delete snap2: %v", err)
	}

	// Hold exports so snap3 stays EXPORTING; verify idempotent retry of a
	// healthy EXPORTING snapshot succeeds while another export is rejected.
	holdExports(agent)
	if got := exportSnapshotRPC(t, c, org.ID, snap3); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("snap3 export state = %v, want EXPORTING", got)
	}
	if got := exportSnapshotRPC(t, c, org.ID, snap3); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("idempotent EXPORTING snap3 retry = %v, want EXPORTING", got)
	}
	_, err = c.Snapshot.ExportSnapshot(ctx, connect.NewRequest(&ownsandv1.ExportSnapshotRequest{
		OrganizationId: org.ID,
		SnapshotId:     snap4,
	}))
	assertQuotaExhausted(t, "fourth snapshot export while snap3 exporting", err)

	// Advancing clock past 14 days lifts the new-org export count quota.
	answerExports(agent)
	env.Clock.Advance(quotas.Age)
	if got := exportSnapshotRPC(t, c, org.ID, snap4); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("snap4 export after 14d = %v, want EXPORTING", got)
	}
	waitExportState(t, c, org.ID, snap4, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED)
}

func TestNewOrgSnapshotExportByteQuota(t *testing.T) {
	t.Parallel()
	quotas := api.DefaultNewOrgQuotas()
	quotas.MaxExportedSnapshots = 10
	quotas.MaxExportBytes = 5 << 20 // 5 MiB
	env := testenv.New(t, withNewOrgQuotas(quotas))
	ctx := context.Background()
	org, _, sandboxID := runningSandbox(t, env)
	c := org.OwnerClient

	snap1 := createReadySnapshot(t, org, sandboxID)
	snap2 := createReadySnapshot(t, org, sandboxID)
	snap3 := createReadySnapshot(t, org, sandboxID)
	snapFallback := createReadySnapshot(t, org, sandboxID)

	setSize := func(snapID string, size int64) {
		t.Helper()
		if _, err := env.DB.Pool.Exec(ctx, "UPDATE snapshots SET size_bytes = $2 WHERE snapshot_id = $1", snapID, size); err != nil {
			t.Fatalf("set snapshot size_bytes: %v", err)
		}
	}
	setSize(snap1, 3<<20)    // 3 MiB
	setSize(snap2, 3<<20)    // 3 MiB (3+3 = 6 MiB > 5 MiB)
	setSize(snap3, 2<<20)    // 2 MiB (3+2 = 5 MiB <= 5 MiB)
	setSize(snapFallback, 0) // falls back to disk_gib << 30 (>> 5 MiB)

	if got := exportSnapshotRPC(t, c, org.ID, snap1); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("snap1 export = %v, want EXPORTING", got)
	}
	waitExportState(t, c, org.ID, snap1, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED)

	// snap2 would exceed 5 MiB total.
	_, err := c.Snapshot.ExportSnapshot(ctx, connect.NewRequest(&ownsandv1.ExportSnapshotRequest{
		OrganizationId: org.ID,
		SnapshotId:     snap2,
	}))
	assertQuotaExhausted(t, "snap2 exceeding byte cap", err)

	// A snapshot with size_bytes = 0 falls back to disk_gib << 30 and is rejected.
	_, err = c.Snapshot.ExportSnapshot(ctx, connect.NewRequest(&ownsandv1.ExportSnapshotRequest{
		OrganizationId: org.ID,
		SnapshotId:     snapFallback,
	}))
	assertQuotaExhausted(t, "disk_gib fallback exceeding byte cap", err)

	// snap3 fits exactly at 5 MiB (3 MiB + 2 MiB).
	if got := exportSnapshotRPC(t, c, org.ID, snap3); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("snap3 export = %v, want EXPORTING", got)
	}
	waitExportState(t, c, org.ID, snap3, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED)

	// Advancing clock past 14 days lifts the byte quota.
	env.Clock.Advance(quotas.Age)
	if got := exportSnapshotRPC(t, c, org.ID, snap2); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("snap2 export after 14d = %v, want EXPORTING", got)
	}
	waitExportState(t, c, org.ID, snap2, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED)
}

func TestNewOrgRelayEgressQuotaAuthorizeAdmissionAndDayReset(t *testing.T) {
	t.Parallel()
	// Anchor the clock cleanly near the start of a UTC day so advancing 10m
	// for sealing stays in the same UTC day.
	clock := testenv.NewClock()
	now := clock.Now().UTC()
	nextDayNoon := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, time.UTC).Add(24 * time.Hour)
	clock.Advance(nextDayNoon.Sub(now))

	quotas := api.DefaultNewOrgQuotas()
	quotas.DailyRelayEgressBytes = 1000
	env := testenv.NewWithClock(t, clock, withNewOrgQuotas(quotas))
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	key := env.Clients(org.APIKey)

	relayConn := agent.ConnectRelay(serveExec)
	relayConn.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

	// Obtain a grant while still under the quota so we can also verify stream
	// admission rejects once the quota is exhausted.
	preReq := newExec(org.ID, sandboxID)
	preGrant, err := authorizeExec(t, key, preReq)
	if err != nil {
		t.Fatalf("pre-quota AuthorizeRelay: %v", err)
	}

	// 1. Exhaust quota via unflushed in-memory Recorder.
	env.App.Metering.Add(org.ID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, env.Clock.Now(), 1000)

	_, err = authorizeExec(t, key, newExec(org.ID, sandboxID))
	assertQuotaExhausted(t, "AuthorizeRelay with in-memory recorder at cap", err)
	if !strings.Contains(env.Logs.String(), `"msg":"relay_egress_quota_exceeded"`) {
		t.Fatalf("missing relay_egress_quota_exceeded log:\n%s", env.Logs.String())
	}

	// Relay stream admission must also reject the pre-authorized grant.
	stream, err := env.ClientsWith(org.APIKey, grantHeader(preGrant.GetGrantId())).Relay.Exec(ctx, connect.NewRequest(preReq))
	if err == nil {
		_, err = collectExec(t, stream)
	}
	assertQuotaExhausted(t, "Relay.Exec admission at cap", err)

	// 2. Flush in-memory counters into usage_counters; quota must still reject.
	if err := env.App.Metering.Flush(ctx); err != nil {
		t.Fatalf("flush usage: %v", err)
	}
	if env.App.Metering.Pending() != 0 {
		t.Fatalf("pending counters after flush = %d, want 0", env.App.Metering.Pending())
	}
	_, err = authorizeExec(t, key, newExec(org.ID, sandboxID))
	assertQuotaExhausted(t, "AuthorizeRelay with usage_counters at cap", err)

	// 3. Seal usage_counters into usage_outbox (still the same UTC day); quota must still reject.
	env.Clock.Advance(10 * time.Minute)
	sealed, err := env.App.Metering.Seal(ctx)
	if err != nil {
		t.Fatalf("seal usage: %v", err)
	}
	if sealed == 0 {
		t.Fatal("expected sealed usage_outbox rows, got 0")
	}
	_, err = authorizeExec(t, key, newExec(org.ID, sandboxID))
	assertQuotaExhausted(t, "AuthorizeRelay with usage_outbox at cap", err)

	// 4. Advance clock to the next UTC day; daily quota resets and AuthorizeRelay succeeds.
	cur := env.Clock.Now().UTC()
	nextUTCDay := time.Date(cur.Year(), cur.Month(), cur.Day(), 0, 0, 0, 0, time.UTC).Add(24*time.Hour + time.Minute)
	env.Clock.Advance(nextUTCDay.Sub(cur))

	if _, err := authorizeExec(t, key, newExec(org.ID, sandboxID)); err != nil {
		t.Fatalf("AuthorizeRelay on next UTC day: %v", err)
	}
}

func TestNewOrgRelayEgressQuotaMidStreamAndWriteFile(t *testing.T) {
	t.Parallel()
	quotas := api.DefaultNewOrgQuotas()
	quotas.DailyRelayEgressBytes = 1024
	env := testenv.New(t, withNewOrgQuotas(quotas))
	ctx := context.Background()

	// Part A: server-streaming Exec cuts off mid-stream when exceeding allowance.
	org1, agent1, sandbox1 := runningSandbox(t, env)
	key1 := env.Clients(org1.APIKey)
	// Use incompressible bytes so gzip response compression does not shrink
	// three 400-byte chunks below the 1024-byte wire egress cap.
	chunk := incompressibleBytes(400)
	relay1 := agent1.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		req := f.GetExecRequest()
		if req == nil {
			return
		}
		s.Send(&ownsandv1.RequestAccepted{})
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Started{Started: &ownsandv1.ExecStarted{ExecId: req.GetExecId()}}})
		// Three 400-byte chunks exceed the 1024-byte allowance mid-stream.
		for i := range 3 {
			s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{
				Offset: int64(i * len(chunk)),
				Data:   chunk,
			}}})
		}
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}}})
	})
	relay1.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

	execReq := newExec(org1.ID, sandbox1)
	execGrant, err := authorizeExec(t, key1, execReq)
	if err != nil {
		t.Fatalf("authorize exec: %v", err)
	}
	stream, err := env.ClientsWith(org1.APIKey, grantHeader(execGrant.GetGrantId())).Relay.Exec(ctx, connect.NewRequest(execReq))
	if err != nil {
		t.Fatalf("open exec stream: %v", err)
	}
	events, err := collectExec(t, stream)
	assertQuotaExhausted(t, "mid-stream Exec cutoff", err)
	stdoutChunks := 0
	for _, ev := range events {
		if ev.GetStdout() != nil {
			stdoutChunks++
		}
	}
	if stdoutChunks == 0 || stdoutChunks >= 3 {
		t.Fatalf("delivered stdout chunks = %d, want between 1 and 2 before mid-stream cutoff", stdoutChunks)
	}

	// Part B: WriteFile exceeding allowance is rejected before forwarding to agent.
	org2, agent2, sandbox2 := runningSandbox(t, env)
	key2 := env.Clients(org2.APIKey)
	var agentWrites atomic.Int32
	relay2 := agent2.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		if wr := f.GetFileWriteChunk(); wr != nil {
			agentWrites.Add(1)
			s.Send(&ownsandv1.WriteFileResponse{WriteId: wr.GetWriteId(), Offset: wr.GetOffset(), Length: int64(len(wr.GetData()))})
		}
	})
	relay2.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

	writeID, _ := uuidv7.NewString()
	salt, _ := relaybinding.NewSalt()
	bigWrite := &ownsandv1.WriteFileRequest{
		OrganizationId: org2.ID,
		SandboxId:      sandbox2,
		WriteId:        writeID,
		Path:           "/tmp/big.bin",
		Data:           incompressibleBytes(2048),
		BindingSalt:    salt,
	}
	writeGrant := authorize(t, key2, org2.ID, sandbox2, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, writeID, relaybinding.WriteFileDigest(bigWrite))
	_, err = env.ClientsWith(org2.APIKey, grantHeader(writeGrant)).Relay.WriteFile(ctx, connect.NewRequest(bigWrite))
	assertQuotaExhausted(t, "oversized WriteFile", err)
	if got := agentWrites.Load(); got != 0 {
		t.Fatalf("agent received %d WriteFile frames for over-quota call, want 0", got)
	}

	// A small WriteFile within the allowance still succeeds.
	smallWriteID, _ := uuidv7.NewString()
	smallSalt, _ := relaybinding.NewSalt()
	smallWrite := &ownsandv1.WriteFileRequest{
		OrganizationId: org2.ID,
		SandboxId:      sandbox2,
		WriteId:        smallWriteID,
		Path:           "/tmp/small.bin",
		Data:           []byte("ok"),
		BindingSalt:    smallSalt,
	}
	smallGrant := authorize(t, key2, org2.ID, sandbox2, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, smallWriteID, relaybinding.WriteFileDigest(smallWrite))
	resp, err := env.ClientsWith(org2.APIKey, grantHeader(smallGrant)).Relay.WriteFile(ctx, connect.NewRequest(smallWrite))
	if err != nil {
		t.Fatalf("small WriteFile: %v", err)
	}
	if resp.Msg.GetLength() != 2 {
		t.Fatalf("small WriteFile length = %d, want 2", resp.Msg.GetLength())
	}
}

func TestEstablishedOrgExemptFromRelayEgressQuota(t *testing.T) {
	t.Parallel()
	quotas := api.DefaultNewOrgQuotas()
	quotas.DailyRelayEgressBytes = 512
	env := testenv.New(t, withNewOrgQuotas(quotas))
	ctx := context.Background()

	org := env.NewOrg("alice")
	// Age the organization to >= 14 days before connecting the agent.
	env.Clock.Advance(quotas.Age)

	_, agent := setupAgent(t, env, org, nil)
	created, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)

	// Record far more than DailyRelayEgressBytes today.
	env.App.Metering.Add(org.ID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, env.Clock.Now(), 100<<10)
	if err := env.App.Metering.Flush(ctx); err != nil {
		t.Fatalf("flush usage: %v", err)
	}

	largePayload := bytes.Repeat([]byte("x"), 2048)
	relayConn := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		switch {
		case f.GetExecRequest() != nil:
			s.Send(&ownsandv1.RequestAccepted{})
			s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Started{Started: &ownsandv1.ExecStarted{ExecId: f.GetExecRequest().GetExecId()}}})
			s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 0, Data: largePayload}}})
			s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}}})
		case f.GetFileWriteChunk() != nil:
			wr := f.GetFileWriteChunk()
			s.Send(&ownsandv1.WriteFileResponse{WriteId: wr.GetWriteId(), Offset: wr.GetOffset(), Length: int64(len(wr.GetData()))})
		}
	})
	relayConn.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

	key := env.Clients(org.APIKey)
	execReq := newExec(org.ID, sandboxID)
	execGrant, err := authorizeExec(t, key, execReq)
	if err != nil {
		t.Fatalf("established org AuthorizeRelay: %v", err)
	}
	stream, err := env.ClientsWith(org.APIKey, grantHeader(execGrant.GetGrantId())).Relay.Exec(ctx, connect.NewRequest(execReq))
	if err != nil {
		t.Fatalf("established org Exec: %v", err)
	}
	events, err := collectExec(t, stream)
	if err != nil {
		t.Fatalf("established org Exec stream: %v", err)
	}
	if len(events) == 0 || events[len(events)-1].GetExited() == nil {
		t.Fatalf("established org Exec did not exit cleanly: %v", events)
	}

	writeID, _ := uuidv7.NewString()
	salt, _ := relaybinding.NewSalt()
	writeReq := &ownsandv1.WriteFileRequest{
		OrganizationId: org.ID,
		SandboxId:      sandboxID,
		WriteId:        writeID,
		Path:           "/tmp/established.bin",
		Data:           largePayload,
		BindingSalt:    salt,
	}
	writeGrant := authorize(t, key, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, writeID, relaybinding.WriteFileDigest(writeReq))
	resp, err := env.ClientsWith(org.APIKey, grantHeader(writeGrant)).Relay.WriteFile(ctx, connect.NewRequest(writeReq))
	if err != nil {
		t.Fatalf("established org WriteFile: %v", err)
	}
	if resp.Msg.GetLength() != int64(len(largePayload)) {
		t.Fatalf("established org WriteFile length = %d, want %d", resp.Msg.GetLength(), len(largePayload))
	}
}

func TestNewOrgRelayEgressQuotaReconcilesReceiptBackedPendingBatch(t *testing.T) {
	t.Parallel()
	quotas := api.DefaultNewOrgQuotas()
	quotas.DailyRelayEgressBytes = 5000
	env := testenv.New(t, withNewOrgQuotas(quotas))
	ctx := context.Background()
	org, _, sandboxID := runningSandbox(t, env)
	key := env.Clients(org.APIKey)

	now := env.Clock.Now()
	dayStart := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)

	// Record 3000 bytes (60% of the 5000-byte cap) and force Flush to seal the
	// batch into rec.pending without acknowledging it by rejecting writes to
	// usage_counters temporarily.
	env.App.Metering.Add(org.ID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, now, 3000)
	for _, stmt := range []string{
		`CREATE FUNCTION fail_quota_usage_write() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected flush failure';
		END $$`,
		`CREATE TRIGGER fail_quota_usage_write_trigger
			BEFORE INSERT OR UPDATE ON usage_counters
			FOR EACH ROW EXECUTE FUNCTION fail_quota_usage_write()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("install flush failure trigger: %v", err)
		}
	}
	if err := env.App.Metering.Flush(ctx); err == nil {
		t.Fatal("expected Flush to fail under injected trigger")
	}
	for _, stmt := range []string{
		`DROP TRIGGER fail_quota_usage_write_trigger ON usage_counters`,
		`DROP FUNCTION fail_quota_usage_write()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("drop flush failure trigger: %v", err)
		}
	}

	snap := env.App.Metering.PendingSnapshotSince(org.ID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, dayStart)
	if len(snap.Pending) != 1 || snap.Pending[0].Quantity != 3000 {
		t.Fatalf("PendingSnapshotSince = %+v, want 1 pending batch of 3000", snap)
	}
	batchID := snap.Pending[0].BatchID

	// Recreate the lost-commit-response state: the batch's receipt and counter
	// row are both committed in Postgres while the unacknowledged batch stays
	// in Metering's pending slice.
	if _, err := env.DB.Pool.Exec(ctx,
		`INSERT INTO usage_flush_receipts (batch_id, create_time) VALUES ($1, $2)`,
		batchID, now); err != nil {
		t.Fatalf("insert receipt: %v", err)
	}
	if _, err := env.DB.Pool.Exec(ctx,
		`INSERT INTO usage_counters (organization_id, meter, window_start, quantity) VALUES ($1, $2, $3, $4)`,
		org.ID, int16(ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS), billing.WindowStart(now), int64(3000)); err != nil {
		t.Fatalf("insert counter: %v", err)
	}

	// Only 3000 of 5000 bytes have been used; AuthorizeRelay must NOT
	// double-count the receipt-backed pending batch to 6000.
	if _, err := authorizeExec(t, key, newExec(org.ID, sandboxID)); err != nil {
		t.Fatalf("AuthorizeRelay with receipt-backed pending batch (3000/5000): %v", err)
	}

	// Adding 2000 more live bytes brings the true total to 5000 and must
	// exhaust the quota even before the pending batch is retried.
	env.App.Metering.Add(org.ID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, now, 2000)
	_, err := authorizeExec(t, key, newExec(org.ID, sandboxID))
	assertQuotaExhausted(t, "AuthorizeRelay after live usage reaches cap with receipt-backed pending batch", err)

	// Retrying Flush reconciles the receipt-backed batch once and persists the
	// 2000 live bytes; total remains 5000 and quota stays exhausted.
	if err := env.App.Metering.Flush(ctx); err != nil {
		t.Fatalf("reconcile Flush: %v", err)
	}
	var persisted int64
	if err := env.DB.Pool.QueryRow(ctx,
		`SELECT COALESCE(SUM(quantity), 0) FROM usage_counters WHERE organization_id = $1 AND meter = $2`,
		org.ID, int16(ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS)).Scan(&persisted); err != nil {
		t.Fatalf("read persisted usage_counters: %v", err)
	}
	if persisted != 5000 {
		t.Fatalf("persisted relay egress = %d, want 5000", persisted)
	}
	_, err = authorizeExec(t, key, newExec(org.ID, sandboxID))
	assertQuotaExhausted(t, "AuthorizeRelay after reconciled Flush", err)
}

func TestNewOrgRelayEgressQuotaConcurrentFlushConsistency(t *testing.T) {
	t.Parallel()
	quotas := api.DefaultNewOrgQuotas()
	quotas.DailyRelayEgressBytes = 1000
	env := testenv.New(t, withNewOrgQuotas(quotas))
	ctx := context.Background()

	// Org A: 1000 bytes recorded (at cap) and flushed concurrently while
	// AuthorizeRelay checks run. A concurrent flush ack must never cause a
	// check to miss the batch and allow an over-quota call.
	orgAtCap, _, sbAtCap := runningSandbox(t, env)
	keyAtCap := env.Clients(orgAtCap.APIKey)

	// Org B: 600 bytes recorded (under cap) and flushed concurrently while
	// AuthorizeRelay checks run. A concurrent flush must never double-count
	// to 1200 and falsely reject an under-quota call.
	orgUnder, _, sbUnder := runningSandbox(t, env)
	keyUnder := env.Clients(orgUnder.APIKey)

	now := env.Clock.Now()
	const rounds = 20
	env.App.Metering.Add(orgAtCap.ID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, now, 1000)
	// Seed orgUnder with 550 bytes so any double-count during Flush reaches
	// 1100 >= 1000 and would falsely reject AuthorizeRelay.
	env.App.Metering.Add(orgUnder.ID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, now, 550)

	var wg sync.WaitGroup
	errCh := make(chan error, 1)
	reportErr := func(err error) {
		select {
		case errCh <- err:
		default:
		}
	}

	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range rounds {
			if i < 10 {
				// Keep orgUnder strictly below 1000 (550 + 10*20 = 750 bytes).
				env.App.Metering.Add(orgUnder.ID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, now, 20)
			}
			env.App.Metering.Add(orgAtCap.ID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, now, 1)
			if err := env.App.Metering.Flush(ctx); err != nil {
				reportErr(err)
				return
			}
		}
		close(stop)
	}()

	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			_, err := authorizeExec(t, keyAtCap, newExec(orgAtCap.ID, sbAtCap))
			if err == nil {
				reportErr(connect.NewError(connect.CodeInternal, errors.New("at-cap org was unexpectedly authorized during concurrent Flush")))
				return
			}
			detail := errDetail(err)
			if testenv.Code(err) != connect.CodeResourceExhausted || detail == nil || detail.GetRetryAfter() != nil {
				reportErr(err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := authorizeExec(t, keyUnder, newExec(orgUnder.ID, sbUnder)); err != nil {
				// Ignore rate limiter / grant limit (which set retry_after);
				// quota rejections never set retry_after.
				if detail := errDetail(err); detail != nil && detail.GetRetryAfter() != nil {
					time.Sleep(20 * time.Millisecond)
					continue
				}
				reportErr(err)
				return
			}
		}
	}()
	wg.Wait()
	select {
	case err := <-errCh:
		t.Fatalf("concurrent flush consistency failure: %v", err)
	default:
	}
}

func TestNewOrgRelayEgressQuotaSharedAcrossConcurrentStreams(t *testing.T) {
	t.Parallel()
	// Cap at 2000 bytes with 1200-byte incompressible stdout chunks: one chunk
	// plus both streams' control envelopes (Accepted, Started, Exited) and the
	// losing stream's resource_exhausted end-of-stream envelope (~1650 bytes
	// total) always fits regardless of write ordering, while two chunks
	// (~2500+ bytes) cannot both fit.
	quotas := api.DefaultNewOrgQuotas()
	quotas.DailyRelayEgressBytes = 2000
	env := testenv.New(t, withNewOrgQuotas(quotas))
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	key := env.Clients(org.APIKey)

	chunk := incompressibleBytes(1200)
	var acceptedCount atomic.Int32
	bothAccepted := make(chan struct{})
	var closeOnce sync.Once

	relayConn := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		req := f.GetExecRequest()
		if req == nil {
			return
		}
		s.Send(&ownsandv1.RequestAccepted{})
		if acceptedCount.Add(1) == 2 {
			closeOnce.Do(func() { close(bothAccepted) })
		}
		<-bothAccepted
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Started{Started: &ownsandv1.ExecStarted{ExecId: req.GetExecId()}}})
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 0, Data: chunk}}})
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}}})
	})
	relayConn.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

	// Pre-authorize two Exec grants while usage is still 0 so both streams are
	// admitted concurrently before either emits payload bytes.
	req1 := newExec(org.ID, sandboxID)
	grant1, err := authorizeExec(t, key, req1)
	if err != nil {
		t.Fatalf("authorize exec 1: %v", err)
	}
	req2 := newExec(org.ID, sandboxID)
	grant2, err := authorizeExec(t, key, req2)
	if err != nil {
		t.Fatalf("authorize exec 2: %v", err)
	}

	type result struct {
		stdoutChunks int
		err          error
	}
	results := make([]result, 2)
	var wg sync.WaitGroup
	runStream := func(idx int, req *ownsandv1.ExecRequest, grantID string) {
		defer wg.Done()
		stream, err := env.ClientsWith(org.APIKey, grantHeader(grantID)).Relay.Exec(ctx, connect.NewRequest(req))
		if err != nil {
			results[idx] = result{err: err}
			return
		}
		events, err := collectExec(t, stream)
		chunks := 0
		for _, ev := range events {
			if ev.GetStdout() != nil {
				chunks++
			}
		}
		results[idx] = result{stdoutChunks: chunks, err: err}
	}
	wg.Add(2)
	go runStream(0, req1, grant1.GetGrantId())
	go runStream(1, req2, grant2.GetGrantId())
	wg.Wait()

	totalChunks := results[0].stdoutChunks + results[1].stdoutChunks
	if totalChunks != 1 {
		t.Fatalf("total stdout chunks across 2 concurrent streams = %d (results=%+v), want 1 so combined egress stays within 2000-byte cap", totalChunks, results)
	}
	quotaErrs := 0
	for i, r := range results {
		if r.err != nil {
			assertQuotaExhausted(t, "concurrent stream quota cutoff", r.err)
			quotaErrs++
		} else if r.stdoutChunks != 1 {
			t.Fatalf("stream %d succeeded with %d stdout chunks, want 1", i, r.stdoutChunks)
		}
	}
	if quotaErrs != 1 {
		t.Fatalf("quota-exhausted streams = %d (results=%+v), want 1", quotaErrs, results)
	}
}

func TestNewOrgRelayEgressQuotaSharedAcrossConcurrentWriteFiles(t *testing.T) {
	t.Parallel()
	quotas := api.DefaultNewOrgQuotas()
	quotas.DailyRelayEgressBytes = 1000
	env := testenv.New(t, withNewOrgQuotas(quotas))
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	key := env.Clients(org.APIKey)

	var agentWrites atomic.Int32
	relayConn := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		if wr := f.GetFileWriteChunk(); wr != nil {
			agentWrites.Add(1)
			s.Send(&ownsandv1.WriteFileResponse{WriteId: wr.GetWriteId(), Offset: wr.GetOffset(), Length: int64(len(wr.GetData()))})
		}
	})
	relayConn.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

	// Pre-authorize four 600-byte WriteFile grants while usage is 0, then fire
	// them concurrently. Exactly one must fit in the 1000-byte shared budget.
	const n = 4
	reqs := make([]*ownsandv1.WriteFileRequest, n)
	grants := make([]string, n)
	for i := range n {
		writeID, _ := uuidv7.NewString()
		salt, _ := relaybinding.NewSalt()
		reqs[i] = &ownsandv1.WriteFileRequest{
			OrganizationId: org.ID,
			SandboxId:      sandboxID,
			WriteId:        writeID,
			Path:           "/tmp/shared.bin",
			Data:           incompressibleBytes(600),
			BindingSalt:    salt,
		}
		grants[i] = authorize(t, key, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, writeID, relaybinding.WriteFileDigest(reqs[i]))
	}

	start := make(chan struct{})
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, errs[idx] = env.ClientsWith(org.APIKey, grantHeader(grants[idx])).Relay.WriteFile(ctx, connect.NewRequest(reqs[idx]))
		}(i)
	}
	close(start)
	wg.Wait()

	succeeded := 0
	quotaErrs := 0
	for _, err := range errs {
		if err == nil {
			succeeded++
			continue
		}
		assertQuotaExhausted(t, "concurrent WriteFile quota rejection", err)
		quotaErrs++
	}
	if succeeded != 1 || quotaErrs != n-1 {
		t.Fatalf("concurrent WriteFile outcomes: succeeded=%d quotaErrs=%d errs=%v, want succeeded=1 quotaErrs=%d", succeeded, quotaErrs, errs, n-1)
	}
	if got := agentWrites.Load(); got != 1 {
		t.Fatalf("agent received %d WriteFile frames, want 1", got)
	}
}

func TestNewOrgRelayEgressQuotaEnforcesConnectJSONWireBytes(t *testing.T) {
	t.Parallel()
	quotas := api.DefaultNewOrgQuotas()
	quotas.DailyRelayEgressBytes = 1000
	env := testenv.New(t, withNewOrgQuotas(quotas))
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	key := env.Clients(org.APIKey)

	// 700 raw bytes has protobuf FrameCost ~715 (< 1000), but under
	// uncompressed Connect JSON base64 encoding expands it to 936 bytes plus
	// JSON fields and the 5-byte Connect envelope (~990+ bytes), which on top
	// of Accepted and Started envelopes exceeds the 1000-byte daily cap.
	payload := incompressibleBytes(700)
	relayConn := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		req := f.GetExecRequest()
		if req == nil {
			return
		}
		s.Send(&ownsandv1.RequestAccepted{})
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Started{Started: &ownsandv1.ExecStarted{ExecId: req.GetExecId()}}})
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 0, Data: payload}}})
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}}})
	})
	relayConn.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

	execReq := newExec(org.ID, sandboxID)
	execGrant, err := authorizeExec(t, key, execReq)
	if err != nil {
		t.Fatalf("authorize exec: %v", err)
	}
	jsonClient := ownsandv1connect.NewRelayServiceClient(
		env.Server.Client(),
		env.Server.URL,
		connect.WithProtoJSON(),
		connect.WithAcceptCompression("gzip", nil, nil),
	)
	req := connect.NewRequest(execReq)
	req.Header().Set("Authorization", "Bearer "+org.APIKey)
	req.Header().Set(api.RelayGrantHeader, execGrant.GetGrantId())

	stream, err := jsonClient.Exec(ctx, req)
	if err != nil {
		t.Fatalf("open Connect JSON Exec stream: %v", err)
	}
	events, err := collectExec(t, stream)
	assertQuotaExhausted(t, "Connect JSON base64 wire-byte cutoff", err)
	for _, ev := range events {
		if ev.GetStdout() != nil {
			t.Fatalf("stdout chunk was delivered despite JSON wire size exceeding 1000-byte daily cap (events=%d)", len(events))
		}
	}
}

func TestNewOrgRelayEgressQuotaCountsAcceptedAndKeepaliveWireBytes(t *testing.T) {
	t.Parallel()
	quotas := api.DefaultNewOrgQuotas()
	quotas.DailyRelayEgressBytes = 120
	relayTiming := api.DefaultRelayTiming()
	relayTiming.Keepalive = 20 * time.Millisecond
	env := testenv.New(t, withNewOrgQuotas(quotas), func(o *app.Options) {
		o.RelayTiming = &relayTiming
	})
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	key := env.Clients(org.APIKey)

	// Agent sends only RequestAccepted and no payload frames; keepalives alone
	// must consume metered wire bytes and terminate the stream at the cap.
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	relayConn := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		if f.GetExecRequest() != nil {
			s.Send(&ownsandv1.RequestAccepted{})
			<-done
		}
	})
	relayConn.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

	execReq := newExec(org.ID, sandboxID)
	execGrant, err := authorizeExec(t, key, execReq)
	if err != nil {
		t.Fatalf("authorize exec: %v", err)
	}
	jsonClient := ownsandv1connect.NewRelayServiceClient(
		env.Server.Client(),
		env.Server.URL,
		connect.WithProtoJSON(),
		connect.WithAcceptCompression("gzip", nil, nil),
	)
	req := connect.NewRequest(execReq)
	req.Header().Set("Authorization", "Bearer "+org.APIKey)
	req.Header().Set(api.RelayGrantHeader, execGrant.GetGrantId())

	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stream, err := jsonClient.Exec(callCtx, req)
	if err != nil {
		t.Fatalf("open Connect JSON Exec stream: %v", err)
	}
	events, err := collectExec(t, stream)
	assertQuotaExhausted(t, "keepalive and accepted wire-byte cutoff", err)
	if len(events) == 0 {
		t.Fatal("expected at least RequestAccepted before keepalives exhausted the 120-byte cap")
	}
}

func TestNewOrgRelayEgressQuotaEnforcesWriteFileAgentConnectJSONWireBytes(t *testing.T) {
	t.Parallel()
	quotas := api.DefaultNewOrgQuotas()
	quotas.DailyRelayEgressBytes = 1000
	env := testenv.New(t, withNewOrgQuotas(quotas))
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	key := env.Clients(org.APIKey)

	var agentWrites atomic.Int32
	relayConn := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		if wr := f.GetFileWriteChunk(); wr != nil {
			agentWrites.Add(1)
			s.Send(&ownsandv1.WriteFileResponse{WriteId: wr.GetWriteId(), Offset: wr.GetOffset(), Length: int64(len(wr.GetData()))})
		}
	}, connect.WithProtoJSON(), connect.WithAcceptCompression("gzip", nil, nil))
	relayConn.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

	// 650 raw bytes has protobuf FrameCost + 5 around ~770 bytes (< 1000), but
	// on an uncompressed Connect JSON agent connection the ConnectResponse
	// wrapper and base64 encoding exceed the 1000-byte daily cap.
	writeID, _ := uuidv7.NewString()
	salt, _ := relaybinding.NewSalt()
	overReq := &ownsandv1.WriteFileRequest{
		OrganizationId: org.ID,
		SandboxId:      sandboxID,
		WriteId:        writeID,
		Path:           "/tmp/json-over.bin",
		Data:           incompressibleBytes(650),
		BindingSalt:    salt,
	}
	overGrant := authorize(t, key, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, writeID, relaybinding.WriteFileDigest(overReq))
	_, err := env.ClientsWith(org.APIKey, grantHeader(overGrant)).Relay.WriteFile(ctx, connect.NewRequest(overReq))
	assertQuotaExhausted(t, "WriteFile over uncompressed Connect JSON agent connection", err)
	if got := agentWrites.Load(); got != 0 {
		t.Fatalf("agent received %d WriteFile frames for over-quota JSON wire message, want 0", got)
	}

	// A smaller WriteFile whose uncompressed Connect JSON ConnectResponse
	// envelope fits within 1000 bytes still succeeds and is metered accurately.
	fitID, _ := uuidv7.NewString()
	fitSalt, _ := relaybinding.NewSalt()
	fitReq := &ownsandv1.WriteFileRequest{
		OrganizationId: org.ID,
		SandboxId:      sandboxID,
		WriteId:        fitID,
		Path:           "/tmp/json-fit.bin",
		Data:           incompressibleBytes(300),
		BindingSalt:    fitSalt,
	}
	fitGrant := authorize(t, key, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, fitID, relaybinding.WriteFileDigest(fitReq))
	resp, err := env.ClientsWith(org.APIKey, grantHeader(fitGrant)).Relay.WriteFile(ctx, connect.NewRequest(fitReq))
	if err != nil {
		t.Fatalf("fitting WriteFile over uncompressed Connect JSON: %v", err)
	}
	if resp.Msg.GetLength() != 300 {
		t.Fatalf("fitting WriteFile length = %d, want 300", resp.Msg.GetLength())
	}
	if got := agentWrites.Load(); got != 1 {
		t.Fatalf("agent received %d WriteFile frames, want 1", got)
	}
	dayStart := time.Date(env.Clock.Now().UTC().Year(), env.Clock.Now().UTC().Month(), env.Clock.Now().UTC().Day(), 0, 0, 0, 0, time.UTC)
	used := env.App.Metering.PendingQuantitySince(org.ID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, dayStart)
	if used <= 300 || used > quotas.DailyRelayEgressBytes {
		t.Fatalf("metered relay egress after fitting JSON WriteFile = %d, want in (300, %d]", used, quotas.DailyRelayEgressBytes)
	}

	// A second 300-byte WriteFile now exceeds the remaining daily budget.
	secondID, _ := uuidv7.NewString()
	secondSalt, _ := relaybinding.NewSalt()
	secondReq := &ownsandv1.WriteFileRequest{
		OrganizationId: org.ID,
		SandboxId:      sandboxID,
		WriteId:        secondID,
		Path:           "/tmp/json-second.bin",
		Data:           incompressibleBytes(300),
		BindingSalt:    secondSalt,
	}
	secondGrant := authorize(t, key, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, secondID, relaybinding.WriteFileDigest(secondReq))
	_, err = env.ClientsWith(org.APIKey, grantHeader(secondGrant)).Relay.WriteFile(ctx, connect.NewRequest(secondReq))
	assertQuotaExhausted(t, "second WriteFile exceeding remaining Connect JSON budget", err)
	if got := agentWrites.Load(); got != 1 {
		t.Fatalf("agent received %d WriteFile frames after rejected second write, want 1", got)
	}
}

func TestNewOrgRelayEgressQuotaEnforcesWriteFileConnectResponseWrapper(t *testing.T) {
	t.Parallel()
	// Compute the exact DataFrame FrameCost + 5-byte envelope prefix for a
	// fixed WriteFile request, then cap the org at that value so only the
	// outer ConnectResponse protobuf wrapper pushes the wire envelope over cap.
	writeID, _ := uuidv7.NewString()
	salt, _ := relaybinding.NewSalt()
	sampleOrgID, _ := uuidv7.NewString()
	sampleSandboxID, _ := uuidv7.NewString()
	sampleReq := &ownsandv1.WriteFileRequest{
		OrganizationId: sampleOrgID,
		SandboxId:      sampleSandboxID,
		WriteId:        writeID,
		Path:           "/tmp/wrapper-boundary.bin",
		Data:           incompressibleBytes(400),
		BindingSalt:    salt,
	}
	// Stream ID 1 encodes in 1 varint byte (same as the first opened stream).
	frameCostPlusEnvelope := datapath.FrameCost(datapath.MustNewFrame(1, sampleSandboxID, sampleReq)) + 5

	quotas := api.DefaultNewOrgQuotas()
	quotas.DailyRelayEgressBytes = frameCostPlusEnvelope
	env := testenv.New(t, withNewOrgQuotas(quotas))
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	key := env.Clients(org.APIKey)

	var agentWrites atomic.Int32
	relayConn := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		if wr := f.GetFileWriteChunk(); wr != nil {
			agentWrites.Add(1)
			s.Send(&ownsandv1.WriteFileResponse{WriteId: wr.GetWriteId(), Offset: wr.GetOffset(), Length: int64(len(wr.GetData()))})
		}
	}, connect.WithAcceptCompression("gzip", nil, nil))
	relayConn.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

	req := &ownsandv1.WriteFileRequest{
		OrganizationId: org.ID,
		SandboxId:      sandboxID,
		WriteId:        writeID,
		Path:           "/tmp/wrapper-boundary.bin",
		Data:           incompressibleBytes(400),
		BindingSalt:    salt,
	}
	grant := authorize(t, key, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, writeID, relaybinding.WriteFileDigest(req))
	_, err := env.ClientsWith(org.APIKey, grantHeader(grant)).Relay.WriteFile(ctx, connect.NewRequest(req))
	assertQuotaExhausted(t, "WriteFile exceeding cap due to outer ConnectResponse protobuf wrapper", err)
	if got := agentWrites.Load(); got != 0 {
		t.Fatalf("agent received %d WriteFile frames when ConnectResponse wrapper pushed wire size over cap, want 0", got)
	}
}
