// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

func TestWarmNoDeviceCooldownAndRecovery(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeFailedPrecondition, errors.New("no eligible device"))
	})
	var calls atomic.Int32
	firstKeys := make(chan string, 2)
	w.fake.SetCreateRequestHook(func(_ context.Context, req *ownsandv1.CreateSandboxRequest) error {
		switch calls.Add(1) {
		case 1:
			firstKeys <- req.GetIdempotencyKey()
			return connect.NewError(connect.CodeUnavailable, errors.New("lost response"))
		case 2:
			firstKeys <- req.GetIdempotencyKey()
		}
		return nil
	})
	profileID := w.createProfile(t, devProfileProto("warm", 1, 0))
	failed := func() int {
		return profileRunnerCount(t, w, profileID, sandrunv1.RunnerState_RUNNER_STATE_FAILED)
	}
	// failedIs polls under the observation context, so a blocked connection
	// checkout or SQL read ends with the poll deadline.
	failedIs := func(ctx context.Context, want int) (bool, error) {
		n, err := profileRunnerCountCtx(ctx, w, profileID, sandrunv1.RunnerState_RUNNER_STATE_FAILED)
		return n == want, err
	}
	cooldown := testenv.FastWorkTiming().PassInterval
	for want := 1; want <= 3; want++ {
		eventuallyCtx(t, "one failed runner for the next warm reservation", func(ctx context.Context) (bool, error) {
			return failedIs(ctx, want)
		})
		if want == 1 {
			var storedKey string
			if err := w.env.DB.Pool.QueryRow(t.Context(),
				"SELECT idempotency_key::text FROM runners WHERE runner_profile_id = $1", profileID).Scan(&storedKey); err != nil {
				t.Fatal(err)
			}
			if len(firstKeys) != 2 {
				t.Fatalf("captured %d create keys, want the first call and its replay", len(firstKeys))
			}
			if first, replay := <-firstKeys, <-firstKeys; first != storedKey || replay != storedKey {
				t.Fatalf("initial and replay keys %q and %q, want stored key %q", first, replay, storedKey)
			}
		}
		retryAt := w.env.Clock.Now().Add(cooldown)
		assertWarmNoDeviceRetry(t, w, profileID, want, &retryAt)
		w.env.Clock.Advance(cooldown - time.Millisecond)
		w.l.Engine.Kick(w.org.ID)
		staysCtx(t, "no create during the cooldown", func(ctx context.Context) (bool, error) {
			if calls.Load() != int32(want+1) {
				return false, nil
			}
			return failedIs(ctx, want)
		})
		if want == 3 {
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })
		}
		w.env.Clock.Advance(time.Millisecond)
		w.l.Engine.Kick(w.org.ID)
		cooldown *= 2
	}
	eventuallyCtx(t, "the profile warms when a device becomes eligible", func(ctx context.Context) (bool, error) {
		n, err := profileRunnerCountCtx(ctx, w, profileID, sandrunv1.RunnerState_RUNNER_STATE_WARM)
		return n == 1, err
	})
	assertWarmNoDeviceRetry(t, w, profileID, 0, nil)
	if calls.Load() != 5 || failed() != 3 || strings.Contains(w.env.Logs.String(), "warm_runner_fill_stopped") {
		t.Fatalf("after recovery: %d create calls, %d failed runners, logs %s", calls.Load(), failed(), w.env.Logs.String())
	}
}

func TestWarmNoDeviceRejectionFromOldRevision(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *workWorld, string)
	}{
		{"profile", renameWarmProfile},
		{"link", func(t *testing.T, w *workWorld, _ string) {
			if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a')); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The held create must outlive the whole subtest. The default
			// create timeout is one second, and a create whose context expires
			// before the release is an uncertain create, not the rejection
			// this test is about: the old revision would then fail for the
			// wrong reason and the assertions below could pass or fail by
			// timing alone.
			timing := testenv.FastWorkTiming()
			timing.CreateTimeout = 15 * time.Second
			w := newWorkWorldWithTiming(t, devsession.Timing{}, &timing)
			profileID := w.createProfile(t, devProfileProto("warm", 0, 0))
			started, releaseCreate := make(chan struct{}), make(chan struct{})
			// release lets the held create return its rejection. It is
			// idempotent and registered as cleanup, so a test that exits early
			// never leaves the held create blocked.
			release := sync.OnceFunc(func() { close(releaseCreate) })
			t.Cleanup(release)
			// firstResult receives what the held first create call returned.
			firstResult := make(chan error, 1)
			var first atomic.Bool
			w.fake.SetCreateHook(func(ctx context.Context) error {
				if !first.CompareAndSwap(false, true) {
					return nil
				}
				close(started)
				var err error
				select {
				case <-releaseCreate:
					err = connect.NewWireError(connect.CodeFailedPrecondition, errors.New("old revision has no eligible device"))
				case <-ctx.Done():
					err = ctx.Err()
				}
				firstResult <- err
				return err
			})
			enableWarmProfiles(t, w, profileID)
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("warm create did not start")
			}
			tc.change(t, w, profileID)
			release()
			// The test only covers a late rejection of the old revision when
			// the original create call returned the wire FailedPrecondition.
			// A deadline or cancellation means the fixture failed.
			select {
			case err := <-firstResult:
				if connect.CodeOf(err) != connect.CodeFailedPrecondition {
					t.Fatalf("the original create call returned %v, want the FailedPrecondition wire error (a deadline or cancellation is a fixture failure)", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the original create call did not return after the release")
			}
			eventuallyCtx(t, "the new revision warms without advancing the clock", func(ctx context.Context) (bool, error) {
				n, err := profileRunnerCountCtx(ctx, w, profileID, sandrunv1.RunnerState_RUNNER_STATE_WARM)
				return n == 1, err
			})
			if got := profileRunnerCount(t, w, profileID, sandrunv1.RunnerState_RUNNER_STATE_FAILED); got != 1 {
				t.Fatalf("old revision failed runners = %d, want 1", got)
			}
			assertWarmNoDeviceRetry(t, w, profileID, 0, nil)
		})
	}
}

