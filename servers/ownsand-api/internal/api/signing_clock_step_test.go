// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// clockStep is how far the wall clock steps back between signing and
// deletion. It exceeds the lifetime of a signed URL (15 minutes), so a final
// sweep that the deletion clock alone decides would precede the expiry.
const clockStep = -30 * time.Minute

// TestSnapshotCleanupWaitsForIssuedExpiryAfterClockStep: DeleteSnapshot
// reads a clock that is earlier than the signer's. The job's final sweep
// still follows the latest issued upload expiry, and the worker keeps the job
// until then.
func TestSnapshotCleanupWaitsForIssuedExpiryAfterClockStep(t *testing.T) {
	t.Parallel()
	env, gate := signingRaceEnv(t)
	org := env.NewOrg("alice")
	snapID, agent := exportingSnapshot(t, env, org)
	prefix := "organizations/" + org.ID + "/snapshots/" + snapID + "/"

	requestUploadURLs(agent, snapID, "sign-before-step")
	if grant := waitGrant(agent, "sign-before-step"); grant.GetError() != nil || len(grant.GetPartUrls()) != 2 {
		t.Fatalf("grant = %v", grant)
	}
	latest, _ := gate.latestExpiry()
	env.Clock.StepWall(clockStep)
	if _, err := org.OwnerClient.Snapshot.DeleteSnapshot(context.Background(), connect.NewRequest(&ownsandv1.DeleteSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID})); err != nil {
		t.Fatal(err)
	}
	if after := cleanupJobs(t, env)[prefix]; !after.Equal(latest) {
		t.Fatalf("final sweep %s, want the latest issued expiry %s (the deletion clock alone gives %s)", after, latest, env.Clock.Now().Add(15*time.Minute))
	}
	assertSweepCoversURLs(t, env, gate, prefix)
	assertCleanupKeepsJobUntil(t, env, gate, prefix)
}

// TestOrganizationCleanupWaitsForIssuedExpiryAfterClockStep is the same for
// DeleteOrganization.
func TestOrganizationCleanupWaitsForIssuedExpiryAfterClockStep(t *testing.T) {
	t.Parallel()
	env, gate := signingRaceEnv(t)
	org := env.NewOrg("alice")
	snapID, agent := exportingSnapshot(t, env, org)
	orgPrefix := "organizations/" + org.ID + "/"

	requestUploadURLs(agent, snapID, "sign-before-step")
	if grant := waitGrant(agent, "sign-before-step"); grant.GetError() != nil || len(grant.GetPartUrls()) != 2 {
		t.Fatalf("grant = %v", grant)
	}
	latest, _ := gate.latestExpiry()
	env.Clock.StepWall(clockStep)
	if _, err := org.OwnerClient.Organization.DeleteOrganization(context.Background(), connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID})); err != nil {
		t.Fatal(err)
	}
	if after := cleanupJobs(t, env)[orgPrefix]; after.Before(latest) {
		t.Fatalf("final sweep %s is before the latest issued expiry %s", after, latest)
	}
	assertSweepCoversURLs(t, env, gate, orgPrefix)
	assertCleanupKeepsJobUntil(t, env, gate, orgPrefix)
}

// TestUploadExpiryRecordIsPrunedAfterRetention: the record of an issued
// expiry stays while a deletion can still need it and goes after the
// retention.
func TestUploadExpiryRecordIsPrunedAfterRetention(t *testing.T) {
	t.Parallel()
	env, _ := signingRaceEnv(t)
	org := env.NewOrg("alice")
	snapID, agent := exportingSnapshot(t, env, org)
	requestUploadURLs(agent, snapID, "sign-once")
	waitGrant(agent, "sign-once")

	ctx := context.Background()
	rows := func() int {
		t.Helper()
		var n int
		if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM snapshot_upload_expiries WHERE snapshot_id = $1", snapID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := rows(); got != 1 {
		t.Fatalf("records after signing = %d, want 1", got)
	}
	env.Clock.Advance(23 * time.Hour)
	env.App.Control.RunCleanupOnce(ctx)
	if got := rows(); got != 1 {
		t.Fatalf("records before the retention ended = %d, want 1", got)
	}
	env.Clock.Advance(2 * time.Hour)
	env.App.Control.RunCleanupOnce(ctx)
	if got := rows(); got != 0 {
		t.Fatalf("records after the retention = %d, want 0", got)
	}
}
