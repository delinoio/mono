// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/lease"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

const reusedGitHubLabel = "sandrun-linux"

// errUnsettledText is the start error of a retry that cannot confirm the
// earlier JIT attempt after a label change.
const errUnsettledText = "the previous GitHub registration of the runner is unsettled"

func TestGitHubLabelReuse(t *testing.T) {
	t.Parallel()
	for _, update := range []bool{false, true} {
		name := "create"
		if update {
			name = "rename"
		}
		t.Run(name, func(t *testing.T) {
			w := newGHWorld(t, worldOpts{})
			w.link(t, 501, "acme")
			w.link(t, 502, "beta")

			var destination string
			if update {
				destination = w.createProfile(t, ghProfile("destination", 0))
			}
			original := w.createProfile(t, ghProfile("linux", 1))
			waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
			eventually(t, "old profile warm in both pools", func() bool {
				return len(w.runnersIn(t, waiting)) == 2
			})
			for _, runner := range w.runnersIn(t, waiting) {
				// Match legacy registrations even when the stored case differs.
				if _, err := w.env.DB.Pool.Exec(t.Context(), "UPDATE github_runners SET github_label = upper(github_label) WHERE runner_id = $1", runner.GetRunnerId()); err != nil {
					t.Fatal(err)
				}
			}
			busy := w.runnersIn(t, waiting)[0]
			busyName := "sandrun-" + busy.GetRunnerId()
			renameGitHubProfile(t, w, original)

			w.gh.Update(func() { w.gh.FailDelete = http.StatusServiceUnavailable })
			_, err := claimLinuxLabel(t, w, destination)
			wantCode(t, "reuse during GitHub failure", err, connect.CodeUnavailable)
			if _, exists := w.gh.RunnerByName(busyName); !exists {
				t.Fatal("failed deletion lost the old registration")
			}

			w.gh.SetBusy(busyName, true)
			w.gh.Update(func() { w.gh.FailDelete = 0 })
			_, err = claimLinuxLabel(t, w, destination)
			wantCode(t, "reuse while GitHub refuses to remove a busy runner", err, connect.CodeFailedPrecondition)
			if got := w.runner(t, busy.GetRunnerId()); got.GetState() != waiting {
				t.Fatalf("GitHub refused removal but SandRun changed the runner to %s", got.GetState())
			}
			if _, exists := w.gh.RunnerByName(busyName); !exists {
				t.Fatal("GitHub refused removal but the registration disappeared")
			}

			w.gh.SetBusy(busyName, false)
			id, err := claimLinuxLabel(t, w, destination)
			if err != nil {
				t.Fatal(err)
			}
			for _, reg := range w.gh.Runners() {
				if slices.ContainsFunc(reg.Labels, func(label string) bool { return strings.EqualFold(label, reusedGitHubLabel) }) {
					t.Fatalf("old label survived in GitHub organization %s", reg.Org)
				}
			}
			assignReusedLabelJob(t, w, id, 10)
			t.Log("Both installation pools released the old label. GitHub's 503 and busy refusal blocked reuse. After recovery, the job ran on the new profile.")
		})
	}
}

