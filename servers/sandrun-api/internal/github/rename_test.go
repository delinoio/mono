// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

const renamedLabel = "sandrun-renamed"

func TestRenamedProfileBeforeLabelPublication(t *testing.T) {
	t.Parallel()
	gate := &registrationLookupGate{entered: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(gate.release) })
	w := newGHWorld(t, worldOpts{}, tracedRenamePool(t, gate))
	defer release()
	w.link(t, 501, "acme")
	// Arm the lookup gate from Prepare, after dispatch has selected its
	// installation and before the driver takes the profile snapshot for Start.
	w.os.SetExec(func(ctx context.Context, sandboxID string, params ownsand.ExecParams) (*ownsand.ExecResult, error) {
		if !strings.Contains(strings.Join(params.Command, " "), "--jitconfig") {
			gate.armed.Store(true)
		}
		return w.progs.exec(ctx, sandboxID, params)
	}, w.progs.attach)

	// Use a warm runner so the new-label job is the only queued request and
	// relies on this start for coverage.
	profileID := w.createProfile(t, ghProfile("linux", 1))
	awaitUnlinkStep(t, "runner installation lookup before label publication", gate.entered)
	preparing := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
	if len(preparing) != 1 {
		t.Fatalf("preparing runners = %d, want 1", len(preparing))
	}
	id := preparing[0].GetRunnerId()
	var published bool
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT EXISTS (SELECT 1 FROM github_runners WHERE runner_id = $1)", id).Scan(&published); err != nil || published {
		t.Fatalf("registration label published before rename = %v, error = %v", published, err)
	}
	renameGitHubProfile(t, w, profileID)
	w.send(t, "workflow_job", job("queued", 501, 1, []string{renamedLabel}, ""))
	w.l.GitHub.Wait()
	release()

	eventually(t, "the original runner waiting for work", func() bool {
		return w.runner(t, id).GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	})
	assertRegistrationLabel(t, w, id, renamedLabel, "acme")
	t.Log("The original runner published the renamed profile label and used it in the GitHub JIT request.")
}

// registrationLookupGate holds the first unlocked installation lookup
// after guest preparation. This is the adapter's first query, after the
// driver's unlocked profile read and before the adapter publishes a label.
type registrationLookupGate struct {
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
	hold    sync.Once
}

func (g *registrationLookupGate) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.HasSuffix(q.SQL, " FROM github_installations WHERE github_installation_id = $1") && g.armed.CompareAndSwap(true, false) {
		g.hold.Do(func() {
			close(g.entered)
			select {
			case <-g.release:
			case <-ctx.Done():
			}
		})
	}
	return ctx
}

func (*registrationLookupGate) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestRenamedProfileRestoredAfterCandidateSelection(t *testing.T) {
	t.Parallel()
	for _, pending := range []bool{false, true} {
		name := "registered"
		if pending {
			name = "pending JIT"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gate := newRenameQueryGate("lower(g.github_label) <> lower($5)", true)
			w := newGHWorld(t, worldOpts{manualDispatch: true}, gate.install(t))
			defer gate.release()
			runSurplusTestDrivers(t, w)

			w.link(t, 501, "acme")
			profileID := w.createProfile(t, ghProfile("linux", 1))
			var jitEntered chan struct{}
			var releaseJIT func()
			if pending {
				jitEntered = make(chan struct{})
				unblock := make(chan struct{})
				releaseJIT = sync.OnceFunc(func() { close(unblock) })
				defer releaseJIT()
				w.gh.Update(func() {
					w.gh.JITGate = func() {
						close(jitEntered)
						<-unblock
					}
				})
			}
			w.l.Engine.Pass(t.Context(), w.org.ID)
			state := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
			if pending {
				awaitUnlinkStep(t, "old-label JIT request", jitEntered)
				state = sandrunv1.RunnerState_RUNNER_STATE_PREPARING
			}
			eventually(t, "original runner", func() bool { return len(w.runnersIn(t, state)) == 1 })
			original := w.runnersIn(t, state)[0]

			setGitHubProfileName(t, w, profileID, "linux2")
			gate.armed.Store(true)
			w.send(t, "workflow_job", job("queued", 501, 1, []string{"sandrun-linux2"}, ""))
			done := startRenameCheck(t, w)
			awaitUnlinkStep(t, "rename candidate selection", gate.entered)
			setGitHubProfileName(t, w, profileID, "linux")
			gate.release()
			awaitUnlinkStep(t, "rename cleanup check", done)
			if pending {
				releaseJIT()
			}

			assertRenameRunnerPreserved(t, w, original, "sandrun-linux")
		})
	}
}

