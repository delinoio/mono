// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// TestWarmReclaimSkipsCanceledDemand: a capacity rejection reclaims a warm
// runner of another profile only while a request still needs the capacity.
// The dispatcher read its queue before the create call, so the request can
// end while the call is held. The warm runner then stays; an uncovered
// request that remains makes the reclamation continue.
func TestWarmReclaimSkipsCanceledDemand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// sessions is the number of sessions that queue while the first
		// create is held; the first one is canceled.
		sessions    int
		wantReclaim bool
	}{
		{name: "the only queued request is canceled", sessions: 1, wantReclaim: false},
		{name: "another uncovered request remains", sessions: 2, wantReclaim: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The held create must outlive the cancellation, so a create that
			// times out is not mistaken for a capacity rejection.
			timing := testenv.FastWorkTiming()
			timing.CreateTimeout = 15 * time.Second
			w := newWorkWorldWithTiming(t, devsession.Timing{}, &timing)
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 1 })
			w.createProfile(t, devProfileProto("warm", 1, sandrunv1.Priority_PRIORITY_LOW))
			demandID := w.createProfile(t, devProfileProto("demand", 0, sandrunv1.Priority_PRIORITY_HIGH))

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

			// Hold the first create of the demand profile. When it continues,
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

			member := w.env.User(w.org.Member)
			first := w.createSession(t, member, demandID)
			select {
			case <-started:
			case <-time.After(10 * time.Second):
				t.Fatal("the demand create did not start")
			}
			var others []*sandrunv1.DevSession
			for range tc.sessions - 1 {
				others = append(others, w.createSession(t, member, demandID))
			}
			if _, err := w.env.User(w.org.Owner).Work.CancelRequest(t.Context(), connect.NewRequest(&sandrunv1.CancelRequestRequest{
				OrganizationId: w.org.ID, RequestId: first.GetDevSessionId(),
			})); err != nil {
				t.Fatal(err)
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
				for _, s := range others {
					w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
				}
				return
			}
			// Wait until the dispatcher has handled the rejection: the held
			// create returned, so it is the second call or none at all. Then
			// assert that the warm runner is untouched for several passes.
			w.waitState(t, first.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_CANCELED)
			staysCtx(t, "the warm runner stays", func(ctx context.Context) (bool, error) {
				runners, err := listWarm(ctx)
				if err != nil || len(runners) != 1 {
					return false, err
				}
				n, err := reclaimedCount(ctx)
				return n == 0 && runners[0].GetRunnerId() == warm.GetRunnerId() &&
					runners[0].GetOwnsandSandboxId() == warm.GetOwnsandSandboxId() && w.fake.Active(w.osOrg) == 1, err
			})
		})
	}
}
