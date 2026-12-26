// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"net/http"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

const renamedOrganization = "acme-renamed"

// newRenamedOrganizationWorld returns a world with one registered warm runner
// of the profile "linux" whose GitHub organization was renamed without a
// webhook, so the stored login is the former one.
func newRenamedOrganizationWorld(t *testing.T) (*ghWorld, string, int64) {
	t.Helper()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 1))
	runSurplusTestDrivers(t, w)
	w.l.Engine.Pass(t.Context(), w.org.ID)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	eventually(t, "a registered warm runner", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
	runnerID := w.runnersIn(t, waiting)[0].GetRunnerId()
	reg, ok := w.gh.RunnerByName("sandrun-" + runnerID)
	if !ok {
		t.Fatal("the warm runner has no GitHub registration")
	}
	w.gh.SetAccountLogin(501, renamedOrganization)
	return w, runnerID, reg.ID
}

func registrationRemoved(t *testing.T, w *ghWorld, runnerID string) bool {
	t.Helper()
	var removed bool
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT registration_removed FROM github_runners WHERE runner_id = $1", runnerID).Scan(&removed); err != nil {
		t.Fatal(err)
	}
	return removed
}

// setLinkedAccountID overwrites the account ID of the link of installation
// 501, whose account the fake reports as 5010.
func setLinkedAccountID(t *testing.T, w *ghWorld, accountID int64) {
	t.Helper()
	tag, err := w.env.DB.Pool.Exec(t.Context(), "UPDATE github_installations SET github_account_id = $1 WHERE github_installation_id = 501", accountID)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("set the linked account ID: rows %d, error %v", tag.RowsAffected(), err)
	}
}

// TestLinkRequiresAccountID: an installation list that omits the account ID
// cannot establish a link, because SandRun could never check the account
// again.
func TestLinkRequiresAccountID(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	inst := w.gh.AddInstallation(501, "acme", "Organization", "octo")
	w.gh.Update(func() { inst.Account.ID = 0 })
	state := w.installState(t, w.org.Admin)
	w.gh.AddCode("code-501", "octo")
	_, err := w.env.User(w.org.Admin).GitHub.LinkGitHubInstallation(t.Context(), connect.NewRequest(&sandrunv1.LinkGitHubInstallationRequest{
		OrganizationId: w.org.ID, GithubInstallationId: 501, Code: "code-501", State: state}))
	wantCode(t, "link without an account ID", err, connect.CodeUnavailable)
	var links int
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM github_installations").Scan(&links); err != nil {
		t.Fatal(err)
	}
	if links != 0 {
		t.Fatalf("stored links = %d, want none", links)
	}
}

// TestRunnerCleanupFollowsOrganizationRename: GitHub answers the former login
// of a renamed organization with 404 for every runner endpoint. Cleanup resolves
// the current login of the installation by its numeric ID and removes the exact
// runner under it, and it never touches a runner of the organization that took
// over the former login.
func TestRunnerCleanupFollowsOrganizationRename(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		reassigned bool
	}{
		{name: "login unused"},
		{name: "former login reassigned", reassigned: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w, runnerID, _ := newRenamedOrganizationWorld(t)
			if tc.reassigned {
				w.gh.AddInstallation(777, "acme", "Organization")
				w.gh.AddRunner(777, "sandrun-"+runnerID, "sandrun-linux")
			}
			if _, err := w.env.User(w.org.Admin).Work.DeleteRunner(t.Context(), connect.NewRequest(&sandrunv1.DeleteRunnerRequest{
				OrganizationId: w.org.ID, RunnerId: runnerID,
			})); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the runner deleted", func() bool {
				return w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
			})
			if !registrationRemoved(t, w, runnerID) {
				t.Fatal("cleanup did not record the removal")
			}
			remaining := 0
			for _, r := range w.gh.Runners() {
				if r.Org == renamedOrganization {
					t.Fatalf("the registration %d of the renamed organization is still present", r.ID)
				}
				remaining++
			}
			if want := map[bool]int{false: 0, true: 1}[tc.reassigned]; remaining != want {
				t.Fatalf("registrations left = %d, want %d: the runner of the organization with the reused login stays", remaining, want)
			}
		})
	}
}