func TestRenamedProfileChangesAgainBeforeCandidateSelection(t *testing.T) {
	t.Parallel()
	gate := newRenameQueryGate("lower(g.github_label) <> lower($5)", false)
	w := newGHWorld(t, worldOpts{manualDispatch: true}, gate.install(t))
	defer gate.release()
	runSurplusTestDrivers(t, w)

	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 0))
	setGitHubProfileName(t, w, profileID, "linux2")
	gate.armed.Store(true)
	w.send(t, "workflow_job", job("queued", 501, 1, []string{"sandrun-linux2"}, ""))
	done := startRenameCheck(t, w)
	awaitUnlinkStep(t, "candidate query after reading the linux2 profile", gate.entered)
	setGitHubProfileName(t, w, profileID, "linux3")
	w.l.Engine.Pass(t.Context(), w.org.ID)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	eventually(t, "runner registered under linux3", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
	original := w.runnersIn(t, waiting)[0]
	assertRegistrationLabel(t, w, original.GetRunnerId(), "sandrun-linux3", "acme")

	gate.release()
	awaitUnlinkStep(t, "rename cleanup check", done)
	assertRenameRunnerPreserved(t, w, original, "sandrun-linux3")
}

func TestRenamedProfileDeregistrationHoldsProfileLock(t *testing.T) {
	t.Parallel()
	gate := newRenameQueryGate("runner_profile_id = $2 FOR SHARE", false)
	w := newGHWorld(t, worldOpts{manualDispatch: true}, gate.install(t))
	defer gate.release()
	runSurplusTestDrivers(t, w)
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 1))
	w.l.Engine.Pass(t.Context(), w.org.ID)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	eventually(t, "old-label warm runner", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
	original := w.runnersIn(t, waiting)[0]

	entered, resume := make(chan struct{}), make(chan struct{})
	releaseDelete := sync.OnceFunc(func() { close(resume) })
	defer releaseDelete()
	w.gh.Update(func() {
		w.gh.DeleteGate = func(int64) {
			close(entered)
			<-resume
		}
	})
	setGitHubProfileName(t, w, profileID, "linux2")
	w.send(t, "workflow_job", job("queued", 501, 1, []string{"sandrun-linux2"}, ""))
	done := startRenameCheck(t, w)
	awaitUnlinkStep(t, "GitHub deregistration", entered)

	_, err := w.env.DB.Pool.Exec(t.Context(), "SELECT 1 FROM runner_profiles WHERE runner_profile_id = $1 FOR UPDATE NOWAIT", profileID)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("exclusive profile lock during deregistration returned %v, want lock_not_available", err)
	}
	// A job whose queued delivery was lost takes a profile share lock.
	w.send(t, "workflow_job", job("in_progress", 501, 2, []string{"sandrun-linux2"}, ""))
	if w.requestOfJob(t, 2) == nil {
		t.Fatal("job delivery did not create a request during deregistration")
	}
	// The delivery overlapped the deregistration: the cleanup check is still
	// paused in the GitHub delete call that took the profile lock.
	select {
	case <-done:
		t.Fatal("rename cleanup check finished before the staged job delivery overlapped it")
	default:
	}

	gate.armed.Store(true)
	releaseDelete()
	awaitUnlinkStep(t, "local retirement after GitHub deregistration", gate.entered)
	setGitHubProfileName(t, w, profileID, "linux")
	gate.release()
	awaitUnlinkStep(t, "rename cleanup check", done)

	if got := w.runner(t, original.GetRunnerId()); got.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETED ||
		got.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP {
		t.Fatalf("deregistered runner was not retired after name restore: %v", got)
	}
	if _, ok := w.gh.RunnerByName("sandrun-" + original.GetRunnerId()); ok || w.os.Active(w.osOrg) != 0 {
		t.Fatal("cleanup retained the old registration or sandbox")
	}
	t.Log("The profile stayed locked through deregistration, job delivery completed, and local retirement finished after the name was restored.")
}

