// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
)

type testAdapter struct {
	BaseAdapter
	kind  sandrunv1.WorkloadKind
	binds bool
}

func (a testAdapter) Kind() sandrunv1.WorkloadKind                     { return a.kind }
func (a testAdapter) BindsAtDispatch() bool                            { return a.binds }
func (testAdapter) Prepare(context.Context, *Guest) error              { return nil }
func (testAdapter) Start(context.Context, *Guest) (StartResult, error) { return StartResult{}, nil }

func testEngine() *Engine {
	e := &Engine{adapters: map[sandrunv1.WorkloadKind]Adapter{}}
	e.RegisterAdapter(testAdapter{kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB})
	e.RegisterAdapter(testAdapter{kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, binds: true})
	return e
}

func ids(reqs []*Request) string {
	var out []string
	for _, r := range reqs {
		out = append(out, r.ID)
	}
	return strings.Join(out, ",")
}

// TestUncovered checks the coverage rules: binding kinds are covered only by
// their own runner; GitHub pools cover their oldest requests with runners in
// CREATING, PREPARING or WAITING_FOR_WORK, per pool.
func TestUncovered(t *testing.T) {
	t.Parallel()
	e := testEngine()
	t0 := time.Unix(1_800_000_000, 0)
	gh := sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
	dev := sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION
	req := func(id string, kind sandrunv1.WorkloadKind, profile, pool string, age int) *Request {
		return &Request{ID: id, Kind: kind, ProfileID: profile, PoolKey: pool, State: reqQueued, QueueTime: t0.Add(time.Duration(age) * time.Second)}
	}
	// Queue order as the dispatcher reads it: d1 has HIGH priority.
	queued := []*Request{
		req("d1", dev, "pd", "", 5),
		req("g1", gh, "pg", "inst-a", 1),
		req("g2", gh, "pg", "inst-a", 2),
		req("g3", gh, "pg", "inst-b", 3),
		req("d2", dev, "pd", "", 4),
	}
	runners := []*Runner{
		{ID: "r1", Kind: gh, ProfileID: "pg", PoolKey: "inst-a", State: runWaiting},
		{ID: "r2", Kind: gh, ProfileID: "pg", PoolKey: "inst-a", State: runBusy},     // busy: covers nothing
		{ID: "r3", Kind: gh, ProfileID: "pg", PoolKey: "inst-b", State: runDeleting}, // deleting: covers nothing
		{ID: "r4", Kind: dev, ProfileID: "pd", State: runCreating, RequestID: "d2"},  // bound to d2
		{ID: "r5", Kind: dev, ProfileID: "pd", State: runWarm},                       // warm: covers nothing
	}
	if got := ids(e.uncovered(queued, runners)); got != "d1,g2,g3" {
		t.Fatalf("uncovered = %s", got)
	}
	runners = append(runners, &Runner{ID: "r6", Kind: gh, ProfileID: "pg", PoolKey: "inst-a", State: runPrep})
	if got := ids(e.uncovered(queued, runners)); got != "d1,g3" {
		t.Fatalf("uncovered with a second pool runner = %s", got)
	}
	// A kind without an adapter stays uncovered (and the pass skips it).
	queued = append(queued, req("a1", sandrunv1.WorkloadKind(99), "pa", "", 0))
	if got := ids(e.uncovered(queued, runners)); got != "d1,g3,a1" {
		t.Fatalf("uncovered with an unknown kind = %s", got)
	}

	t.Run("pool covers oldest across priorities", func(t *testing.T) {
		newer := req("newer", gh, "pg", "inst-a", 2)
		newer.Priority = sandrunv1.Priority_PRIORITY_HIGH
		other := req("other", gh, "pg", "inst-b", 0)
		other.Priority = sandrunv1.Priority_PRIORITY_NORMAL
		older := req("older", gh, "pg", "inst-a", 1)
		older.Priority = sandrunv1.Priority_PRIORITY_NORMAL

		queued := []*Request{newer, other, older}
		runners := []*Runner{
			{ID: "r1", Kind: gh, ProfileID: "pg", PoolKey: "inst-a", State: runWaiting},
		}
		const want = "newer,other"
		if got := ids(e.uncovered(queued, runners)); got != want {
			t.Fatalf("uncovered = %q, want %q", got, want)
		}
	})

	t.Run("profiles sharing a pool key keep separate pools", func(t *testing.T) {
		// Both requests use the installation pool key "inst-a" but belong to
		// different GitHub profiles. The WAITING runner of "pg2" covers only the
		// request of "pg2", even though the request of "pg" is older; grouping
		// by pool key alone would cover the older request instead.
		first := req("pg-req", gh, "pg", "inst-a", 1)
		second := req("pg2-req", gh, "pg2", "inst-a", 2)
		queued := []*Request{first, second}
		runners := []*Runner{
			{ID: "r1", Kind: gh, ProfileID: "pg2", PoolKey: "inst-a", State: runWaiting},
		}
		const want = "pg-req"
		if got := ids(e.uncovered(queued, runners)); got != want {
			t.Fatalf("uncovered = %q, want %q", got, want)
		}
	})
}

