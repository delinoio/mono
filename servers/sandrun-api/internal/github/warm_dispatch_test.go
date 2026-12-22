// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

func TestWarmDispatchContinuesAfterRejection(t *testing.T) {
	t.Parallel()
	for _, pooled := range []bool{false, true} {
		t.Run(warmProfileKind(pooled), func(t *testing.T) {
			w, first, later := newWarmDispatchWorld(t, pooled)
			var attempts []string
			w.os.SetCreateRequestHook(func(_ context.Context, req *ownsandv1.CreateSandboxRequest) error {
				id := req.GetLabels()[ownsandclient.LabelRunnerProfileID]
				attempts = append(attempts, id)
				if id == first {
					return connect.NewWireError(connect.CodeUnavailable, errors.New("no device has free capacity for this profile"))
				}
				return nil
			})

			w.l.Engine.Pass(t.Context(), w.org.ID)
			if want := []string{first, later, later}; !slices.Equal(attempts, want) {
				t.Fatalf("first pass attempts = %v, want %v", attempts, want)
			}
			runners := w.runners(t)
			if len(runners) != 2 {
				t.Fatalf("first pass stored %d runners, want 2", len(runners))
			}
			for _, r := range runners {
				if r.GetRunnerProfileId() != later || r.GetOwnsandSandboxId() == "" {
					t.Fatalf("expected a sandbox for the later profile, got %v", r)
				}
			}

			attempts = nil
			w.l.Engine.Pass(t.Context(), w.org.ID)
			if want := []string{first}; !slices.Equal(attempts, want) {
				t.Fatalf("second pass attempts = %v, want %v", attempts, want)
			}
		})
	}
}

func TestWarmDispatchStopsAfterDeadlineOrCancellation(t *testing.T) {
	t.Parallel()
	const watchdogTimeout = 5 * time.Second
	scenarios := []struct {
		name          string
		wantCallErr   error
		wantParentErr error
	}{
		{name: "deadline", wantCallErr: context.DeadlineExceeded},
		{name: "cancellation", wantCallErr: context.Canceled, wantParentErr: context.Canceled},
	}
	for _, pooled := range []bool{false, true} {
		t.Run(warmProfileKind(pooled), func(t *testing.T) {
			for _, scenario := range scenarios {
				t.Run(scenario.name, func(t *testing.T) {
					w, first, _ := newWarmDispatchWorld(t, pooled)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					var attempts []*ownsandv1.CreateSandboxRequest
					var callErr, parentErr error
					var watchdogFired bool
					w.os.SetCreateRequestHook(func(callCtx context.Context, req *ownsandv1.CreateSandboxRequest) error {
						attempts = append(attempts, req)
						watchdog := time.NewTimer(watchdogTimeout)
						defer watchdog.Stop()
						if scenario.name == "cancellation" {
							cancel()
						}
						select {
						case <-callCtx.Done():
							callErr, parentErr = callCtx.Err(), ctx.Err()
							return callErr
						case <-watchdog.C:
							watchdogFired = true
							cancel()
							return ctx.Err()
						}
					})

					w.l.Engine.Pass(ctx, w.org.ID)
					if watchdogFired {
						t.Fatalf("CreateSandbox watchdog fired after %v while waiting for the RPC context to end", watchdogTimeout)
					}
					if len(attempts) != 1 || attempts[0].GetLabels()[ownsandclient.LabelRunnerProfileID] != first {
						t.Fatalf("expected one create attempt for the first profile, got %v", attempts)
					}
					if !errors.Is(callErr, scenario.wantCallErr) || !errors.Is(parentErr, scenario.wantParentErr) {
						t.Fatalf("CreateSandbox context error = %v, dispatcher parent error = %v, want %v and %v", callErr, parentErr, scenario.wantCallErr, scenario.wantParentErr)
					}
					runners := w.runners(t)
					if len(runners) != 1 || runners[0].GetState() != sandrunv1.RunnerState_RUNNER_STATE_CREATING || runners[0].GetOwnsandSandboxId() != "" {
						t.Fatalf("expected one uncertain CREATING runner, got %v", runners)
					}
					if scenario.name == "deadline" {
						checkWarmDriverRetry(t, w, attempts[0])
					}
				})
			}
		})
	}
}

