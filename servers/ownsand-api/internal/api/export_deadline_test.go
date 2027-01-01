// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestExportAttemptDeadlineOnLiveChannel(t *testing.T) {
	t.Parallel()
	env, gate := signingRaceEnv(t)
	org := env.NewOrg("alice")
	snapshotID, agent := exportingSnapshot(t, env, org)
	first, channel := exportColumns(t, env, snapshotID)
	prefix := attemptPrefixOf(org.ID, snapshotID, first)
	if got := env.App.Service.PendingCommands(); got != 1 {
		t.Fatalf("pending commands before expiry = %d, want the export command", got)
	}

	env.Clock.Advance(7*24*time.Hour - time.Second)
	env.App.Control.RunExportVerifyOnce(t.Context())
	if got := snapshotExportState(t, org.OwnerClient, org.ID, snapshotID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("export state before deadline = %s, want EXPORTING", got)
	}

	gate.arm()
	defer gate.open()
	requestUploadURLs(agent, snapshotID, "signing-at-deadline")
	gate.waitEntered(t)
	env.Clock.Advance(time.Second)
	env.App.Control.RunExportVerifyOnce(t.Context())
	if jobs := cleanupJobs(t, env); len(jobs) != 0 {
		t.Fatalf("cleanup jobs while the signer holds the snapshot row = %v", jobs)
	}
	env.Clock.Advance(time.Minute)
	gate.open()
	grant := waitGrant(agent, "signing-at-deadline")
	if grant.GetError() != nil || len(grant.GetPartUrls()) != 2 {
		t.Fatalf("grant for the in-flight request = %v", grant)
	}
	gate.PutObject(prefix+"1", []byte("part of the expired export"))

	// Give the expiry recorded by the signer precedence over the worker's
	// calculation of the final sweep, even after a backward wall clock step.
	env.Clock.StepWall(-time.Minute)
	env.App.Control.RunExportVerifyOnce(t.Context())
	env.App.Control.RunExportVerifyOnce(t.Context())
	if got := snapshotExportState(t, org.OwnerClient, org.ID, snapshotID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED {
		t.Fatalf("export state after deadline = %s, want EXPORT_FAILED", got)
	}
	waitExportFailureLog(t, env, snapshotID, first, "attempt_deadline_exceeded")
	if got := env.App.Service.PendingCommands(); got != 0 {
		t.Errorf("pending commands after committed expiry = %d, want 0", got)
	}
	jobs := cleanupJobs(t, env)
	if expiry, _ := gate.latestExpiry(); len(jobs) != 1 || jobs[prefix].Before(expiry) {
		t.Fatalf("cleanup jobs = %v, want one job for %s with final sweep at or after %s", jobs, prefix, expiry)
	}

	requestUploadURLs(agent, snapshotID, "expired-attempt")
	denied := waitGrant(agent, "expired-attempt")
	if denied.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION || len(denied.GetPartUrls()) != 0 {
		t.Fatalf("grant after expiry = %v, want FAILED_PRECONDITION without URLs", denied)
	}
	_, err := org.OwnerClient.Snapshot.ExportSnapshot(t.Context(), connect.NewRequest(&ownsandv1.ExportSnapshotRequest{
		OrganizationId: org.ID, SnapshotId: snapshotID,
	}))
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("retry on the expired attempt's live channel = %v, want unavailable", err)
	}
	if got := exportCommandIDs(agent); len(got) != 1 {
		t.Fatalf("the expired channel received a retry command: %v", got)
	}
	select {
	case <-agent.Closed():
	case <-time.After(channelPollTimeout):
		t.Fatal("retry did not close the expired attempt's channel")
	}
	reconnect(agent)
	if got := exportSnapshotRPC(t, org.OwnerClient, org.ID, snapshotID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("retry state = %s, want EXPORTING", got)
	}
	second := waitExportCommands(t, agent, 2)[1]
	if second == first {
		t.Fatal("retry reused the expired command ID")
	}
	requestUploadURLs(agent, snapshotID, "retry-attempt")
	retryGrant := waitGrant(agent, "retry-attempt")
	if retryGrant.GetError() != nil || len(retryGrant.GetPartUrls()) != 2 {
		t.Fatalf("grant on the replacement channel = %v", retryGrant)
	}
	retryPrefix := attemptPrefixOf(org.ID, snapshotID, second)
	for _, part := range retryGrant.GetPartUrls() {
		if !strings.Contains(part.GetUrl(), retryPrefix) {
			t.Fatalf("retry grant does not address its attempt prefix: %v", part)
		}
	}

	sendExportResult(agent, first, partsFor(grant))
	agent.Heartbeat(100)
	agent.WaitFor("heartbeat after the late result", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetHeartbeatAck().GetSequence() == 100
	})
	var stale bool
	for line := range strings.SplitSeq(env.Logs.String(), "\n") {
		if logRecordHasParts(line, []string{`"msg":"export_result_stale"`, `"command_id":"` + first + `"`, `"reason":"attempt_deadline_exceeded"`}) {
			stale = true
			break
		}
	}
	if !stale {
		t.Errorf("late result for timed-out export %s was not reported as stale", first)
	}
	if got := len(manifestHashes(t, env, snapshotID)); got != 0 {
		t.Fatalf("late result stored %d parts", got)
	}
	if got := env.App.Service.PendingCommands(); got != 1 {
		t.Fatalf("pending commands after the late result = %d, want the retry command", got)
	}
	retryParts := partsFor(retryGrant)
	gate.PutSized(retryPrefix+"1", retryParts[0].GetSizeBytes())
	gate.PutSized(retryPrefix+"2", retryParts[1].GetSizeBytes())
	sendExportResult(agent, second, retryParts)
	waitExportState(t, org.OwnerClient, org.ID, snapshotID, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED)
	if command, retryChannel := exportColumns(t, env, snapshotID); command != second || retryChannel == channel || retryChannel == "" {
		t.Fatalf("completed retry has command %q and channel %q, want %q on a replacement for %q", command, retryChannel, second, channel)
	}
	assertCleanupKeepsJobUntil(t, env, gate, prefix)
	env.App.Control.RunExportVerifyOnce(t.Context())
	var verified bool
	if err := env.DB.Pool.QueryRow(t.Context(), `SELECT export_verified FROM snapshots WHERE snapshot_id = $1`, snapshotID).Scan(&verified); err != nil || !verified {
		t.Fatalf("retry verified = %v, query error = %v", verified, err)
	}
}