func TestRenamedProfileKeepsRunnerBoundAfterCandidateSelection(t *testing.T) {
	t.Parallel()
	gate := newRenameQueryGate("lower(g.github_label) <> lower($5)", true)
	w := newGHWorld(t, worldOpts{manualDispatch: true}, gate.install(t))
	defer gate.release()
	runSurplusTestDrivers(t, w)
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	w.l.GitHub.Wait()
	w.l.Engine.Pass(t.Context(), w.org.ID)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	eventually(t, "old-label idle runner", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
	original := w.runnersIn(t, waiting)[0]

	setGitHubProfileName(t, w, profileID, "linux2")
	gate.armed.Store(true)
	w.send(t, "workflow_job", job("queued", 501, 2, []string{"sandrun-linux2"}, ""))
	done := startRenameCheck(t, w)
	awaitUnlinkStep(t, "rename candidate selection", gate.entered)
	w.send(t, "workflow_job", job("in_progress", 501, 1, sandRunLinux, "sandrun-"+original.GetRunnerId()))
	gate.release()
	awaitUnlinkStep(t, "rename cleanup check", done)

	if got := w.runner(t, original.GetRunnerId()); got.GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY {
		t.Fatalf("original runner did not remain bound: %v", got)
	}
	assertRegistrationLabel(t, w, original.GetRunnerId(), "sandrun-linux", "acme")
	if w.gh.Calls("delete_runner") != 0 || w.os.Calls("DeleteSandbox") != 0 {
		t.Fatal("rename cleanup tried to delete the bound runner's registration or sandbox")
	}
}

func startRenameCheck(t *testing.T, w *ghWorld) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.l.GitHub.CheckSurplusOnce(t.Context())
	}()
	return done
}

func assertRenameRunnerPreserved(t *testing.T, w *ghWorld, original *sandrunv1.Runner, label string) {
	t.Helper()
	id := original.GetRunnerId()
	eventually(t, "original runner waiting for work", func() bool {
		return w.runner(t, id).GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	})
	assertRegistrationLabel(t, w, id, label, "acme")
	var removed bool
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT registration_removed FROM github_runners WHERE runner_id = $1", id).
		Scan(&removed); err != nil || removed {
		t.Fatalf("registration removed = %v, error = %v", removed, err)
	}
	if w.gh.Calls("delete_runner") != 0 || w.os.Calls("DeleteSandbox") != 0 {
		t.Fatal("rename cleanup tried to delete a registration or sandbox")
	}
	found := slices.ContainsFunc(w.os.Sandboxes(w.osOrg), func(s *ownsandv1.Sandbox) bool {
		return s.GetSandboxId() == original.GetOwnsandSandboxId()
	})
	if !found || w.os.Active(w.osOrg) != 1 {
		t.Fatal("the original sandbox did not remain active")
	}
	t.Logf("The original runner kept its %s registration and its sandbox.", label)
}

type renameQueryKey struct{}

type renameQueryGate struct {
	fragment string
	armOn    string
	after    bool
	armed    atomic.Bool
	entered  chan struct{}
	resume   chan struct{}
	release  func()
}

func newRenameQueryGate(fragment string, after bool) *renameQueryGate {
	resume := make(chan struct{})
	return &renameQueryGate{
		fragment: fragment, after: after, entered: make(chan struct{}), resume: resume,
		release: sync.OnceFunc(func() { close(resume) }),
	}
}

func (g *renameQueryGate) install(t *testing.T) func(*app.Options) {
	t.Helper()
	return tracedRenamePool(t, g)
}

// renamePoolCapacity is the application pool size that the rename fixtures need
// while a gate pauses an operation. A paused operation keeps its connection
// (and, for the profile-lock gate, its transaction), and the staged overlapping
// operations (a job delivery, an Engine pass, a registration or a cleanup check)
// each need their own connection from the same pool. A smaller pool (for
// example pool_max_conns=1 in the test database URL) starves those operations
// before the staged overlap is reached, so the tests fail on a deadline instead
// of on the behavior that they check. Three connections are the measured
// minimum: with two, the restored-after-candidate-selection fixture still times
// out. Separate probes on w.env.DB.Pool do not use the traced application pool.
const renamePoolCapacity = 3

// tracedRenamePool replaces the application pool with a pool that uses tracer
// and has at least renamePoolCapacity connections. A nil tracer keeps the
// tracer of the inherited pool. A larger configured limit stays unchanged.
func tracedRenamePool(t *testing.T, tracer pgx.QueryTracer) func(*app.Options) {
	t.Helper()
	return func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		if tracer != nil {
			cfg.ConnConfig.Tracer = tracer
		}
		cfg.MaxConns = max(cfg.MaxConns, renamePoolCapacity)
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		if got := pool.Config().MaxConns; got < renamePoolCapacity {
			t.Fatalf("traced application pool capacity = %d, want at least %d", got, renamePoolCapacity)
		}
		o.DB = &db.DB{Pool: pool}
	}
}

func (g *renameQueryGate) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if g.armOn != "" && strings.Contains(q.SQL, g.armOn) {
		g.armed.Store(true)
	}
	if !strings.Contains(q.SQL, g.fragment) || !g.armed.CompareAndSwap(true, false) {
		return ctx
	}
	if g.after {
		return context.WithValue(ctx, renameQueryKey{}, true)
	}
	g.pause(ctx)
	return ctx
}