func TestWarmDispatchWaitsForUncoveredQueue(t *testing.T) {
	t.Parallel()
	w, _, _ := newWarmDispatchWorld(t, true)
	queuedProfile := w.createProfile(t, ghProfile("queued", 0))
	w.send(t, "workflow_job", job("queued", 501, 9001, []string{"sandrun-queued"}, ""))
	var attempts []string
	w.os.SetCreateRequestHook(func(_ context.Context, req *ownsandv1.CreateSandboxRequest) error {
		attempts = append(attempts, req.GetLabels()[ownsandclient.LabelRunnerProfileID])
		return connect.NewWireError(connect.CodeUnavailable, errors.New("no device has free capacity"))
	})

	w.l.Engine.Pass(t.Context(), w.org.ID)
	if want := []string{queuedProfile}; !slices.Equal(attempts, want) {
		t.Fatalf("create attempts = %v, want only the queued job's profile %v", attempts, want)
	}
	if req := w.requestOfJob(t, 9001); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("request state = %v, want QUEUED", req.GetState())
	}
}

func newWarmDispatchWorld(t *testing.T, pooled bool) (*ghWorld, string, string) {
	t.Helper()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	first := ghProfile("first", 2)
	if pooled {
		w.link(t, 501, "acme")
		w.link(t, 502, "other")
	} else {
		first.WorkloadKind = sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION
		first.WorkspacePath = "/home/dev/work"
	}
	later := ghProfile("later", 2)
	later.WorkloadKind = sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION
	later.WorkspacePath = "/home/dev/work"
	// Profile IDs increase in creation order, which is also dispatch order.
	return w, w.createProfile(t, first), w.createProfile(t, later)
}

func warmProfileKind(pooled bool) string {
	if pooled {
		return "github_pool"
	}
	return "binding"
}

func checkWarmDriverRetry(t *testing.T, w *ghWorld, initial *ownsandv1.CreateSandboxRequest) {
	t.Helper()
	retry := make(chan *ownsandv1.CreateSandboxRequest, 1)
	w.os.SetCreateRequestHook(func(ctx context.Context, req *ownsandv1.CreateSandboxRequest) error {
		select {
		case retry <- req:
		case <-ctx.Done():
			return ctx.Err()
		}
		return nil
	})
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = w.l.Engine.RunReconciler(ctx)
	}()
	defer func() {
		stop()
		<-done
	}()
	eventually(t, "driver retries the uncertain create", func() bool { return len(retry) > 0 })
	if req := <-retry; !proto.Equal(req, initial) {
		t.Fatalf("driver retry = %v, want original request %v", req, initial)
	}
}

