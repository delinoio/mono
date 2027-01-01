// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// newSharedDirectoryQueueEnv starts a shared Accounts directory environment
// where admin and viewer have direct grants and SandCrew has a shared grant
// for viewer. It returns the organization and the delegated bearer token.
func newSharedDirectoryQueueEnv(t *testing.T) (*testenv.Env, string, string) {
	t.Helper()
	orgID := api.NewID()
	directory := &delegatedDirectory{
		admin:  productaccess.Grant{OrganizationID: orgID, MembershipID: api.NewID(), Name: "Studio", Created: time.Now(), Role: accounts.ProductRole_PRODUCT_ROLE_ADMIN},
		member: productaccess.Grant{OrganizationID: orgID, MembershipID: api.NewID(), Name: "Studio", Created: time.Now(), Role: accounts.ProductRole_PRODUCT_ROLE_MEMBER},
		direct: true,
	}
	opt, token, _ := delegationTokens(t)
	fake := ownsandfake.New()
	fake.AddOrg(orgID, ownsandKey('a'))
	env := testenv.New(t, testenv.WithLayerOptions(layers.Options{
		OwnSand: runnerVisibilityOwnSand{fake}, WatchQueueTiming: work.WatchQueueTiming{Poll: 50 * time.Millisecond},
	}, &layers.Layers{}), opt, func(options *app.Options) {
		options.Directory = runnerVisibilityDirectory{directory}
		options.SandCrewClientID = serviceID
	})
	return env, orgID, token
}

// warmRunnerQueueWatch creates a profile with one warm runner and opens a
// queue watch whose snapshot contains that runner.
func warmRunnerQueueWatch(t *testing.T, ctx context.Context, env *testenv.Env, orgID string) (string, string, *connect.ServerStreamForClient[sandrunv1.WatchQueueResponse], context.CancelFunc) {
	t.Helper()
	admin := env.User("admin")
	created, err := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{
		OrganizationId: orgID, Profile: devProfileProto("warm", 1, sandrunv1.Priority_PRIORITY_NORMAL),
	}))
	if err != nil {
		t.Fatal(err)
	}
	profileID := created.Msg.GetProfile().GetRunnerProfileId()
	var warmID string
	eventuallyCtx(t, "one warm runner", func(ctx context.Context) (bool, error) {
		runners, err := listRunners(ctx, admin.Work, orgID, sandrunv1.RunnerState_RUNNER_STATE_WARM)
		if err != nil || len(runners) != 1 {
			return false, err
		}
		warmID = runners[0].GetRunnerId()
		return true, nil
	})
	watchCtx, watchCancel := context.WithCancel(ctx)
	watch := startQueueWatchWith(t, watchCtx, admin.Work, testenv.Org{ID: orgID})
	runner := nextQueueWatchEvent(t, watch).GetRunner()
	if runner == nil || runner.GetRunnerId() != warmID || runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_WARM {
		watchCancel()
		watch.Close()
		t.Fatalf("watch snapshot runner = %v, want warm runner %s", runner, warmID)
	}
	if nextQueueWatchEvent(t, watch).GetSnapshotComplete() == nil {
		watchCancel()
		watch.Close()
		t.Fatalf("watch snapshot included another event: %v", watch.Msg())
	}
	return profileID, warmID, watch, watchCancel
}

// TestWatchQueueRemovesDelegatedWarmRunner: a warm runner sent in a queue
// watch leaves the direct view when a delegated session binds it. The watch
// sends the runner once more as DELETED with CLEAN_UP and no delegated
// request data, and sends no event for the delegated request.
func TestWatchQueueRemovesDelegatedWarmRunner(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	env, orgID, token := newSharedDirectoryQueueEnv(t)
	profileID, warmID, watch, watchCancel := warmRunnerQueueWatch(t, ctx, env, orgID)
	defer watchCancel()
	defer watch.Close()

	created, err := env.Bearer(token).DevSession.CreateDevSession(ctx, actingAs("viewer", &sandrunv1.CreateDevSessionRequest{
		OrganizationId: orgID, RunnerProfileId: profileID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	sessionID := created.Msg.GetDevSession().GetDevSessionId()

	deleted := 0
	removed := false
	var timer *time.Timer
	observe := func(msg *sandrunv1.WatchQueueResponse) {
		t.Helper()
		if req := msg.GetRequest(); req != nil {
			t.Fatalf("watch sent request %s: %v", req.GetRequestId(), req)
		}
		r := msg.GetRunner()
		if r == nil || r.GetRunnerId() != warmID {
			return
		}
		if r.GetRequestId() == sessionID {
			t.Fatalf("watch sent the bound warm runner with delegated request %s: %v", sessionID, r)
		}
		if r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETED || r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP {
			return
		}
		if r.GetRequestId() != "" {
			t.Fatalf("removed warm runner has request ID %q", r.GetRequestId())
		}
		deleted++
		if deleted == 1 {
			removed = true
			timer = time.AfterFunc(250*time.Millisecond, watchCancel)
		}
	}
	for !removed && watch.Receive() {
		observe(watch.Msg())
	}
	if !removed {
		t.Fatalf("watch did not remove bound warm runner %s: %v", warmID, watch.Err())
	}
	for watch.Receive() {
		observe(watch.Msg())
	}
	if timer != nil {
		timer.Stop()
	}
	if deleted != 1 {
		t.Fatalf("bound warm runner %s was sent as DELETED %d times, want once", warmID, deleted)
	}
}

// TestWatchQueueUpdatesDirectBoundWarmRunner: a warm runner bound by a direct
// session stays in the direct view. The watch sends a normal runner update
// with the request ID and no synthetic removal.
func TestWatchQueueUpdatesDirectBoundWarmRunner(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	env, orgID, _ := newSharedDirectoryQueueEnv(t)
	profileID, warmID, watch, watchCancel := warmRunnerQueueWatch(t, ctx, env, orgID)
	defer watchCancel()
	defer watch.Close()

	created, err := env.User("admin").DevSession.CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId: orgID, RunnerProfileId: profileID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	sessionID := created.Msg.GetDevSession().GetDevSessionId()

	updated := false
	removed := false
	var timer *time.Timer
	observe := func(msg *sandrunv1.WatchQueueResponse) {
		t.Helper()
		r := msg.GetRunner()
		if r == nil || r.GetRunnerId() != warmID {
			return
		}
		if r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED && r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP {
			removed = true
			return
		}
		if r.GetRequestId() == sessionID {
			if r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED {
				t.Fatalf("directly bound warm runner update has state DELETED: %v", r)
			}
			updated = true
			if timer == nil {
				timer = time.AfterFunc(250*time.Millisecond, watchCancel)
			}
		}
	}
	for !updated && watch.Receive() {
		observe(watch.Msg())
	}
	if !updated {
		t.Fatalf("watch did not update directly bound warm runner %s with request %s: %v", warmID, sessionID, watch.Err())
	}
	for watch.Receive() {
		observe(watch.Msg())
	}
	if timer != nil {
		timer.Stop()
	}
	if removed {
		t.Fatalf("directly bound warm runner %s was removed", warmID)
	}
}