func TestExportAttemptDeadlineStartsLegacyAttemptClockOnFirstSight(t *testing.T) {
	t.Parallel()
	const timeout = 2 * time.Minute
	env := testenv.New(t, func(o *app.Options) { o.Timing.ExportAttemptTimeout = timeout })
	org := env.NewOrg("alice")
	snapshotID, _ := exportingSnapshot(t, env, org)
	_, channel := exportColumns(t, env, snapshotID)
	startedAt := func() *time.Time {
		t.Helper()
		var started *time.Time
		if err := env.DB.Pool.QueryRow(t.Context(), `SELECT export_started_at FROM snapshots WHERE snapshot_id = $1`, snapshotID).Scan(&started); err != nil {
			t.Fatal(err)
		}
		return started
	}
	if started := startedAt(); started == nil || !started.Equal(env.Clock.Now()) {
		t.Fatalf("claim timestamp = %v, want %v", started, env.Clock.Now())
	}

	// An older writer replaces the claim without writing export_started_at.
	// The worker must not apply the first attempt's elapsed time to it.
	env.Clock.Advance(timeout)
	const legacyCommand = "018f0000-0000-7000-8000-000000000039"
	claimLegacyExport(t, env.DB, snapshotID, legacyCommand, channel)
	if started := startedAt(); started != nil {
		t.Fatalf("legacy claim inherited a timestamp: %v", started)
	}
	env.Clock.Advance(time.Hour)
	firstSight := env.Clock.Now()
	env.App.Control.RunExportVerifyOnce(t.Context())
	env.Clock.Advance(timeout - time.Second)
	env.App.Control.RunExportVerifyOnce(t.Context())
	if started := startedAt(); started == nil || !started.Equal(firstSight) {
		t.Fatalf("legacy claim timestamp = %v, want first sight at %v", started, firstSight)
	}
	if got := snapshotExportState(t, org.OwnerClient, org.ID, snapshotID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("legacy export state before its deadline = %s, want EXPORTING", got)
	}
	env.Clock.Advance(time.Second)
	env.App.Control.RunExportVerifyOnce(t.Context())
	if got := snapshotExportState(t, org.OwnerClient, org.ID, snapshotID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED {
		t.Fatalf("legacy export state at its deadline = %s, want EXPORT_FAILED", got)
	}
	prefix := attemptPrefixOf(org.ID, snapshotID, legacyCommand)
	if jobs := cleanupJobs(t, env); len(jobs) != 1 || jobs[prefix].IsZero() {
		t.Fatalf("cleanup jobs = %v, want one job for %s", jobs, prefix)
	}
}

func TestExportAttemptDeadlineRollsBackAfterDatabaseLeaseExpiry(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, func(o *app.Options) {
		o.Timing.ExportAttemptTimeout = time.Minute
		o.LeaseRenewTicks = make(chan time.Time)
	})
	org := env.NewOrg("alice")
	snapshotID, _ := exportingSnapshot(t, env, org)
	env.Clock.Advance(time.Minute)
	// The worker's local lease stays held, but the database lease expires
	// before its transaction acquires the shared lease row lock.
	if _, err := env.DB.Pool.Exec(t.Context(), `UPDATE instance_leases SET expire_time = clock_timestamp() WHERE lease_name = $1`, lease.Name); err != nil {
		t.Fatal(err)
	}
	env.App.Control.RunExportVerifyOnce(t.Context())
	if !env.App.Lease.Held() {
		t.Fatal("local lease ended before the database guard could be exercised")
	}
	if got := snapshotExportState(t, org.OwnerClient, org.ID, snapshotID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("export state after lease expiry = %s, want EXPORTING", got)
	}
	if jobs := cleanupJobs(t, env); len(jobs) != 0 {
		t.Fatalf("the rolled-back expiry queued cleanup: %v", jobs)
	}
	if logs := snapshotExportLogs(env, snapshotID, "export_failed"); len(logs) != 0 {
		t.Fatalf("the rolled-back expiry logged a terminal outcome: %v", logs)
	}
	if got := env.App.Service.PendingCommands(); got != 1 {
		t.Fatalf("pending commands after rolled-back expiry = %d, want the original command", got)
	}
}