func TestNoDeviceRejectionForQueuedDemand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		kind   sandrunv1.WorkloadKind
		source work.Source
		pool   string
	}{
		{"binding", sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, work.SourceDevSession, ""},
		{"GitHub sponsor", sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, work.SourceGitHub, "123"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorkWorld(t, devsession.Timing{})
			if tc.kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB {
				// The GitHub adapter holds requests back without the App
				// (CheckDispatch), so the sponsor request needs a configured one.
				fake := ownsandfake.New()
				w = newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: fake, GitHub: githubAppOptions(t)})
			}
			spec := devProfileProto("demand", 0, 0)
			spec.WorkloadKind = tc.kind
			if tc.pool != "" {
				spec.WorkspacePath = ""
			}
			profileID := w.createProfile(t, spec)
			w.env.Stop()
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.CreateError = connect.NewWireError(connect.CodeFailedPrecondition, errors.New("no eligible device"))
			})
			ctx := t.Context()
			database := w.env.DB
			p, err := w.l.Profiles.Get(ctx, database.Pool, w.org.ID, profileID)
			if err != nil {
				t.Fatal(err)
			}
			id := api.NewID()
			if err := database.InTx(ctx, func(tx pgx.Tx) error {
				_, _, err := w.l.Engine.CreateRequest(ctx, tx, work.NewRequest{
					Profile: p, Source: tc.source, PoolKey: tc.pool, RequestID: id, OwnerUserID: w.org.Owner,
				})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			w.l.Engine.Pass(ctx, w.org.ID)
			req, err := w.l.Engine.GetRequest(ctx, database.Pool, w.org.ID, id)
			if err != nil {
				t.Fatal(err)
			}
			if req.State != sandrunv1.RequestState_REQUEST_STATE_FAILED ||
				req.EndReason != sandrunv1.RequestEndReason_REQUEST_END_REASON_NO_ELIGIBLE_DEVICE || req.StartAttempts != 0 {
				t.Fatalf("request after rejection: state %s, reason %s, start attempts %d", req.State, req.EndReason, req.StartAttempts)
			}
			if count := profileRunnerCount(t, w, profileID, sandrunv1.RunnerState_RUNNER_STATE_FAILED); count != 1 || w.fake.Calls("CreateSandbox") != 1 {
				t.Fatalf("queued demand: %d failed runners and %d create calls", count, w.fake.Calls("CreateSandbox"))
			}
			assertWarmNoDeviceRetry(t, w, profileID, 0, nil)
		})
	}
}

// createReply is the scripted answer of the fake OwnSand to one CreateSandbox call.
type createReply int

const (
	// replyRejection is a qualifying rejection (invalid argument): it counts
	// toward the streak and starts a warm cooldown.
	replyRejection createReply = iota
	// replyNoCapacity is a definitive no-capacity reply: it ends the streak
	// and leaves the cooldown unchanged.
	replyNoCapacity
	// replyCreated lets the call create the sandbox (also for every later call).
	replyCreated
)