// TestUncoveredBoundRunnerSkipsPool checks that a queued request already
// bound to its runner does not consume a waiting runner of the pool.
func TestUncoveredBoundRunnerSkipsPool(t *testing.T) {
	t.Parallel()
	e := testEngine()
	t0 := time.Unix(1_800_000_000, 0)
	gh := sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
	req := func(id string, age int) *Request {
		return &Request{ID: id, Kind: gh, ProfileID: "pg", PoolKey: "inst-a", State: reqQueued, QueueTime: t0.Add(time.Duration(age) * time.Second)}
	}
	queued := []*Request{req("g1", 1), req("g2", 2)}
	runners := []*Runner{
		{ID: "r1", Kind: gh, ProfileID: "pg", PoolKey: "inst-a", State: runWaiting},
		{ID: "r2", Kind: gh, ProfileID: "pg", PoolKey: "inst-a", State: runWaiting},
	}
	if got := ids(e.uncovered(queued, runners)); got != "" {
		t.Fatalf("uncovered with two waiting runners = %q", got)
	}
	// r1 binds to the oldest request between reads: g1 is covered by r1
	// and g2 stays covered by r2.
	runners[0].RequestID = "g1"
	if got := ids(e.uncovered(queued, runners)); got != "" {
		t.Fatalf("uncovered after binding g1 = %q", got)
	}
	// With only the bound runner left, g2 is uncovered.
	if got := ids(e.uncovered(queued, runners[:1])); got != "g2" {
		t.Fatalf("uncovered with only the bound runner = %q", got)
	}
}

func TestOldestWarm(t *testing.T) {
	t.Parallel()
	runners := []*Runner{
		{ID: "busy", ProfileID: "p", State: runBusy},
		{ID: "bound", ProfileID: "p", State: runWarm, RequestID: "x"},
		{ID: "other", ProfileID: "q", State: runWarm},
		{ID: "w1", ProfileID: "p", State: runWarm, DeviceID: "paused"},
		{ID: "w2", ProfileID: "p", State: runWarm},
	}
	if r := oldestWarm(runners, "p", nil); r == nil || r.ID != "w1" {
		t.Fatalf("oldest warm = %v", r)
	}
	hosts := []*ownsandv1.Device{{DeviceId: "paused", NewWorkPaused: true}, {DeviceId: "ready"}}
	if r := oldestWarm(runners, "p", hosts); r == nil || r.ID != "w2" {
		t.Fatalf("oldest warm on a host accepting new work = %v", r)
	}
	if oldestWarm(runners, "z", nil) != nil {
		t.Fatal("warm runner of another profile")
	}
}