func TestExportAttemptDeadlineKeepsCopyChannelWhileOriginalCanRetry(t *testing.T) {
	t.Parallel()
	f := newCopyExportFixtureWith(t, true)
	f.agentA.Close()
	holdExports(f.agentB)
	c := f.org.OwnerClient
	exportSnapshotRPC(t, c, f.org.ID, f.snapID)
	waitExportCommands(t, f.agentB, 1)
	f.run(7 * 24 * time.Hour)
	waitExportState(t, c, f.org.ID, f.snapID, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)

	// B still serves a separate export, which must survive A taking over.
	request := createReq(f.org.ID)
	request.Placement = &ownsandv1.Placement{DeviceId: &f.devB.ID}
	created, err := c.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(request))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, c, f.org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	otherSnapshot := plainSnapshot(t, f.org, sandboxID)
	exportSnapshotRPC(t, c, f.org.ID, otherSnapshot)
	waitExportCommands(t, f.agentB, 2)

	holdExports(f.agentA)
	reconnect(f.agentA)
	if got := exportSnapshotRPC(t, c, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("retry on original A = %s, want EXPORTING", got)
	}
	aCommand := waitExportCommands(t, f.agentA, 2)[1] // A also made the first export during setup.
	requestUploadURLs(f.agentB, f.snapID, "expired-copy-channel")
	requireDenied(t, waitGrant(f.agentB, "expired-copy-channel"))
	requestUploadURLs(f.agentB, otherSnapshot, "unrelated-export")
	if grant := waitGrant(f.agentB, "unrelated-export"); grant.GetError() != nil || len(grant.GetPartUrls()) != 2 {
		t.Fatalf("unrelated export on B lost its upload grants: %v", grant)
	}

	sendExportResult(f.agentA, aCommand, nil) // An invalid manifest ends A's attempt.
	waitExportState(t, c, f.org.ID, f.snapID, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)
	f.agentA.Close()
	if got := connect.CodeOf(exportErr(t, f)); got != connect.CodeUnavailable {
		t.Fatalf("retry when only the expired channel holds a copy = %s, want unavailable", got)
	}
	select {
	case <-f.agentB.Closed():
	case <-time.After(channelPollTimeout):
		t.Fatal("retry did not request a new channel from B")
	}
	if got := exportCommandIDs(f.agentB); len(got) != 2 {
		t.Fatalf("B's expired channel received another export command: %v", got)
	}
	reconnect(f.agentB)
	if got := exportSnapshotRPC(t, c, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("retry on B's new channel = %s, want EXPORTING", got)
	}
	waitExportCommands(t, f.agentB, 3)
}