// TestRunnerRemovalLeavesAmbiguousAnswersPending: a failed installation lookup
// and a 404 that an organization listing contradicts both leave the removal
// marker unset and the registration in place, so the label stays reserved and
// cleanup runs again. Once GitHub gives a clear answer, the removal completes.
func TestRunnerRemovalLeavesAmbiguousAnswersPending(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		inject func(w *ghWorld)
		clear  func(w *ghWorld)
	}{
		{name: "failed installation lookup",
			inject: func(w *ghWorld) { w.gh.Update(func() { w.gh.FailInstallationLookup = http.StatusInternalServerError }) }},
		{name: "unknown linked account ID",
			inject: func(w *ghWorld) { setLinkedAccountID(t, w, 0) },
			clear:  func(w *ghWorld) { setLinkedAccountID(t, w, 5010) }},
		{name: "another account",
			inject: func(w *ghWorld) { setLinkedAccountID(t, w, 5011) },
			clear:  func(w *ghWorld) { setLinkedAccountID(t, w, 5010) }},
		{name: "404 for a listed runner",
			inject: func(w *ghWorld) { w.gh.Update(func() { w.gh.FailDelete = http.StatusNotFound }) },
			clear:  func(w *ghWorld) { w.gh.Update(func() { w.gh.FailDelete = 0 }) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w, runnerID, regID := newRenamedOrganizationWorld(t)
			renameGitHubProfile(t, w, w.runner(t, runnerID).GetRunnerProfileId())
			tc.inject(w)
			_, err := claimLinuxLabel(t, w, "")
			wantCode(t, "claim of the label while the removal is ambiguous", err, connect.CodeUnavailable)
			if registrationRemoved(t, w, runnerID) {
				t.Fatal("an ambiguous answer advanced the removal marker")
			}
			if w.runner(t, runnerID).GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
				t.Fatal("an ambiguous answer changed the runner")
			}
			stillRegistered := false
			for _, r := range w.gh.Runners() {
				stillRegistered = stillRegistered || r.ID == regID
			}
			if !stillRegistered {
				t.Fatal("the registration disappeared although no removal was confirmed")
			}

			if tc.clear != nil {
				tc.clear(w)
			}
			if _, err := claimLinuxLabel(t, w, ""); err != nil {
				t.Fatalf("claim after a clear answer: %v", err)
			}
			for _, r := range w.gh.Runners() {
				if r.ID == regID {
					t.Fatal("the registration survived the retried removal")
				}
			}
		})
	}
}

// TestRunnerRemovalWaitsForCompleteListing: a listing that reports more
// runners than it returns cannot confirm the absence after a DELETE 404, so
// the removal stays pending until a complete listing confirms it.
func TestRunnerRemovalWaitsForCompleteListing(t *testing.T) {
	t.Parallel()
	w, runnerID, regID := newRenamedOrganizationWorld(t)
	renameGitHubProfile(t, w, w.runner(t, runnerID).GetRunnerProfileId())
	w.gh.ForgetRunner(regID)
	w.gh.Update(func() { w.gh.UnreturnedRunners = 1 })
	_, err := claimLinuxLabel(t, w, "")
	wantCode(t, "claim of the label while the listing is incomplete", err, connect.CodeUnavailable)
	if registrationRemoved(t, w, runnerID) {
		t.Fatal("an incomplete listing advanced the removal marker")
	}
	if w.runner(t, runnerID).GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
		t.Fatal("an incomplete listing changed the runner")
	}

	w.gh.Update(func() { w.gh.UnreturnedRunners = 0 })
	if _, err := claimLinuxLabel(t, w, ""); err != nil {
		t.Fatalf("claim after a complete listing: %v", err)
	}
	if !registrationRemoved(t, w, runnerID) {
		t.Fatal("the complete listing did not confirm the removal")
	}
}

// TestRecoveredSurplusClaimFollowsOrganizationRename: a worker recovers a claim
// for a registered runner after the organization was renamed without a webhook.
// The registration still exists, so the recovery must recheck demand before it
// removes anything, and it must finish the removal of a registration that
// GitHub confirms absent.
func TestRecoveredSurplusClaimFollowsOrganizationRename(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		present    bool
		incomplete bool
	}{
		{name: "present registration", present: true},
		{name: "absent registration"},
		{name: "absent from an incomplete listing", incomplete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			runnerID := prepareSurplusRunner(t, w)
			reg, ok := w.gh.RunnerByName("sandrun-" + runnerID)
			if !ok {
				t.Fatal("the runner has no GitHub registration")
			}
			tag, err := w.env.DB.Pool.Exec(t.Context(), `UPDATE github_surplus_checks SET claimed_runner_id = $2, claimed_registration_id = $3
				WHERE organization_id = $1`, w.org.ID, runnerID, reg.ID)
			if err != nil || tag.RowsAffected() != 1 {
				t.Fatalf("record the claim: rows %d, error %v", tag.RowsAffected(), err)
			}
			w.gh.SetAccountLogin(501, renamedOrganization)
			if !tc.present {
				w.gh.ForgetRunner(reg.ID)
			} else {
				// The claim came from an earlier pass. A job queued since then, so
				// the pool needs the runner.
				w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
			}
			if tc.incomplete {
				w.gh.Update(func() { w.gh.UnreturnedRunners = 1 })
			}
			w.l.GitHub.CheckSurplusOnce(t.Context())

			if tc.incomplete {
				if registrationRemoved(t, w, runnerID) {
					t.Fatal("an incomplete listing advanced the removal marker")
				}
				if w.runner(t, runnerID).GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
					t.Fatal("an incomplete listing changed the runner")
				}
				return
			}
			if tc.present {
				if w.gh.Calls("delete_runner") != 0 {
					t.Fatal("recovery deleted the registration of a runner that queued demand needs")
				}
				if _, ok := w.gh.RunnerByName("sandrun-" + runnerID); !ok || registrationRemoved(t, w, runnerID) {
					t.Fatal("recovery removed the registration or recorded its removal")
				}
				if w.runner(t, runnerID).GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
					t.Fatal("recovery changed the runner that the queued job needs")
				}
				return
			}
			eventually(t, "the runner of the absent registration deleted", func() bool {
				return w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
			})
			if !registrationRemoved(t, w, runnerID) {
				t.Fatal("recovery did not record the confirmed removal")
			}
		})
	}
}