func TestGitHubLabelReuseDuringPendingJIT(t *testing.T) {
	t.Parallel()
	// The gated JIT request keeps one application connection while the test
	// needs another.
	w := newGHWorld(t, worldOpts{}, testenv.WithPoolCapacityAtLeast(t, 2))
	w.link(t, 501, "acme")
	entered, release := make(chan struct{}), make(chan struct{})
	releaseJIT := sync.OnceFunc(func() { close(release) })
	defer releaseJIT()
	w.gh.Update(func() {
		w.gh.JITGate = func() {
			close(entered)
			<-release
		}
	})
	original := w.createProfile(t, ghProfile("linux", 1))
	awaitUnlinkStep(t, "old-label JIT request", entered)
	starting := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
	if len(starting) != 1 {
		t.Fatalf("preparing runners = %d, want 1", len(starting))
	}
	oldID := starting[0].GetRunnerId()
	w.gh.Update(func() {
		w.gh.JITGate = nil
		w.gh.FailDelete = http.StatusServiceUnavailable
	})
	renameGitHubProfile(t, w, original)
	_, err := claimLinuxLabel(t, w, "")
	wantCode(t, "reuse while old JIT is in flight", err, connect.CodeFailedPrecondition)
	eventually(t, "old runner deleted during JIT", func() bool {
		return w.runner(t, oldID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})
	releaseJIT()
	eventually(t, "late registration ID and cleanup request", func() bool {
		return lateRegistrationCleanupPending(t, w.env.DB.Pool, oldID)
	})
	_, err = claimLinuxLabel(t, w, "")
	wantCode(t, "reuse while late registration removal fails", err, connect.CodeUnavailable)
	w.gh.Update(func() { w.gh.FailDelete = 0 })
	id, err := claimLinuxLabel(t, w, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := w.gh.RunnerByName("sandrun-" + oldID); exists {
		t.Fatal("reused the label before settling the late registration")
	}
	assignReusedLabelJob(t, w, id, 20)
	t.Log("An in-flight JIT reserved the label across sandbox deletion. A late registration kept it reserved until GitHub accepted removal.")
}

func TestGitHubLabelReuseRechecksAfterPreflight(t *testing.T) {
	t.Parallel()
	gate := newRenameQueryGate("AND NOT EXISTS (SELECT 1 FROM runner_profiles WHERE organization_id = $1 AND name = $4)", true)
	// The gate holds the preflight query's connection while the rename needs a
	// second one, and install clones the pool config, so raise the capacity first.
	w := newGHWorld(t, worldOpts{}, testenv.WithPoolCapacityAtLeast(t, 2), gate.install(t))
	defer gate.release()
	w.link(t, 501, "acme")
	original := w.createProfile(t, ghProfile("linux", 1))
	eventually(t, "old profile warm", func() bool {
		return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1
	})
	gate.armed.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := claimLinuxLabel(t, w, "")
		done <- err
	}()
	awaitUnlinkStep(t, "candidate scan while the original profile still holds the name", gate.entered)
	// Bound the rename so a stuck connection fails the test instead of hanging
	// until the package timeout; the deferred release still opens the gate.
	renameCtx, cancelRename := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancelRename()
	setGitHubProfileNameContext(renameCtx, t, w, original, "renamed")
	gate.release()
	wantCode(t, "reuse racing the old profile's rename", awaitUnlinkStep(t, "name claim", done), connect.CodeFailedPrecondition)
	id, err := claimLinuxLabel(t, w, "")
	if err != nil {
		t.Fatal(err)
	}
	assignReusedLabelJob(t, w, id, 30)
}

func claimLinuxLabel(t *testing.T, w *ghWorld, existing string) (string, error) {
	t.Helper()
	return claimLinuxLabelContext(t.Context(), t, w, existing)
}

func claimLinuxLabelContext(ctx context.Context, t *testing.T, w *ghWorld, existing string) (string, error) {
	t.Helper()
	client := w.env.User(w.org.Admin).Profile
	if existing != "" {
		response, err := client.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: existing, Profile: &sandrunv1.RunnerProfile{Name: "linux"},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}},
		}))
		if err != nil {
			return "", err
		}
		return response.Msg.GetProfile().GetRunnerProfileId(), nil
	}
	response, err := client.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{
		OrganizationId: w.org.ID, Profile: ghProfile("linux", 0),
	}))
	if err != nil {
		return "", err
	}
	return response.Msg.GetProfile().GetRunnerProfileId(), nil
}

func assignReusedLabelJob(t *testing.T, w *ghWorld, profileID string, jobID int64) {
	t.Helper()
	labels := []string{strings.ToUpper(reusedGitHubLabel)}
	w.send(t, "workflow_job", job("queued", 501, jobID, labels, ""))
	var name string
	eventually(t, "a waiting runner matches the provider job labels", func() bool {
		// The provider selects by organization and label. It cannot see the
		// SandRun profile, so try the oldest matching registration first.
		for _, reg := range w.gh.Runners() {
			if reg.Org == "acme" && !reg.Busy &&
				slices.ContainsFunc(reg.Labels, func(label string) bool { return strings.EqualFold(label, labels[0]) }) {
				id := strings.TrimPrefix(reg.Name, "sandrun-")
				runner := w.runner(t, id)
				if runner.GetRunnerProfileId() != profileID {
					t.Fatalf("provider selected an older profile's registration %s", reg.Name)
				}
				if runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
					return false
				}
				name = reg.Name
				return true
			}
		}
		return false
	})
	w.gh.SetBusy(name, true)
	w.send(t, "workflow_job", job("in_progress", 501, jobID, labels, name))
	req := w.requestOfJob(t, jobID)
	if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || req.GetRunnerProfileId() != profileID ||
		req.GetRunnerId() != strings.TrimPrefix(name, "sandrun-") {
		t.Fatalf("reused label request did not bind to the new profile: %v", req)
	}
}