func TestSandboxRequest(t *testing.T) {
	t.Parallel()
	p := &profile.Profile{ID: "p1", OrganizationID: "o1", Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, GuestOS: sandrunv1.GuestOs_GUEST_OS_MACOS,
		BaseImage: sandrunv1.GuestOs_GUEST_OS_MACOS, Resources: profile.Resources{VCPUCount: 4, MemoryMiB: 8192, DiskGiB: 80}, IdleTTL: time.Hour, MaxTTL: 2 * time.Hour}
	r := &Runner{ID: "r1", OrganizationID: "o1", IdempotencyKey: "k1"}
	req := sandboxRequest(p, r)
	if req.GetIdempotencyKey() != "k1" || req.GetPlacement() != nil || req.GetSource().GetBaseImage() != ownsandv1.BaseImage_BASE_IMAGE_MACOS ||
		req.GetResources().GetMemoryMib() != 8192 || req.GetMaxTtl().AsDuration() != 2*time.Hour || req.GetNetwork().GetMode() != ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND ||
		req.GetLabels()["sandrun.runner-id"] != "r1" || req.GetLabels()["sandrun.organization-id"] != "o1" || req.GetLabels()["sandrun.runner-profile-id"] != "p1" {
		t.Fatalf("request %v", req)
	}
	for priority, want := range map[sandrunv1.Priority]ownsandv1.SandboxPriority{
		sandrunv1.Priority_PRIORITY_HIGH:   ownsandv1.SandboxPriority_SANDBOX_PRIORITY_HIGH,
		sandrunv1.Priority_PRIORITY_NORMAL: ownsandv1.SandboxPriority_SANDBOX_PRIORITY_NORMAL,
		sandrunv1.Priority_PRIORITY_LOW:    ownsandv1.SandboxPriority_SANDBOX_PRIORITY_LOW,
	} {
		p.Priority = priority
		if got := sandboxRequest(p, r); got.GetPriority() != want || got.GetMaxQueueWait() != nil {
			t.Errorf("profile priority %v: %v", priority, got)
		}
	}
	p.BaseImage, p.TemplateID = 0, "t1"
	if sandboxRequest(p, r).GetSource().GetTemplateId() != "t1" {
		t.Fatal("template source")
	}
}

func TestBaseAdapterOutcomes(t *testing.T) {
	t.Parallel()
	var b BaseAdapter
	if end, keep := b.ProgramExited(nil, nil); keep || end.State != reqEnded || end.Reason != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
		t.Fatalf("program exit %v", end)
	}
	if out := b.SandboxEnded(nil, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE); out.RunnerState != runFailed || out.Request.Reason != sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST {
		t.Fatalf("sandbox end %v", out)
	}
	if end, _ := b.RunnerDeleted(nil, DeleteMemberRemoved); end.Reason != sandrunv1.RequestEndReason_REQUEST_END_REASON_MEMBER_REMOVED {
		t.Fatalf("member removed %v", end)
	}
	if !RequestTerminal(reqExpired) || RequestTerminal(reqStarting) || !RunnerTerminal(runFailed) || RunnerTerminal(runDeleting) {
		t.Fatal("terminal states")
	}
}

func TestRunnerProtoGitHubInstallation(t *testing.T) {
	t.Parallel()
	r := &Runner{ID: "r1", Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, PoolKey: "123456"}
	if got := r.Proto().GetGithubInstallationId(); got != 123456 {
		t.Fatalf("github installation = %d", got)
	}
	r.Kind = sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION
	if r.Proto().GetGithubInstallationId() != 0 {
		t.Fatal("installation on a dev session runner")
	}
}

// workIDRows returns one valid ID followed by a scan or iteration error.
type workIDRows struct {
	pgx.Rows

	failScan bool
	fail     func() error
	err      error
	index    int
	closed   bool
}

func (r *workIDRows) Next() bool {
	r.index++
	switch {
	case r.fail == nil:
		return false
	case r.index == 1:
		return true
	case r.index == 2 && r.failScan:
		return true
	default:
		r.err = r.fail()
		return false
	}
}

func (r *workIDRows) Scan(dst ...any) error {
	if r.index == 2 {
		return r.fail()
	}
	*dst[0].(*string) = "first-id"
	return nil
}

func (r *workIDRows) Close()     { r.closed = true }
func (r *workIDRows) Err() error { return r.err }

