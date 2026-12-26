// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin/devinfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// devinClaimedEntry is a queue-entry lookup that names acceptor as the holder
// of sid. An empty outpost omits the field.
func devinClaimedEntry(sid, outpost, acceptor string) *string {
	if outpost != "" {
		outpost = fmt.Sprintf(`,"outpost_id":%q`, outpost)
	}
	body := fmt.Sprintf(`{"metadata":{"session_id":%q%s},"status":{"phase":"claimed","acceptor_id":%q,"session_status":"claimed"}}`,
		sid, outpost, acceptor)
	return &body
}

var devinUnconfirmedOutposts = []struct{ name, outpost string }{
	{"other outpost", "outpost_env-other"},
	{"missing outpost", ""},
}

// TestDevinAdmissionRecoveryChecksOutpost keeps a pending marker, and sends no
// release, while the lookup does not name the outpost of the marker.
func TestDevinAdmissionRecoveryChecksOutpost(t *testing.T) {
	t.Parallel()
	for _, tc := range devinUnconfirmedOutposts {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const sid = "ses-scope-recovery"
			fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
			timing := fastAgentTiming()
			timing.PollInterval = time.Hour
			w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
				layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL}})
			eventually(t, "the original Devin stream", func() bool { return fake.Streams() == 1 })
			fake.AddSession(sid, false)
			requestID := api.NewID()
			workerID := "sandrun-" + requestID
			vendorClaim, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
				fake.Server.URL+"/opbeta/outposts/devins/"+sid+"/claim", strings.NewReader(`{"acceptor_id":"`+workerID+`"}`))
			if err != nil {
				t.Fatal(err)
			}
			vendorClaim.Header.Set("Authorization", "Bearer "+devinAPIToken)
			resp, err := http.DefaultClient.Do(vendorClaim)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("vendor claim status = %d, want 200", resp.StatusCode)
			}
			if _, err := w.env.DB.Pool.Exec(t.Context(), `INSERT INTO pending_agent_claims
				(request_id, organization_id, agent_integration_id, vendor, vendor_request_id, phase, worker_id, scope)
				SELECT $1, organization_id, agent_integration_id, $2, $3, 2, $4, $5
				FROM runner_profiles WHERE runner_profile_id = $6`, requestID, int16(sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN),
				sid, workerID, fake.OutpostID, w.profileID); err != nil {
				t.Fatal(err)
			}
			fake.SetLookupBody(sid, devinClaimedEntry(sid, tc.outpost, workerID))
			w.env.Stop()

			var next layers.Layers
			replica := w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{
				OwnSand: w.fake, AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL},
			}, &next))
			eventuallyCtx(t, "recovery to refuse the lookup", func(ctx context.Context) (bool, error) {
				next.Agents.Poll(ctx)
				return strings.Contains(replica.Logs.String(), "does not confirm the outpost"), nil
			})
			if got := pendingAdmissions(t, replica, w.org.ID); got != 1 {
				t.Fatalf("pending markers = %d, want 1", got)
			}
			if got := fake.ReleaseAttempts(sid); got != 0 {
				t.Fatalf("release attempts = %d, want 0", got)
			}

			// The matching outpost confirms the claim, so recovery releases it.
			fake.SetLookupBody(sid, nil)
			if err := waitLegacyMarkerRemoved(observeBudget, next.Agents, replica, w.org.ID); err != nil {
				t.Fatal(err)
			}
			if got := fake.Releases(sid); got != 1 {
				t.Fatalf("releases = %d, want 1", got)
			}
		})
	}
}

// TestDevinReleaseRetryChecksOutpost sends no second release, after an
// unconfirmed one, while the lookup does not name the outpost of the claim.
func TestDevinReleaseRetryChecksOutpost(t *testing.T) {
	t.Parallel()
	for _, tc := range devinUnconfirmedOutposts {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const sid = "ses-scope-release"
			proxy := newAdmissionProxy(t, admissionDelayRollback)
			fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
			timing := fastAgentTiming()
			timing.PollInterval = time.Hour // Each step runs one poll explicitly.
			var kicks atomic.Int32
			w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
				layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL, ReleaseGrace: time.Minute}},
				proxy.option(t, &kicks))
			eventually(t, "the Devin stream", func() bool { return fake.Streams() == 1 })
			fake.AddSession(sid, true)
			eventually(t, "admission returns with an unresolved commit", func() bool {
				return strings.Contains(w.env.Logs.String(), "agent_admit_failed")
			})
			proxy.requireFaultConsumed(t)
			_, workerID := fake.State(sid)
			fake.FailReleases(true)
			proxy.finish()
			eventuallyCtx(t, "failed release after rollback", func(ctx context.Context) (bool, error) {
				w.l.Agents.Poll(ctx)
				return fake.ReleaseAttempts(sid) == 1, nil
			})

			fake.FailReleases(false)
			fake.SetLookupBody(sid, devinClaimedEntry(sid, tc.outpost, workerID))
			w.l.Agents.Poll(t.Context())
			w.l.Agents.Poll(t.Context())
			if got := fake.ReleaseAttempts(sid); got != 1 {
				t.Fatalf("release attempts with an unconfirmed outpost = %d, want 1", got)
			}
			if got := pendingAdmissions(t, w.env, w.org.ID); got != 1 {
				t.Fatalf("pending markers = %d, want 1", got)
			}

			fake.SetLookupBody(sid, nil)
			eventuallyCtx(t, "release with the matching outpost", func(ctx context.Context) (bool, error) {
				w.l.Agents.Poll(ctx)
				return fake.Releases(sid) == 1, nil
			})
		})
	}
}