// TestWarmReclaimRechecksQueuedDemand: the dispatcher picks a warm runner to
// reclaim from a snapshot taken before its OwnSand calls. A job of the
// runner's own pool that queues during the pass makes the runner needed, so
// the reclaim leaves it. Without that demand the runner is reclaimed.
func TestWarmReclaimRechecksQueuedDemand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		lateDemand  bool
		wantReclaim bool
	}{
		{name: "demand queued during the pass", lateDemand: true},
		{name: "no new demand", wantReclaim: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			w.os.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 1 })
			w.link(t, 501, "acme")
			low := ghProfile("linux", 1)
			low.Priority = sandrunv1.Priority_PRIORITY_LOW
			lowID := w.createProfile(t, low)
			runSurplusTestDrivers(t, w)
			w.l.Engine.Pass(t.Context(), w.org.ID)
			var warm *sandrunv1.Runner
			eventually(t, "a warm runner", func() bool {
				idle := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
				if len(idle) != 1 {
					return false
				}
				warm = idle[0]
				return true
			})
			high := ghProfile("big", 0)
			high.Priority = sandrunv1.Priority_PRIORITY_HIGH
			highID := w.createProfile(t, high)
			w.send(t, "workflow_job", job("queued", 501, 1, []string{"sandrun-big"}, ""))

			var injected atomic.Bool
			w.os.SetCreateRequestHook(func(_ context.Context, req *ownsandv1.CreateSandboxRequest) error {
				// OwnSand has no capacity for the high priority request. The
				// job of the warm runner's own pool queues while this call
				// runs, after the dispatcher took its snapshot.
				if tc.lateDemand && req.GetLabels()[ownsandclient.LabelRunnerProfileID] == highID && injected.CompareAndSwap(false, true) {
					w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
				}
				return nil
			})
			w.l.Engine.Pass(t.Context(), w.org.ID)

			if tc.wantReclaim {
				eventually(t, "the warm runner reclaimed", func() bool {
					r := w.runner(t, warm.GetRunnerId())
					return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED &&
						r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WARM_RECLAIMED
				})
				return
			}
			if !injected.Load() {
				t.Fatalf("the hook did not queue the job of profile %s", lowID)
			}
			stays(t, "the warm runner that now covers queued demand", func() bool {
				return w.runner(t, warm.GetRunnerId()).GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
			})
			if _, ok := w.gh.RunnerByName("sandrun-" + warm.GetRunnerId()); !ok {
				t.Fatal("the registration of the kept runner was removed")
			}
		})
	}
}

// TestWarmReclaimIgnoresRemovedRegistrations: two warm runners of one pool
// are idle, and the registration of the newer one was removed after the
// dispatcher took its snapshot (an unlink commits the removal marker and can
// fail to retire the runner row). A job of the pool queues during the same
// pass. The removed registration cannot take that job, so the older runner,
// which the dispatcher tries first, is the only usable capacity and the
// reclaim leaves it, together with its registration. The runner with the
// removed registration is reclaimed instead.
func TestWarmReclaimIgnoresRemovedRegistrations(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.os.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 2 })
	w.link(t, 501, "acme")
	low := ghProfile("linux", 2)
	low.Priority = sandrunv1.Priority_PRIORITY_LOW
	w.createProfile(t, low)
	runSurplusTestDrivers(t, w)
	w.l.Engine.Pass(t.Context(), w.org.ID)
	var warm []*sandrunv1.Runner
	eventually(t, "two warm runners", func() bool {
		warm = w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
		return len(warm) == 2
	})
	// The dispatcher tries the oldest runner first and breaks ties by ID.
	slices.SortFunc(warm, func(a, b *sandrunv1.Runner) int {
		if c := a.GetCreatedAt().AsTime().Compare(b.GetCreatedAt().AsTime()); c != 0 {
			return c
		}
		return strings.Compare(a.GetRunnerId(), b.GetRunnerId())
	})
	usable, removed := warm[0], warm[1]

	high := ghProfile("big", 0)
	high.Priority = sandrunv1.Priority_PRIORITY_HIGH
	highID := w.createProfile(t, high)
	w.send(t, "workflow_job", job("queued", 501, 1, []string{"sandrun-big"}, ""))

	var injected atomic.Bool
	w.os.SetCreateRequestHook(func(_ context.Context, req *ownsandv1.CreateSandboxRequest) error {
		// OwnSand has no capacity for the high priority request. While this
		// call runs, the registration of the newer runner is removed and a
		// job of the warm runners' pool queues.
		if req.GetLabels()[ownsandclient.LabelRunnerProfileID] == highID && injected.CompareAndSwap(false, true) {
			tag, err := w.env.DB.Pool.Exec(context.WithoutCancel(t.Context()),
				"UPDATE github_runners SET registration_removed = true WHERE runner_id = $1 AND github_runner_id IS NOT NULL", removed.GetRunnerId())
			if err != nil || tag.RowsAffected() != 1 {
				t.Errorf("mark the registration of %s removed: rows %d, error %v", removed.GetRunnerId(), tag.RowsAffected(), err)
			}
			w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
		}
		return nil
	})
	w.l.Engine.Pass(t.Context(), w.org.ID)

	if !injected.Load() {
		t.Fatal("the hook did not run for the high priority request")
	}
	eventually(t, "the runner with the removed registration reclaimed", func() bool {
		r := w.runner(t, removed.GetRunnerId())
		return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED &&
			r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WARM_RECLAIMED
	})
	stays(t, "the usable warm runner that covers queued demand", func() bool {
		return w.runner(t, usable.GetRunnerId()).GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	})
	if _, ok := w.gh.RunnerByName("sandrun-" + usable.GetRunnerId()); !ok {
		t.Fatal("the registration of the usable runner was removed")
	}
}