func (g *renameQueryGate) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if ctx.Value(renameQueryKey{}) == true {
		g.pause(ctx)
	}
}

func (g *renameQueryGate) pause(ctx context.Context) {
	close(g.entered)
	select {
	case <-g.resume:
	case <-ctx.Done():
	}
}

func TestRenamedProfileWhileJITRegistrationIsPending(t *testing.T) {
	t.Parallel()
	// The gated JIT request overlaps the replacement runners' registrations.
	w := newGHWorld(t, worldOpts{}, tracedRenamePool(t, nil))
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 0))

	entered, release := make(chan struct{}), make(chan struct{})
	releaseJIT := sync.OnceFunc(func() { close(release) })
	defer releaseJIT()
	w.gh.Update(func() {
		w.gh.JITGate = func() {
			close(entered)
			<-release
		}
	})
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	awaitUnlinkStep(t, "old-label JIT request", entered)
	preparing := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
	if len(preparing) != 1 {
		t.Fatalf("preparing runners = %d, want 1", len(preparing))
	}
	id := preparing[0].GetRunnerId()
	var label string
	var githubID *int64
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT github_label, github_runner_id FROM github_runners WHERE runner_id = $1", id).
		Scan(&label, &githubID); err != nil || label != "sandrun-linux" || githubID != nil {
		t.Fatalf("pending registration label = %q, ID = %v, error = %v", label, githubID, err)
	}
	// The first call is already gated. Let replacement runners register.
	w.gh.Update(func() { w.gh.JITGate = nil })
	renameGitHubProfile(t, w, profileID)
	w.send(t, "workflow_job", job("queued", 501, 2, []string{renamedLabel}, ""))
	eventually(t, "deletion of the old-label runner while JIT is pending", func() bool {
		return w.runner(t, id).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})
	if r := w.runner(t, id); r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP {
		t.Fatalf("old runner end reason = %v", r.GetEndReason())
	}
	assertRenamedCapacity(t, w, id)
	releaseJIT()

	eventually(t, "recording and removal of the late GitHub registration", func() bool {
		var removed bool
		if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT github_runner_id IS NOT NULL AND registration_removed FROM github_runners WHERE runner_id = $1", id).
			Scan(&removed); err != nil {
			t.Fatal(err)
		}
		return removed
	})
	if _, ok := w.gh.RunnerByName("sandrun-" + id); ok {
		t.Fatal("late GitHub registration was retained")
	}
	w.progs.mu.Lock()
	started := w.progs.running[preparing[0].GetOwnsandSandboxId()] != nil
	w.progs.mu.Unlock()
	if started {
		t.Fatal("the deleted runner started its program")
	}
	t.Log("The queue received new-label capacity while old-label JIT was held. Cleanup removed the late registration before guest startup.")
}

func TestRenamedProfileKeepsBusyAndOtherPool(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.link(t, 502, "beta")
	profileID := w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	w.send(t, "workflow_job", job("queued", 502, 2, sandRunLinux, ""))
	eventually(t, "one runner in each pool", func() bool {
		return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 2
	})
	var busy, other *sandrunv1.Runner
	for _, r := range w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK) {
		if r.GetGithubInstallationId() == 501 {
			busy = r
		} else if r.GetGithubInstallationId() == 502 {
			other = r
		}
	}
	if busy == nil || other == nil {
		t.Fatal("the two installations did not get separate runners")
	}
	eventually(t, "initial cleanup checks acknowledged", func() bool {
		var pending bool
		if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM github_surplus_checks WHERE organization_id = $1)", w.org.ID).Scan(&pending); err != nil {
			t.Fatal(err)
		}
		return !pending
	})
	w.gh.SetBusy("sandrun-"+busy.GetRunnerId(), true)
	renameGitHubProfile(t, w, profileID)
	w.send(t, "workflow_job", job("queued", 501, 3, []string{renamedLabel}, ""))
	eventually(t, "GitHub refuses removal of the busy runner", func() bool {
		return strings.Contains(w.env.Logs.String(), "github_runner_removal_refused")
	})
	assertRenamedCapacity(t, w, busy.GetRunnerId())
	for _, r := range []*sandrunv1.Runner{busy, other} {
		if got := w.runner(t, r.GetRunnerId()); got.GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
			t.Fatalf("runner in installation %d changed: %v", r.GetGithubInstallationId(), got.GetState())
		}
	}
	assertRegistrationLabel(t, w, busy.GetRunnerId(), "sandrun-linux", "acme")
	assertRegistrationLabel(t, w, other.GetRunnerId(), "sandrun-linux", "beta")
	if w.os.Calls("DeleteSandbox") != 0 || !strings.Contains(w.env.Logs.String(), "github_runner_removal_refused") {
		t.Fatal("rename cleanup did not preserve both sandboxes after GitHub refused the busy deletion")
	}
	t.Log("GitHub refused to remove the busy registration. Both its sandbox and the other installation's runner remained.")
}