// TestWarmCreateRejectionStreakResets covers the streak of consecutive
// qualifying CreateSandbox rejections: a definitive no-capacity reply ends
// the streak, while three rejections in a row still stop warm fill.
func TestWarmCreateRejectionStreakResets(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		replies      []createReply
		wantWarm     bool
		wantRejected int
	}{
		{"alternating_never_stops", []createReply{
			replyRejection, replyNoCapacity, replyRejection, replyNoCapacity,
			replyRejection, replyNoCapacity, replyRejection, replyCreated,
		}, true, 0},
		{"three_in_a_row_stops", []createReply{replyRejection, replyRejection, replyRejection, replyCreated}, false, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorkWorld(t, devsession.Timing{})
			var calls atomic.Int32
			w.fake.SetCreateHook(func(context.Context) error {
				n := int(calls.Add(1))
				if n > len(tc.replies) {
					return nil
				}
				switch tc.replies[n-1] {
				case replyRejection:
					return connect.NewWireError(connect.CodeInvalidArgument, errors.New("fixture rejects the profile"))
				case replyNoCapacity:
					return connect.NewWireError(connect.CodeUnavailable, errors.New("fixture has no capacity"))
				default:
					return nil
				}
			})
			profileID := w.createProfile(t, devProfileProto("warm", 1, 0))
			// Only a rejection starts a cooldown, so only a rejection needs the
			// clock to move: a no-capacity reply leaves the cooldown as it was,
			// and the dispatcher issues the next create call on its own. Move
			// the clock exactly once per rejection, after the runner failure
			// and its cooldown committed together (warm_failures counts them),
			// and never after the last scripted rejection. An extra Advance
			// that lands while the final runner is CREATING with its sandbox
			// stored moves that runner past the engine's one-minute start
			// timeout. The runner then fails, and the frozen clock never ends
			// its cooldown, so no warm runner would ever appear.
			rejections := 0
			for _, reply := range tc.replies {
				if reply != replyRejection {
					continue
				}
				rejections++
				eventuallyCtx(t, "the rejection is recorded", func(ctx context.Context) (bool, error) {
					failures, err := profileWarmFailuresCtx(ctx, w, profileID)
					return failures >= rejections, err
				})
				// Move past the cooldown (the cap is ten minutes).
				w.env.Clock.Advance(11 * time.Minute)
				w.l.Engine.Kick(w.org.ID)
			}
			if tc.wantWarm {
				eventuallyCtx(t, "warm fill continues to a warm runner", func(ctx context.Context) (bool, error) {
					n, err := profileRunnerCountCtx(ctx, w, profileID, sandrunv1.RunnerState_RUNNER_STATE_WARM)
					return n == 1, err
				})
			} else {
				staysCtx(t, "warm fill stops after three rejections", func(ctx context.Context) (bool, error) {
					if calls.Load() != 3 {
						return false, nil
					}
					n, err := profileRunnerCountCtx(ctx, w, profileID, sandrunv1.RunnerState_RUNNER_STATE_WARM)
					return n == 0, err
				})
			}
			var rejected int
			if err := w.env.DB.Pool.QueryRow(t.Context(),
				"SELECT warm_create_rejections FROM runner_profiles WHERE runner_profile_id = $1", profileID).Scan(&rejected); err != nil {
				t.Fatal(err)
			}
			if rejected != tc.wantRejected {
				t.Fatalf("warm_create_rejections = %d, want %d", rejected, tc.wantRejected)
			}
		})
	}
}

// TestWarmNoDevicePollBoundsBlockedRead checks that a SQL read that waits on a
// fixture-owned lock ends with the poll deadline and names the condition. The
// legacy polls passed context.Background() to the query, so a blocked read
// outlived the deadline.
func TestWarmNoDevicePollBoundsBlockedRead(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	profileID := w.createProfile(t, devProfileProto("warm", 0, 0))
	tx, err := w.env.DB.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if _, err := tx.Exec(t.Context(), "LOCK TABLE runners IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	const budget = 500 * time.Millisecond
	start := time.Now()
	err = waitObserved(budget, "a blocked runner count", func(ctx context.Context) (bool, error) {
		n, err := profileRunnerCountCtx(ctx, w, profileID, sandrunv1.RunnerState_RUNNER_STATE_WARM)
		return n == 0, err
	})
	if elapsed := time.Since(start); err == nil || elapsed > budget+2*time.Second ||
		!strings.Contains(err.Error(), "a blocked runner count") || !strings.Contains(err.Error(), "counting") {
		t.Fatalf("blocked read returned %v after %s, want a condition-specific failure within the %s budget", err, elapsed, budget)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := waitObserved(budget, "an unblocked runner count", func(ctx context.Context) (bool, error) {
		n, err := profileRunnerCountCtx(ctx, w, profileID, sandrunv1.RunnerState_RUNNER_STATE_WARM)
		return n == 0, err
	}); err != nil {
		t.Fatalf("timely read after the lock ended: %v", err)
	}
}

func assertWarmNoDeviceRetry(t *testing.T, w *workWorld, profileID string, wantFailures int, wantRetryAt *time.Time) {
	t.Helper()
	var failures, rejections int
	var retryAt *time.Time
	if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT warm_failures, warm_create_rejections, warm_retry_after
		FROM runner_profiles WHERE runner_profile_id = $1`, profileID).Scan(&failures, &rejections, &retryAt); err != nil {
		t.Fatal(err)
	}
	if failures != wantFailures || rejections != 0 || (wantRetryAt == nil && retryAt != nil) ||
		(wantRetryAt != nil && (retryAt == nil || !retryAt.Equal(*wantRetryAt))) {
		t.Fatalf("warm retry state: %d failures, %d permanent rejections, retry at %v; want %d failures, 0 permanent rejections, retry at %v",
			failures, rejections, retryAt, wantFailures, wantRetryAt)
	}
}