func TestWorkIDReadFailure(t *testing.T) {
	t.Parallel()
	errRead := errors.New("work ID read failed")
	for _, operation := range []struct {
		name    string
		warning string
		run     func(*Engine, context.Context)
	}{
		{"dispatch", "dispatcher_list_failed", func(e *Engine, ctx context.Context) { e.passAll(ctx, nil) }},
		{"expiry", "dispatcher_pass_failed", func(e *Engine, ctx context.Context) { e.Pass(ctx, "org") }},
		{"expiry list", "dispatcher_expiry_list_failed", (*Engine).expireAll},
		{"reconcile", "reconcile_list_failed", (*Engine).reconcile},
	} {
		t.Run(operation.name, func(t *testing.T) {
			for _, scenario := range []struct {
				name     string
				failScan bool
				cancel   bool
				empty    bool
			}{
				{name: "scan", failScan: true},
				{name: "iteration"},
				{name: "canceled scan", failScan: true, cancel: true},
				{name: "canceled iteration", cancel: true},
				{name: "empty", empty: true},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					rows := &workIDRows{failScan: scenario.failScan}
					if !scenario.empty {
						rows.fail = func() error {
							if scenario.cancel {
								cancel()
							}
							return errRead
						}
					}
					var logs bytes.Buffer
					// Leave the pool and links unset. Any expiry transaction
					// or later steps of an organization pass would panic.
					e := &Engine{svc: &api.Service{Now: time.Now, Logger: slog.New(slog.NewTextHandler(&logs, nil))}}
					var queries int
					e.queryWorkIDs = func(context.Context, string, ...any) (pgx.Rows, error) {
						queries++
						return rows, nil
					}
					e.SetReconcileDriverObserver(func(string, bool) {
						t.Error("made a driver decision with no complete runner IDs")
					})

					if scenario.empty && operation.name == "expiry" {
						if err := e.expire(ctx, "org"); err != nil {
							t.Fatalf("empty expiry returned %v", err)
						}
					} else {
						operation.run(e, ctx)
					}
					if !rows.closed || queries != 1 {
						t.Fatalf("rows closed = %v, queries = %d, want closed rows and one query", rows.closed, queries)
					}
					if scenario.empty || scenario.cancel {
						if logs.Len() != 0 {
							t.Fatalf("unexpected warning: %s", &logs)
						}
					} else if !strings.Contains(logs.String(), operation.warning) || !strings.Contains(logs.String(), errRead.Error()) {
						t.Fatalf("want %q with the read error, got %s", operation.warning, &logs)
					}
				})
			}
		})
	}
}

func TestUncoveredIgnoresStaleGroupRunner(t *testing.T) {
	t.Parallel()
	e := testEngine()
	t0 := time.Unix(1_800_000_000, 0)
	gh := sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
	queued := []*Request{{ID: "g1", Kind: gh, ProfileID: "pg", PoolKey: "inst-a", State: reqQueued, QueueTime: t0}}
	runners := []*Runner{{ID: "old", Kind: gh, ProfileID: "pg", PoolKey: "inst-a", State: runWaiting, staleGroup: true}}
	if got := ids(e.uncovered(queued, runners)); got != "g1" {
		t.Fatalf("uncovered with an old-group runner = %q", got)
	}
	runners = append(runners, &Runner{ID: "new", Kind: gh, ProfileID: "pg", PoolKey: "inst-a", State: runCreating})
	if got := ids(e.uncovered(queued, runners)); got != "" {
		t.Fatalf("uncovered with a current-group runner = %q", got)
	}
}

func TestUncoveredIgnoresStaleLabelRunner(t *testing.T) {
	t.Parallel()
	e := testEngine()
	t0 := time.Unix(1_800_000_000, 0)
	gh := sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
	queued := []*Request{{ID: "g1", Kind: gh, ProfileID: "pg", PoolKey: "inst-a", State: reqQueued, QueueTime: t0}}
	runners := []*Runner{{ID: "old", Kind: gh, ProfileID: "pg", PoolKey: "inst-a", State: runWaiting, staleLabel: true}}
	if got := ids(e.uncovered(queued, runners)); got != "g1" {
		t.Fatalf("uncovered with an old-label runner = %q", got)
	}
	runners = append(runners, &Runner{ID: "new", Kind: gh, ProfileID: "pg", PoolKey: "inst-a", State: runWaiting})
	if got := ids(e.uncovered(queued, runners)); got != "" {
		t.Fatalf("uncovered with a current-label runner = %q", got)
	}
}