func TestExportAttemptDeadlineRetriesReadbackAfterLostCommitReply(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		rollback bool
	}{
		{name: "committed"},
		{name: "rolled back", rollback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const timeout = time.Minute
			fault := newTransactionCommitFault(t, false, tc.rollback, func(query string) bool {
				return query == "UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1"
			})
			var readDropped atomic.Bool
			fault.dropBind = func(query string) bool {
				return fault.triggered.Load() && strings.HasPrefix(query, "SELECT EXISTS (SELECT 1 FROM snapshots WHERE snapshot_id = $1 AND organization_id = $2") &&
					strings.Contains(query, "snapshot_export_expired_channels") && readDropped.CompareAndSwap(false, true)
			}
			fault.release()
			env := testenv.New(t, func(o *app.Options) {
				o.Timing.ExportAttemptTimeout = timeout
				fault.install(t, o)
			})
			first := env.NewOrg("first")
			snapshotID, _ := exportingSnapshot(t, env, first)
			env.Clock.Advance(timeout / 2)
			second := env.NewOrg("second")
			otherID, otherAgent := exportingSnapshot(t, env, second)
			otherCommand := waitExportCommands(t, otherAgent, 1)[0]
			env.Clock.Advance(timeout / 2)

			env.App.Control.RunExportVerifyOnce(t.Context())
			if tc.rollback {
				fault.wantOutcome(t, "ROLLBACK")
			} else {
				fault.wantOutcome(t, "COMMIT")
			}
			if !readDropped.Load() {
				t.Fatal("the first readback did not encounter the connection failure")
			}
			if got := env.App.Service.PendingCommands(); got != 2 {
				t.Fatalf("first pass left %d pending commands, want 2 until readback succeeds", got)
			}
			// If PostgreSQL rolled back, the original command is still active.
			// Move before its deadline so the next pass only rechecks the outcome.
			env.Clock.StepWall(-time.Second)
			env.App.Control.RunExportVerifyOnce(t.Context())
			wantPending := 1
			wantState := ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED
			if tc.rollback {
				wantPending = 2
				wantState = ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING
			}
			if got := env.App.Service.PendingCommands(); got != wantPending {
				t.Errorf("second pass left %d pending commands, want %d", got, wantPending)
			}
			if got := snapshotExportState(t, first.OwnerClient, first.ID, snapshotID); got != wantState {
				t.Fatalf("first export state = %s, want %s", got, wantState)
			}
			if got := snapshotExportState(t, second.OwnerClient, second.ID, otherID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
				t.Fatalf("unrelated export state = %s, want EXPORTING", got)
			}
			// A result on the unrelated command must still find its record.
			sendExportResult(otherAgent, otherCommand, nil)
			waitExportState(t, second.OwnerClient, second.ID, otherID, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)
		})
	}
}