// TestGitHubLabelReuseCleanupTimeout holds the second registration deletion
// past the injected cleanup budget. The first deletion has succeeded by then.
func TestGitHubLabelReuseCleanupTimeout(t *testing.T) {
	t.Parallel()
	for _, update := range []bool{false, true} {
		name := "create"
		if update {
			name = "rename"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			const budget = 400 * time.Millisecond
			w := newGHWorld(t, worldOpts{labelClaimTimeout: budget})
			w.link(t, 501, "acme")
			w.link(t, 502, "beta")
			var destination string
			if update {
				destination = w.createProfile(t, ghProfile("destination", 0))
			}
			original := w.createProfile(t, ghProfile("linux", 1))
			eventually(t, "old profile warm in both pools", func() bool {
				return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 2
			})
			renameGitHubProfile(t, w, original)

			// Hold every deletion after the first until the test ends. The
			// server closes only after its handlers return.
			stop := make(chan struct{})
			t.Cleanup(func() { close(stop) })
			var deletes atomic.Int32
			w.gh.Update(func() {
				w.gh.DeleteGate = func(int64) {
					if deletes.Add(1) > 1 {
						<-stop
					}
				}
			})
			profilesBefore, auditsBefore := labelClaimRows(t, w)
			registrationsBefore := oldLabelRegistrations(w)

			start := time.Now()
			_, err := claimLinuxLabel(t, w, destination)
			wantCode(t, "cleanup budget expired while the caller waits", err, connect.CodeUnavailable)
			if elapsed := time.Since(start); elapsed < budget {
				t.Fatalf("returned after %s, before the %s cleanup budget", elapsed, budget)
			}
			if profilesAfter, auditsAfter := labelClaimRows(t, w); profilesAfter != profilesBefore || auditsAfter != auditsBefore {
				t.Fatalf("failed claim changed profiles %q -> %q or audit events %d -> %d", profilesBefore, profilesAfter, auditsBefore, auditsAfter)
			}
			if got := oldLabelRegistrations(w); got != registrationsBefore-1 {
				t.Fatalf("GitHub registrations after the timeout = %d, want %d: the one retired before it stays removed", got, registrationsBefore-1)
			}
		})
	}
}

// createProfileSuffix ends the path of the request that claims the label in
// the label reuse tests.
const createProfileSuffix = "/CreateRunnerProfile"

// claimWatch observes how one blocked GitHub runner deletion of a label claim
// ends on the server side. Its signals do not depend on the caller deadline.
type claimWatch struct {
	entered  chan struct{}
	canceled chan struct{}
	stop     chan struct{}
	// inFlight counts the running claim requests of SandRun. The watch counts
	// a deletion only while one runs, so deletions of background work do not
	// count, and an unseen handler fails the watch at the first step.
	inFlight func() int
	// suppressCancel makes the gate ignore the request context, as if the
	// deletion never learned that the caller gave up. The watch must then fail.
	suppressCancel bool

	enteredOnce, canceledOnce, releaseOnce sync.Once
}

func newClaimWatch(w *ghWorld, suppressCancel bool) *claimWatch {
	return &claimWatch{
		entered: make(chan struct{}), canceled: make(chan struct{}), stop: make(chan struct{}),
		inFlight:       func() int { return w.env.InFlightRequests(createProfileSuffix) },
		suppressCancel: suppressCancel,
	}
}

// gate blocks the GitHub runner deletion until the request context ends or
// the watch is released.
func (c *claimWatch) gate(ctx context.Context, _ int64) {
	// The handler can return before the fake sees the cancellation, so the
	// deletion counts as the claim's by the state at its start.
	fromClaim := c.inFlight() > 0
	if fromClaim {
		c.enteredOnce.Do(func() { close(c.entered) })
	}
	if c.suppressCancel {
		<-c.stop
		return
	}
	select {
	case <-ctx.Done():
		if fromClaim {
			c.canceledOnce.Do(func() { close(c.canceled) })
		}
	case <-c.stop:
	}
}

