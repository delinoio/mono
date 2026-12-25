// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin/devinfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// TestWarmReclaimSkipsRequestThatPassedItsDeadlineDuringCreate: a Devin
// request reaches an OwnSand create call and passes its queue deadline while
// the call is held. The expiry loop then holds its source check, so the
// request stays QUEUED. When OwnSand rejects the call for capacity, the
// request is no demand and the warm runner of another profile stays. The
// control keeps the request before its deadline: the dispatcher reclaims the
// warm runner as before.
func TestWarmReclaimSkipsRequestThatPassedItsDeadlineDuringCreate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		overdue     bool
		wantReclaim bool
	}{
		{name: "request passed its deadline during the create", overdue: true, wantReclaim: false},
		{name: "request before its deadline", overdue: false, wantReclaim: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The held create must outlive the clock change, so a create that
			// times out is not mistaken for a capacity rejection.
			timing := testenv.FastWorkTiming()
			timing.CreateTimeout = 15 * time.Second
			fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
			w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
				layers.Options{Devin: devin.Options{BaseURL: fake.Server.URL, ReleaseGrace: time.Minute}, WorkTiming: &timing})
			eventually(t, "the Devin watch", func() bool { return fake.Streams() == 1 })
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 1 })
			// The test clock moves two hours, so the warm runner must not be
			// idle-expired by that.
			warmProfile := devProfileProto("warm", 1, sandrunv1.Priority_PRIORITY_LOW)
			warmProfile.IdleTtl, warmProfile.MaxTtl = durationpb.New(24*time.Hour), durationpb.New(48*time.Hour)
			w.createProfile(t, warmProfile)

			listWarm := func(ctx context.Context) ([]*sandrunv1.Runner, error) {
				return listRunners(ctx, w.env.User(w.org.Owner).Work, w.org.ID, sandrunv1.RunnerState_RUNNER_STATE_WARM)
			}
			var warm *sandrunv1.Runner
			eventuallyCtx(t, "a warm runner", func(ctx context.Context) (bool, error) {
				runners, err := listWarm(ctx)
				if err != nil || len(runners) != 1 || runners[0].GetOwnsandSandboxId() == "" {
					return false, err
				}
				warm = runners[0]
				return true, nil
			})

			// Hold the first create of the Devin request. When it continues,
			// OwnSand has no capacity: the warm runner holds the only slot.
			started, releaseCreate := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(releaseCreate) })
			t.Cleanup(release)
			var calls atomic.Int32
			w.fake.SetCreateHook(func(ctx context.Context) error {
				if calls.Add(1) != 1 {
					return nil
				}
				close(started)
				select {
				case <-releaseCreate:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			const sid = "ses-overdue-reclaim"
			w.devin.AddSession(sid, true)
			id := w.requestBySource(t, sid).GetRequestId()
			select {
			case <-started:
			case <-time.After(10 * time.Second):
				t.Fatal("the create of the Devin request did not start")
			}

			var gate *devinfake.LookupGate
			if tc.overdue {
				// Hold the source check of the expiry loop, then pass the
				// profile's one-hour maximum queue wait. The request stays
				// QUEUED while the check is held.
				gate = w.devin.GateLookups(sid)
				w.env.Clock.Advance(2 * time.Hour)
				select {
				case <-gate.Entered():
				case <-time.After(10 * time.Second):
					t.Fatal("the expiry check of the overdue request did not reach the gate")
				}
				t.Cleanup(gate.Release)
			}
			release()

			reclaimedCount := func(ctx context.Context) (int, error) {
				resp, err := w.env.User(w.org.Owner).Work.ListRunners(ctx, connect.NewRequest(&sandrunv1.ListRunnersRequest{OrganizationId: w.org.ID, IncludeEnded: true}))
				if err != nil {
					return 0, err
				}
				n := 0
				for _, r := range resp.Msg.GetRunners() {
					if r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WARM_RECLAIMED {
						n++
					}
				}
				return n, nil
			}
			if tc.wantReclaim {
				eventuallyCtx(t, "the warm runner is reclaimed", func(ctx context.Context) (bool, error) {
					n, err := reclaimedCount(ctx)
					return n == 1, err
				})
				return
			}
			staysCtx(t, "the warm runner stays", func(ctx context.Context) (bool, error) {
				runners, err := listWarm(ctx)
				if err != nil || len(runners) != 1 {
					return false, err
				}
				n, err := reclaimedCount(ctx)
				return n == 0 && runners[0].GetRunnerId() == warm.GetRunnerId() &&
					runners[0].GetOwnsandSandboxId() == warm.GetOwnsandSandboxId() && w.fake.Active(w.osOrg) == 1, err
			})
			// The source check ends: the request expires under the usual rule
			// and the warm runner is still untouched.
			gate.Release()
			w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
			if n, err := reclaimedCount(t.Context()); err != nil || n != 0 {
				t.Fatalf("reclaimed warm runners after the expiry = %d (%v), want 0", n, err)
			}
		})
	}
}
