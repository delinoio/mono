// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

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
	chunk := bytes.Repeat([]byte("a"), 400)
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
		Data:           bytes.Repeat([]byte("b"), 2048),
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
