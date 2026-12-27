// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// skewedSignerEnv starts a control plane whose object store signs with a
// clock that reads skew later than the clock of the control plane, which is
// what a backward clock adjustment between signing and deletion looks like.
func skewedSignerEnv(t *testing.T) (*testenv.Env, *gateStore, *atomic.Int64) {
	t.Helper()
	gate := &gateStore{}
	skew := &atomic.Int64{}
	env := testenv.New(t, func(o *app.Options) {
		now := o.Now
		gate.Memory = objectstore.NewMemory(func() time.Time { return now().Add(time.Duration(skew.Load())) })
		o.Objects = gate
	})
	return env, gate, skew
}

func uploadExpiryRecords(t *testing.T, env *testenv.Env) int {
	t.Helper()
	var n int
	if err := env.DB.Pool.QueryRow(context.Background(), "SELECT count(*) FROM r2_upload_expiries").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestCleanupWaitsForUploadURLsOfASkewedSigner signs upload URLs with a
// clock ahead of the clock that records the clean-up job. Every path that
// records a job must keep it until the issued expiry, including through a
// failed final sweep, and then drop the expiry record with the job.
func TestCleanupWaitsForUploadURLsOfASkewedSigner(t *testing.T) {
	t.Parallel()
	const lifetime = 15 * time.Minute // the signed URL lifetime
	const ahead = 10 * time.Minute
	for _, tc := range []struct {
		name string
		// end stops the export and returns a prefix that must have a job.
		end func(t *testing.T, env *testenv.Env, org *testenv.Org, agent *testenv.FakeAgent, snapshotID string) string
	}{
		{"snapshot deletion", func(t *testing.T, _ *testenv.Env, org *testenv.Org, _ *testenv.FakeAgent, snapshotID string) string {
			if _, err := org.OwnerClient.Snapshot.DeleteSnapshot(context.Background(), connect.NewRequest(&ownsandv1.DeleteSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapshotID})); err != nil {
				t.Fatal(err)
			}
			return snapshotPrefixOf(org.ID, snapshotID)
		}},
		{"organization deletion", func(t *testing.T, _ *testenv.Env, org *testenv.Org, _ *testenv.FakeAgent, _ string) string {
			if _, err := org.OwnerClient.Organization.DeleteOrganization(context.Background(), connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID})); err != nil {
				t.Fatal(err)
			}
			return "organizations/" + org.ID + "/"
		}},
		{"failed export", func(t *testing.T, _ *testenv.Env, org *testenv.Org, agent *testenv.FakeAgent, snapshotID string) string {
			commandID := waitExportCommands(t, agent, 1)[0]
			agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: &ownsandv1.AgentCommandResult{
				CommandId: commandID, Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "upload failed"},
			}}})
			waitExportState(t, org.OwnerClient, org.ID, snapshotID, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)
			return attemptPrefixOf(org.ID, snapshotID, commandID)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env, gate, skew := skewedSignerEnv(t)
			org := env.NewOrg("alice")
			snapshotID, agent := exportingSnapshot(t, env, org)

			skew.Store(int64(ahead))
			requestUploadURLs(agent, snapshotID, "ahead")
			if e := waitGrant(agent, "ahead").GetError(); e != nil {
				t.Fatal(e)
			}
			// A later grant with an earlier expiry must not lower the record.
			skew.Store(0)
			requestUploadURLs(agent, snapshotID, "adjusted")
			if e := waitGrant(agent, "adjusted").GetError(); e != nil {
				t.Fatal(e)
			}
			expiry, ok := gate.latestExpiry()
			if !ok || !expiry.Equal(env.Clock.Now().Add(lifetime+ahead)) {
				t.Fatalf("latest expiry = %s, want %s", expiry, env.Clock.Now().Add(lifetime+ahead))
			}

			prefix := tc.end(t, env, org, agent, snapshotID)
			assertSweepCoversURLs(t, env, gate, prefix)

			env.App.Control.RunCleanupOnce(ctx) // first sweep
			env.Clock.Advance(lifetime + time.Second)
			env.App.Control.RunCleanupOnce(ctx) // past now+lifetime, before the issued expiry
			if _, ok := cleanupJobs(t, env)[prefix]; !ok {
				t.Fatal("the job was removed before the issued upload expiry")
			}
			if uploadExpiryRecords(t, env) == 0 {
				t.Fatal("the expiry record was removed before the final sweep")
			}

			env.Clock.Advance(expiry.Sub(env.Clock.Now()) + time.Second)
			gate.SetFail(errors.New("storage unavailable"))
			env.App.Control.RunCleanupOnce(ctx)
			if _, ok := cleanupJobs(t, env)[prefix]; !ok {
				t.Fatal("a failed final sweep removed the job")
			}
			if uploadExpiryRecords(t, env) == 0 {
				t.Fatal("a failed final sweep removed the expiry record")
			}

			gate.SetFail(nil)
			env.Clock.Advance(time.Hour) // past every retry backoff
			env.App.Control.RunCleanupOnce(ctx)
			if got := cleanupJobs(t, env); len(got) != 0 {
				t.Fatalf("jobs left after the final sweep: %v", got)
			}
			if n := uploadExpiryRecords(t, env); n != 0 {
				t.Fatalf("expiry records left after the final sweep: %d", n)
			}
			var sweeps int
			for _, p := range gate.DeletedPrefixes() {
				if p == prefix {
					sweeps++
				}
			}
			if sweeps != 2 {
				t.Fatalf("prefix %s swept %d times, want 2 (first and final): %v", prefix, sweeps, gate.DeletedPrefixes())
			}
		})
	}
}