// release unblocks a deletion that is still waiting. It is safe to call twice.
func (c *claimWatch) release() { c.releaseOnce.Do(func() { close(c.stop) }) }

// awaitStep waits until ch is closed or the window ends. The window does not
// depend on the deadline of the caller of the claim.
func awaitStep(t pollT, window time.Duration, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(window):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// awaitClaimEnd waits for the three server-side steps of an abandoned label
// claim: the GitHub deletion starts, the deletion request is canceled, and the
// SandRun handler returns. Each wait uses its own window.
func (c *claimWatch) awaitClaimEnd(t pollT, window time.Duration) {
	t.Helper()
	awaitStep(t, window, "the fake GitHub to receive the runner deletion", c.entered)
	awaitStep(t, window, "the runner deletion request to be canceled", c.canceled)
	eventuallyWithin(t, window, "the SandRun handler of the claim to return", func() bool { return c.inFlight() == 0 })
}

// TestGitHubLabelReuseCallerDeadline is the control: when the caller gives up
// before the cleanup budget, its own code reaches the client. The claim must
// also stop on the server side before the test reads the rows, or the check
// would pass while the handler still held the cleanup open.
func TestGitHubLabelReuseCallerDeadline(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{labelClaimTimeout: time.Minute})
	w.link(t, 501, "acme")
	original := w.createProfile(t, ghProfile("linux", 1))
	eventually(t, "old profile warm", func() bool {
		return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1
	})
	renameGitHubProfile(t, w, original)
	watch := newClaimWatch(w, false)
	// The release stays unconditional so a failed wait cannot leave the
	// deletion blocked at teardown.
	t.Cleanup(watch.release)
	w.gh.Update(func() { w.gh.DeleteRequestGate = watch.gate })
	profilesBefore, auditsBefore := labelClaimRows(t, w)

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := claimLinuxLabelContext(ctx, t, w, "")
	wantCode(t, "caller deadline before the cleanup budget", err, connect.CodeDeadlineExceeded)
	watch.awaitClaimEnd(t, 10*time.Second)
	if profilesAfter, auditsAfter := labelClaimRows(t, w); profilesAfter != profilesBefore || auditsAfter != auditsBefore {
		t.Fatalf("canceled claim changed profiles %q -> %q or audit events %d -> %d", profilesBefore, profilesAfter, auditsBefore, auditsAfter)
	}
}

// TestGitHubLabelReuseCallerDeadlineWatchFailsWhenInert runs the watch against
// a gate that never reports the cancellation. The watch must fail within its
// own window and name the missing step, so a regression that stops the server
// from canceling the deletion cannot pass unnoticed.
func TestGitHubLabelReuseCallerDeadlineWatchFailsWhenInert(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{labelClaimTimeout: time.Minute})
	w.link(t, 501, "acme")
	original := w.createProfile(t, ghProfile("linux", 1))
	eventually(t, "old profile warm", func() bool {
		return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1
	})
	renameGitHubProfile(t, w, original)
	watch := newClaimWatch(w, true)
	t.Cleanup(watch.release)
	w.gh.Update(func() { w.gh.DeleteRequestGate = watch.gate })

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := claimLinuxLabelContext(ctx, t, w, "")
	wantCode(t, "caller deadline before the cleanup budget", err, connect.CodeDeadlineExceeded)

	// The caller gives up after 300ms, but the deletion reaches the fake GitHub
	// on the server side and a loaded runner can delay it past the short window
	// below. Wait for that first step with the full window, so the short window
	// only measures how long the watch takes to fail on the missing cancellation.
	awaitStep(t, 10*time.Second, "the fake GitHub to receive the runner deletion", watch.entered)

	rt := &recordT{ctx: t.Context(), failed: make(chan string, 1)}
	msg, took := runPoll(t, rt, 10*time.Second, func() { watch.awaitClaimEnd(rt, 500*time.Millisecond) })
	if !strings.Contains(msg, "the runner deletion request to be canceled") {
		t.Fatalf("inert watch reported %q, want the missing cancellation", msg)
	}
	if took > 3*time.Second {
		t.Fatalf("inert watch failed after %v, want about its 500ms window", took)
	}
}