// TestRenamedProfileSingleNewLabelJobStartsReplacement proves that an
// old-label waiting runner whose removal GitHub refuses does not cover the
// only queued job, which uses the new label. No second queued request exists
// that the old runner could cover instead.
func TestRenamedProfileSingleNewLabelJobStartsReplacement(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	eventually(t, "old-label runner", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
	old := w.runnersIn(t, waiting)[0]
	eventually(t, "initial cleanup checks acknowledged", func() bool {
		var pending bool
		if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM github_surplus_checks WHERE organization_id = $1)", w.org.ID).Scan(&pending); err != nil {
			t.Fatal(err)
		}
		return !pending
	})

	// GitHub already assigned a job to the old runner, so it refuses the
	// removal. SandRun learns of the assignment later. The old-label job
	// leaves the queue, so the only queued request has the new label.
	w.gh.SetBusy("sandrun-"+old.GetRunnerId(), true)
	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
	w.l.GitHub.Wait()
	renameGitHubProfile(t, w, profileID)
	w.send(t, "workflow_job", job("queued", 501, 2, []string{renamedLabel}, ""))
	eventually(t, "GitHub refuses removal of the old runner", func() bool {
		return strings.Contains(w.env.Logs.String(), "github_runner_removal_refused")
	})

	assertRenamedCapacity(t, w, old.GetRunnerId())
	queued := 0
	for _, r := range w.requests(t) {
		if r.GetState() == sandrunv1.RequestState_REQUEST_STATE_QUEUED {
			queued++
		}
	}
	if queued != 1 {
		t.Fatalf("queued requests = %d, want the single new-label job", queued)
	}
	// GitHub refused the removal, so the old runner keeps its registration and
	// its sandbox and may finish the work it took.
	if got := w.runner(t, old.GetRunnerId()); got.GetState() != waiting {
		t.Fatalf("old runner state = %v", got.GetState())
	}
	assertRegistrationLabel(t, w, old.GetRunnerId(), "sandrun-linux", "acme")
	if _, ok := w.gh.RunnerByName("sandrun-" + old.GetRunnerId()); !ok || w.os.Calls("DeleteSandbox") != 0 {
		t.Fatal("the old runner lost its registration or sandbox")
	}
	t.Log("The refused old-label runner did not cover the single new-label job. A replacement runner registered under the new label, and the old runner stayed.")
}

func renameGitHubProfile(t *testing.T, w *ghWorld, id string) {
	t.Helper()
	setGitHubProfileName(t, w, id, "renamed")
}

func setGitHubProfileName(t *testing.T, w *ghWorld, id, name string) {
	t.Helper()
	setGitHubProfileNameContext(t.Context(), t, w, id, name)
}

func setGitHubProfileNameContext(ctx context.Context, t *testing.T, w *ghWorld, id, name string) {
	t.Helper()
	if _, err := w.env.User(w.org.Admin).Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: id, Profile: &sandrunv1.RunnerProfile{Name: name}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}},
	})); err != nil {
		t.Fatal(err)
	}
}

func assertRenamedCapacity(t *testing.T, w *ghWorld, oldID string) {
	t.Helper()
	var id string
	eventually(t, "a replacement waiting under the new label in the first pool", func() bool {
		for _, r := range w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK) {
			if r.GetGithubInstallationId() == 501 && r.GetRunnerId() != oldID {
				id = r.GetRunnerId()
				return true
			}
		}
		return false
	})
	assertRegistrationLabel(t, w, id, renamedLabel, "acme")
}

func assertRegistrationLabel(t *testing.T, w *ghWorld, id, want, org string) {
	t.Helper()
	var stored string
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT github_label FROM github_runners WHERE runner_id = $1", id).
		Scan(&stored); err != nil || stored != want {
		t.Fatalf("stored label = %q, want %q, error = %v", stored, want, err)
	}
	if reg, ok := w.gh.RunnerByName("sandrun-" + id); !ok || reg.Org != org || !slices.Equal(reg.Labels, []string{"self-hosted", want}) {
		t.Fatalf("registration present = %v, organization = %q, labels = %v, want %q and [self-hosted %s]", ok, reg.Org, reg.Labels, org, want)
	}
}