// TestWarmReclaimIgnoresStaleRegistrations: a pool has two idle runners and
// one of them may hold a registration that cannot take a job of the current
// group or label. A job of the pool queues after the dispatcher took its
// snapshot, before the reclaim rechecks demand. The stale runner does not
// cover that job, so the current runner keeps its registration. With two
// current runners the second one is spare, so the reclaim goes on.
func TestWarmReclaimIgnoresStaleRegistrations(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// staleSQL makes the registration of one runner stale.
		staleSQL    string
		wantReclaim bool
	}{
		{name: "former runner group", staleSQL: "UPDATE github_runners SET registered_runner_group_id = 999999 WHERE runner_id = $1"},
		{name: "former label", staleSQL: "UPDATE github_runners SET github_label = 'sandrun-former' WHERE runner_id = $1"},
		{name: "spare current runner", wantReclaim: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			w.os.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 2 })
			w.link(t, 501, "acme")
			low := ghProfile("linux", 2)
			low.Priority = sandrunv1.Priority_PRIORITY_LOW
			w.createProfile(t, low)
			runSurplusTestDrivers(t, w)
			w.l.Engine.Pass(t.Context(), w.org.ID)
			var warm []*sandrunv1.Runner
			eventually(t, "two warm runners", func() bool {
				warm = w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
				return len(warm) == 2
			})
			// The dispatcher tries the oldest runner first and breaks ties by ID.
			slices.SortFunc(warm, func(a, b *sandrunv1.Runner) int {
				if c := a.GetCreatedAt().AsTime().Compare(b.GetCreatedAt().AsTime()); c != 0 {
					return c
				}
				return strings.Compare(a.GetRunnerId(), b.GetRunnerId())
			})
			current, other := warm[0], warm[1]
			if tc.staleSQL != "" {
				tag, err := w.env.DB.Pool.Exec(t.Context(), tc.staleSQL, other.GetRunnerId())
				if err != nil || tag.RowsAffected() != 1 {
					t.Fatalf("make the registration of %s stale: rows %d, error %v", other.GetRunnerId(), tag.RowsAffected(), err)
				}
			}

			high := ghProfile("big", 0)
			high.Priority = sandrunv1.Priority_PRIORITY_HIGH
			highID := w.createProfile(t, high)
			w.send(t, "workflow_job", job("queued", 501, 1, []string{"sandrun-big"}, ""))

			var injected atomic.Bool
			w.os.SetCreateRequestHook(func(_ context.Context, req *ownsandv1.CreateSandboxRequest) error {
				// OwnSand has no capacity for the high priority request. A job
				// of the warm runners' pool queues while this call runs.
				if req.GetLabels()[ownsandclient.LabelRunnerProfileID] == highID && injected.CompareAndSwap(false, true) {
					w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
				}
				return nil
			})
			w.l.Engine.Pass(t.Context(), w.org.ID)

			if !injected.Load() {
				t.Fatal("the hook did not run for the high priority request")
			}
			if tc.wantReclaim {
				eventually(t, "a spare warm runner reclaimed", func() bool {
					r := w.runner(t, current.GetRunnerId())
					return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED &&
						r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WARM_RECLAIMED
				})
				return
			}
			stays(t, "the only current warm runner", func() bool {
				return w.runner(t, current.GetRunnerId()).GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
			})
			if _, ok := w.gh.RunnerByName("sandrun-" + current.GetRunnerId()); !ok {
				t.Fatal("the registration of the current runner was removed")
			}
		})
	}
}