// oldLabelRegistrations counts the GitHub registrations that still carry the reused label.
// A renamed profile may register replacement runners under its new label.
func oldLabelRegistrations(w *ghWorld) int {
	n := 0
	for _, reg := range w.gh.Runners() {
		if slices.ContainsFunc(reg.Labels, func(label string) bool { return strings.EqualFold(label, reusedGitHubLabel) }) {
			n++
		}
	}
	return n
}

// labelClaimRows returns the profile names and the audit event count of the organization.
func labelClaimRows(t *testing.T, w *ghWorld) (string, int) {
	t.Helper()
	var names string
	var audits int
	if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT
		(SELECT coalesce(string_agg(name, ',' ORDER BY name), '') FROM runner_profiles WHERE organization_id = $1),
		(SELECT count(*) FROM audit_events WHERE organization_id = $1)`, w.org.ID).Scan(&names, &audits); err != nil {
		t.Fatal(err)
	}
	return names, audits
}

// failedUnsettledWorld returns a world whose only runner failed after an
// uncertain JIT attempt: GitHub answered 503 and no runner ID was stored.
func failedUnsettledWorld(t *testing.T) (*ghWorld, string) {
	t.Helper()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	ctx := t.Context()
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 0))
	w.gh.Update(func() { w.gh.FailJIT = http.StatusServiceUnavailable })
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	w.l.Engine.Pass(ctx, w.org.ID)
	done := make(chan error, 1)
	go func() { done <- w.l.Engine.RunReconciler(ctx) }()
	t.Cleanup(func() { <-done })
	eventually(t, "runner start to fail after the GitHub 503", func() bool {
		return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_FAILED)) == 1
	})
	renameGitHubProfile(t, w, profileID)
	return w, w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_FAILED)[0].GetRunnerId()
}

// TestGitHubLabelReuseKeepsUnresolvedRegistration covers a failed runner
// whose JIT response was lost. An empty lookup by name does not prove that
// GitHub holds no registration, so the reservation keeps blocking reuse.
func TestGitHubLabelReuseKeepsUnresolvedRegistration(t *testing.T) {
	t.Parallel()
	for _, update := range []bool{false, true} {
		name := "create"
		if update {
			name = "rename"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, runnerID := failedUnsettledWorld(t)
			var destination string
			if update {
				destination = w.createProfile(t, ghProfile("destination", 0))
			}
			profilesBefore, auditsBefore := labelClaimRows(t, w)
			_, err := claimLinuxLabel(t, w, destination)
			wantCode(t, "reuse with an unconfirmed JIT attempt", err, connect.CodeFailedPrecondition)
			if profilesAfter, auditsAfter := labelClaimRows(t, w); profilesAfter != profilesBefore || auditsAfter != auditsBefore {
				t.Fatalf("failed claim changed profiles %q -> %q or audit events %d -> %d", profilesBefore, profilesAfter, auditsBefore, auditsAfter)
			}
			var removed bool
			if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT registration_removed FROM github_runners WHERE runner_id = $1", runnerID).Scan(&removed); err != nil {
				t.Fatal(err)
			}
			if removed {
				t.Fatal("the unresolved registration was marked removed")
			}
		})
	}
}

// TestGitHubLabelReuseClearsProvenRegistration covers the two ways a failed
// runner's reservation can clear: GitHub confirms the deletion after a lookup
// finds the registration, or the row proves that no JIT attempt exists.
func TestGitHubLabelReuseClearsProvenRegistration(t *testing.T) {
	t.Parallel()
	t.Run("lookup finds the registration", func(t *testing.T) {
		t.Parallel()
		w, runnerID := failedUnsettledWorld(t)
		w.gh.Update(func() { w.gh.FailJIT = 0 })
		// The lost response did register the runner at GitHub.
		w.gh.AddRunner(501, "sandrun-"+runnerID, reusedGitHubLabel)
		if _, err := claimLinuxLabel(t, w, ""); err != nil {
			t.Fatal(err)
		}
		if _, exists := w.gh.RunnerByName("sandrun-" + runnerID); exists {
			t.Fatal("the found registration survived the label claim")
		}
	})
	t.Run("no JIT attempt exists", func(t *testing.T) {
		t.Parallel()
		w, runnerID := failedUnsettledWorld(t)
		if _, err := w.env.DB.Pool.Exec(t.Context(), "UPDATE github_runners SET jit_not_attempted = true WHERE runner_id = $1", runnerID); err != nil {
			t.Fatal(err)
		}
		if _, err := claimLinuxLabel(t, w, ""); err != nil {
			t.Fatal(err)
		}
	})
}

// interruptedStartWorld returns a world whose first lease holder stopped while
// its JIT request was in flight. The runner is still PREPARING, its row holds
// the former label with a JIT attempt marker and no runner ID, and the profile
// was renamed afterwards. With registered, the lost request did register the
// runner at GitHub. The next lease holder runs on the replica.
func interruptedStartWorld(t *testing.T, registered bool) (*ghWorld, string) {
	t.Helper()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 0))
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	// The gate holds the first request unanswered and unregistered until the
	// test ends. Later requests do not wait.
	w.gh.Update(func() {
		w.gh.JITGate = func() {
			first := false
			once.Do(func() { first = true })
			if first {
				close(entered)
				<-release
			}
		}
	})
	t.Cleanup(func() { close(release) })
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	stopDrivers := runSurplusTestDrivers(t, w)
	w.l.Engine.Pass(t.Context(), w.org.ID)
	awaitUnlinkStep(t, "first JIT request", entered)
	stopDrivers()
	preparing := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
	if len(preparing) != 1 {
		t.Fatalf("preparing runners = %d, want 1", len(preparing))
	}
	runnerID := preparing[0].GetRunnerId()
	// The rename is written directly. The API rename also queues a cleanup
	// check, and the new lease holder would run it concurrently with the
	// start retry that this test observes.
	if _, err := w.env.DB.Pool.Exec(t.Context(), "UPDATE runner_profiles SET name = 'renamed' WHERE runner_profile_id = $1", profileID); err != nil {
		t.Fatal(err)
	}
	// The queued delivery left a pending cleanup check. Drop it so that the new
	// lease holder does not remove the runner as renamed before the retry.
	if _, err := w.env.DB.Pool.Exec(t.Context(), "DELETE FROM github_surplus_checks WHERE organization_id = $1", w.org.ID); err != nil {
		t.Fatal(err)
	}
	w.env.Stop()
	if registered {
		w.gh.AddRunner(501, "sandrun-"+runnerID, reusedGitHubLabel)
	}
	if _, err := w.env.DB.Pool.Exec(t.Context(), "DELETE FROM instance_leases WHERE lease_name = $1 AND holder = 'manual-dispatch'", lease.Name); err != nil {
		t.Fatal(err)
	}
	w.env = w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{OwnSand: w.os, GitHub: w.githubOptions(w.env.Clock.Now)}, &layers.Layers{}))
	return w, runnerID
}

// TestStartRetryKeepsUnsettledLabelReserved covers a start retry after a lease
// handover and a profile rename. The name lookup of the retry finds nothing, so
// SandRun cannot tell whether the first JIT attempt registered a runner. The
// retry must not publish the new label: that would release the former label
// while the first attempt can still hold a registration.
func TestStartRetryKeepsUnsettledLabelReserved(t *testing.T) {
	t.Parallel()
	w, runnerID := interruptedStartWorld(t, false)
	// The failed runner can move on to deletion before a poll sees FAILED.
	eventually(t, "the retry to fail without a confirmed removal", func() bool {
		return strings.Contains(w.env.Logs.String(), errUnsettledText)
	})
	var label string
	var removed bool
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT github_label, registration_removed FROM github_runners WHERE runner_id = $1", runnerID).
		Scan(&label, &removed); err != nil || label != reusedGitHubLabel || removed {
		t.Fatalf("stored label = %q, removed = %v, error = %v; want the former label still reserved", label, removed, err)
	}
	_, err := claimLinuxLabel(t, w, "")
	wantCode(t, "reuse while the retry left the registration unsettled", err, connect.CodeFailedPrecondition)
}

// TestStartRetryRegistersCurrentLabelAfterConfirmedRemoval covers the same
// retry when the name lookup finds the earlier registration. GitHub confirms
// the removal, so SandRun releases the former label and registers the runner
// with the current label of the profile.
func TestStartRetryRegistersCurrentLabelAfterConfirmedRemoval(t *testing.T) {
	t.Parallel()
	w, runnerID := interruptedStartWorld(t, true)
	eventually(t, "registration with the current label", func() bool {
		return registrationHasLabel(t, w.env.DB.Pool, runnerID, renamedLabel)
	})
	assertRegistrationLabel(t, w, runnerID, renamedLabel, "acme")
}
